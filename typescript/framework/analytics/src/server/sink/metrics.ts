import { incCounter, incCounterWithAttributes, observeHistogramWithAttributes } from '@putnami/application';
import type { AnalyticsConfigValues } from '../analytics.config';
import { truncateUtf8 } from '../enrich/referrer';
import { utcDay } from '../identity/visitor-hash';
import {
  DEVICE_TYPES,
  EVENT_ACTION,
  EVENT_FORM_SUBMIT,
  EVENT_PAGE_VIEW,
  MAX_UTM_LEN,
  OUTCOMES,
  REFERRER_TYPES,
} from '../sanitize/vocabulary';
import { DEDUP_CAPACITY } from './dedup-cache';
import { type EventRow, NONE_KEY, referrerHostOf } from './fold';
import type { Sink, SinkCounts } from './sink';

/**
 * Page views, by route (declared path or pattern), referrer type and host, UTM
 * source and campaign, country, device type and status class.
 */
export const PAGE_VIEWS_METRIC = 'analytics.page_views';
/** Declared actions and form submissions, by action name and outcome. */
export const ACTIONS_METRIC = 'analytics.actions';
/** The server render time of a page view, in milliseconds, by route. */
export const RENDER_METRIC = 'analytics.page_view.render_ms';
/** The visible time of a page view, in seconds, by route. */
export const ENGAGEMENT_METRIC = 'analytics.page_view.engagement_s';

/** The value an attribute takes outside its vocabulary, or past the daily cap. */
export const OTHER_VALUE = 'other';

/**
 * The `action` value of a form submission, whose outcome is the response's.
 * A sentinel: a declared action name starts with a letter, so none takes it.
 */
export const FORM_SUBMIT_ACTION = '__form_submit__';

/**
 * The distinct values of `referrer_host` and of `utm_campaign` one instance
 * counts in a UTC day, when `maxPathKeysPerDay` is not lower.
 *
 * Each refines an attribute the series already carry, `referrer_type` and
 * `utm_source`, and both are long tails: at the route cap they would multiply
 * the series of `analytics.page_views` by up to 2000 each. At 100, a day's
 * sources and campaigns stay readable and a new one past them counts as
 * `other` (doc/data-model.md, "Without a database: the metrics").
 */
export const SOURCE_VALUES_PER_DAY = 100;

/** A two-letter uppercase ISO country, the only shape a country may take. */
const COUNTRY_RE = /^[A-Z]{2}$/;

/** What {@link createMetricsSink} needs from its host. */
export interface MetricsSinkDeps {
  /** The resolved analytics configuration: `serverPageViews` and `maxPathKeysPerDay`. */
  config: Pick<AnalyticsConfigValues, 'serverPageViews' | 'maxPathKeysPerDay'>;
  /** Whether the server minted this page-view id (`isPageViewId` under the secret). */
  isServerPageView: (eventId: string) => boolean;
  /** The clock, injected so the daily cap is testable. */
  now: () => Date;
  /** How many ids of each kind one instance remembers; defaults to `DEDUP_CAPACITY`. */
  capacity?: number;
}

/**
 * Builds the sink used when the application composes no `SqlPlugin`.
 *
 * It stores nothing and never reaches `database()`: each accepted row adds to
 * the OTel counters and histograms of `@putnami/application`, which leave the
 * process only when the application exports telemetry (the
 * without-a-database-events-are-counted-in-metrics requirement of
 * specs/web-analytics-collection.json).
 *
 * One view reaches a sink up to three times, and the browser's sends can reach
 * any instance, so each row is counted from what it carries alone:
 *
 * - the server's page view counts, with its render time;
 * - a browser page view that carries engagement gives the engagement time, and
 *   counts as a view only when the server did not mint its id, or when
 *   `serverPageViews` is off;
 * - a browser page view without engagement counts nothing: it completes a
 *   server row, or precedes the send that carries its engagement.
 *
 * Each instance also remembers the ids it counted, so a batch that reaches it
 * again counts nothing. The browser re-sends a batch it handed to
 * `sendBeacon`: another instance, or this one after a restart, counts that
 * second delivery of an action or a client navigation again.
 *
 * @param deps - The configuration, the server-id check and the clock.
 * @returns A sink that counts by bounded dimension and stores nothing.
 */
