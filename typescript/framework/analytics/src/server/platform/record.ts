import { truncateUtf8 } from '../enrich/referrer';
import { ROUTE_NONE, ROUTE_UNKNOWN, ROUTE_UNMATCHED } from '../http/rows';
import {
  EVENT_ACTION,
  EVENT_FORM_SUBMIT,
  EVENT_PAGE_VIEW,
  MAX_ROUTE_LEN,
  MAX_UTM_LEN,
  utf8Bytes,
} from '../sanitize/vocabulary';
import { type EventRow, NONE_KEY, referrerHostOf } from '../sink/fold';
import { OTHER_VALUE } from '../sink/metrics';

/**
 * The record a workload without a database forwards to the platform, one per
 * accepted event: the TypeScript twin of the forwarded record of
 * `go.putnami.dev/protocol/analytics` (`record.go`), held to its corpus in
 * `protocols/analytics/fixtures/record/`.
 */

/** The instrumentation scope the collector routes the records on. */
export const RECORD_SCOPE_NAME = 'putnami.analytics';

/** The scope version: the version of the record. */
export const RECORD_SCOPE_VERSION = '1';

/** The OTLP event name of every forwarded record. */
export const RECORD_EVENT_NAME = 'putnami.analytics.event';

/**
 * The `analytics.action` of a form submission. A declared action name starts
 * with a letter, so none takes it; the metrics count form submissions under
 * the same value.
 */
export const RECORD_FORM_SUBMIT_ACTION = '__form_submit__';

/** The OTLP value kind of one record attribute. */
export type RecordAttributeKind = 'string' | 'int';

/** One attribute the record defines. */
export interface RecordAttribute {
  key: string;
  kind: RecordAttributeKind;
  required: boolean;
}

/**
 * The closed list of the record's attributes, in the order of
 * `fixtures/record/attributes.json`, which a test holds it to.
 */
export const RECORD_ATTRIBUTES: readonly RecordAttribute[] = [
  { key: 'analytics.event_id', kind: 'string', required: true },
  { key: 'analytics.name', kind: 'string', required: true },
  { key: 'analytics.source', kind: 'string', required: true },
  { key: 'analytics.day', kind: 'string', required: true },
  { key: 'analytics.app_version', kind: 'string', required: false },
  { key: 'analytics.visitor', kind: 'string', required: true },
  { key: 'analytics.session_id', kind: 'string', required: false },
  { key: 'analytics.seq', kind: 'int', required: false },
  { key: 'analytics.route', kind: 'string', required: true },
  { key: 'analytics.path', kind: 'string', required: false },
  { key: 'analytics.referrer_host', kind: 'string', required: false },
  { key: 'analytics.referrer_type', kind: 'string', required: true },
  { key: 'analytics.utm_source', kind: 'string', required: false },
  { key: 'analytics.utm_medium', kind: 'string', required: false },
  { key: 'analytics.utm_campaign', kind: 'string', required: false },
  { key: 'analytics.utm_content', kind: 'string', required: false },
  { key: 'analytics.utm_term', kind: 'string', required: false },
  { key: 'analytics.status_code', kind: 'int', required: false },
  { key: 'analytics.render_ms', kind: 'int', required: false },
  { key: 'analytics.engagement_ms', kind: 'int', required: false },
  { key: 'analytics.action', kind: 'string', required: false },
  { key: 'analytics.outcome', kind: 'string', required: false },
  { key: 'analytics.browser', kind: 'string', required: true },
  { key: 'analytics.browser_major', kind: 'int', required: false },
  { key: 'analytics.os', kind: 'string', required: true },
  { key: 'analytics.device_type', kind: 'string', required: true },
  { key: 'analytics.language', kind: 'string', required: false },
  { key: 'analytics.viewport_class', kind: 'string', required: false },
  { key: 'analytics.country', kind: 'string', required: false },
];

/** A lowercase host with an optional port: `ReferrerHostRe` of the protocol. */
const REFERRER_HOST_RE = /^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$/;

/** `MaxReferrerHostLen` of the protocol: a DNS name's length. */
const MAX_REFERRER_HOST_LEN = 253;

/** `MaxBrowserMajor` of the protocol. */
const MAX_BROWSER_MAJOR = 9999;

/** A two-letter uppercase ISO country. */
const COUNTRY_RE = /^[A-Z]{2}$/;

