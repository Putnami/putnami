/**
 * Collector access — the bearer of each push and the warnings a collector's
 * answers raise, shared by the telemetry plugin and the OTLP log sink.
 */

import { getTelemetryHeaderSource, getTelemetryTokenSource, JsonSink, Logger } from '@putnami/runtime';
import type { OtlpSendResult } from './telemetry.sender';

const diagnostics = new Logger([new JsonSink({ stream: 'stderr' })], 'telemetry');

/**
 * The logger the exporter writes its own diagnostics to, a refused push, a
 * failed credential or records dropped at shutdown: JSON lines on stderr,
 * never the root logger, which the OTLP log sink may export, so a failing
 * export cannot feed itself.
 */
export function telemetryDiagnostics(): Logger {
  return diagnostics;
}

/**
 * The bearer of one push and the headers the registered header source adds
 * beside it, or `ok: false` when the batch must be dropped.
 */
export type PushCredential = { ok: true; bearer?: string; headers?: Record<string, string> } | { ok: false };

/** Headers a header source may not set: the content type and the credential belong to the push. */
const reservedPushHeaders = new Set(['content-type', 'authorization']);

/**
 * Resolves the bearer of each push to one collector and logs the first
 * credential failure and the first refusal; later ones stay silent.
 */
export class CollectorAccess {
  private refusalWarned = false;
  private credentialWarned = false;

  /**
   * @param endpoint The collector base URL the token source is asked about.
   * @param bearer A static bearer; it wins over the registered token source.
   */
  constructor(
    readonly endpoint: string,
    private readonly bearer?: string,
  ) {}

  /**
   * The bearer of one push: the static bearer, else the registered token
   * source's answer, else none. A failing source answers `ok: false`: nothing
   * is sent without a credential.
   */
  async credential(): Promise<PushCredential> {
    const headers = await this.headers();
    if (this.bearer) return { ok: true, bearer: this.bearer, headers };
    const source = getTelemetryTokenSource();
    if (!source) return { ok: true, headers };
    try {
      const bearer = await source(this.endpoint);
      return bearer ? { ok: true, bearer, headers } : { ok: true, headers };
    } catch {
      if (!this.credentialWarned) {
        this.credentialWarned = true;
        telemetryDiagnostics().warn(
          'telemetry could not obtain a credential for its collector; the batch was dropped. Later failures are not logged.',
          { endpoint: this.endpoint },
        );
      }
      return { ok: false };
    }
  }

  /**
   * The headers the registered header source adds to one push, without
   * `Content-Type` and `Authorization`. A failing source adds none.
   */
  private async headers(): Promise<Record<string, string> | undefined> {
    const source = getTelemetryHeaderSource();
    if (!source) return undefined;
    let answered: Record<string, string> | undefined;
    try {
      answered = await source(this.endpoint);
    } catch {
      return undefined;
    }
    if (!answered) return undefined;
    const headers: Record<string, string> = {};
    for (const [name, value] of Object.entries(answered)) {
      if (!value || reservedPushHeaders.has(name.trim().toLowerCase())) continue;
      headers[name] = value;
    }
    return Object.keys(headers).length > 0 ? headers : undefined;
  }

  /** Log the first refusal (401 or 403) by the collector; later ones stay silent. */
  observe(result: OtlpSendResult): void {
    if ((result.status === 401 || result.status === 403) && !this.refusalWarned) {
      this.refusalWarned = true;
      telemetryDiagnostics().warn(
        `the telemetry collector refused a push (HTTP ${result.status}); check the credential its token source supplies. Later refusals are not logged.`,
        { endpoint: this.endpoint },
      );
    }
  }
}
