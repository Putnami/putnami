/**
 * Sub-resource span conventions — the telemetry protocol's rule, which the Go
 * runtime follows too (`protocols/telemetry/span_conventions.go` and
 * `span_check.go`).
 *
 * Every runtime records the sub-resources a request uses as spans with the
 * names, kinds, attributes and statuses these builders return, so the Go and
 * TypeScript producers and the trace page agree on one shape. This module holds
 * the shared parts (bounds, error types, the span shape and its checker) and
 * the outbound families: an HTTP request, an object storage operation and an
 * event publish. The cases are committed in
 * `protocols/telemetry/fixtures/conventions/http-client-spans.json`,
 * `storage-spans.json`, `publish-spans.json` and `sub-resource-spans.json`,
 * which the tests of both runtimes read.
 */

import type { TelemetrySpanRecord } from './telemetry.collector';

// ---------------------------------------------------------------------------
// Shared

export const ATTR_SERVER_ADDRESS = 'server.address';
export const ATTR_SERVER_PORT = 'server.port';
export const ATTR_ERROR_TYPE = 'error.type';

/** The error.type of a failure no other value names. */
export const ERROR_TYPE_OTHER = '_OTHER';
/** The error.type values of a failure that has no status code of its own. */
export const TRANSPORT_ERROR_TYPES: readonly string[] = Object.freeze(['canceled', 'connection', 'timeout', '_OTHER']);
/** A transport error type: one of {@link TRANSPORT_ERROR_TYPES}. */
export type TransportErrorType = 'canceled' | 'connection' | 'timeout' | '_OTHER';

/** Bounds url.full, in Unicode code points. */
export const MAX_URL_FULL_LENGTH = 2048;
/** Bounds putnami.storage.object.key, in Unicode code points. */
export const MAX_OBJECT_KEY_LENGTH = 512;
/** Bounds every other string attribute, in Unicode code points. */
export const MAX_ATTRIBUTE_LENGTH = 256;
/** Ends a value cut to its bound. */
export const TRUNCATION_MARKER = '…';

/** OTLP span kinds of the sub-resource spans. */
export const SPAN_KIND_INTERNAL = 1;
export const SPAN_KIND_CLIENT = 3;
export const SPAN_KIND_PRODUCER = 4;
/** The OTLP status code of a failed span. */
export const SPAN_STATUS_ERROR = 2;

/** What a convention pins of a span. An unset status is absent. */
export interface SpanShape {
  name: string;
  kind: number;
  attributes: Record<string, string | number | boolean>;
  status?: { code: number; message?: string };
}

/**
 * `value` when it holds at most `limit` Unicode code points, else its first
 * `limit - 1` code points followed by {@link TRUNCATION_MARKER}.
 */
export function truncateCodePoints(value: string, limit: number): string {
  // A string of at most `limit` UTF-16 units holds at most `limit` code points.
  if (value.length <= limit) return value;
  const points = Array.from(value);
  if (points.length <= limit) return value;
  return points.slice(0, limit - 1).join('') + TRUNCATION_MARKER;
}

function failed(message: string, errorType: string | undefined): SpanShape['status'] {
  return errorType ? { code: SPAN_STATUS_ERROR, message } : undefined;
}

function shape(
  name: string,
  kind: number,
  attributes: SpanShape['attributes'],
  status: SpanShape['status'],
): SpanShape {
  return status ? { name, kind, attributes, status } : { name, kind, attributes };
}

/**
 * The transport error type of a thrown failure: `canceled` for an abort,
 * `timeout` for a timeout, `connection` for a network failure fetch reports
 * as a TypeError or a socket error code, else `_OTHER`. An error's own text
 * never becomes an attribute.
 */
export function transportErrorTypeOf(error: unknown, signal?: AbortSignal | null): TransportErrorType {
  const name = errorName(error);
  if (name === 'TimeoutError') return 'timeout';
  if (signal?.aborted) return errorName(signal.reason) === 'TimeoutError' ? 'timeout' : 'canceled';
  if (name === 'AbortError') return 'canceled';
  const code = (error as { code?: unknown } | undefined)?.code;
  if (typeof code === 'string') {
    if (code === 'ETIMEDOUT' || code === 'UND_ERR_CONNECT_TIMEOUT' || code === 'UND_ERR_HEADERS_TIMEOUT') {
      return 'timeout';
    }
    if (
      /^(E(CONN\w+|HOSTUNREACH|NETUNREACH|NOTFOUND|AI_AGAIN|PIPE)|ConnectionRefused|ConnectionClosed|FailedToOpenSocket)$/.test(
        code,
      )
    ) {
      return 'connection';
    }
  }
  if (error instanceof TypeError) return 'connection';
  return ERROR_TYPE_OTHER;
}

