import { describe, expect } from 'bun:test';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  RECORD_ATTRIBUTES,
  RECORD_EVENT_NAME,
  RECORD_SCOPE_NAME,
  RECORD_SCOPE_VERSION,
  type RecordTrace,
  toAnalyticsRecord,
} from '../src/server/platform/record';
import type { EventRow } from '../src/server/sink/fold';

// The record corpus of protocols/analytics: the Go collector validates the
// same files in protocols/analytics/record_test.go.
const RECORD_DIR = join(__dirname, '../../../../protocols/analytics/fixtures/record');

const FEATURE = 'analytics/forwarded-record';
const KEYS = {
  feature: FEATURE,
  requirement: 'the-record-names-its-scope-and-attributes',
  check: 'the-typescript-record-keys-equal-the-fixture',
};
const MAPPING = {
  feature: FEATURE,
  requirement: 'the-typescript-mapping-follows-the-corpus',
  check: 'the-typescript-mapping-gives-each-expected-record',
};
const PRIVATE = {
  feature: FEATURE,
  requirement: 'the-typescript-mapping-follows-the-corpus',
  check: 'nothing-outside-the-record-crosses',
};

/** One file of `fixtures/record/mapping/`. */
interface MappingFixture {
  event: Record<string, unknown>;
  visitor: string;
  trace?: RecordTrace;
  record: unknown;
}

function readJson<T>(...path: string[]): T {
  return JSON.parse(readFileSync(join(RECORD_DIR, ...path), 'utf8')) as T;
}

/** The `analytics_event` columns of a fixture, as the row the sink receives. */
function rowOf(event: Record<string, unknown>): EventRow {
  const camel = (key: string) => key.replace(/_([a-z])/g, (_, letter: string) => letter.toUpperCase());
  const row: Record<string, unknown> = {};
  for (const [key, value] of Object.entries(event)) {
    row[camel(key)] = value;
  }
  row['ts'] = new Date(event['ts'] as string);
  return row as unknown as EventRow;
}

const MAPPINGS = readdirSync(join(RECORD_DIR, 'mapping'))
  .filter((name) => name.endsWith('.json'))
  .sort()
  .map((name) => ({ name, fixture: readJson<MappingFixture>('mapping', name) }));

describe('forwarded record: the attributes', () => {
  specTest('names the scope, the event name and the attributes of the shared list', KEYS, () => {
    const shared = readJson<{
      scope: { name: string; version: string };
      eventName: string;
      attributes: unknown[];
    }>('attributes.json');

    expect(shared.scope).toEqual({ name: RECORD_SCOPE_NAME, version: RECORD_SCOPE_VERSION });
    expect(shared.eventName).toBe(RECORD_EVENT_NAME);
    expect(RECORD_ATTRIBUTES).toEqual(shared.attributes as typeof RECORD_ATTRIBUTES);
  });

  specTest('builds only defined attributes, of their declared kind', KEYS, () => {
    const kinds = new Map(RECORD_ATTRIBUTES.map((attribute) => [attribute.key, attribute.kind]));
    for (const { fixture } of MAPPINGS) {
      const record = toAnalyticsRecord(rowOf(fixture.event), { visitor: fixture.visitor, trace: fixture.trace });
      for (const [key, value] of Object.entries(record.attributes)) {
        expect(kinds.get(key)).toBe(Number.isInteger(value) ? 'int' : 'string');
      }
      for (const attribute of RECORD_ATTRIBUTES.filter((candidate) => candidate.required)) {
        expect(record.attributes[attribute.key]).toBeDefined();
      }
    }
  });
});

describe('forwarded record: the mapping corpus', () => {
  specTest('reads the five mapping fixtures', MAPPING, () => {
    expect(MAPPINGS.map(({ name }) => name)).toEqual([
      'action.json',
      'campaign-with-email.json',
      'client-page-view.json',
      'form-submit.json',
      'server-page-view.json',
    ]);
  });

  for (const { name, fixture } of MAPPINGS) {
    specTest(`maps ${name} to its expected record`, MAPPING, () => {
      const record = toAnalyticsRecord(rowOf(fixture.event), { visitor: fixture.visitor, trace: fixture.trace });

      expect(record).toEqual(fixture.record as typeof record);
    });
  }
});

describe('forwarded record: what never crosses', () => {
  const base = rowOf(MAPPINGS.find(({ name }) => name === 'server-page-view.json')!.fixture.event);
  const trace: RecordTrace = { traceId: '4bf92f3577b34da6a3ce929d0e0e4736', spanId: '00f067aa0ba902b7' };

  specTest('forwards no user id, property, cookie id, referrer path or e-mail', PRIVATE, () => {
    const row: EventRow = {
      ...base,
      userId: 'user-secret-sub',
      visitorId: 'cookie-visitor-id-xyz12',
      visitorKind: 'cookie',
      referrer: 'https://partner.example.com/private/report-7781',
      referrerType: 'other',
      utmSource: 'mail',
      utmMedium: 'jane.doe@example.com',
      utmCampaign: '  ',
      props: { email: 'jane.doe@example.com' },
    };

    const record = toAnalyticsRecord(row, { visitor: 'q3F9k2LmZ8xTn4Rb7Wc1Ya', trace });
    const sent = JSON.stringify(record);

    for (const secret of ['user-secret-sub', 'cookie-visitor-id-xyz12', '/private/report-7781', 'jane.doe']) {
      expect(sent).not.toContain(secret);
    }
    expect(record.attributes['analytics.referrer_host']).toBe('partner.example.com');
    expect(record.attributes['analytics.utm_source']).toBe('mail');
    expect(record.attributes['analytics.utm_medium']).toBeUndefined();
    expect(record.attributes['analytics.utm_campaign']).toBeUndefined();
    expect(record.attributes['analytics.visitor']).toBe('q3F9k2LmZ8xTn4Rb7Wc1Ya');
  });

  specTest('keeps the trace on a server page view only', PRIVATE, () => {
    expect(toAnalyticsRecord(base, { visitor: 'q3F9k2LmZ8xTn4Rb7Wc1Ya', trace }).traceId).toBe(trace.traceId);
    for (const row of [
      { ...base, source: 'client' },
      { ...base, name: 'action', actionName: 'signup_click', path: null },
      { ...base, name: 'form_submit', path: null, outcome: 'ok' },
    ]) {
      const record = toAnalyticsRecord(row, { visitor: 'q3F9k2LmZ8xTn4Rb7Wc1Ya', trace });
      expect(record.traceId).toBeUndefined();
      expect(record.spanId).toBeUndefined();
      expect(record.attributes['analytics.status_code']).toBeUndefined();
    }
  });

  specTest('names no host for a direct or an internal referrer', PRIVATE, () => {
    for (const referrerType of ['direct', 'internal'] as const) {
      const row: EventRow = { ...base, referrer: 'https://tasks.example.com/board', referrerType };
      expect(
        toAnalyticsRecord(row, { visitor: 'q3F9k2LmZ8xTn4Rb7Wc1Ya' }).attributes['analytics.referrer_host'],
      ).toBeUndefined();
    }
  });
});
