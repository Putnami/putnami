import { useLogger } from '@putnami/runtime';
import { configServerTimeoutFromEnv } from './remote-retry';
import { asyncFetch, type SyncFetchRequest, type SyncFetchResponse, syncFetch } from './sync-fetch';
import {
  CONFIG_SERVER_TOKEN_ENV_NAMES,
  discoverTokenSource,
  resolveBearerAsync,
  type TokenSource,
} from './token-source';

/**
 * The header that carries the Putnami workload token beside the Google ID
 * token in `Authorization`, which the platform services check until they
 * verify the workload token.
 */
export const WORKLOAD_TOKEN_HEADER = 'X-Putnami-Workload-Token';

/**
 * The environment variable that names the collector Putnami configures for the
 * workload. Runtime stamps it beside `OTEL_EXPORTER_OTLP_ENDPOINT`; a push
 * presents the workload token only to its origin, never to a collector a user
 * set.
 */
export const PLATFORM_COLLECTOR_ENV = 'PUTNAMI_TELEMETRY_COLLECTOR_URL';

/** The environment variable that carries the revision's opaque boot reference. */
export const PREPARED_BOOT_BINDING_ENV = 'PUTNAMI_CONFIG_BOOT_BINDING';

const WORKLOAD_TOKEN_PATH = '/internal/config/prepared-configuration/workload-token';
const BOOT_REFERENCE_PATTERN = /^pcb_[A-Za-z0-9_-]{43}$/;
const MAX_TOKEN_BYTES = 64 * 1024;
const MINUTE_MS = 60_000;
const DEFAULT_TIMEOUT_MS = 5000;
/** A token is no longer presented this long before it expires. */
const EXPIRY_SKEW_MS = 30_000;
/** A token is refreshed no sooner than this after it arrives. */
const MIN_REFRESH_MS = 1000;
const RETRY_INITIAL_MS = 30_000;
const RETRY_MAX_MS = 5 * 60_000;
/** The longest life Config gives a token; a later expiry is held as this one. */
const MAX_LIFETIME_MS = 60 * MINUTE_MS;

/** A scheduled refresh, cancelled when a newer one replaces it. */
export interface WorkloadTokenTimer {
  cancel(): void;
}

/** Options of {@link WorkloadTokens}. Tests inject the clock, the timers and the fetches. */
export interface WorkloadTokensOptions {
  /** Config's origin, such as `https://config.example`. */
  origin: string;
  /** The revision's opaque boot reference (`pcb_…`). */
  reference: string;
  /** The Google ID token of the request, the same credential as the config and secrets sources. */
  tokenSource: TokenSource;
  /** Timeout of one request. Default 5 s. */
  timeoutMs?: number;
  now?: () => number;
  schedule?: (run: () => void, delayMs: number) => WorkloadTokenTimer;
  fetchSync?: (request: SyncFetchRequest) => SyncFetchResponse;
  fetchAsync?: (request: SyncFetchRequest) => Promise<SyncFetchResponse>;
}

type Answer = { token: string; expiresAt: number } | { failure: string; status?: number };

/** A compact JWS: three base64url parts. Any other token is no token. */
const COMPACT_JWS = /^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$/;

/**
 * Holds the Putnami workload token Config issues for the revision's boot
 * reference. The token lives in memory only and is never logged.
 *
 * This package has no prepared boot source, so the token comes from Config's
 * workload-token route, asked with the boot reference and the workload's
 * Google ID token: synchronously on the first config or secrets load, or on
 * the first telemetry push when no remote source loads. It is refreshed at two
 * thirds of its life. A failure, a Config that issues no token included, logs
 * its cause, keeps a held token until it expires, and tries again with
 * backoff, unless Config has no token route or the holder is stopped; without
 * a token, calls carry the Google ID token alone.
 */
export class WorkloadTokens {
  private token: string | undefined;
  private expiresAt = 0;
  private asked = false;
  private failures = 0;
  private timer: WorkloadTokenTimer | undefined;
  private inflight: Promise<void> | undefined;
  private stopped = false;
  /** Increases with every token held. */
  private generation = 0;
  /** The generation each consumer saw refused; it presents no token until a newer one. */
  private readonly refused = new Map<string, number>();
  private readonly now: () => number;
  private readonly schedule: (run: () => void, delayMs: number) => WorkloadTokenTimer;
  private readonly fetchSync: (request: SyncFetchRequest) => SyncFetchResponse;
  private readonly fetchAsync: (request: SyncFetchRequest) => Promise<SyncFetchResponse>;