export function createMetricsSink(deps: MetricsSinkDeps): Sink {
  const capacity = deps.capacity ?? DEDUP_CAPACITY;
  const views = createRecentIds(capacity);
  const engagements = createRecentIds(capacity);
  const actions = createRecentIds(capacity);
  const limit = deps.config.maxPathKeysPerDay;
  const sourceLimit = Math.min(limit, SOURCE_VALUES_PER_DAY);
  const cap = createDailyCap(
    (attribute) => (attribute === 'referrer_host' || attribute === 'utm_campaign' ? sourceLimit : limit),
    deps.now,
  );

  /** Counts one page view under its bounded dimensions, once per id. */
  function countView(row: EventRow): boolean {
    if (!views.add(row.eventId)) {
      return false;
    }
    incCounterWithAttributes(PAGE_VIEWS_METRIC, 1, {
      route: cap(row.route, 'route'),
      referrer_type: closed(REFERRER_TYPES, row.referrerType),
      referrer_host: hostOf(row, cap),
      utm_source: row.utmSource === null ? NONE_KEY : cap(row.utmSource, 'utm_source'),
      utm_campaign: campaignOf(row.utmCampaign, cap),
      country: countryOf(row.country),
      device_type: closed(DEVICE_TYPES, row.deviceType),
      status_class: statusClassOf(row.statusCode),
    });
    return true;
  }

  /** Records what one page-view row carries; true when it moved a metric. */
  function recordPageView(row: EventRow): boolean {
    if (row.source === 'server') {
      if (!countView(row)) {
        return false;
      }
      if (row.renderMs !== null) {
        observeHistogramWithAttributes(RENDER_METRIC, row.renderMs, { route: cap(row.route, 'route') });
      }
      return true;
    }
    if (row.engagementMs <= 0 || !engagements.add(row.eventId)) {
      return false;
    }
    observeHistogramWithAttributes(ENGAGEMENT_METRIC, row.engagementMs / 1000, { route: cap(row.route, 'route') });
    if (!(deps.config.serverPageViews && deps.isServerPageView(row.eventId))) {
      countView(row);
    }
    return true;
  }

  /** Counts one declared action or form submission, once per id. */
  function recordAction(row: EventRow): boolean {
    if (!actions.add(row.eventId)) {
      return false;
    }
    const attributes =
      row.name === EVENT_ACTION
        ? { action: cap(row.actionName ?? NONE_KEY, 'action'), outcome: NONE_KEY }
        : { action: FORM_SUBMIT_ACTION, outcome: row.outcome === null ? NONE_KEY : closed(OUTCOMES, row.outcome) };
    incCounterWithAttributes(ACTIONS_METRIC, 1, attributes);
    return true;
  }

  return {
    write(rows: EventRow[]): Promise<SinkCounts> {
      incCounter('analytics.ingest.accepted', rows.length);
      let counted = 0;
      for (const row of rows) {
        const moved =
          row.name === EVENT_PAGE_VIEW
            ? recordPageView(row)
            : row.name === EVENT_ACTION || row.name === EVENT_FORM_SUBMIT
              ? recordAction(row)
              : false;
        if (moved) {
          counted += 1;
        }
      }
      return Promise.resolve({ inserted: counted, enriched: rows.length - counted });
    },
  };
}

/** The ids one instance counted, by insertion order, evicting the oldest past capacity. */
interface RecentIds {
  /** Adds `id`; false when it was already there. */
  add(id: string): boolean;
}

/** Builds a bounded memory of recently counted ids. */
function createRecentIds(capacity: number): RecentIds {
  const seen = new Set<string>();
  return {
    add(id: string): boolean {
      if (seen.has(id)) {
        return false;
      }
      seen.add(id);
      if (seen.size > capacity) {
        seen.delete(seen.values().next().value as string);
      }
      return true;
    },
  };
}

/** Admits a value of an open attribute, or answers {@link OTHER_VALUE} past the cap. */
type DailyCap = (value: string, attribute: string) => string;

/**
 * Builds the per-instance cap on the distinct values of each open attribute.
 *
 * It is the path cap of the Postgres sink, kept in memory: `limitOf(attribute)`
 * distinct values of one attribute a UTC day, after which a new value counts
 * as `other` until the day changes. A value already admitted keeps its own
 * series all day.
 */
function createDailyCap(limitOf: (attribute: string) => number, now: () => Date): DailyCap {
  let day = '';
  const admitted = new Map<string, Set<string>>();
  return (value: string, attribute: string): string => {
    const today = utcDay(now());
    if (today !== day) {
      day = today;
      admitted.clear();
    }
    let values = admitted.get(attribute);
    if (values === undefined) {
      values = new Set();
      admitted.set(attribute, values);
    }
    if (values.has(value)) {
      return value;
    }
    if (values.size >= limitOf(attribute)) {
      return OTHER_VALUE;
    }
    values.add(value);
    return value;
  };
}

/** The value when the vocabulary holds it, otherwise {@link OTHER_VALUE}. */
function closed(vocabulary: readonly string[], value: string): string {
  return vocabulary.includes(value) ? value : OTHER_VALUE;
}

/**
 * The external host a view came from, capped; `__none__` for a direct visit.
 *
 * An internal referrer never names the site's own host, whether it was stored
 * app-relative or as an absolute URL on that host: it is `__none__` too, and
 * `referrer_type` tells it apart from a direct visit.
 */
function hostOf(row: EventRow, cap: DailyCap): string {
  if (row.referrerType === 'internal') {
    return NONE_KEY;
  }
  const host = referrerHostOf(row.referrer);
  return host === NONE_KEY ? NONE_KEY : cap(host, 'referrer_host');
}

/**
 * The campaign a view arrived with, normalized and capped.
 *
 * The server path trims and cuts it already; a browser send carries the wire
 * value, so it is trimmed and cut to `MAX_UTM_LEN` bytes here too, and a blank
 * one is `__none__`. A campaign is text whoever wrote the link chose: one that
 * holds an `@`, the shape of an e-mail address, counts as `other` and never
 * leaves the process.
 */
function campaignOf(campaign: string | null, cap: DailyCap): string {
  const trimmed = campaign?.trim() ?? '';
  if (trimmed === '') {
    return NONE_KEY;
  }
  return trimmed.includes('@') ? OTHER_VALUE : cap(truncateUtf8(trimmed, MAX_UTM_LEN), 'utm_campaign');
}

/** A two-letter country, `__none__` when absent, `other` for any other shape. */
function countryOf(country: string | null): string {
  if (country === null) {
    return NONE_KEY;
  }
  return COUNTRY_RE.test(country) ? country : OTHER_VALUE;
}

/**
 * The status class of the response that served a page view.
 *
 * A browser send carries no status: a client navigation is `__none__`.
 */
export function statusClassOf(status: number | null): string {
  if (status === null) {
    return NONE_KEY;
  }
  return Number.isInteger(status) && status >= 100 && status <= 599 ? `${Math.floor(status / 100)}xx` : OTHER_VALUE;
}