function errorName(value: unknown): string | undefined {
  return value !== null && typeof value === 'object' && typeof (value as { name?: unknown }).name === 'string'
    ? (value as { name: string }).name
    : undefined;
}

// ---------------------------------------------------------------------------
// Outbound HTTP

export const ATTR_HTTP_REQUEST_METHOD = 'http.request.method';
export const ATTR_HTTP_REQUEST_METHOD_ORIGINAL = 'http.request.method_original';
export const ATTR_HTTP_RESPONSE_STATUS_CODE = 'http.response.status_code';
export const ATTR_URL_FULL = 'url.full';

/** The http.request.method values kept as they are; matching is case-sensitive. */
export const HTTP_CLIENT_KNOWN_METHODS: readonly string[] = Object.freeze([
  'CONNECT',
  'DELETE',
  'GET',
  'HEAD',
  'OPTIONS',
  'PATCH',
  'POST',
  'PUT',
  'QUERY',
  'TRACE',
]);
/** Replaces a method outside {@link HTTP_CLIENT_KNOWN_METHODS}. */
export const HTTP_METHOD_OTHER = '_OTHER';
/** The status message of a failed HTTP client span. */
export const HTTP_CLIENT_FAILURE_MESSAGE = 'http.request_failed';

/** An outbound HTTP request. */
export interface HttpClientRequest {
  method: string;
  /** The URL as the caller handed it to the client: the string given to fetch. */
  url: string;
  /** The response status, absent or 0 without a response. */
  statusCode?: number;
  /** One of {@link TRANSPORT_ERROR_TYPES} on a transport failure. */
  errorType?: string;
}

/**
 * The span of an outbound HTTP request: kind client, named
 * `<method> <server.address>`, or `HTTP <server.address>` for a method outside
 * the known set. A status of 400 or more is an error whose error.type is the
 * status; a transport failure is an error whose error.type is its transport
 * error type. A URL {@link redactUrl} does not record leaves out url.full,
 * server.address and server.port, and the span is named after the method alone.
 */
export function httpClientSpan(request: HttpClientRequest): SpanShape {
  const attributes: SpanShape['attributes'] = {};
  let method = request.method;
  let name = method;
  if (!HTTP_CLIENT_KNOWN_METHODS.includes(method)) {
    attributes[ATTR_HTTP_REQUEST_METHOD_ORIGINAL] = truncateCodePoints(method, MAX_ATTRIBUTE_LENGTH);
    method = HTTP_METHOD_OTHER;
    name = 'HTTP';
  }
  attributes[ATTR_HTTP_REQUEST_METHOD] = method;
  const target = parseHttpTarget(request.url);
  if (target) {
    attributes[ATTR_SERVER_ADDRESS] = target.host;
    attributes[ATTR_SERVER_PORT] = target.port;
    attributes[ATTR_URL_FULL] = target.redacted;
    name += ` ${target.host}`;
  }
  let errorType = request.errorType || undefined;
  const status = request.statusCode ?? 0;
  if (status > 0) {
    attributes[ATTR_HTTP_RESPONSE_STATUS_CODE] = status;
    if (status >= 400) errorType = String(status);
  }
  if (errorType) attributes[ATTR_ERROR_TYPE] = errorType;
  return shape(name, SPAN_KIND_CLIENT, attributes, failed(HTTP_CLIENT_FAILURE_MESSAGE, errorType));
}

/**
 * The url.full of an absolute http or https URL, read as a string rather than
 * through a URL parser, so every runtime computes the same value from the
 * string the caller handed to the client: no credentials, query string or
 * fragment, the scheme and host lowercased in ASCII only, a port other than
 * the scheme's default in decimal, an empty path as `/`, cut to
 * {@link MAX_URL_FULL_LENGTH} code points. A URL holding a space, an ASCII
 * control character or DEL, or that is not an absolute http or https URL with
 * a valid host and port, gives `''`.
 */