  constructor(private readonly options: WorkloadTokensOptions) {
    this.now = options.now ?? Date.now;
    this.schedule = options.schedule ?? scheduleUnref;
    this.fetchSync = options.fetchSync ?? syncFetch;
    this.fetchAsync = options.fetchAsync ?? asyncFetch;
  }

  /** The held token while it has not expired. */
  current(): string | undefined {
    return this.token && this.now() < this.expiresAt - EXPIRY_SKEW_MS ? this.token : undefined;
  }

  /**
   * The held token, asking Config once, synchronously, the first time. It
   * never throws: a failure answers `undefined`.
   */
  ensureSync(): string | undefined {
    if (!this.asked) {
      this.asked = true;
      let answer: Answer;
      try {
        const bearer = this.options.tokenSource.token();
        answer = bearer ? this.read(() => this.fetchSync(this.request(bearer))) : noBearer();
      } catch {
        answer = noBearer();
      }
      this.settle(answer);
    }
    return this.current();
  }

  /**
   * The token `consumer` presents: the held token, asked synchronously the
   * first time, unless that consumer saw it refused and no newer token has
   * arrived since.
   */
  presentSync(consumer: string): string | undefined {
    const token = this.ensureSync();
    return token && this.refused.get(consumer) !== this.generation ? token : undefined;
  }

  /** {@link presentSync} without blocking the event loop. */
  async present(consumer: string): Promise<string | undefined> {
    const token = await this.ensure();
    return token && this.refused.get(consumer) !== this.generation ? token : undefined;
  }

  /**
   * Records that a service refused `presented`, the token `consumer` sent:
   * while that token is the held one, the consumer presents none. A newer
   * token held meanwhile stays presentable. The first refusal of a token
   * logs, without the token: a 401 or 403 as a refusal, a 5xx as a token the
   * service could not check.
   */
  refuse(consumer: string, status: number, presented: string): void {
    if (presented !== this.token || this.refused.get(consumer) === this.generation) return;
    this.refused.set(consumer, this.generation);
    const refused = status === 401 || status === 403;
    log(
      refused ? 'warn' : 'info',
      `${consumer} ${refused ? 'refused' : 'could not check'} the workload token; its calls carry the Google ID token alone until the next token`,
      { status },
    );
  }

  /** {@link ensureSync} without blocking the event loop. */
  async ensure(): Promise<string | undefined> {
    if (!this.asked) {
      this.asked = true;
      await this.refresh();
    }
    return this.current();
  }

  /** The header that presents the held token, or `undefined` when none is held. */
  headers(): Record<string, string> | undefined {
    const token = this.current();
    return token ? { [WORKLOAD_TOKEN_HEADER]: token } : undefined;
  }

  /** Cancels the scheduled refresh; a refresh in flight schedules no other. */
  stop(): void {
    this.stopped = true;
    this.timer?.cancel();
    this.timer = undefined;
  }

  /** Asks Config once, without blocking; concurrent callers share the request. */
  private refresh(): Promise<void> {
    this.inflight ??= (async () => {
      try {
        let answer: Answer;
        try {
          const bearer = await resolveBearerAsync(this.options.tokenSource, undefined);
          answer = bearer ? await this.readAsync(this.request(bearer)) : noBearer();
        } catch {
          answer = noBearer();
        }
        this.settle(answer);
      } catch {
        // settle never throws; a refresh never rejects.
      } finally {
        this.inflight = undefined;
      }
    })();
    return this.inflight;
  }