/** `MaxAppVersionLen` of the protocol. */
const MAX_APP_VERSION_LEN = 128;

/**
 * A route as the server matched it, `recordRouteRe` of the protocol: the
 * wire's route pattern, which may end in the `/*` of a catch-all page.
 */
const RECORD_ROUTE_RE = /^\/$|^\/\*$|^(\/([A-Za-z0-9._~-]+|\[[A-Za-z0-9_]+\]|\[\.\.\.[A-Za-z0-9_]+\]))+(\/\*)?$/;

/** The three route sentinels of the event table. */
const ROUTE_SENTINELS: ReadonlySet<string> = new Set([ROUTE_UNMATCHED, ROUTE_UNKNOWN, ROUTE_NONE]);

/** A non-zero lowercase hex id of `length` characters. */
const hexId = (value: string, length: number): boolean =>
  value.length === length && /^[0-9a-f]+$/.test(value) && /[1-9a-f]/.test(value);

/**
 * The values the record admits where the sink guards a value it would
 * otherwise forward as it is: the twin of the Go rules, held to the shared
 * edge corpus `fixtures/record/grammar.json`, which both runtimes run. A
 * value one refuses, the sink leaves out or folds, so the collector never
 * drops a record for it.
 */
export const RECORD_GRAMMAR = {
  'analytics.app_version': (value: unknown): boolean =>
    typeof value === 'string' &&
    value !== '' &&
    utf8Bytes(value) <= MAX_APP_VERSION_LEN &&
    // biome-ignore lint/suspicious/noControlCharactersInRegex: control characters are what this refuses.
    !/[\u0000-\u001f\u007f-\u009f]/.test(value),
  'analytics.route': (value: unknown): boolean =>
    typeof value === 'string' &&
    (ROUTE_SENTINELS.has(value) || (utf8Bytes(value) <= MAX_ROUTE_LEN && RECORD_ROUTE_RE.test(value))),
  'analytics.referrer_host': (value: unknown): boolean =>
    typeof value === 'string' &&
    REFERRER_HOST_RE.test(value) &&
    utf8Bytes(value.split(':')[0] ?? '') <= MAX_REFERRER_HOST_LEN,
  'analytics.browser_major': (value: unknown): boolean =>
    typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= MAX_BROWSER_MAJOR,
  'analytics.country': (value: unknown): boolean => typeof value === 'string' && COUNTRY_RE.test(value),
  traceId: (value: unknown): boolean => typeof value === 'string' && hexId(value, 32),
  spanId: (value: unknown): boolean => typeof value === 'string' && hexId(value, 16),
} as const;

/** The trace of the request a server page view was recorded in. */
export interface RecordTrace {
  /** 32 lowercase hex characters. */
  traceId: string;
  /** 16 lowercase hex characters. */
  spanId: string;
}

/**
 * One forwarded record: what the OTLP log record carries besides its scope,
 * its event name and its empty body.
 */
export interface AnalyticsRecord {
  /** The event time, nanoseconds since the epoch, as OTLP/JSON renders it. */
  timeUnixNano: string;
  /** Always {@link RECORD_EVENT_NAME}. */
  eventName: string;
  /** On a server page view only. */
  traceId?: string;
  /** On a server page view only. */
  spanId?: string;
  /** The defined attributes the event has a value for. */
  attributes: Record<string, string | number>;
}

/** What the mapping needs besides the row. */
export interface RecordInput {
  /**
   * The daily visitor hash, keyed on the row's own UTC day. In identified
   * mode too: the cookie id never crosses.
   */
  visitor: string;
  /** The trace the row was recorded under; kept on a server page view only. */
  trace?: RecordTrace;
}

/**
 * Maps one accepted row to the record forwarded for it.
 *
 * It carries the bounded columns the record defines, and nothing else: no
 * user id, no properties, no cookie visitor id, no referrer path, no utm
 * value holding an `@`, which is the shape of an e-mail address. An optional
 * value the row does not have is left out rather than sent empty.
 *
 * @param row - The accepted row, sanitized and classified.
 * @param input - The day-keyed visitor hash and the request's trace.
 * @returns The record.
 */
