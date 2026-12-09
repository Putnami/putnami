import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { type MetricsBucket, setCollector, TelemetryCollector } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { NONE_KEY } from '../src/server/sink/fold';
import {
  ACTIONS_METRIC,
  createMetricsSink,
  ENGAGEMENT_METRIC,
  FORM_SUBMIT_ACTION,
  type MetricsSinkDeps,
  OTHER_VALUE,
  PAGE_VIEWS_METRIC,
  RENDER_METRIC,
  SOURCE_VALUES_PER_DAY,
  statusClassOf,
} from '../src/server/sink/metrics';
import type { EventRow } from '../src/server/sink/fold';
import { isPageViewId, pageViewId, uuidv7 } from '../src/server/uuidv7';
import { actionRow, formSubmitRow, pageViewRow } from './utils/fixtures';
import { TEST_SECRET } from './utils/runtime';

const FEATURE = 'typescript/web-analytics-collection';
const REQUIREMENT = 'without-a-database-events-are-counted-in-metrics';
const ONCE = { feature: FEATURE, requirement: REQUIREMENT, check: 'a-page-view-is-counted-once-across-its-sends' };
const BOUNDED = { feature: FEATURE, requirement: REQUIREMENT, check: 'attribute-values-stay-bounded' };
const TIMINGS = { feature: FEATURE, requirement: REQUIREMENT, check: 'timings-are-histograms-by-route' };

const NOW = new Date('2026-09-02T10:00:00.000Z');

let collector: TelemetryCollector;

beforeEach(() => {
  collector = new TelemetryCollector();
  setCollector(collector);
});

afterEach(() => {
  setCollector(undefined);
});

/** A metrics sink that recognizes the ids `pageViewId(TEST_SECRET)` mints. */
function sinkWith(overrides: Partial<MetricsSinkDeps> = {}) {
  return createMetricsSink({
    config: { serverPageViews: true, maxPathKeysPerDay: 2000 },
    isServerPageView: (id) => isPageViewId(id, TEST_SECRET),
    now: () => NOW,
    ...overrides,
  });
}

/** Every bucket the collector holds, drained once. */
let drained: MetricsBucket[] | undefined;
function buckets(): MetricsBucket[] {
  drained = [...(drained ?? []), ...collector.drainAll()];
  return drained;
}
afterEach(() => {
  drained = undefined;
});

/** The total of one counter, by its attributes. */
function counts(name: string): Array<{ attributes: Record<string, unknown>; value: number }> {
  const totals = new Map<string, { attributes: Record<string, unknown>; value: number }>();
  for (const bucket of buckets()) {
    for (const series of bucket.counterSeries ?? []) {
      if (series.name !== name) continue;
      const key = JSON.stringify(series.attributes);
      const current = totals.get(key) ?? { attributes: { ...series.attributes }, value: 0 };
      current.value += series.value;
      totals.set(key, current);
    }
  }
  return [...totals.values()];
}

/** The sum of a counter over every series. */
function total(name: string): number {
  return counts(name).reduce((sum, series) => sum + series.value, 0);
}

/** The observations of one histogram, by its attributes. */
function observations(name: string): Array<{ attributes: Record<string, unknown>; count: number; sum: number }> {
  const out: Array<{ attributes: Record<string, unknown>; count: number; sum: number }> = [];
  for (const bucket of buckets()) {
    for (const series of bucket.histogramSeries ?? []) {
      if (series.name === name) {
        out.push({ attributes: { ...series.attributes }, count: series.aggregate.count, sum: series.aggregate.sum });
      }
    }
  }
  return out;
}

/** The server's page view, under an id the server minted. */
function serverView(overrides: Partial<EventRow> = {}): EventRow {
  return pageViewRow({
    eventId: pageViewId(TEST_SECRET, NOW.getTime()),
    source: 'server',
    sessionId: null,
    seq: null,
    engagementMs: 0,
    ...overrides,
  });
}

/** A browser send of the same view, with no status and no render time. */
function browserSend(view: EventRow, engagementMs: number): EventRow {
  return { ...view, source: 'client', statusCode: null, renderMs: null, engagementMs };
}

