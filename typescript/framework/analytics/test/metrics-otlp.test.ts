import { afterEach, beforeEach, describe, expect } from 'bun:test';
import { type Application, application, type HttpRequestContext, HttpResponse, http } from '@putnami/application';
import { resetConfigLoader } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { analytics } from '../src/server/analytics.plugin';
import { declareEvents } from '../src/server/declare';
import { flushAnalytics, setAnalyticsRuntime } from '../src/server/runtime';
import { NONE_KEY } from '../src/server/sink/fold';
import { ACTIONS_METRIC, PAGE_VIEWS_METRIC } from '../src/server/sink/metrics';
import { track } from '../src/server/track';
import { uuidv7 } from '../src/server/uuidv7';
import { restoreProjectRoot, TEST_SECRET, useTempProjectRoot } from './utils/runtime';

const FEATURE = 'typescript/web-analytics-collection';
const REQUIREMENT = 'without-a-database-events-are-counted-in-metrics';
const OTEL_KEYS = ['OTEL_EXPORTER_OTLP_ENDPOINT', 'OTEL_SDK_DISABLED', 'OTEL_SERVICE_NAME'] as const;
const HTML = { 'content-type': 'text/html;charset=utf-8' };
const CHROME_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36';

/** One OTLP/JSON metric data point, as a collector receives it. */
interface DataPoint {
  attributes?: Array<{ key: string; value: { stringValue?: string } }>;
  asInt?: string;
}

/** A collector on a local port that keeps the body of every metrics push. */
function stubCollector() {
  const metrics: Record<string, unknown>[] = [];
  const server = Bun.serve({
    port: 0,
    async fetch(req) {
      const body = (await req.json()) as Record<string, unknown>;
      if (new URL(req.url).pathname === '/v1/metrics') {
        metrics.push(body);
      }
      return new Response(null, { status: 200 });
    },
  });
  return { url: `http://localhost:${server.port}`, metrics, stop: () => server.stop(true) };
}

/** The total of a counter across every push, by the value of one attribute. */
function totalsBy(pushes: Record<string, unknown>[], name: string, attribute: string): Record<string, number> {
  const totals: Record<string, number> = {};
  for (const body of pushes) {
    const resources = body['resourceMetrics'] as Array<{
      scopeMetrics: Array<{ metrics: Array<{ name: string; sum?: { dataPoints?: DataPoint[] } }> }>;
    }>;
    for (const metric of resources.flatMap((r) => r.scopeMetrics.flatMap((s) => s.metrics))) {
      if (metric.name !== name) continue;
      for (const point of metric.sum?.dataPoints ?? []) {
        const key = point.attributes?.find((a) => a.key === attribute)?.value.stringValue ?? NONE_KEY;
        totals[key] = (totals[key] ?? 0) + Number(point.asInt ?? 0);
      }
    }
  }
  return totals;
}

describe('an application with analytics() and no database', () => {
  let app: Application | undefined;
  let collector: ReturnType<typeof stubCollector> | undefined;
  let saved: Record<string, string | undefined>;

  beforeEach(() => {
    saved = Object.fromEntries(OTEL_KEYS.map((key) => [key, process.env[key]]));
    for (const key of OTEL_KEYS) delete process.env[key];
    process.env['CONFIG_DATA'] = JSON.stringify({ analytics: { secret: TEST_SECRET } });
    useTempProjectRoot();
  });

  afterEach(async () => {
    await app?.stop();
    app = undefined;
    collector?.stop();
    collector = undefined;
    setAnalyticsRuntime(undefined);
    for (const key of OTEL_KEYS) {
      if (saved[key] === undefined) delete process.env[key];
      else process.env[key] = saved[key];
    }
    process.env['CONFIG_DATA'] = undefined;
    restoreProjectRoot();
    resetConfigLoader();
  });

  specTest(
    'pushes page views per route, referrer host and campaign, and declared actions per name, to its OTLP collector',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'page-views-and-actions-reach-the-otlp-collector' },
    async () => {
      collector = stubCollector();
      process.env['OTEL_EXPORTER_OTLP_ENDPOINT'] = collector.url;
      const events = declareEvents({ signup_started: {}, docs_search_open: { hits: Number } });
      const server = http({ port: 0 });
      server.get('/docs/[slug]', () => new HttpResponse('<html lang="en"><body>doc</body></html>', { headers: HTML }));
      server.get('/pricing', () => new HttpResponse('<html lang="en"><body>pricing</body></html>', { headers: HTML }));
      server.get('/api/signup', async (ctx) => {
        await track(ctx as HttpRequestContext, 'signup_started');
        return HttpResponse.json({ ok: true });
      });
      app = application().use(server).use(analytics({ events }));
      await app.start();
      const base = `http://localhost:${server.getServer()?.port}`;
      const get = (path: string, referer?: string) =>
        fetch(`${base}${path}`, { headers: { 'user-agent': CHROME_UA, ...(referer ? { referer } : {}) } });

      await get('/docs/install?utm_source=newsletter&utm_campaign=spring', 'https://www.news.example.com/issue/12');
      await get('/docs/configure');
      await get('/pricing', `${base}/docs/install`);
      await get('/api/signup');
      const now = new Date().toISOString();
      const ingest = await fetch(`${base}/_putnami/analytics/events`, {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'user-agent': CHROME_UA },
        body: JSON.stringify({
          protocolVersion: 1,
          sentAt: now,
          events: [
            {
              eventId: uuidv7(),
              name: 'action',
              clientTs: now,
              seq: 0,
              sessionId: uuidv7(),
              action: 'docs_search_open',
              props: { hits: 0 },
            },
          ],
        }),
      });
      expect(ingest.status).toBe(202);
      await flushAnalytics();
      await app.stop();
      app = undefined;

      expect(totalsBy(collector.metrics, PAGE_VIEWS_METRIC, 'route')).toEqual({ '/docs/[slug]': 2, '/pricing': 1 });
      expect(totalsBy(collector.metrics, PAGE_VIEWS_METRIC, 'referrer_host')).toEqual({
        'news.example.com': 1,
        [NONE_KEY]: 2,
      });
      expect(totalsBy(collector.metrics, PAGE_VIEWS_METRIC, 'utm_campaign')).toEqual({ spring: 1, [NONE_KEY]: 2 });
      expect(totalsBy(collector.metrics, ACTIONS_METRIC, 'action')).toEqual({
        docs_search_open: 1,
        signup_started: 1,
      });
    },
  );
});
