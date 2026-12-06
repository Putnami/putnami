import { afterEach, beforeEach, describe, expect } from 'bun:test';
import {
  getTelemetryHeaderSource,
  Logger,
  resetConfigLoader,
  resetDefaultLogger,
  setRootLogger,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger, resetTelemetryHeaderSourceForTest } from '@putnami/runtime/testing';
import { cloudConfigLoaderResetHooks, register } from '../src/runtime/register';
import {
  discoverRemoteSource,
  RemoteConfigSource,
  remoteConfigRefreshSettledForTest,
  resetRemoteConfigSourceCacheForTest,
} from '../src/runtime/remote-config-source';
import { setRemoteRefreshClockForTest } from '../src/runtime/remote-refresh';
import {
  discoverRemoteSecretsSource,
  resetRemoteSecretsSourceCacheForTest,
} from '../src/runtime/remote-secrets-source';
import {
  asyncFetch,
  type SyncFetchRequest,
  type SyncFetchResponse,
  setSyncFetchForTest,
} from '../src/runtime/sync-fetch';
import { CONFIG_SERVER_TOKEN_ENV_NAMES, resetTokenSourceCacheForTest } from '../src/runtime/token-source';
import {
  cloudTelemetryHeaderSource,
  discoverWorkloadTokens,
  PLATFORM_COLLECTOR_ENV,
  PREPARED_BOOT_BINDING_ENV,
  platformOrigin,
  resetWorkloadTokensForTest,
  fetchPresentingAsync,
  fetchPresentingSync,
  WORKLOAD_TOKEN_HEADER,
  WorkloadTokens,
} from '../src/runtime/workload-token';

const FEATURE = 'cloud/typescript-runtime-destination';
const REFERENCE = 'pcb_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA';
const TOKEN = 'eyJhbGciOiJFUzI1NiJ9.workload-claims.signature';
const TOKEN_PATH = '/internal/config/prepared-configuration/workload-token';
const START = Date.UTC(2026, 11, 3, 12);
const MINUTE = 60_000;

const COLLECTOR = 'https://ws-otel-collector.example.test';

const envNames = [
  PREPARED_BOOT_BINDING_ENV,
  PLATFORM_COLLECTOR_ENV,
  'CONFIG_SERVER_URL',
  'CONFIG_SERVER_AUDIENCE',
  'CONFIG_SERVER_REQUIRED',
  'CONFIG_SERVER_RETRY_BUDGET',
  ...CONFIG_SERVER_TOKEN_ENV_NAMES,
  'K_SERVICE',
  'GOOGLE_CLOUD_PROJECT',
  'APP_NAME',
  'APP_ENV',
  'NODE_ENV',
] as const;

function tokenBody(token: string, expiresAtMs: number): string {
  return JSON.stringify({ token, expiresAt: new Date(expiresAtMs).toISOString() });
}

/** A Config double for the sync and async fetch seam: it records every request and answers the token route with `token`. */
function configDouble(token: () => SyncFetchResponse) {
  const requests: SyncFetchRequest[] = [];
  setSyncFetchForTest((request) => {
    requests.push(request);
    const path = new URL(request.url).pathname;
    if (path === TOKEN_PATH) return token();
    if (path.endsWith('/api/secrets/resolve')) {
      return { status: 200, body: JSON.stringify({ secrets: { key: 'value' }, resolved: true, schemaMatch: true }) };
    }
    return { status: 200, body: JSON.stringify({ config: { port: 8080 }, resolved: true, schemaMatch: true }) };
  });
  return {
    requests,
    tokenRequests: () => requests.filter((request) => new URL(request.url).pathname === TOKEN_PATH),
    resolveRequests: () => requests.filter((request) => new URL(request.url).pathname !== TOKEN_PATH),
  };
}

/** A holder whose clock and timers the test drives. */
function fakeHolder(fetch: (request: SyncFetchRequest) => SyncFetchResponse) {
  let now = START;
  const delays: number[] = [];
  const timers: Array<() => void> = [];
  const requests: SyncFetchRequest[] = [];
  const answer = (request: SyncFetchRequest) => {
    requests.push(request);
    return fetch(request);
  };
  const tokens = new WorkloadTokens({
    origin: 'https://config.example.test',
    reference: REFERENCE,
    tokenSource: { token: () => 'google-id-token' },
    now: () => now,
    schedule: (run, delayMs) => {
      delays.push(delayMs);
      timers.push(run);
      return { cancel: () => undefined };
    },
    fetchSync: answer,
    fetchAsync: async (request) => answer(request),
  });
  return {
    tokens,
    requests,
    delays,
    advance: (ms: number) => {
      now += ms;
    },
    /** Runs the last scheduled refresh and waits for it. */
    fire: async () => {
      timers[timers.length - 1]?.();
      await tokens.ensure();
      await new Promise((resolve) => setTimeout(resolve, 0));
    },
  };
}

