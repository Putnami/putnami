import { describe, expect } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import {
  DB_FAILURE_MESSAGE,
  DB_OPERATION_BATCH,
  DB_SYSTEM_POSTGRESQL,
  DB_TRANSACTION_SPAN_NAME,
  type DatabaseOperation,
  type DatabaseTransaction,
  databaseSpan,
  databaseTransactionSpan,
  MAX_ATTRIBUTE_LENGTH,
  MAX_QUERY_TEXT_LENGTH,
  type SpanShape,
  sanitizeQueryText,
  SPAN_KIND_CLIENT,
  SPAN_KIND_INTERNAL,
  STATUS_ERROR,
  summarizeQuery,
  TRANSPORT_ERROR_TYPES,
  TRUNCATION_MARKER,
  truncateCodePoints,
} from '../src/observability/span-conventions';
import { checkSubResourceSpan, type SpanViolation } from './utils/span-check';

// The conventions the Go reference builders keep equal to these files
// (protocols/telemetry/span_conventions_test.go): Go and TypeScript produce
// the same spans for the same operation.
const CONVENTIONS = join(import.meta.dir, '../../../../protocols/telemetry/fixtures/conventions');

interface InvalidSpan {
  name: string;
  span: SpanShape;
  violations: SpanViolation[];
}

interface DatabaseFixture {
  kind: number;
  system: string;
  batchOperation: string;
  failureMessage: string;
  attributes: { required: string[]; optional: string[] };
  transaction: { name: string; kind: number; outcomes: string[]; required: string[]; optional: string[] };
  maxQueryTextLength: number;
  queryText: { name: string; statement: string; text: string }[];
  summaries: { name: string; statement: string; operation: string; collection: string }[];
  cases: { name: string; operation: DatabaseOperation; span: SpanShape }[];
  transactions: { name: string; transaction: DatabaseTransaction; span: SpanShape }[];
  invalid: InvalidSpan[];
}

interface SubResourceFixture {
  maxAttributeLength: number;
  truncationMarker: string;
  transportErrorTypes: string[];
  errorStatusCode: number;
  invalid: InvalidSpan[];
}

function readFixture<T>(name: string): T {
  return JSON.parse(readFileSync(join(CONVENTIONS, name), 'utf8')) as T;
}

const database = readFixture<DatabaseFixture>('database-spans.json');
const subResource = readFixture<SubResourceFixture>('sub-resource-spans.json');

/** A span as the fixture writes it: an unset status is absent. */
function plain(span: SpanShape): SpanShape {
  return JSON.parse(JSON.stringify(span)) as SpanShape;
}

describe('database span conventions', () => {
  specTest(
    'the TypeScript builders produce the span of every fixture case and transaction',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'database-spans-are-shared',
      check: 'the-typescript-database-spans-match-the-fixture',
    },
    () => {
      expect(database.kind).toBe(SPAN_KIND_CLIENT);
      expect(database.system).toBe(DB_SYSTEM_POSTGRESQL);
      expect(database.batchOperation).toBe(DB_OPERATION_BATCH);
      expect(database.failureMessage).toBe(DB_FAILURE_MESSAGE);
      expect(database.transaction.name).toBe(DB_TRANSACTION_SPAN_NAME);
      expect(database.transaction.kind).toBe(SPAN_KIND_INTERNAL);
      expect(subResource.errorStatusCode).toBe(STATUS_ERROR);
      expect(subResource.maxAttributeLength).toBe(MAX_ATTRIBUTE_LENGTH);
      expect(subResource.truncationMarker).toBe(TRUNCATION_MARKER);
      expect(subResource.transportErrorTypes).toEqual([...TRANSPORT_ERROR_TYPES]);
      for (const c of database.cases) {
        const span = databaseSpan(c.operation);
        expect({ name: c.name, span: plain(span) }).toEqual({ name: c.name, span: c.span });
        expect({ name: c.name, violations: checkSubResourceSpan(span) }).toEqual({ name: c.name, violations: [] });
      }
      for (const c of database.transactions) {
        const span = databaseTransactionSpan(c.transaction);
        expect({ name: c.name, span: plain(span) }).toEqual({ name: c.name, span: c.span });
        expect({ name: c.name, violations: checkSubResourceSpan(span) }).toEqual({ name: c.name, violations: [] });
      }
    },
  );

  specTest(
    'the TypeScript redaction sanitizes every fixture statement as Go does',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'sub-resource-span-attributes-are-redacted',
      check: 'the-typescript-query-text-redaction-matches-the-fixture',
    },
    () => {
      expect(database.maxQueryTextLength).toBe(MAX_QUERY_TEXT_LENGTH);
      for (const c of database.queryText) {
        const text = sanitizeQueryText(c.statement);
        expect({ name: c.name, text }).toEqual({ name: c.name, text: c.text });
        // Sanitizing a sanitized text returns it unchanged.
        expect({ name: c.name, again: sanitizeQueryText(text) }).toEqual({ name: c.name, again: text });
      }
      for (const c of database.summaries) {
        const [operation, collection] = summarizeQuery(sanitizeQueryText(c.statement));
        expect({ name: c.name, operation, collection }).toEqual({
          name: c.name,
          operation: c.operation,
          collection: c.collection,
        });
      }
    },
  );

  specTest(
    'the TypeScript checker refuses every invalid database and sub-resource span with the Go verdict',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'an-invalid-sub-resource-span-is-refused',
      check: 'the-typescript-checker-refuses-the-invalid-database-spans',
    },
    () => {
      for (const c of [...database.invalid, ...subResource.invalid]) {
        expect({ name: c.name, violations: checkSubResourceSpan(c.span) }).toEqual({
          name: c.name,
          violations: c.violations,
        });
      }
    },
  );
});

describe('summarizeQuery', () => {
  specTest(
    'matches a keyword under Go case folding',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'sub-resource-span-attributes-are-redacted',
      check: 'the-typescript-query-text-redaction-matches-the-fixture',
    },
    () => {
      expect(summarizeQuery('insert into t (a) VALUES ($1)')).toEqual(['INSERT', 't']);
      // A dotless i folds onto no ASCII letter: no INTO, no collection.
      expect(summarizeQuery('INSERT \u0131nto t (a) VALUES ($1)')).toEqual(['INSERT', '']);
      // A long s upper-cases and folds onto S.
      expect(summarizeQuery('\u017felect id FROM tasks')).toEqual(['SELECT', 'tasks']);
      expect(summarizeQuery('DELETE FROM tasks \u017fET')).toEqual(['DELETE', 'tasks']);
    },
  );
});

describe('truncateCodePoints', () => {
  specTest(
    'counts code points, not UTF-16 units',
    {
      feature: 'telemetry/otlp-push-contract',
      requirement: 'sub-resource-span-attributes-are-redacted',
      check: 'the-typescript-query-text-redaction-matches-the-fixture',
    },
    () => {
      expect(truncateCodePoints('abc', 3)).toBe('abc');
      expect(truncateCodePoints('abcd', 3)).toBe(`ab${TRUNCATION_MARKER}`);
      // Two astral code points are four UTF-16 units and fit a bound of 2.
      expect(truncateCodePoints('😀😀', 2)).toBe('😀😀');
      expect(truncateCodePoints('😀😀😀', 2)).toBe(`😀${TRUNCATION_MARKER}`);
    },
  );
});