export function redactUrl(raw: string): string {
  return parseHttpTarget(raw)?.redacted ?? '';
}

interface HttpTarget {
  host: string;
  port: number;
  redacted: string;
}

function parseHttpTarget(raw: string): HttpTarget | undefined {
  for (let i = 0; i < raw.length; i++) {
    const c = raw.charCodeAt(i);
    if (c <= 0x20 || c === 0x7f) return undefined;
  }
  const schemeEnd = raw.indexOf('://');
  if (schemeEnd <= 0) return undefined;
  const scheme = asciiLower(raw.slice(0, schemeEnd));
  let defaultPort: number;
  if (scheme === 'http') defaultPort = 80;
  else if (scheme === 'https') defaultPort = 443;
  else return undefined;
  let rest = raw.slice(schemeEnd + 3);
  const cut = rest.search(/[?#]/);
  if (cut >= 0) rest = rest.slice(0, cut);
  let authority = rest;
  let path = '/';
  const slash = rest.search(/[/\\]/);
  if (slash >= 0) {
    authority = rest.slice(0, slash);
    path = rest.slice(slash);
  }
  const at = authority.lastIndexOf('@');
  if (at >= 0) authority = authority.slice(at + 1);
  let host = authority;
  let portText = '';
  let bracketed = false;
  if (authority.startsWith('[')) {
    const closing = authority.indexOf(']');
    if (closing < 0) return undefined;
    host = authority.slice(1, closing);
    bracketed = true;
    const after = authority.slice(closing + 1);
    if (after !== '') {
      if (!after.startsWith(':')) return undefined;
      portText = after.slice(1);
    }
  } else {
    const colon = authority.lastIndexOf(':');
    if (colon >= 0) {
      host = authority.slice(0, colon);
      portText = authority.slice(colon + 1);
    }
  }
  host = asciiLower(host);
  if (host === '') return undefined;
  let port = defaultPort;
  if (portText !== '' || authority.endsWith(':')) {
    if (!/^[0-9]{1,5}$/.test(portText)) return undefined;
    const parsed = Number.parseInt(portText, 10);
    if (parsed < 1 || parsed > 65_535) return undefined;
    port = parsed;
  }
  let hostPart = bracketed ? `[${host}]` : host;
  if (port !== defaultPort) hostPart += `:${port}`;
  return {
    host: truncateCodePoints(host, MAX_ATTRIBUTE_LENGTH),
    port,
    redacted: truncateCodePoints(`${scheme}://${hostPart}${path}`, MAX_URL_FULL_LENGTH),
  };
}

/** Lowercase the ASCII letters of value and leave every other character as it is. */
function asciiLower(value: string): string {
  return value.replace(/[A-Z]+/g, (letters) => letters.toLowerCase());
}

// ---------------------------------------------------------------------------
// Storage

export const ATTR_STORAGE_SYSTEM = 'putnami.storage.system';
export const ATTR_STORAGE_BUCKET = 'putnami.storage.bucket';
export const ATTR_STORAGE_OPERATION = 'putnami.storage.operation';
export const ATTR_STORAGE_OBJECT_KEY = 'putnami.storage.object.key';
export const ATTR_STORAGE_OBJECT_SIZE = 'putnami.storage.object.size';

/** The values of putnami.storage.operation. */
export const STORAGE_OPERATIONS: readonly string[] = Object.freeze([
  'copy',
  'delete',
  'exists',
  'get',
  'list',
  'put',
  'stat',
]);
/** The values of putnami.storage.system. */
export const STORAGE_SYSTEMS: readonly string[] = Object.freeze(['azure_blob', 'file', 'gcs', 'memory', 'other', 's3']);
/** The error.type values of a failed storage operation. */
export const STORAGE_ERROR_TYPES: readonly string[] = Object.freeze([
  'already_exists',
  'canceled',
  'connection',
  'not_found',
  'permission_denied',
  'timeout',
  '_OTHER',
]);
/** The case-insensitive substrings that keep an object key out of a span. */
export const CREDENTIAL_MARKERS: readonly string[] = Object.freeze([
  'apikey',
  'api_key',
  'api-key',
  'credential',
  'passwd',
  'password',
  'private_key',
  'private-key',
  'secret',
  'signature',
  'token',
  'x-amz-',
  'x-goog-',
]);
/** The status message of a failed storage span. */
export const STORAGE_FAILURE_MESSAGE = 'storage.operation_failed';

/** An object storage operation. */
export interface StorageSpanOperation {
  /** One of {@link STORAGE_SYSTEMS}. */
  system: string;
  bucket: string;
  /** One of {@link STORAGE_OPERATIONS}. */
  operation: string;
  /** The object key; a copy gives its destination, a list none. */
  key?: string;
  /** The object's size in bytes: sent by a put, read by a get or a stat. */
  size?: number;
  /** One of {@link STORAGE_ERROR_TYPES} on failure. */
  errorType?: string;
}

/**
 * The span of an object storage operation: kind client, named
 * `<operation> <bucket>`. The key is recorded only when
 * {@link storageObjectKey} accepts it.
 */
export function storageSpan(operation: StorageSpanOperation): SpanShape {
  const bucket = truncateCodePoints(operation.bucket, MAX_ATTRIBUTE_LENGTH);
  const attributes: SpanShape['attributes'] = {
    [ATTR_STORAGE_SYSTEM]: operation.system,
    [ATTR_STORAGE_BUCKET]: bucket,
    [ATTR_STORAGE_OPERATION]: operation.operation,
  };
  const key = storageObjectKey(operation.key ?? '');
  if (key !== undefined) attributes[ATTR_STORAGE_OBJECT_KEY] = key;
  if (operation.size !== undefined && !operation.errorType) attributes[ATTR_STORAGE_OBJECT_SIZE] = operation.size;
  if (operation.errorType) attributes[ATTR_ERROR_TYPE] = operation.errorType;
  return shape(
    `${operation.operation} ${bucket}`,
    SPAN_KIND_CLIENT,
    attributes,
    failed(STORAGE_FAILURE_MESSAGE, operation.errorType),
  );
}

/**
 * The putnami.storage.object.key of a key, cut to
 * {@link MAX_OBJECT_KEY_LENGTH} code points, or `undefined` when the key must
 * not be recorded: empty, or holding a `?`, a `#`, a control character (C0,
 * DEL, C1, a line or paragraph separator), or a segment between slashes that
 * holds one of {@link CREDENTIAL_MARKERS}, in any case.
 */
export function storageObjectKey(key: string): string | undefined {
  if (key === '' || key.includes('?') || key.includes('#') || hasControl(key)) return undefined;
  for (const segment of simpleLower(key).split('/')) {
    if (CREDENTIAL_MARKERS.some((marker) => segment.includes(marker))) return undefined;
  }
  return truncateCodePoints(key, MAX_OBJECT_KEY_LENGTH);
}

/** A C0 or C1 control character, DEL, or a line or paragraph separator. */
function hasControl(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const c = value.charCodeAt(i);
    if (c < 0x20 || (c >= 0x7f && c <= 0x9f) || c === 0x20_28 || c === 0x20_29) return true;
  }
  return false;
}

/** Lowercase each code point to one code point, as Go's simple case mapping does. */
function simpleLower(value: string): string {
  let out = '';
  for (const point of value) {
    const lower = point.toLowerCase();
    out += lower.length === point.length ? lower : (Array.from(lower)[0] ?? point);
  }
  return out;
}

// ---------------------------------------------------------------------------
// Event publish

export const ATTR_MESSAGING_SYSTEM = 'messaging.system';
export const ATTR_MESSAGING_OPERATION_NAME = 'messaging.operation.name';
export const ATTR_MESSAGING_OPERATION_TYPE = 'messaging.operation.type';
export const ATTR_MESSAGING_DESTINATION_NAME = 'messaging.destination.name';
export const ATTR_MESSAGING_MESSAGE_ID = 'messaging.message.id';
/** The messaging.operation.name of a publish. */
export const MESSAGING_OPERATION_PUBLISH = 'publish';
/** The messaging.operation.type of a publish. */
export const MESSAGING_OPERATION_TYPE_SEND = 'send';
/** Starts the name of a publish span. */
export const PUBLISH_SPAN_NAME_PREFIX = 'publish ';
/** The status message of a failed publish span. */
export const PUBLISH_FAILURE_MESSAGE = 'events.publish_failed';

/**
 * The messaging.system of an event transport kind: the OpenTelemetry value
 * when one exists, the Putnami event server's own value, else the kind itself.
 */
export function messagingSystemOf(transport: string): string {
  if (transport === 'pubsub') return 'gcp_pubsub';
  if (transport === 'eventserver') return 'putnami_eventserver';
  return transport;
}

/** An event publish. */
export interface PublishSpanOperation {
  /** messaging.system, from {@link messagingSystemOf}; absent when unknown. */
  system?: string;
  topic: string;
  messageId?: string;
  /** One of {@link TRANSPORT_ERROR_TYPES} on failure, never the transport's own text. */
  errorType?: string;
}

/**
 * The span of an event publish: kind producer, named `publish <topic>`. The
 * traceparent the event attributes carry names this span.
 */
export function publishSpan(operation: PublishSpanOperation): SpanShape {
  const topic = truncateCodePoints(operation.topic, MAX_ATTRIBUTE_LENGTH);
  const attributes: SpanShape['attributes'] = {
    [ATTR_MESSAGING_OPERATION_NAME]: MESSAGING_OPERATION_PUBLISH,
    [ATTR_MESSAGING_OPERATION_TYPE]: MESSAGING_OPERATION_TYPE_SEND,
    [ATTR_MESSAGING_DESTINATION_NAME]: topic,
  };
  if (operation.system) attributes[ATTR_MESSAGING_SYSTEM] = operation.system;
  if (operation.messageId && !operation.errorType) {
    attributes[ATTR_MESSAGING_MESSAGE_ID] = truncateCodePoints(operation.messageId, MAX_ATTRIBUTE_LENGTH);
  }
  if (operation.errorType) attributes[ATTR_ERROR_TYPE] = operation.errorType;
  return shape(
    PUBLISH_SPAN_NAME_PREFIX + topic,
    SPAN_KIND_PRODUCER,
    attributes,
    failed(PUBLISH_FAILURE_MESSAGE, operation.errorType),
  );
}

// ---------------------------------------------------------------------------
// Checker

/** A rule a span breaks, and the attribute it concerns, if any. */
export interface SpanViolation {
  rule: string;
  attribute?: string;
}

/** The families of sub-resource spans. */
export type SubResourceSpanFamily = 'database' | 'transaction' | 'http-client' | 'storage' | 'publish';

/** The family of a span by its attributes, or `undefined` when it is no sub-resource span. */
export function subResourceSpanFamily(span: SpanShape): SubResourceSpanFamily | undefined {
  const has = (key: string): boolean => Object.hasOwn(span.attributes, key);
  if (
    has('putnami.db.transaction.outcome') ||
    (has('db.system.name') && span.name === 'transaction' && span.kind === SPAN_KIND_INTERNAL)
  ) {
    return 'transaction';
  }
  if (has('db.system.name')) return 'database';
  if (has(ATTR_HTTP_REQUEST_METHOD)) return 'http-client';
  if (has(ATTR_STORAGE_SYSTEM)) return 'storage';
  if (
    has(ATTR_MESSAGING_OPERATION_TYPE) ||
    span.attributes[ATTR_MESSAGING_OPERATION_NAME] === MESSAGING_OPERATION_PUBLISH
  ) {
    return 'publish';
  }
  return undefined;
}

interface FamilyRules {
  kind: number;
  required: readonly string[];
  optional: readonly string[];
  ints: readonly string[];
  message: string;
  check(span: SpanShape, str: Map<string, string>, num: Map<string, number>, add: Add): void;
}

type Add = (rule: string, attribute?: string) => void;

/**
 * The outbound families. The database and transaction families are checked by
 * the database span producer's own port of the rules.
 */
const FAMILY_RULES: Partial<Record<SubResourceSpanFamily, FamilyRules>> = {
  'http-client': {
    kind: SPAN_KIND_CLIENT,
    required: [ATTR_HTTP_REQUEST_METHOD],
    optional: [
      ATTR_SERVER_ADDRESS,
      ATTR_SERVER_PORT,
      ATTR_URL_FULL,
      ATTR_HTTP_REQUEST_METHOD_ORIGINAL,
      ATTR_HTTP_RESPONSE_STATUS_CODE,
      ATTR_ERROR_TYPE,
    ],
    ints: [ATTR_SERVER_PORT, ATTR_HTTP_RESPONSE_STATUS_CODE],
    message: HTTP_CLIENT_FAILURE_MESSAGE,
    check(span, str, num, add) {
      const method = str.get(ATTR_HTTP_REQUEST_METHOD);
      const original = str.has(ATTR_HTTP_REQUEST_METHOD_ORIGINAL);
      let prefix = method ?? '';
      if (method === HTTP_METHOD_OTHER) {
        prefix = 'HTTP';
        if (!original) add('attribute-missing', ATTR_HTTP_REQUEST_METHOD_ORIGINAL);
      } else if (!HTTP_CLIENT_KNOWN_METHODS.includes(method ?? '')) {
        add('attribute-value', ATTR_HTTP_REQUEST_METHOD);
      } else if (original) {
        add('attribute-unknown', ATTR_HTTP_REQUEST_METHOD_ORIGINAL);
      }
      const url = str.get(ATTR_URL_FULL);
      const address = str.get(ATTR_SERVER_ADDRESS);
      if (url !== undefined) {
        const target = parseHttpTarget(url);
        if (!target || target.redacted !== url) add('url-not-redacted', ATTR_URL_FULL);
        else if (target.host !== address || target.port !== (num.get(ATTR_SERVER_PORT) ?? 0)) {
          add('attribute-value', ATTR_SERVER_ADDRESS);
        }
      } else if (address !== undefined || num.has(ATTR_SERVER_PORT)) {
        add('attribute-missing', ATTR_URL_FULL);
      }
      const name = address !== undefined ? `${prefix} ${address}` : prefix;
      if (span.name !== name) add('name');
      const errorType = str.get(ATTR_ERROR_TYPE) ?? '';
      const status = num.get(ATTR_HTTP_RESPONSE_STATUS_CODE);
      if (status !== undefined && status >= 400) {
        if (errorType !== String(status)) add('attribute-value', ATTR_ERROR_TYPE);
      } else if (errorType !== '' && !TRANSPORT_ERROR_TYPES.includes(errorType)) {
        add('attribute-value', ATTR_ERROR_TYPE);
      }
    },
  },
  storage: {
    kind: SPAN_KIND_CLIENT,
    required: [ATTR_STORAGE_SYSTEM, ATTR_STORAGE_BUCKET, ATTR_STORAGE_OPERATION],
    optional: [ATTR_STORAGE_OBJECT_KEY, ATTR_STORAGE_OBJECT_SIZE, ATTR_ERROR_TYPE],
    ints: [ATTR_STORAGE_OBJECT_SIZE],
    message: STORAGE_FAILURE_MESSAGE,
    check(span, str, _num, add) {
      const system = str.get(ATTR_STORAGE_SYSTEM);
      if (system !== undefined && !STORAGE_SYSTEMS.includes(system)) add('attribute-value', ATTR_STORAGE_SYSTEM);
      const operation = str.get(ATTR_STORAGE_OPERATION);
      if (operation !== undefined && !STORAGE_OPERATIONS.includes(operation)) {
        add('attribute-value', ATTR_STORAGE_OPERATION);
      }
      const key = str.get(ATTR_STORAGE_OBJECT_KEY);
      if (key !== undefined && storageObjectKey(key) !== key) add('object-key-not-allowed', ATTR_STORAGE_OBJECT_KEY);
      const errorType = str.get(ATTR_ERROR_TYPE) ?? '';
      if (errorType !== '' && !STORAGE_ERROR_TYPES.includes(errorType)) add('attribute-value', ATTR_ERROR_TYPE);
      if (span.name !== `${operation ?? ''} ${str.get(ATTR_STORAGE_BUCKET) ?? ''}`) add('name');
    },
  },
  publish: {
    kind: SPAN_KIND_PRODUCER,
    required: [ATTR_MESSAGING_OPERATION_NAME, ATTR_MESSAGING_OPERATION_TYPE, ATTR_MESSAGING_DESTINATION_NAME],
    optional: [ATTR_MESSAGING_SYSTEM, ATTR_MESSAGING_MESSAGE_ID, ATTR_ERROR_TYPE],
    ints: [],
    message: PUBLISH_FAILURE_MESSAGE,
    check(span, str, _num, add) {
      const operation = str.get(ATTR_MESSAGING_OPERATION_NAME);
      if (operation !== undefined && operation !== MESSAGING_OPERATION_PUBLISH) {
        add('attribute-value', ATTR_MESSAGING_OPERATION_NAME);
      }
      const type = str.get(ATTR_MESSAGING_OPERATION_TYPE);
      if (type !== undefined && type !== MESSAGING_OPERATION_TYPE_SEND) {
        add('attribute-value', ATTR_MESSAGING_OPERATION_TYPE);
      }
      if (span.name !== PUBLISH_SPAN_NAME_PREFIX + (str.get(ATTR_MESSAGING_DESTINATION_NAME) ?? '')) add('name');
      const errorType = str.get(ATTR_ERROR_TYPE) ?? '';
      if (errorType !== '' && !TRANSPORT_ERROR_TYPES.includes(errorType)) add('attribute-value', ATTR_ERROR_TYPE);
    },
  },
};

/**
 * The rules an outbound span (HTTP client, storage or publish) breaks against
 * its family's convention, in the order the shared fixture's `violationOrder`
 * gives, or nothing when it conforms. A span of no family breaks `family`.
 * Throws for a database or transaction span, whose rules this module does not
 * hold.
 */
export function checkSubResourceSpan(span: SpanShape): SpanViolation[] {
  const family = subResourceSpanFamily(span);
  if (family === undefined) return [{ rule: 'family' }];
  const rules = FAMILY_RULES[family];
  if (!rules) throw new Error(`the ${family} span rules are not held by this module`);
  const violations: SpanViolation[] = [];
  const add: Add = (rule, attribute) => {
    violations.push(attribute === undefined ? { rule } : { rule, attribute });
  };
  if (span.kind !== rules.kind) add('kind');
  for (const key of rules.required) {
    if (!Object.hasOwn(span.attributes, key)) add('attribute-missing', key);
  }
  const str = new Map<string, string>();
  const num = new Map<string, number>();
  for (const key of Object.keys(span.attributes).sort(compareCodePoints)) {
    const value = span.attributes[key];
    if (!rules.required.includes(key) && !rules.optional.includes(key)) {
      add('attribute-unknown', key);
      continue;
    }
    if (rules.ints.includes(key)) {
      if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0) add('attribute-type', key);
      else num.set(key, value);
      continue;
    }
    if (typeof value !== 'string' || value === '') {
      add('attribute-type', key);
      continue;
    }
    const limit =
      key === ATTR_URL_FULL
        ? MAX_URL_FULL_LENGTH
        : key === ATTR_STORAGE_OBJECT_KEY
          ? MAX_OBJECT_KEY_LENGTH
          : MAX_ATTRIBUTE_LENGTH;
    if (Array.from(value).length > limit) {
      add('attribute-too-long', key);
      continue;
    }
    str.set(key, value);
  }
  rules.check(span, str, num, add);
  const errorType = str.get(ATTR_ERROR_TYPE) ?? '';
  const status = span.status;
  if (errorType === '') {
    if (status && (status.code !== 0 || (status.message ?? '') !== '')) add('status');
  } else if (!status || status.code !== SPAN_STATUS_ERROR || status.message !== rules.message) {
    add('status');
  }
  return violations;
}

function compareCodePoints(left: string, right: string): number {
  // Attribute keys are ASCII in practice; comparing UTF-16 units orders them by code point.
  return left < right ? -1 : left > right ? 1 : 0;
}

/**
 * The shape of a recorded span, so a test can check it with
 * {@link checkSubResourceSpan}: an unset status (code 0, no message) is absent.
 */
export function spanShapeOf(record: TelemetrySpanRecord): SpanShape {
  const attributes: SpanShape['attributes'] = { ...record.attributes };
  const unset = record.statusCode === 0 && !record.statusMessage;
  return shape(
    record.name,
    record.kind,
    attributes,
    unset ? undefined : { code: record.statusCode, ...(record.statusMessage ? { message: record.statusMessage } : {}) },
  );
}