describe('workload token', () => {
  let envSnapshot: Record<string, string | undefined>;
  let logs: MemoryLogger;

  beforeEach(() => {
    envSnapshot = Object.fromEntries(envNames.map((name) => [name, process.env[name]]));
    for (const name of envNames) delete process.env[name];
    resetConfigLoader();
    resetRemoteConfigSourceCacheForTest();
    resetRemoteSecretsSourceCacheForTest();
    resetTokenSourceCacheForTest();
    resetWorkloadTokensForTest();
    logs = new MemoryLogger();
    setRootLogger(logs);
  });

  afterEach(() => {
    for (const name of envNames) {
      const value = envSnapshot[name];
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
    setSyncFetchForTest(undefined);
    resetWorkloadTokensForTest();
    resetTelemetryHeaderSourceForTest();
    resetDefaultLogger();
  });

  function bootEnvironment(): void {
    process.env[PREPARED_BOOT_BINDING_ENV] = REFERENCE;
    process.env['CONFIG_SERVER_URL'] = 'https://config.example.test';
    process.env['CONFIG_SERVER_TOKEN'] = 'google-id-token';
    process.env['APP_NAME'] = 'orders';
    process.env[PLATFORM_COLLECTOR_ENV] = COLLECTOR;
  }

  const logText = () => JSON.stringify(logs.entries);

  specTest(
    'the first load asks the token route once, with the reference and the Google token, and every resolve presents it',
    {
      feature: FEATURE,
      requirement: 'workload-token-request',
      check: 'the-token-route-is-asked-once-with-the-reference-and-google-token',
    },
    () => {
      bootEnvironment();
      const config = configDouble(() => ({ status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) }));

      expect(discoverRemoteSource()?.load()).toEqual({ port: 8080 });
      expect(discoverRemoteSecretsSource()?.load()).toEqual({ key: 'value' });

      const asked = config.tokenRequests();
      expect(asked).toHaveLength(1);
      expect(asked[0].url).toBe(`https://config.example.test${TOKEN_PATH}`);
      expect(asked[0].method).toBe('POST');
      expect(asked[0].headers?.['Authorization']).toBe('Bearer google-id-token');
      expect(asked[0].headers?.[WORKLOAD_TOKEN_HEADER]).toBeUndefined();
      expect(JSON.parse(asked[0].body ?? '')).toEqual({ reference: REFERENCE });
    },
  );

  specTest(
    'config and secrets resolves carry the workload token beside the Google token',
    {
      feature: FEATURE,
      requirement: 'workload-token-presentation',
      check: 'config-and-secrets-requests-carry-the-workload-token',
    },
    () => {
      bootEnvironment();
      const config = configDouble(() => ({ status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) }));

      discoverRemoteSource()?.load();
      discoverRemoteSecretsSource()?.load();

      const resolves = config.resolveRequests();
      expect(resolves.map((request) => new URL(request.url).pathname)).toEqual([
        '/api/configs/resolve',
        '/api/secrets/resolve',
      ]);
      for (const request of resolves) {
        expect(request.headers?.['Authorization']).toBe('Bearer google-id-token');
        expect(request.headers?.[WORKLOAD_TOKEN_HEADER]).toBe(TOKEN);
      }
    },
  );

  specTest(
    'register makes each collector push present the workload token beside the Google token',
    {
      feature: FEATURE,
      requirement: 'workload-token-presentation',
      check: 'collector-pushes-carry-the-workload-token-beside-the-google-token',
    },
    async () => {
      bootEnvironment();
      const config = configDouble(() => ({ status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) }));
      register({ registerSourceDiscoverer: () => {} });
      expect(getTelemetryHeaderSource()).toBe(cloudTelemetryHeaderSource);
      expect(cloudConfigLoaderResetHooks).toContain(resetWorkloadTokensForTest);

      const source = getTelemetryHeaderSource();
      expect(await source?.(COLLECTOR)).toEqual({ [WORKLOAD_TOKEN_HEADER]: TOKEN });
      expect(await source?.(`${COLLECTOR}/`)).toEqual({ [WORKLOAD_TOKEN_HEADER]: TOKEN });
      expect(config.tokenRequests()).toHaveLength(1);
    },
  );

  specTest(
    'a Config that issues no token leaves every call on the Google token, and never fails the load',
    {
      feature: FEATURE,
      requirement: 'workload-token-refresh',
      check: 'a-config-without-issuer-keeps-the-google-token',
    },
    async () => {
      bootEnvironment();
      process.env['CONFIG_SERVER_REQUIRED'] = 'true';
      const config = configDouble(() => ({ status: 503, body: '' }));

      expect(discoverRemoteSource()?.load()).toEqual({ port: 8080 });
      const resolve = config.resolveRequests()[0];
      expect(resolve.headers?.['Authorization']).toBe('Bearer google-id-token');
      expect(resolve.headers?.[WORKLOAD_TOKEN_HEADER]).toBeUndefined();
      expect(await cloudTelemetryHeaderSource(COLLECTOR)).toBeUndefined();
      expect(logText()).toContain('HTTP 503');

      // An unreachable route is no different.
      resetWorkloadTokensForTest();
      setSyncFetchForTest(() => {
        throw new Error('connect ECONNREFUSED');
      });
      expect(discoverWorkloadTokens()?.ensureSync()).toBeUndefined();
    },
  );

  specTest(
    'without a boot reference, a Config URL or a credential, no token is asked',
    { feature: FEATURE, requirement: 'workload-token-request', check: 'no-token-is-asked-without-a-boot-reference' },
    async () => {
      const config = configDouble(() => ({ status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) }));
      process.env['CONFIG_SERVER_URL'] = 'https://config.example.test';
      process.env['CONFIG_SERVER_TOKEN'] = 'google-id-token';
      expect(discoverWorkloadTokens()).toBeUndefined();
      discoverRemoteSource()?.load();
      expect(config.resolveRequests()[0].headers?.[WORKLOAD_TOKEN_HEADER]).toBeUndefined();

      process.env[PREPARED_BOOT_BINDING_ENV] = 'opaque://caller';
      expect(discoverWorkloadTokens()).toBeUndefined();
      process.env[PREPARED_BOOT_BINDING_ENV] = REFERENCE;
      process.env['CONFIG_SERVER_URL'] = 'http://config.example.test';
      expect(discoverWorkloadTokens()).toBeUndefined();
      process.env['CONFIG_SERVER_URL'] = 'https://config.example.test';
      delete process.env['CONFIG_SERVER_TOKEN'];
      expect(discoverWorkloadTokens()).toBeUndefined();
      expect(await cloudTelemetryHeaderSource(COLLECTOR)).toBeUndefined();
      expect(config.tokenRequests()).toHaveLength(0);
    },
  );

  specTest(
    'the token refreshes at two thirds of its life',
    { feature: FEATURE, requirement: 'workload-token-refresh', check: 'the-token-refreshes-before-expiry' },
    async () => {
      let answer = tokenBody('first.token.value', START + 15 * MINUTE);
      const holder = fakeHolder(() => ({ status: 200, body: answer }));

      expect(holder.tokens.ensureSync()).toBe('first.token.value');
      expect(holder.delays.at(-1)).toBe(10 * MINUTE);

      answer = tokenBody('fresh.token.value', START + 25 * MINUTE);
      holder.advance(10 * MINUTE);
      await holder.fire();

      expect(holder.requests).toHaveLength(2);
      expect(holder.requests[1].headers?.['Authorization']).toBe('Bearer google-id-token');
      expect(holder.tokens.current()).toBe('fresh.token.value');
      expect(holder.delays.at(-1)).toBe(10 * MINUTE);
    },
  );

  specTest(
    'a failed refresh logs its cause, keeps the token until it expires, and retries with backoff',
    {
      feature: FEATURE,
      requirement: 'workload-token-refresh',
      check: 'a-failed-refresh-logs-its-cause-and-keeps-the-token-until-expiry',
    },
    async () => {
      let response: SyncFetchResponse = { status: 200, body: tokenBody(TOKEN, START + 15 * MINUTE) };
      const holder = fakeHolder(() => response);
      holder.tokens.ensureSync();

      response = { status: 403, body: '' };
      holder.advance(10 * MINUTE);
      await holder.fire();
      expect(holder.tokens.current()).toBe(TOKEN);
      expect(holder.delays.at(-1)).toBe(30_000);
      await holder.fire();
      expect(holder.delays.at(-1)).toBe(60_000);
      expect(logText()).toContain('HTTP 403');

      response = { status: 200, body: tokenBody('fresh.token.value', START + 40 * MINUTE) };
      await holder.fire();
      expect(holder.tokens.current()).toBe('fresh.token.value');
    },
  );

  specTest(
    'an expired token is no longer presented',
    { feature: FEATURE, requirement: 'workload-token-refresh', check: 'an-expired-token-is-not-presented' },
    async () => {
      let response: SyncFetchResponse = { status: 200, body: tokenBody(TOKEN, START + 15 * MINUTE) };
      const holder = fakeHolder(() => response);
      holder.tokens.ensureSync();
      expect(holder.tokens.headers()).toEqual({ [WORKLOAD_TOKEN_HEADER]: TOKEN });

      response = { status: 503, body: '' };
      holder.advance(15 * MINUTE - 30_000);
      expect(holder.tokens.current()).toBeUndefined();
      expect(holder.tokens.headers()).toBeUndefined();

      // An answer already expired is refused.
      const expired = fakeHolder(() => ({ status: 200, body: tokenBody(TOKEN, START - MINUTE) }));
      expect(expired.tokens.ensureSync()).toBeUndefined();
    },
  );

  specTest(
    'no log record carries the token',
    { feature: FEATURE, requirement: 'workload-token-confinement', check: 'no-log-carries-the-token' },
    async () => {
      let response: SyncFetchResponse = { status: 200, body: tokenBody(TOKEN, START + 15 * MINUTE) };
      const holder = fakeHolder(() => response);
      holder.tokens.ensureSync();
      for (const failing of [
        { status: 500, body: TOKEN },
        { status: 200, body: JSON.stringify({ token: `has space ${TOKEN}`, expiresAt: '2027-01-01T00:00:00Z' }) },
        { status: 200, body: JSON.stringify({ token: TOKEN, expiresAt: 'tomorrow' }) },
        { status: 200, body: `not json ${TOKEN}` },
      ]) {
        response = failing;
        await holder.fire();
      }
      expect(logs.entries.length).toBeGreaterThanOrEqual(4);
      expect(logText()).not.toContain('workload-claims');
    },
  );

  specTest(
    'a collector endpoint Putnami did not configure never receives the token',
    {
      feature: FEATURE,
      requirement: 'workload-token-confinement',
      check: 'a-foreign-collector-endpoint-never-receives-the-token',
    },
    async () => {
      bootEnvironment();
      const config = configDouble(() => ({ status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) }));
      for (const endpoint of [
        'https://vendor.example.com',
        'http://ws-otel-collector.example.test',
        'https://ws-otel-collector.example.test.attacker.example',
        'https://user@ws-otel-collector.example.test',
        '',
      ]) {
        expect(await cloudTelemetryHeaderSource(endpoint)).toBeUndefined();
      }
      delete process.env[PLATFORM_COLLECTOR_ENV];
      expect(await cloudTelemetryHeaderSource(COLLECTOR)).toBeUndefined();
      process.env[PLATFORM_COLLECTOR_ENV] = 'http://ws-otel-collector.example.test';
      expect(await cloudTelemetryHeaderSource('http://ws-otel-collector.example.test')).toBeUndefined();
      // No foreign push even asked Config for the token.
      expect(config.tokenRequests()).toHaveLength(0);
    },
  );

  specTest(
    'no failure throws or carries the token',
    { feature: FEATURE, requirement: 'workload-token-confinement', check: 'no-error-carries-the-token' },
    async () => {
      const holder = fakeHolder(() => {
        throw new Error(`connect failed ${TOKEN}`);
      });
      expect(() => holder.tokens.ensureSync()).not.toThrow();
      expect(holder.tokens.ensureSync()).toBeUndefined();
      await holder.fire();
      expect(logText()).not.toContain('workload-claims');

      bootEnvironment();
      process.env['CONFIG_SERVER_REQUIRED'] = 'true';
      process.env['CONFIG_SERVER_RETRY_BUDGET'] = '0';
      setSyncFetchForTest((request) => {
        if (new URL(request.url).pathname === TOKEN_PATH) {
          return { status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) };
        }
        return { status: 500, body: 'unavailable' };
      });
      let message = '';
      try {
        discoverRemoteSource()?.load();
      } catch (error) {
        message = error instanceof Error ? error.message : String(error);
      }
      expect(message).not.toBe('');
      expect(message).not.toContain('workload-claims');
    },
  );

  specTest(
    'a lifetime beyond one hour is held as one hour',
    { feature: FEATURE, requirement: 'workload-token-lifecycle', check: 'a-lifetime-beyond-one-hour-is-capped' },
    () => {
      const holder = fakeHolder(() => ({ status: 200, body: tokenBody(TOKEN, START + 1000 * 24 * 60 * MINUTE) }));
      expect(holder.tokens.ensureSync()).toBe(TOKEN);
      expect(holder.delays.at(-1)).toBe(40 * MINUTE);
      holder.advance(60 * MINUTE - 30_000);
      expect(holder.tokens.current()).toBeUndefined();
    },
  );

  specTest(
    'a stopped holder schedules no refresh, even from a refresh in flight',
    { feature: FEATURE, requirement: 'workload-token-lifecycle', check: 'a-stopped-holder-schedules-no-refresh' },
    async () => {
      const holder = fakeHolder(() => ({ status: 503, body: '' }));
      holder.tokens.ensureSync();
      const scheduled = holder.delays.length;
      holder.tokens.stop();
      await holder.fire();
      expect(holder.delays.length).toBe(scheduled);
      // The failure after stop is still logged, but it names no retry: nothing asks again.
      const failures = logs.entries.filter((entry) => entry.message.includes('workload token'));
      expect(failures).toHaveLength(2);
      expect(JSON.stringify(failures[0])).toContain('retryMs');
      expect(JSON.stringify(failures[1])).not.toContain('retryMs');
    },
  );

  specTest(
    'no redirect and no retry through the audience fallback carries the token',
    {
      feature: FEATURE,
      requirement: 'workload-token-confinement',
      check: 'a-redirect-or-audience-fallback-never-carries-the-token',
    },
    async () => {
      bootEnvironment();
      process.env['CONFIG_SERVER_AUDIENCE'] = 'https://audience.example.test';
      const requests: SyncFetchRequest[] = [];
      setSyncFetchForTest((request) => {
        requests.push(request);
        const url = new URL(request.url);
        if (url.pathname === TOKEN_PATH) return { status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) };
        if (url.origin === 'https://config.example.test') return { status: 404, body: '{}' };
        return { status: 200, body: JSON.stringify({ config: { port: 8080 }, resolved: true, schemaMatch: true }) };
      });
      expect(discoverRemoteSource()?.load()).toEqual({ port: 8080 });
      const [token, primary, fallback] = requests;
      expect(token.followRedirects).toBe(false);
      expect(primary.headers?.[WORKLOAD_TOKEN_HEADER]).toBe(TOKEN);
      expect(primary.followRedirects).toBe(false);
      expect(new URL(fallback.url).origin).toBe('https://audience.example.test');
      expect(fallback.headers?.[WORKLOAD_TOKEN_HEADER]).toBeUndefined();
      expect(fallback.headers?.['Authorization']).toBe('Bearer google-id-token');

      // A request that follows no redirect answers the 3xx, and the target is never reached.
      setSyncFetchForTest(undefined);
      let reached = 0;
      const target = Bun.serve({
        port: 0,
        fetch: () => {
          reached += 1;
          return new Response('ok');
        },
      });
      const redirector = Bun.serve({
        port: 0,
        fetch: () => Response.redirect(`http://localhost:${target.port}/`, 307),
      });
      try {
        const answer = await asyncFetch({
          url: `http://localhost:${redirector.port}/`,
          headers: { [WORKLOAD_TOKEN_HEADER]: TOKEN },
          throwOnHttpError: false,
          followRedirects: false,
        });
        expect(answer.status).toBe(307);
        expect(reached).toBe(0);
      } finally {
        target.stop(true);
        redirector.stop(true);
      }
    },
  );

  specTest(
    'only the first failure of a streak warns',
    { feature: FEATURE, requirement: 'workload-token-lifecycle', check: 'only-the-first-failure-of-a-streak-warns' },
    async () => {
      let response: SyncFetchResponse = { status: 503, body: '' };
      const holder = fakeHolder(() => response);
      holder.tokens.ensureSync();
      await holder.fire();
      await holder.fire();
      const levels = () => logs.entries.filter((entry) => entry.message.includes('workload token')).map((e) => e.level);
      expect(levels()).toEqual(['info', 'debug', 'debug']);

      response = { status: 200, body: tokenBody(TOKEN, START + 15 * MINUTE) };
      await holder.fire();
      response = { status: 503, body: '' };
      await holder.fire();
      expect(levels()).toEqual(['info', 'debug', 'debug', 'warn']);
    },
  );

  specTest(
    'a resolve that refuses the token is sent again without it, and the source presents none until the next token',
    {
      feature: FEATURE,
      requirement: 'workload-token-refusal',
      check: 'a-refused-token-is-dropped-until-the-next-token',
    },
    () => {
      bootEnvironment();
      const requests: SyncFetchRequest[] = [];
      setSyncFetchForTest((request) => {
        requests.push(request);
        const path = new URL(request.url).pathname;
        if (path === TOKEN_PATH) return { status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) };
        if (request.headers?.[WORKLOAD_TOKEN_HEADER]) return { status: 403, body: '' };
        if (path.endsWith('/api/secrets/resolve')) {
          return {
            status: 200,
            body: JSON.stringify({ secrets: { key: 'value' }, resolved: true, schemaMatch: true }),
          };
        }
        return { status: 200, body: JSON.stringify({ config: { port: 8080 }, resolved: true, schemaMatch: true }) };
      });
      expect(discoverRemoteSource()?.load()).toEqual({ port: 8080 });
      expect(discoverRemoteSecretsSource()?.load()).toEqual({ key: 'value' });
      const resolves = () => requests.filter((request) => new URL(request.url).pathname !== TOKEN_PATH);
      expect(resolves().map((request) => Boolean(request.headers?.[WORKLOAD_TOKEN_HEADER]))).toEqual([
        true,
        false,
        true,
        false,
      ]);

      resetRemoteConfigSourceCacheForTest();
      expect(discoverRemoteSource()?.load()).toEqual({ port: 8080 });
      expect(resolves().at(-1)?.headers?.[WORKLOAD_TOKEN_HEADER]).toBeUndefined();
      expect(resolves()).toHaveLength(5);
      // Every resolve, the retry without the token included, keeps the Google ID token.
      for (const request of resolves()) {
        expect(request.headers?.['Authorization']).toBe('Bearer google-id-token');
      }
      const refusals = logs.entries.filter((entry) => entry.message.includes('refused the workload token'));
      expect(refusals).toHaveLength(2);
      expect(logText()).not.toContain('workload-claims');
    },
  );

  specTest(
    'platform origins follow the table the Go runtime tests',
    { feature: FEATURE, requirement: 'workload-token-origins', check: 'platform-origins-follow-the-shared-table' },
    () => {
      const table: Array<[string, string, boolean]> = [
        ['https://c.example.test', 'https://c.example.test:443/v1/logs', true],
        ['http://localhost:80', 'http://localhost/', true],
        ['https://C.Example.TEST', 'https://c.example.test', true],
        ['https://c.example.test.', 'https://c.example.test', false],
        ['https://c.example.test', 'https://user@c.example.test', false],
        ['https://bücher.example', 'https://xn--bcher-kva.example', false],
        ['https://xn--bcher-kva.example', 'https://xn--bcher-kva.example/', true],
        ['http://127.0.0.1:4318', 'http://127.0.0.1:4318/v1', true],
        ['http://127.1.2.3:4318', 'http://127.1.2.3:4318', true],
        ['http://[::1]:4318', 'http://[::1]:4318', true],
        ['http://[::ffff:127.0.0.1]:4318', 'http://[::ffff:127.0.0.1]:4318', false],
        ['http://c.example.test', 'http://c.example.test', false],
        ['https://c.example.test:8443', 'https://c.example.test', false],
        ['http://LOCALHOST:4318', 'http://localhost:4318', true],
      ];
      for (const [platform, endpoint, same] of table) {
        const origin = platformOrigin(platform);
        expect({ platform, endpoint, same: Boolean(origin) && origin === platformOrigin(endpoint) }).toEqual({
          platform,
          endpoint,
          same,
        });
      }
    },
  );

  specTest(
    'a throwing token source or logger never reaches the caller',
    { feature: FEATURE, requirement: 'workload-token-lifecycle', check: 'a-throwing-token-source-never-throws' },
    async () => {
      const throwing = new WorkloadTokens({
        origin: 'https://config.example.test',
        reference: REFERENCE,
        tokenSource: {
          token: () => {
            throw new Error('metadata server down');
          },
          tokenAsync: async () => {
            throw new Error('metadata server down');
          },
        },
        schedule: () => ({ cancel: () => undefined }),
        fetchSync: () => ({ status: 200, body: tokenBody(TOKEN, Date.now() + 15 * MINUTE) }),
      });
      expect(() => throwing.ensureSync()).not.toThrow();
      expect(throwing.ensureSync()).toBeUndefined();
      const asyncHolder = new WorkloadTokens({
        origin: 'https://config.example.test',
        reference: REFERENCE,
        tokenSource: {
          token: () => undefined,
          tokenAsync: async () => {
            throw new Error('metadata server down');
          },
        },
        schedule: () => ({ cancel: () => undefined }),
      });
      expect(await asyncHolder.ensure()).toBeUndefined();

      setRootLogger(
        new Logger([
          {
            write: () => {
              throw new Error('sink down');
            },
          },
        ]),
      );
      const failing = fakeHolder(() => ({ status: 500, body: '' }));
      expect(() => failing.tokens.ensureSync()).not.toThrow();
    },
  );

  specTest(
    'a Config without the route is not asked again, and one with issuance off is asked at the longest interval',
    { feature: FEATURE, requirement: 'workload-token-lifecycle', check: 'issuance-off-is-polled-quietly' },
    () => {
      const missing = fakeHolder(() => ({ status: 404, body: '' }));
      missing.tokens.ensureSync();
      expect(missing.delays).toHaveLength(0);
      const off = fakeHolder(() => ({ status: 503, body: '' }));
      off.tokens.ensureSync();
      expect(off.delays).toEqual([5 * MINUTE]);
      const levels = logs.entries.filter((entry) => entry.message.includes('workload token')).map((e) => e.level);
      expect(levels).toEqual(['info', 'info']);
    },
  );

  specTest(
    'only a compact JWS is held',
    { feature: FEATURE, requirement: 'workload-token-lifecycle', check: 'only-a-compact-jws-is-held' },
    () => {
      for (const token of ['a.b', 'a.b.c.d', 'a.b\u0001.c', 'a.b.cé', 'a.b.c=', 'a..c', `${TOKEN} `]) {
        const holder = fakeHolder(() => ({ status: 200, body: tokenBody(token, START + 15 * MINUTE) }));
        expect(holder.tokens.ensureSync()).toBeUndefined();
      }
      const holder = fakeHolder(() => ({ status: 200, body: tokenBody(TOKEN, START + 15 * MINUTE) }));
      expect(holder.tokens.ensureSync()).toBe(TOKEN);
    },
  );

  specTest(
    'a 401, a 5xx or an async refusal drops the token until a newer one, which is presented again',
    {
      feature: FEATURE,
      requirement: 'workload-token-refusal',
      check: 'a-refused-token-is-dropped-until-the-next-token',
    },
    async () => {
      let token = 'first.token.value';
      const holder = fakeHolder(() => ({ status: 200, body: tokenBody(token, START + 15 * MINUTE) }));
      const sent: SyncFetchRequest[] = [];
      for (const [consumer, status, path] of [
        ['sync-401', 401, 'sync'],
        ['sync-500', 500, 'sync'],
        ['async-403', 403, 'async'],
        ['async-503', 503, 'async'],
      ] as const) {
        setSyncFetchForTest((request) => {
          sent.push(request);
          return request.headers?.[WORKLOAD_TOKEN_HEADER] ? { status, body: '' } : { status: 200, body: '{}' };
        });
        const presented = path === 'sync' ? holder.tokens.presentSync(consumer) : await holder.tokens.present(consumer);
        expect(presented).toBe('first.token.value');
        const request: SyncFetchRequest = {
          url: 'https://config.example.test/api/configs/resolve',
          headers: { Authorization: 'Bearer google-id-token', [WORKLOAD_TOKEN_HEADER]: presented ?? '' },
        };
        const answer =
          path === 'sync'
            ? fetchPresentingSync(holder.tokens, consumer, request)
            : await fetchPresentingAsync(holder.tokens, consumer, request);
        expect(answer.status).toBe(200);
        expect(sent.at(-1)?.headers?.[WORKLOAD_TOKEN_HEADER]).toBeUndefined();
        expect(sent.at(-1)?.headers?.['Authorization']).toBe('Bearer google-id-token');
        expect(holder.tokens.presentSync(consumer)).toBeUndefined();
      }
      const levels = logs.entries
        .filter((e) => e.message.includes('the workload token; its calls'))
        .map((e) => e.level);
      expect(levels).toEqual(['warn', 'info', 'warn', 'info']);

      // A newer token is presented again.
      token = 'second.token.value';
      await holder.fire();
      expect(holder.tokens.presentSync('sync-401')).toBe('second.token.value');
      expect(await holder.tokens.present('async-403')).toBe('second.token.value');

      // A refusal of an older token, answered after a newer one arrived, withholds nothing.
      holder.tokens.refuse('sync-500', 403, 'first.token.value');
      expect(holder.tokens.presentSync('sync-500')).toBe('second.token.value');
    },
  );

  specTest(
    "a source's periodic refresh that is refused the token sends it again without it, and presents none until the next token",
    {
      feature: FEATURE,
      requirement: 'workload-token-refusal',
      check: 'a-refused-token-is-dropped-until-the-next-token',
    },
    async () => {
      let now = START;
      setRemoteRefreshClockForTest(() => now);
      try {
        let token = 'first.token.value';
        const holder = fakeHolder(() => ({ status: 200, body: tokenBody(token, START + 15 * MINUTE) }));
        expect(holder.tokens.ensureSync()).toBe('first.token.value');
        let refusing = false;
        let port = 8080;
        const resolves: SyncFetchRequest[] = [];
        setSyncFetchForTest((request) => {
          resolves.push(request);
          if (refusing && request.headers?.[WORKLOAD_TOKEN_HEADER]) return { status: 403, body: '' };
          return { status: 200, body: JSON.stringify({ config: { port }, resolved: true, schemaMatch: true }) };
        });
        const source = new RemoteConfigSource({
          serverUrl: 'https://config.example.test',
          appName: 'orders',
          token: 'google-id-token',
          refreshPeriod: MINUTE,
          workloadTokens: holder.tokens,
        });
        // Once the period has passed, a load starts one refresh; the next load returns what it answered.
        const refreshed = async (answer: number) => {
          port = answer;
          now += MINUTE;
          source.load();
          await remoteConfigRefreshSettledForTest();
          expect(source.load()).toEqual({ port: answer });
        };

        // The first load presents the token, which Config accepts.
        expect(source.load()).toEqual({ port: 8080 });
        expect(resolves.map((request) => request.headers?.[WORKLOAD_TOKEN_HEADER])).toEqual(['first.token.value']);

        // The refresh that Config refuses is sent again at once without the token, and its answer is kept.
        refusing = true;
        await refreshed(8081);
        expect(resolves.slice(1).map((request) => request.headers?.[WORKLOAD_TOKEN_HEADER])).toEqual([
          'first.token.value',
          undefined,
        ]);
        expect(holder.tokens.presentSync('config-server')).toBeUndefined();
        expect(
          logs.entries
            .filter((entry) => entry.message.includes('config-server refused the workload token'))
            .map((entry) => entry.level),
        ).toEqual(['warn']);

        // While the refused token is the held one, the next refresh presents none.
        await refreshed(8082);
        expect(resolves.slice(3).map((request) => request.headers?.[WORKLOAD_TOKEN_HEADER])).toEqual([undefined]);

        // A newer token is presented again by the next refresh.
        token = 'second.token.value';
        refusing = false;
        await holder.fire();
        await refreshed(8083);
        expect(resolves.slice(4).map((request) => request.headers?.[WORKLOAD_TOKEN_HEADER])).toEqual([
          'second.token.value',
        ]);
        // Every resolve keeps the Google ID token, the retry without the workload token included.
        for (const request of resolves) {
          expect(request.headers?.['Authorization']).toBe('Bearer google-id-token');
        }
      } finally {
        await remoteConfigRefreshSettledForTest();
        setRemoteRefreshClockForTest(undefined);
      }
    },
  );
});