  private request(bearer: string): SyncFetchRequest {
    return {
      url: `${this.options.origin}${WORKLOAD_TOKEN_PATH}`,
      method: 'POST',
      headers: { Authorization: `Bearer ${bearer}`, 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify({ reference: this.options.reference }),
      timeoutMs: this.options.timeoutMs ?? DEFAULT_TIMEOUT_MS,
      throwOnHttpError: false,
      followRedirects: false,
    };
  }

  private read(fetch: () => SyncFetchResponse): Answer {
    try {
      return parseAnswer(fetch(), this.now());
    } catch {
      return { failure: 'the workload token route is unreachable' };
    }
  }

  private async readAsync(request: SyncFetchRequest): Promise<Answer> {
    try {
      return parseAnswer(await this.fetchAsync(request), this.now());
    } catch {
      return { failure: 'the workload token route is unreachable' };
    }
  }

  private settle(answer: Answer): void {
    if ('token' in answer) {
      this.token = answer.token;
      this.expiresAt = Math.min(answer.expiresAt, this.now() + MAX_LIFETIME_MS);
      this.failures = 0;
      this.generation += 1;
      this.arm(Math.max(MIN_REFRESH_MS, Math.floor(((this.expiresAt - this.now()) * 2) / 3)));
      return;
    }
    this.failures += 1;
    // A Config whose issuance is off (503), or one without the route (404),
    // is not an incident while no token was ever held: it logs at info, and
    // the route is asked again at the longest interval after a 503 and never
    // after a 404. The first failure of any other streak warns; the next
    // ones of a streak are debug records.
    const quiet = this.generation === 0 && (answer.status === 404 || answer.status === 503);
    const noRoute = quiet && answer.status === 404;
    const retryMs = quiet ? RETRY_MAX_MS : Math.min(RETRY_MAX_MS, RETRY_INITIAL_MS * 2 ** (this.failures - 1));
    const level = this.failures > 1 ? 'debug' : quiet ? 'info' : 'warn';
    log(
      level,
      this.token
        ? 'workload token refresh failed; the held token stays until it expires and calls then carry the Google ID token alone'
        : 'no workload token from Config; calls carry the Google ID token alone',
      // A record names a retry only when one is scheduled: never after a quiet 404, nor once stopped.
      { cause: answer.failure, attempt: this.failures, retryMs: noRoute || this.stopped ? undefined : retryMs },
    );
    if (noRoute) return;
    this.arm(retryMs);
  }

  private arm(delayMs: number): void {
    if (this.stopped) return;
    this.timer?.cancel();
    this.timer = this.schedule(() => {
      void this.refresh();
    }, delayMs);
  }
}

/** Logs a record of the holder; a failing logger never reaches the caller. */
function log(level: 'debug' | 'info' | 'warn', message: string, fields: Record<string, unknown>): void {
  try {
    useLogger('workload-token')[level](message, fields);
  } catch {
    // Logging is best effort.
  }
}

/** Statuses by which a service refuses a token it was presented. */
function refusesToken(status: number): boolean {
  return status === 401 || status === 403 || status >= 500;
}

/** `request` without the workload token. */
export function withoutWorkloadToken(request: SyncFetchRequest): SyncFetchRequest {
  const { [WORKLOAD_TOKEN_HEADER]: _token, ...headers } = request.headers ?? {};
  return { ...request, headers, followRedirects: true };
}

/**
 * Sends `request`; when it carried the workload token and the service answers
 * 401, 403 or 5xx, records the refusal for `consumer` and sends it again at
 * once without the token.
 */
export function fetchPresentingSync(
  tokens: WorkloadTokens | undefined,
  consumer: string,
  request: SyncFetchRequest,
): SyncFetchResponse {
  const response = syncFetch(request);
  const presented = request.headers?.[WORKLOAD_TOKEN_HEADER];
  if (!tokens || !presented || !refusesToken(response.status)) return response;
  tokens.refuse(consumer, response.status, presented);
  return syncFetch(withoutWorkloadToken(request));
}

/** {@link fetchPresentingSync} without blocking the event loop. */
export async function fetchPresentingAsync(
  tokens: WorkloadTokens | undefined,
  consumer: string,
  request: SyncFetchRequest,
): Promise<SyncFetchResponse> {
  const response = await asyncFetch(request);
  const presented = request.headers?.[WORKLOAD_TOKEN_HEADER];
  if (!tokens || !presented || !refusesToken(response.status)) return response;
  tokens.refuse(consumer, response.status, presented);
  return asyncFetch(withoutWorkloadToken(request));
}

function noBearer(): Answer {
  return { failure: 'the Google ID token of the request is unavailable' };
}

/** Reads a WorkloadToken answer. A failure never carries the token. */
function parseAnswer(response: SyncFetchResponse, now: number): Answer {
  if (response.status !== 200) {
    return { failure: `the workload token route answered HTTP ${response.status}`, status: response.status };
  }
  if (response.body.length > MAX_TOKEN_BYTES) {
    return { failure: 'the workload token answer exceeds its limit' };
  }
  let answer: { token?: unknown; expiresAt?: unknown };
  try {
    answer = JSON.parse(response.body) as { token?: unknown; expiresAt?: unknown };
  } catch {
    return { failure: 'the workload token answer is not JSON' };
  }
  const token = typeof answer?.token === 'string' ? answer.token : '';
  if (token.length > MAX_TOKEN_BYTES || !COMPACT_JWS.test(token)) {
    return { failure: 'the workload token is malformed' };
  }
  const expiresAt = typeof answer.expiresAt === 'string' ? Date.parse(answer.expiresAt) : Number.NaN;
  if (Number.isNaN(expiresAt)) {
    return { failure: 'the workload token expiry is not an RFC 3339 time' };
  }
  if (now >= expiresAt - EXPIRY_SKEW_MS) {
    return { failure: 'the workload token is already expired' };
  }
  return { token, expiresAt };
}

function scheduleUnref(run: () => void, delayMs: number): WorkloadTokenTimer {
  const handle = setTimeout(run, delayMs);
  if (typeof handle === 'object' && handle && 'unref' in handle) handle.unref();
  return { cancel: () => clearTimeout(handle) };
}

let discovered: { key: string; tokens: WorkloadTokens | undefined } | undefined;

/**
 * The process-wide holder for the environment: present when
 * `PUTNAMI_CONFIG_BOOT_BINDING` holds a boot reference and `CONFIG_SERVER_URL`
 * names Config over HTTPS (plain HTTP only to a loopback host). The token is
 * asked of that URL's origin, with the Google ID token the config and secrets
 * sources send. One holder serves every caller while the environment does not
 * change.
 */
export function discoverWorkloadTokens(): WorkloadTokens | undefined {
  const reference = process.env[PREPARED_BOOT_BINDING_ENV]?.trim() ?? '';
  const serverUrl = process.env['CONFIG_SERVER_URL']?.trim() ?? '';
  const key = JSON.stringify([
    reference,
    serverUrl,
    process.env['CONFIG_SERVER_AUDIENCE'],
    process.env['PUTNAMI_CLOUD_TOKEN'],
    process.env['CONFIG_SERVER_TOKEN'],
    process.env['PUTNAMI_TOKEN'],
    process.env['K_SERVICE'],
    process.env['GOOGLE_CLOUD_PROJECT'],
  ]);
  if (discovered?.key === key) return discovered.tokens;
  discovered?.tokens?.stop();
  const origin = platformOrigin(serverUrl);
  // Like the prepared boot, the token is never asked without a credential.
  const credentialed =
    CONFIG_SERVER_TOKEN_ENV_NAMES.some((name) => process.env[name]?.trim()) ||
    Boolean(process.env['K_SERVICE'] || process.env['GOOGLE_CLOUD_PROJECT']);
  const tokens =
    origin && credentialed && BOOT_REFERENCE_PATTERN.test(reference)
      ? new WorkloadTokens({
          origin,
          reference,
          tokenSource: discoverTokenSource(serverUrl),
          timeoutMs: configServerTimeoutFromEnv(),
        })
      : undefined;
  discovered = { key, tokens };
  return tokens;
}

/**
 * The origin of a platform URL a token may travel to, or `undefined`: scheme
 * and host in lower case, the scheme's default port dropped. Only https, or
 * http to a loopback host, qualifies; a URL with user information or a host
 * outside ASCII does not. The Go runtime applies the same rule.
 */
export function platformOrigin(raw: string | undefined): string | undefined {
  const text = raw?.trim() ?? '';
  if ([...text].some((character) => character.charCodeAt(0) > 0x7f)) return undefined;
  let url: URL;
  try {
    url = new URL(text);
  } catch {
    return undefined;
  }
  if (url.username || url.password) return undefined;
  if (url.protocol !== 'https:' && !(url.protocol === 'http:' && platformLoopbackHost(url.hostname))) return undefined;
  return url.origin;
}

/** Whether a URL host is localhost, an IPv4 address in 127.0.0.0/8 or the IPv6 address ::1. */
function platformLoopbackHost(hostname: string): boolean {
  return hostname === 'localhost' || hostname === '[::1]' || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(hostname);
}

/**
 * The telemetry header source `register` installs: every push to the
 * collector Putnami configures (the origin of `PUTNAMI_TELEMETRY_COLLECTOR_URL`)
 * presents the held workload token, asked once the first time. A push to any
 * other endpoint gets no header.
 */
export async function cloudTelemetryHeaderSource(endpoint: string): Promise<Record<string, string> | undefined> {
  const platform = platformOrigin(process.env[PLATFORM_COLLECTOR_ENV]);
  if (!platform || platformOrigin(endpoint) !== platform) return undefined;
  const tokens = discoverWorkloadTokens();
  if (!tokens) return undefined;
  await tokens.ensure();
  return tokens.headers();
}

/** Forgets the process-wide holder. A config-loader reset hook. */
export function resetWorkloadTokensForTest(): void {
  discovered?.tokens?.stop();
  discovered = undefined;
}