export function toAnalyticsRecord(row: EventRow, input: RecordInput): AnalyticsRecord {
  const attributes: Record<string, string | number> = {};
  const put = (key: string, value: string | number | null | undefined): void => {
    if (value !== null && value !== undefined) {
      // A JavaScript string can hold a lone surrogate, which an exporter
      // sends as invalid UTF-8 and the collector refuses with the record.
      attributes[`analytics.${key}`] = typeof value === 'string' ? value.toWellFormed() : value;
    }
  };
  const pageView = row.name === EVENT_PAGE_VIEW;
  const serverView = pageView && row.source === 'server';

  put('event_id', row.eventId);
  put('name', row.name);
  put('source', row.source);
  put('day', row.day);
  put('app_version', appVersionOf(row.appVersion));
  put('visitor', input.visitor);
  put('session_id', row.sessionId);
  put('seq', row.seq);
  put('route', routeOf(row));
  put('path', pageView ? row.path : null);
  put('referrer_host', referrerHost(row));
  put('referrer_type', row.referrerType);
  put('utm_source', campaignValue(row.utmSource));
  put('utm_medium', campaignValue(row.utmMedium));
  put('utm_campaign', campaignValue(row.utmCampaign));
  put('utm_content', campaignValue(row.utmContent));
  put('utm_term', campaignValue(row.utmTerm));
  put('status_code', serverView ? row.statusCode : null);
  put('render_ms', serverView ? row.renderMs : null);
  put('engagement_ms', pageView && row.engagementMs > 0 ? row.engagementMs : null);
  put('action', actionOf(row));
  put('outcome', row.name === EVENT_FORM_SUBMIT ? row.outcome : null);
  put('browser', row.browser);
  put('browser_major', RECORD_GRAMMAR['analytics.browser_major'](row.browserMajor) ? row.browserMajor : null);
  put('os', row.os);
  put('device_type', row.deviceType);
  put('language', row.language);
  put('viewport_class', row.viewportClass);
  put('country', RECORD_GRAMMAR['analytics.country'](row.country) ? row.country : null);

  const record: AnalyticsRecord = {
    timeUnixNano: `${BigInt(row.ts.getTime()) * 1_000_000n}`,
    eventName: RECORD_EVENT_NAME,
    attributes,
  };
  if (
    serverView &&
    input.trace &&
    RECORD_GRAMMAR.traceId(input.trace.traceId) &&
    RECORD_GRAMMAR.spanId(input.trace.spanId)
  ) {
    record.traceId = input.trace.traceId;
    record.spanId = input.trace.spanId;
  }
  return record;
}

/**
 * The external host a view came from: never the referrer's path, and nothing
 * for a direct visit or an internal one, which would name the site's own host.
 */
function referrerHost(row: EventRow): string | null {
  if (row.referrerType === 'direct' || row.referrerType === 'internal') {
    return null;
  }
  const host = referrerHostOf(row.referrer);
  if (host === NONE_KEY || !RECORD_GRAMMAR['analytics.referrer_host'](host)) {
    return null;
  }
  return host;
}

/**
 * A campaign value bounded to `MAX_UTM_LEN` bytes, none when blank. One that
 * holds an `@`, the shape of an e-mail address, is `other`, as in the
 * metrics: the page view still counts, and the address never leaves.
 */
function campaignValue(value: string | null): string | null {
  const trimmed = value?.trim() ?? '';
  if (trimmed === '') {
    return null;
  }
  return trimmed.includes('@') ? OTHER_VALUE : truncateUtf8(trimmed, MAX_UTM_LEN);
}

/**
 * The route as the record spells it. A route outside its grammar, which the
 * collector would refuse with the whole record, is `__unknown__`.
 */
function routeOf(row: EventRow): string {
  if (row.name === EVENT_PAGE_VIEW && row.route === ROUTE_NONE) {
    return ROUTE_UNKNOWN;
  }
  return RECORD_GRAMMAR['analytics.route'](row.route) ? row.route : ROUTE_UNKNOWN;
}

/** `APP_VERSION` when it is 1..128 bytes of printable text, otherwise none. */
function appVersionOf(version: string | null): string | null {
  return RECORD_GRAMMAR['analytics.app_version'](version) ? version : null;
}

/** The declared action name, or the form-submission sentinel. */
function actionOf(row: EventRow): string | null {
  if (row.name === EVENT_ACTION) {
    return row.actionName;
  }
  return row.name === EVENT_FORM_SUBMIT ? RECORD_FORM_SUBMIT_ACTION : null;
}
