/**
 * A port of `CheckSubResourceSpan` (protocols/telemetry/span_check.go) for
 * the families this package produces: the family of any sub-resource span,
 * the rules every family shares, and the rules of the database, transaction
 * and publish families, so a test can check the spans the package exports
 * against the convention with the Go checker's verdicts and order.
 */
import {
  codePointLength,
  DB_FAILURE_MESSAGE,
  DB_TRANSACTION_COMMIT,
  DB_TRANSACTION_ROLLBACK,
  DB_TRANSACTION_SPAN_NAME,
  isSqlState,
  MAX_ATTRIBUTE_LENGTH,
  MAX_QUERY_TEXT_LENGTH,
  type SpanShape,
  sanitizeQueryText,
  SPAN_KIND_CLIENT,
  SPAN_KIND_INTERNAL,
  STATUS_ERROR,
  TRANSPORT_ERROR_TYPES,
} from '../../src/observability/span-conventions';

export interface SpanViolation {
  rule: string;
  attribute?: string;
}

const SPAN_KIND_PRODUCER = 4;

interface FamilyRules {
  kind: number;
  required: string[];
  optional: string[];
  ints: string[];
  message: string;
  /** Whether this port checks the family's own rules. */
  own: boolean;
}

const FAMILIES: Record<string, FamilyRules> = {
  database: {
    kind: SPAN_KIND_CLIENT,
    required: ['db.system.name'],
    optional: [
      'db.namespace',
      'db.operation.name',
      'db.collection.name',
      'db.query.summary',
      'db.query.text',
      'db.operation.batch.size',
      'db.response.returned_rows',
      'server.address',
      'server.port',
      'error.type',
      'db.response.status_code',
    ],
    ints: ['db.operation.batch.size', 'db.response.returned_rows', 'server.port'],
    message: DB_FAILURE_MESSAGE,
    own: true,
  },
  transaction: {
    kind: SPAN_KIND_INTERNAL,
    required: ['db.system.name', 'putnami.db.transaction.outcome'],
    optional: ['db.namespace', 'server.address', 'server.port', 'error.type', 'db.response.status_code'],
    ints: ['server.port'],
    message: DB_FAILURE_MESSAGE,
    own: true,
  },
  'http-client': {
    kind: SPAN_KIND_CLIENT,
    required: ['http.request.method'],
    optional: [
      'server.address',
      'server.port',
      'url.full',
      'http.request.method_original',
      'http.response.status_code',
      'error.type',
    ],
    ints: ['server.port', 'http.response.status_code'],
    message: 'http.request_failed',
    own: false,
  },
  storage: {
    kind: SPAN_KIND_CLIENT,
    required: ['putnami.storage.system', 'putnami.storage.bucket', 'putnami.storage.operation'],
    optional: ['putnami.storage.object.key', 'putnami.storage.object.size', 'error.type'],
    ints: ['putnami.storage.object.size'],
    message: 'storage.operation_failed',
    own: false,
  },
  publish: {
    kind: SPAN_KIND_PRODUCER,
    required: ['messaging.operation.name', 'messaging.operation.type', 'messaging.destination.name'],
    optional: ['messaging.system', 'messaging.message.id', 'error.type'],
    ints: [],
    message: 'events.publish_failed',
    own: true,
  },
};

const LIMITS: Record<string, number> = {
  'db.query.text': MAX_QUERY_TEXT_LENGTH,
  'url.full': 2048,
  'putnami.storage.object.key': 512,
};

/** The family of a span by its attributes, or '' when it is no sub-resource span. */
export function subResourceSpanFamily(span: SpanShape): string {
  const has = (key: string): boolean => Object.hasOwn(span.attributes, key);
  if (
    has('putnami.db.transaction.outcome') ||
    (has('db.system.name') && span.name === DB_TRANSACTION_SPAN_NAME && span.kind === SPAN_KIND_INTERNAL)
  ) {
    return 'transaction';
  }
  if (has('db.system.name')) return 'database';
  if (has('http.request.method')) return 'http-client';
  if (has('putnami.storage.system')) return 'storage';
  if (has('messaging.operation.type') || span.attributes['messaging.operation.name'] === 'publish') return 'publish';
  return '';
}