describe('the metrics sink', () => {
  specTest('counts a server-recorded view once, whatever the browser sends after it', ONCE, async () => {
    const sink = sinkWith();
    const view = serverView();

    await sink.write([view]);
    await sink.write([browserSend(view, 0)]);
    await sink.write([browserSend(view, 4200)]);

    expect(total(PAGE_VIEWS_METRIC)).toBe(1);
    expect(observations(ENGAGEMENT_METRIC).reduce((sum, h) => sum + h.count, 0)).toBe(1);
  });

  specTest('counts a client navigation once, when its engagement arrives', ONCE, async () => {
    const sink = sinkWith();
    const navigation = pageViewRow({ eventId: uuidv7(NOW.getTime()), statusCode: null, renderMs: null });

    await sink.write([{ ...navigation, engagementMs: 0 }]);
    expect(total(PAGE_VIEWS_METRIC)).toBe(0);

    await sink.write([{ ...navigation, engagementMs: 3000 }]);
    expect(total(PAGE_VIEWS_METRIC)).toBe(1);
    expect(counts(PAGE_VIEWS_METRIC)[0]?.attributes['status_class']).toBe(NONE_KEY);
  });

  specTest('counts a navigation whose first send the browser merged into its engagement', ONCE, async () => {
    const sink = sinkWith();

    await sink.write([pageViewRow({ eventId: uuidv7(NOW.getTime()), engagementMs: 900 })]);

    expect(total(PAGE_VIEWS_METRIC)).toBe(1);
  });

  specTest('counts nothing twice when a batch reaches the same instance again', ONCE, async () => {
    const sink = sinkWith();
    const view = serverView();
    const navigation = pageViewRow({ eventId: uuidv7(NOW.getTime()), engagementMs: 1200 });
    const batch = [view, browserSend(view, 800), navigation, actionRow({ eventId: uuidv7(NOW.getTime()) })];

    await sink.write(batch);
    expect(await sink.write(batch)).toEqual({ inserted: 0, enriched: batch.length });

    expect(total(PAGE_VIEWS_METRIC)).toBe(2);
    expect(total(ACTIONS_METRIC)).toBe(1);
    expect(observations(ENGAGEMENT_METRIC).reduce((sum, h) => sum + h.count, 0)).toBe(2);
  });

  specTest(
    'counts a server-recorded view once across instances, and a re-sent action once per instance',
    ONCE,
    async () => {
      const first = sinkWith();
      const second = sinkWith();
      const view = serverView();
      const beaconed = [browserSend(view, 2500), actionRow({ eventId: uuidv7(NOW.getTime()) })];

      await first.write([view]);
      await first.write(beaconed);
      // The browser re-sends a batch it handed to sendBeacon; here it reaches another instance.
      await second.write(beaconed);

      expect(total(PAGE_VIEWS_METRIC)).toBe(1);
      expect(total(ACTIONS_METRIC)).toBe(2);
    },
  );

  specTest('counts a server-minted view at its engagement when the server records no page views', ONCE, async () => {
    const sink = sinkWith({ config: { serverPageViews: false, maxPathKeysPerDay: 2000 } });
    const view = serverView();

    await sink.write([browserSend(view, 0), browserSend(view, 5000)]);

    expect(total(PAGE_VIEWS_METRIC)).toBe(1);
  });

  specTest('labels a page view with its eight bounded dimensions', BOUNDED, async () => {
    const sink = sinkWith();

    await sink.write([serverView({ utmSource: null, country: null })]);

    expect(counts(PAGE_VIEWS_METRIC)).toEqual([
      {
        attributes: {
          country: NONE_KEY,
          device_type: 'desktop',
          referrer_host: 'google.com',
          referrer_type: 'search',
          route: '/docs/[slug]',
          status_class: '2xx',
          utm_campaign: 'launch',
          utm_source: NONE_KEY,
        },
        value: 1,
      },
    ]);
  });

  specTest('counts a value outside its vocabulary as other', BOUNDED, async () => {
    const sink = sinkWith();

    await sink.write([
      serverView({
        referrerType: 'carrier-pigeon' as EventRow['referrerType'],
        deviceType: 'toaster' as EventRow['deviceType'],
        country: 'FRA',
        statusCode: 700,
      }),
      formSubmitRow({ eventId: uuidv7(NOW.getTime()), outcome: 'maybe' }),
    ]);

    const [view] = counts(PAGE_VIEWS_METRIC);
    expect(view?.attributes).toMatchObject({
      referrer_type: OTHER_VALUE,
      device_type: OTHER_VALUE,
      country: OTHER_VALUE,
      status_class: OTHER_VALUE,
    });
    expect(counts(ACTIONS_METRIC)).toEqual([
      { attributes: { action: FORM_SUBMIT_ACTION, outcome: OTHER_VALUE }, value: 1 },
    ]);
  });

  specTest('counts a new open value as other past the daily cap, until the day changes', BOUNDED, async () => {
    let now = NOW;
    const sink = sinkWith({ config: { serverPageViews: true, maxPathKeysPerDay: 2 }, now: () => now });
    const view = (utmSource: string) =>
      serverView({ eventId: pageViewId(TEST_SECRET, now.getTime()), route: '/', utmSource });

    await sink.write([view('a'), view('b'), view('c'), view('a')]);
    now = new Date('2026-09-03T00:00:00.000Z');
    await sink.write([view('c')]);

    const bySource = Object.fromEntries(
      counts(PAGE_VIEWS_METRIC).map((series) => [series.attributes['utm_source'], series.value]),
    );
    expect(bySource).toEqual({ a: 2, b: 1, [OTHER_VALUE]: 1, c: 1 });
  });

  specTest('names the external referrer host, and never the site itself', BOUNDED, async () => {
    const sink = sinkWith();
    const view = (overrides: Partial<EventRow>) =>
      serverView({ eventId: pageViewId(TEST_SECRET, NOW.getTime()), ...overrides });

    await sink.write([
      view({ referrer: 'https://WWW.News.Example.com/story', referrerType: 'other' }),
      view({ referrer: null, referrerType: 'direct' }),
      view({ referrer: '/pricing', referrerType: 'internal' }),
      view({ referrer: 'https://shop.example.org/cart', referrerType: 'internal' }),
      view({ referrer: 'not a url', referrerType: 'other' }),
    ]);

    const byHost = Object.fromEntries(
      counts(PAGE_VIEWS_METRIC).map((series) => [
        `${series.attributes['referrer_type']}:${series.attributes['referrer_host']}`,
        series.value,
      ]),
    );
    expect(byHost).toEqual({
      'other:news.example.com': 1,
      [`direct:${NONE_KEY}`]: 1,
      [`internal:${NONE_KEY}`]: 2,
      [`other:${NONE_KEY}`]: 1,
    });
  });

  specTest('counts a missing campaign as none', BOUNDED, async () => {
    const sink = sinkWith();

    await sink.write([serverView({ utmCampaign: null })]);

    expect(counts(PAGE_VIEWS_METRIC)[0]?.attributes['utm_campaign']).toBe(NONE_KEY);
  });

  specTest('trims a campaign, cuts it to 128 bytes, and counts a blank one as none', BOUNDED, async () => {
    const sink = sinkWith();
    const long = `${'é'.repeat(70)}tail`;

    await sink.write([
      serverView({ eventId: pageViewId(TEST_SECRET, NOW.getTime()), utmCampaign: '  spring  ' }),
      serverView({ eventId: pageViewId(TEST_SECRET, NOW.getTime()), utmCampaign: '   ' }),
      serverView({ eventId: pageViewId(TEST_SECRET, NOW.getTime()), utmCampaign: long }),
    ]);

    const campaigns = counts(PAGE_VIEWS_METRIC).map((series) => series.attributes['utm_campaign'] as string);
    expect(campaigns).toEqual(expect.arrayContaining(['spring', NONE_KEY, 'é'.repeat(64)]));
    expect(campaigns).toHaveLength(3);
    expect(campaigns.every((campaign) => new TextEncoder().encode(campaign).length <= 128)).toBe(true);
  });

  specTest('counts a campaign that holds an @ as other', BOUNDED, async () => {
    const sink = sinkWith();

    await sink.write([
      serverView({ eventId: pageViewId(TEST_SECRET, NOW.getTime()), utmCampaign: 'jane.doe@example.com' }),
      serverView({ eventId: pageViewId(TEST_SECRET, NOW.getTime()), utmCampaign: `${'a'.repeat(130)}@example.com` }),
    ]);

    expect(counts(PAGE_VIEWS_METRIC)).toEqual([
      expect.objectContaining({ attributes: expect.objectContaining({ utm_campaign: OTHER_VALUE }), value: 2 }),
    ]);
  });

  specTest('caps referrer hosts and campaigns lower than routes and sources', BOUNDED, async () => {
    const sink = sinkWith();
    const extra = SOURCE_VALUES_PER_DAY + 1;
    const views = Array.from({ length: extra }, (_, i) =>
      serverView({
        eventId: pageViewId(TEST_SECRET, NOW.getTime()),
        referrer: `https://site-${i}.example.com/`,
        referrerType: 'other',
        utmSource: `source-${i}`,
        utmCampaign: `campaign-${i}`,
      }),
    );

    await sink.write(views);

    const distinct = (attribute: string) =>
      new Set(counts(PAGE_VIEWS_METRIC).map((series) => series.attributes[attribute]));
    expect(distinct('referrer_host').size).toBe(extra);
    expect(distinct('referrer_host').has(OTHER_VALUE)).toBe(true);
    expect(distinct('utm_campaign').has(OTHER_VALUE)).toBe(true);
    expect(distinct('utm_campaign').has(`campaign-${SOURCE_VALUES_PER_DAY - 1}`)).toBe(true);
    expect(distinct('utm_source').has(OTHER_VALUE)).toBe(false);
  });

  specTest('applies maxPathKeysPerDay to hosts and campaigns when it is lower', BOUNDED, async () => {
    const sink = sinkWith({ config: { serverPageViews: true, maxPathKeysPerDay: 1 } });
    const view = (host: string, campaign: string) =>
      serverView({
        eventId: pageViewId(TEST_SECRET, NOW.getTime()),
        referrer: `https://${host}/`,
        referrerType: 'other',
        utmCampaign: campaign,
      });

    await sink.write([view('a.example', 'spring'), view('b.example', 'autumn')]);

    const pairs = counts(PAGE_VIEWS_METRIC).map((series) => [
      series.attributes['referrer_host'],
      series.attributes['utm_campaign'],
    ]);
    expect(pairs).toEqual(
      expect.arrayContaining([
        ['a.example', 'spring'],
        [OTHER_VALUE, OTHER_VALUE],
      ]),
    );
  });

  specTest('caps the declared action names like any open value', BOUNDED, async () => {
    const sink = sinkWith({ config: { serverPageViews: true, maxPathKeysPerDay: 1 } });

    await sink.write([
      actionRow({ eventId: uuidv7(NOW.getTime()), actionName: 'signup_started' }),
      actionRow({ eventId: uuidv7(NOW.getTime()), actionName: 'docs_search_open' }),
    ]);

    expect(counts(ACTIONS_METRIC)).toHaveLength(2);
    expect(counts(ACTIONS_METRIC)).toEqual(
      expect.arrayContaining([
        { attributes: { action: 'signup_started', outcome: NONE_KEY }, value: 1 },
        { attributes: { action: OTHER_VALUE, outcome: NONE_KEY }, value: 1 },
      ]),
    );
  });

  specTest('records render time from the server and engagement in seconds from the browser', TIMINGS, async () => {
    const sink = sinkWith();
    const view = serverView({ route: '/pricing', renderMs: 37 });

    await sink.write([view, browserSend(view, 12_500)]);

    expect(observations(RENDER_METRIC)).toEqual([{ attributes: { route: '/pricing' }, count: 1, sum: 37 }]);
    expect(observations(ENGAGEMENT_METRIC)).toEqual([{ attributes: { route: '/pricing' }, count: 1, sum: 12.5 }]);
  });

  it('counts declared actions by name and form submissions by outcome', async () => {
    const sink = sinkWith();

    await sink.write([
      actionRow({ eventId: uuidv7(NOW.getTime()), actionName: 'signup_started' }),
      formSubmitRow({ eventId: uuidv7(NOW.getTime()), outcome: 'validation_error' }),
    ]);

    expect(counts(ACTIONS_METRIC)).toHaveLength(2);
    expect(counts(ACTIONS_METRIC)).toEqual(
      expect.arrayContaining([
        { attributes: { action: 'signup_started', outcome: NONE_KEY }, value: 1 },
        { attributes: { action: FORM_SUBMIT_ACTION, outcome: 'validation_error' }, value: 1 },
      ]),
    );
  });

  it('still counts every accepted row and never reaches a database', async () => {
    const sink = sinkWith();

    expect(await sink.write([serverView(), actionRow()])).toEqual({ inserted: 2, enriched: 0 });
    expect(await sink.write([])).toEqual({ inserted: 0, enriched: 0 });
    const accepted = buckets().reduce((sum, bucket) => sum + (bucket.counters['analytics.ingest.accepted'] ?? 0), 0);
    expect(accepted).toBe(2);
  });

  it('records nothing without a collector', async () => {
    setCollector(undefined);

    expect(await sinkWith().write([serverView()])).toEqual({ inserted: 1, enriched: 0 });
  });
});

describe('statusClassOf', () => {
  it('names the class of a status, none without one, and other outside HTTP', () => {
    expect(statusClassOf(204)).toBe('2xx');
    expect(statusClassOf(304)).toBe('3xx');
    expect(statusClassOf(null)).toBe(NONE_KEY);
    expect(statusClassOf(42)).toBe(OTHER_VALUE);
  });
});