/** The rules a span breaks against its family's convention, in the Go checker's order. */
export function checkSubResourceSpan(span: SpanShape): SpanViolation[] {
  const family = subResourceSpanFamily(span);
  const rules = FAMILIES[family];
  if (rules === undefined) return [{ rule: 'family' }];
  const violations: SpanViolation[] = [];
  const add = (rule: string, attribute?: string): void => {
    violations.push(attribute === undefined ? { rule } : { rule, attribute });
  };
  if (span.kind !== rules.kind) add('kind');
  for (const key of rules.required) {
    if (!Object.hasOwn(span.attributes, key)) add('attribute-missing', key);
  }
  const str: Record<string, string> = {};
  const num: Record<string, number> = {};
  for (const key of Object.keys(span.attributes).sort()) {
    const value: unknown = span.attributes[key];
    if (!rules.required.includes(key) && !rules.optional.includes(key)) {
      add('attribute-unknown', key);
      continue;
    }
    if (rules.ints.includes(key)) {
      if (typeof value !== 'number' || !Number.isInteger(value) || value < 0) {
        add('attribute-type', key);
        continue;
      }
      num[key] = value;
      continue;
    }
    if (typeof value !== 'string' || value === '') {
      add('attribute-type', key);
      continue;
    }
    if (codePointLength(value) > (LIMITS[key] ?? MAX_ATTRIBUTE_LENGTH)) {
      add('attribute-too-long', key);
      continue;
    }
    str[key] = value;
  }
  if (!rules.own) throw new Error(`the ${family} family's own rules are not ported`);
  violations.push(...checkFamily(family, span, str, num));
  const errorType = str['error.type'] ?? '';
  if (errorType === '') {
    if (span.status !== undefined && (span.status.code !== 0 || (span.status.message ?? '') !== '')) add('status');
  } else if (span.status?.code !== STATUS_ERROR || span.status.message !== rules.message) {
    add('status');
  }
  return violations;
}

function checkFamily(
  family: string,
  span: SpanShape,
  str: Record<string, string>,
  num: Record<string, number>,
): SpanViolation[] {
  const violations: SpanViolation[] = [];
  const add = (rule: string, attribute?: string): void => {
    violations.push(attribute === undefined ? { rule } : { rule, attribute });
  };
  const errorType = str['error.type'] ?? '';
  const transport: readonly string[] = TRANSPORT_ERROR_TYPES;
  if (family === 'database' || family === 'transaction') {
    const text = str['db.query.text'];
    if (text !== undefined && sanitizeQueryText(text) !== text) add('query-text-not-sanitized', 'db.query.text');
    if (errorType !== '' && !isSqlState(errorType) && !transport.includes(errorType)) {
      add('attribute-value', 'error.type');
    }
    const code = str['db.response.status_code'];
    if (code !== undefined && (code !== errorType || !isSqlState(code))) {
      add('attribute-value', 'db.response.status_code');
    }
    if (code === undefined && isSqlState(errorType)) add('attribute-missing', 'db.response.status_code');
    if (family === 'transaction') {
      const outcome = str['putnami.db.transaction.outcome'];
      if (outcome !== undefined && outcome !== DB_TRANSACTION_COMMIT && outcome !== DB_TRANSACTION_ROLLBACK) {
        add('attribute-value', 'putnami.db.transaction.outcome');
      }
      if (span.name !== DB_TRANSACTION_SPAN_NAME) add('name');
    } else {
      const want = str['db.query.summary'] || str['db.system.name'] || '';
      if (span.name !== want) add('name');
      const size = num['db.operation.batch.size'];
      if (size !== undefined && size < 2) add('attribute-value', 'db.operation.batch.size');
    }
  } else if (family === 'publish') {
    const operation = str['messaging.operation.name'];
    if (operation !== undefined && operation !== 'publish') add('attribute-value', 'messaging.operation.name');
    const type = str['messaging.operation.type'];
    if (type !== undefined && type !== 'send') add('attribute-value', 'messaging.operation.type');
    if (span.name !== `publish ${str['messaging.destination.name'] ?? ''}`) add('name');
    if (errorType !== '' && !transport.includes(errorType)) add('attribute-value', 'error.type');
  }
  return violations;
}
