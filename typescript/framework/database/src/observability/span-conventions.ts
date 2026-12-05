/**
 * The database span conventions of `protocols/telemetry`, ported from its Go
 * reference builders (`span_conventions.go`, `query_text.go`): the names,
 * kinds, attributes and statuses of the spans of a query, a batch, a copy and
 * a transaction, and the redaction of `db.query.text`. The Go and TypeScript
 * runtimes produce the same spans for the same operation; the cases are
 * committed in `protocols/telemetry/fixtures/conventions/database-spans.json`,
 * which `test/span-conventions.test.ts` reads.
 */

/** Attribute keys of the database spans. */
export const ATTR_DB_SYSTEM_NAME = 'db.system.name';
export const ATTR_DB_NAMESPACE = 'db.namespace';
export const ATTR_DB_OPERATION_NAME = 'db.operation.name';
export const ATTR_DB_COLLECTION_NAME = 'db.collection.name';
export const ATTR_DB_QUERY_TEXT = 'db.query.text';
export const ATTR_DB_QUERY_SUMMARY = 'db.query.summary';
export const ATTR_DB_OPERATION_BATCH_SIZE = 'db.operation.batch.size';
export const ATTR_DB_RETURNED_ROWS = 'db.response.returned_rows';
export const ATTR_DB_RESPONSE_STATUS_CODE = 'db.response.status_code';
/** `commit` or `rollback`. */
export const ATTR_DB_TRANSACTION_OUTCOME = 'putnami.db.transaction.outcome';
export const ATTR_SERVER_ADDRESS = 'server.address';
export const ATTR_SERVER_PORT = 'server.port';
export const ATTR_ERROR_TYPE = 'error.type';

/** The `db.system.name` of PostgreSQL. */
export const DB_SYSTEM_POSTGRESQL = 'postgresql';
/** Names a batch, alone or before the operation all its statements share. */
export const DB_OPERATION_BATCH = 'BATCH';
/** The name of a transaction span. */
export const DB_TRANSACTION_SPAN_NAME = 'transaction';
export const DB_TRANSACTION_COMMIT = 'commit';
export const DB_TRANSACTION_ROLLBACK = 'rollback';
/** The status message of a failed database span: never the driver's message. */
export const DB_FAILURE_MESSAGE = 'db.operation_failed';
/** The `error.type` of a failure no other value names. */
export const ERROR_TYPE_OTHER = '_OTHER';
/** The `error.type` values of a failure without a SQLSTATE. */
export const TRANSPORT_ERROR_TYPES = ['canceled', 'connection', 'timeout', ERROR_TYPE_OTHER] as const;

/** Bounds `db.query.text`, in Unicode code points. */
export const MAX_QUERY_TEXT_LENGTH = 2048;
/** Bounds every other string attribute, in Unicode code points. */
export const MAX_ATTRIBUTE_LENGTH = 256;
/** Ends a value cut to its bound. */
export const TRUNCATION_MARKER = '…';

/** OTLP span kinds the database spans use. */
export const SPAN_KIND_INTERNAL = 1;
export const SPAN_KIND_CLIENT = 3;
/** The OTLP status code of a failed span; a successful one leaves its status unset. */
export const STATUS_ERROR = 2;

/** A span attribute value: a string or an integer. */
export type SpanAttributeValue = string | number;

/** What the conventions pin of a span: its name, its OTLP kind, its attributes and its status, absent when unset. */
export interface SpanShape {
  name: string;
  kind: number;
  attributes: Record<string, SpanAttributeValue>;
  status?: { code: number; message?: string };
}

/** A query, a batch or a copy. */
export interface DatabaseOperation {
  /** `db.system.name`, {@link DB_SYSTEM_POSTGRESQL} by default. */
  system?: string;
  namespace?: string;
  /** The statement as the driver receives it, with its placeholders; a batch holds one per queued statement. */
  statements: readonly string[];
  /** Marks a batch; a batch of one statement is a single operation. */
  batch?: boolean;
  /** The `db.operation.name` the caller knows, never read from the statement. */
  operation?: string;
  /** The `db.collection.name` the caller knows, never read from the statement. */
  collection?: string;
  returnedRows?: number;
  serverAddress?: string;
  serverPort?: number;
  /** Absent on success, the SQLSTATE the server returned, or one of {@link TRANSPORT_ERROR_TYPES}. */
  errorType?: string;
}

/** A transaction, from BEGIN to its COMMIT or ROLLBACK. */
export interface DatabaseTransaction {
  system?: string;
  namespace?: string;
  serverAddress?: string;
  serverPort?: number;
  outcome: typeof DB_TRANSACTION_COMMIT | typeof DB_TRANSACTION_ROLLBACK;
  /** Absent when the work and the commit succeeded, even on a rollback the caller asked for. */
  errorType?: string;
}

/**
 * The span of a query, a batch or a copy: kind client, named after its
 * `db.query.summary`, "<operation> <collection>", or the system without one.
 * The summary takes the caller's operation and collection, else the ones
 * {@link summarizeQuery} reads from the statement; a batch's starts with BATCH.
 */
export function databaseSpan(op: DatabaseOperation): SpanShape {
  const system = op.system || DB_SYSTEM_POSTGRESQL;
  const attributes: Record<string, SpanAttributeValue> = { [ATTR_DB_SYSTEM_NAME]: system };
  if (op.namespace) attributes[ATTR_DB_NAMESPACE] = truncateCodePoints(op.namespace, MAX_ATTRIBUTE_LENGTH);
  const batch = op.batch === true && op.statements.length > 1;
  let [operation, collection, text] = summarizeStatements(op.statements, batch);
  if (op.operation) {
    operation = op.operation;
    if (batch && !operation.startsWith(`${DB_OPERATION_BATCH} `)) operation = `${DB_OPERATION_BATCH} ${op.operation}`;
    attributes[ATTR_DB_OPERATION_NAME] = truncateCodePoints(operation, MAX_ATTRIBUTE_LENGTH);
  }
  if (op.collection) {
    attributes[ATTR_DB_COLLECTION_NAME] = truncateCodePoints(op.collection, MAX_ATTRIBUTE_LENGTH);
    collection = op.collection;
  }
  const summary = truncateCodePoints(joinSummary(operation, collection), MAX_ATTRIBUTE_LENGTH);
  if (summary) attributes[ATTR_DB_QUERY_SUMMARY] = summary;
  if (text) attributes[ATTR_DB_QUERY_TEXT] = text;
  if (batch) attributes[ATTR_DB_OPERATION_BATCH_SIZE] = op.statements.length;
  addServer(attributes, op.serverAddress, op.serverPort);
  Object.assign(attributes, databaseOutcomeAttributes(op.errorType, op.returnedRows));
  return {
    name: summary || system,
    kind: SPAN_KIND_CLIENT,
    attributes,
    ...(op.errorType ? { status: { code: STATUS_ERROR, message: DB_FAILURE_MESSAGE } } : {}),
  };
}

/**
 * The attributes a database span gains when it ends: the returned rows on
 * success, `error.type` on failure, and `db.response.status_code` when that
 * type is a SQLSTATE.
 */
export function databaseOutcomeAttributes(
  errorType: string | undefined,
  returnedRows?: number,
): Record<string, SpanAttributeValue> {
  if (!errorType) return returnedRows === undefined ? {} : { [ATTR_DB_RETURNED_ROWS]: returnedRows };
  return isSqlState(errorType)
    ? { [ATTR_ERROR_TYPE]: errorType, [ATTR_DB_RESPONSE_STATUS_CODE]: errorType }
    : { [ATTR_ERROR_TYPE]: errorType };
}

/**
 * The span of a transaction: kind internal, named
 * {@link DB_TRANSACTION_SPAN_NAME}, the parent of the spans of its queries.
 * BEGIN, COMMIT and ROLLBACK make no span of their own.
 */
export function databaseTransactionSpan(tx: DatabaseTransaction): SpanShape {
  const system = tx.system || DB_SYSTEM_POSTGRESQL;
  const attributes: Record<string, SpanAttributeValue> = {
    [ATTR_DB_SYSTEM_NAME]: system,
    [ATTR_DB_TRANSACTION_OUTCOME]: tx.outcome,
  };
  if (tx.namespace) attributes[ATTR_DB_NAMESPACE] = truncateCodePoints(tx.namespace, MAX_ATTRIBUTE_LENGTH);
  addServer(attributes, tx.serverAddress, tx.serverPort);
  Object.assign(attributes, databaseOutcomeAttributes(tx.errorType));
  return {
    name: DB_TRANSACTION_SPAN_NAME,
    kind: SPAN_KIND_INTERNAL,
    attributes,
    ...(tx.errorType ? { status: { code: STATUS_ERROR, message: DB_FAILURE_MESSAGE } } : {}),
  };
}

function joinSummary(operation: string, collection: string): string {
  if (operation && collection) return `${operation} ${collection}`;
  return operation || collection;
}

function addServer(attributes: Record<string, SpanAttributeValue>, address?: string, port?: number): void {
  if (!address) return;
  attributes[ATTR_SERVER_ADDRESS] = truncateCodePoints(address, MAX_ATTRIBUTE_LENGTH);
  if (port !== undefined && port > 0) attributes[ATTR_SERVER_PORT] = port;
}

/**
 * The operation, the collection and the `db.query.text` of one statement or
 * of a batch. A batch's operation is "BATCH <operation>" when every statement
 * shares one, else "BATCH"; its collection is set when every statement shares
 * one; its text joins its distinct sanitized statements with "; ".
 */
function summarizeStatements(statements: readonly string[], batch: boolean): [string, string, string] {
  if (!batch) {
    if (statements.length === 0) return ['', '', ''];
    const text = sanitizeQueryText(statements[0] as string);
    const [operation, collection] = summarizeQuery(text);
    return [operation, collection, text];
  }
  const texts: string[] = [];
  const seen = new Set<string>();
  let sharedOperation = '';
  let sharedCollection = '';
  statements.forEach((statement, i) => {
    const text = sanitizeQueryText(statement);
    const [operation, collection] = summarizeQuery(text);
    if (i === 0) {
      sharedOperation = operation;
      sharedCollection = collection;
    } else {
      if (operation !== sharedOperation) sharedOperation = '';
      if (collection !== sharedCollection) sharedCollection = '';
    }
    if (text && !seen.has(text)) {
      seen.add(text);
      texts.push(text);
    }
  });
  const operation = sharedOperation ? `${DB_OPERATION_BATCH} ${sharedOperation}` : DB_OPERATION_BATCH;
  return [operation, sharedCollection, truncateQueryText(texts.join('; '))];
}

/** Whether `value` is a SQLSTATE: five digits or upper-case ASCII letters. */
export function isSqlState(value: string): boolean {
  return /^[0-9A-Z]{5}$/.test(value);
}

// ---------------------------------------------------------------------------
// Bounds

/** `value` when it holds at most `limit` code points, else its first `limit - 1` followed by {@link TRUNCATION_MARKER}. */
export function truncateCodePoints(value: string, limit: number): string {
  // A string of at most `limit` UTF-16 units holds at most `limit` code points.
  if (value.length <= limit || codePointLength(value) <= limit) return value;
  let end = 0;
  let count = 0;
  for (const char of value) {
    if (count === limit - 1) break;
    end += char.length;
    count++;
  }
  return value.slice(0, end) + TRUNCATION_MARKER;
}

/** The number of code points of `value`. */
export function codePointLength(value: string): number {
  let count = 0;
  for (let i = 0; i < value.length; i++) {
    const unit = value.charCodeAt(i);
    // A high surrogate followed by a low one is one code point.
    if (unit >= 0xd8_00 && unit <= 0xdb_ff && i + 1 < value.length) {
      const next = value.charCodeAt(i + 1);
      if (next >= 0xdc_00 && next <= 0xdf_ff) i++;
    }
    count++;
  }
  return count;
}

// ---------------------------------------------------------------------------
// Query text

/**
 * The `db.query.text` of a PostgreSQL statement: the statement with every
 * literal replaced by ?, its comments removed, its whitespace collapsed to
 * one space and trimmed, cut to {@link MAX_QUERY_TEXT_LENGTH} code points. A
 * literal is a string constant ('…', E'…', B'…', X'…', N'…', U&'…'), a
 * dollar-quoted string ($$…$$, $tag$…$tag$) or a number. Positional
 * placeholders ($1), keywords such as NULL and TRUE, and quoted identifiers
 * stay as they are. An unterminated literal or comment runs to the end of the
 * statement, and so does an unterminated quoted identifier, which becomes one
 * ?. A cut never ends inside a quoted identifier. The result never holds a
 * value the statement carried inline, and sanitizing it again returns it
 * unchanged. Strings read as PostgreSQL reads them with
 * standard_conforming_strings on: a backslash escapes only in an E'…' string.
 */
export function sanitizeQueryText(statement: string): string {
  const s = statement;
  let out = '';
  let space = false;
  const emit = (token: string): void => {
    if (space && out.length > 0) out += ' ';
    space = false;
    out += token;
  };
  let i = 0;
  while (i < s.length) {
    const c = s.charCodeAt(i);
    const next = i + 1 < s.length ? s.charCodeAt(i + 1) : -1;
    if (c === 0x20 || c === 0x09 || c === 0x0a || c === 0x0d || c === 0x0c || c === 0x0b) {
      space = true;
      i++;
    } else if (c === DASH && next === DASH) {
      while (i < s.length && s.charCodeAt(i) !== 0x0a) i++;
      space = true;
    } else if (c === SLASH && next === STAR) {
      i = skipBlockComment(s, i);
      space = true;
    } else if (c === QUOTE) {
      i = skipQuoted(s, i, false);
      emit('?');
    } else if ((c === 0x45 || c === 0x65) && next === QUOTE) {
      i = skipQuoted(s, i + 1, true);
      emit('?');
    } else if ((c === 0x42 || c === 0x62 || c === 0x58 || c === 0x78 || c === 0x4e || c === 0x6e) && next === QUOTE) {
      i = skipQuoted(s, i + 1, false);
      emit('?');
    } else if ((c === 0x55 || c === 0x75) && next === AMPERSAND && i + 2 < s.length && s.charCodeAt(i + 2) === QUOTE) {
      i = skipQuoted(s, i + 2, false);
      emit('?');
    } else if (c === DOUBLE_QUOTE) {
      const end = skipQuotedIdentifier(s, i);
      if (end > s.length) {
        // An unterminated identifier may swallow literals: hide it all.
        emit('?');
        i = s.length;
      } else {
        emit(s.slice(i, end));
        i = end;
      }
    } else if (c === DOLLAR) {
      if (isDigit(next)) {
        let end = i + 1;
        while (end < s.length && isDigit(s.charCodeAt(end))) end++;
        emit(s.slice(i, end));
        i = end;
      } else {
        const tag = dollarTag(s, i);
        if (tag !== undefined) {
          const closing = s.indexOf(tag, i + tag.length);
          i = closing < 0 ? s.length : closing + tag.length;
          emit('?');
        } else {
          emit('$');
          i++;
        }
      }
    } else if (isDigit(c) || (c === DOT && isDigit(next))) {
      i = skipNumber(s, i);
      emit('?');
    } else if (isIdentStart(c)) {
      let end = i + 1;
      while (end < s.length && isIdentPart(s.charCodeAt(end))) end++;
      emit(s.slice(i, end));
      i = end;
    } else {
      emit(s[i] as string);
      i++;
    }
  }
  return truncateQueryText(out);
}

const DASH = 0x2d;
const SLASH = 0x2f;
const STAR = 0x2a;
const QUOTE = 0x27;
const DOUBLE_QUOTE = 0x22;
const DOLLAR = 0x24;
const DOT = 0x2e;
const AMPERSAND = 0x26;
const BACKSLASH = 0x5c;

/**
 * Cuts a sanitized text to {@link MAX_QUERY_TEXT_LENGTH} code points. A cut
 * inside a quoted identifier drops that identifier before the marker, so the
 * cut text holds no unterminated identifier and sanitizes to itself.
 */
function truncateQueryText(text: string): string {
  const cut = truncateCodePoints(text, MAX_QUERY_TEXT_LENGTH);
  if (cut === text) return text;
  const prefix = cut.slice(0, cut.length - TRUNCATION_MARKER.length);
  for (let i = 0; i < prefix.length; i++) {
    if (prefix.charCodeAt(i) !== DOUBLE_QUOTE) continue;
    const end = skipQuotedIdentifier(prefix, i);
    if (end > prefix.length) return prefix.slice(0, i).replace(/ +$/, '') + TRUNCATION_MARKER;
    i = end - 1;
  }
  return cut;
}

function isDigit(c: number): boolean {
  return c >= 0x30 && c <= 0x39;
}

/** A letter, `_` or any non-ASCII character, as PostgreSQL starts an identifier. */
function isIdentStart(c: number): boolean {
  return c === 0x5f || (c >= 0x61 && c <= 0x7a) || (c >= 0x41 && c <= 0x5a) || c >= 0x80;
}

function isIdentPart(c: number): boolean {
  return isIdentStart(c) || isDigit(c) || c === DOLLAR;
}

/** The index after the block comment at `i`; PostgreSQL block comments nest. */
function skipBlockComment(s: string, i: number): number {
  let depth = 0;
  while (i < s.length) {
    const c = s.charCodeAt(i);
    const next = i + 1 < s.length ? s.charCodeAt(i + 1) : -1;
    if (c === SLASH && next === STAR) {
      depth++;
      i += 2;
    } else if (c === STAR && next === SLASH) {
      depth--;
      i += 2;
      if (depth === 0) return i;
    } else {
      i++;
    }
  }
  return i;
}

/** The index after the '…' string whose opening quote is at `i`: '' escapes a quote, and in an escape string so does a backslash. */
function skipQuoted(s: string, i: number, backslash: boolean): number {
  i++;
  while (i < s.length) {
    const c = s.charCodeAt(i);
    if (backslash && c === BACKSLASH) {
      i += 2;
    } else if (c === QUOTE) {
      if (i + 1 >= s.length || s.charCodeAt(i + 1) !== QUOTE) return i + 1;
      i += 2;
    } else {
      i++;
    }
  }
  return s.length;
}

/** The index after the "…" identifier at `i`, or `s.length + 1` when it is never closed. */
function skipQuotedIdentifier(s: string, i: number): number {
  i++;
  while (i < s.length) {
    if (s.charCodeAt(i) === DOUBLE_QUOTE) {
      if (i + 1 < s.length && s.charCodeAt(i + 1) === DOUBLE_QUOTE) {
        i += 2;
        continue;
      }
      return i + 1;
    }
    i++;
  }
  return s.length + 1;
}

/**
 * The $tag$ delimiter that opens at `i`: $$, or $, a tag and $. A tag starts
 * like an identifier and goes on with identifier characters and digits.
 */
function dollarTag(s: string, i: number): string | undefined {
  let end = i + 1;
  if (end < s.length && s.charCodeAt(end) === DOLLAR) return '$$';
  if (end >= s.length || !isIdentStart(s.charCodeAt(end))) return undefined;
  while (end < s.length && (isIdentStart(s.charCodeAt(end)) || isDigit(s.charCodeAt(end)))) end++;
  return end < s.length && s.charCodeAt(end) === DOLLAR ? s.slice(i, end + 1) : undefined;
}

/** The index after the numeric constant at `i`: digits with underscores, a fraction and an exponent, or a 0x, 0o or 0b integer. */
function skipNumber(s: string, i: number): number {
  if (s.charCodeAt(i) === 0x30 && i + 1 < s.length && 'xXoObB'.includes(s[i + 1] as string)) {
    i += 2;
    while (i < s.length && (isDigit(s.charCodeAt(i)) || s[i] === '_' || 'abcdefABCDEF'.includes(s[i] as string))) i++;
    return i;
  }
  while (i < s.length && (isDigit(s.charCodeAt(i)) || s[i] === '_')) i++;
  if (i < s.length && s[i] === '.') {
    i++;
    while (i < s.length && (isDigit(s.charCodeAt(i)) || s[i] === '_')) i++;
  }
  if (i < s.length && (s[i] === 'e' || s[i] === 'E')) {
    let j = i + 1;
    if (j < s.length && (s[j] === '+' || s[j] === '-')) j++;
    if (j < s.length && isDigit(s.charCodeAt(j))) {
      while (j < s.length && isDigit(s.charCodeAt(j))) j++;
      i = j;
    }
  }
  return i;
}

// ---------------------------------------------------------------------------
// Summary

/**
 * The `db.operation.name` and the `db.collection.name` of a sanitized
 * statement. The operation is its first keyword in upper case, after any
 * opening parentheses. The collection is the table that follows FROM in a
 * SELECT or a DELETE, INTO in an INSERT, UPDATE, COPY, or TRUNCATE [TABLE],
 * skipping ONLY, written as the statement names it, quotes removed; it is
 * empty when that table is not a plain name, when a comma follows it or its
 * alias or, after FROM, a parenthesis, or when the statement, outside
 * parentheses, also holds JOIN, USING, UNION, INTERSECT or EXCEPT, or FROM
 * after an UPDATE: the operation then touches more than one collection.
 */
export function summarizeQuery(sanitized: string): [operation: string, collection: string] {
  const tokens = tokenizeSql(sanitized);
  let start = 0;
  while (start < tokens.length && tokens[start]?.text === '(') start++;
  const first = tokens[start];
  if (first === undefined || first.kind !== WORD) return ['', ''];
  const operation = upper(first.text);
  let after: string;
  switch (operation) {
    case 'SELECT':
    case 'DELETE':
      after = 'FROM';
      break;
    case 'INSERT':
      after = 'INTO';
      break;
    case 'UPDATE':
    case 'COPY':
    case 'TRUNCATE':
      after = operation;
      break;
    default:
      return [operation, ''];
  }
  let at = -1;
  let depth = 0;
  for (let i = start; i < tokens.length; i++) {
    const token = tokens[i] as SqlToken;
    if (token.text === '(') depth++;
    else if (token.text === ')') depth--;
    if (depth === 0 && isWord(token, after)) {
      at = i + 1;
      break;
    }
  }
  if (at < 0) return [operation, ''];
  if (operation === 'TRUNCATE' && isWord(tokens[at], 'TABLE')) at++;
  if (isWord(tokens[at], 'ONLY')) at++;
  const [collection, afterName] = readQualifiedName(tokens, at);
  if (!collection) return [operation, ''];
  const next = tokens[skipAlias(tokens, afterName)];
  if (next !== undefined && (next.text === ',' || (next.text === '(' && after === 'FROM'))) return [operation, ''];
  depth = 0;
  for (let i = start; i < tokens.length; i++) {
    const token = tokens[i] as SqlToken;
    if (token.text === '(') depth++;
    else if (token.text === ')') depth--;
    if (depth > 0 || token.kind !== WORD) continue;
    const word = upper(token.text);
    if (MULTI_COLLECTION.has(word) || (operation === 'UPDATE' && word === 'FROM')) return [operation, ''];
  }
  return [operation, collection];
}

const MULTI_COLLECTION = new Set(['JOIN', 'USING', 'UNION', 'INTERSECT', 'EXCEPT']);

const WORD = 0;
const QUOTED = 1;
const OTHER = 2;

interface SqlToken {
  kind: typeof WORD | typeof QUOTED | typeof OTHER;
  text: string;
}

/**
 * Upper-cases each character that has a single upper-case form, close to
 * Go's strings.ToUpper; a character whose upper case is longer stays. Known
 * divergence, kept: about 80 code points differ from Go, the Greek letters
 * with a iota subscript (ᾳ, ᾀ–ᾯ, ῃ, ῳ), whose JavaScript upper case is two
 * characters and Go's one, and a few whose mapping changed between the
 * Unicode versions of the two runtimes. It reaches only db.operation.name
 * and the summary of a statement whose keyword holds one, never the
 * redaction of db.query.text.
 */
function upper(value: string): string {
  if (!NON_ASCII.test(value)) return value.toUpperCase();
  let out = '';
  for (const char of value) {
    const mapped = char.toUpperCase();
    out += [...mapped].length === 1 ? mapped : char;
  }
  return out;
}

/** Characters outside ASCII. */
const NON_ASCII = /[^\p{ASCII}]/u;

function isWord(token: SqlToken | undefined, keyword: string): boolean {
  return token !== undefined && token.kind === WORD && equalFold(token.text, keyword);
}

/**
 * Whether `word` matches the ASCII `keyword` under simple case folding, as
 * Go's strings.EqualFold: only ſ (to S) and the Kelvin sign (to K) fold onto
 * an ASCII letter from outside ASCII; ı does not.
 */
function equalFold(word: string, keyword: string): boolean {
  if (word.length !== keyword.length) return false;
  for (let i = 0; i < word.length; i++) {
    let c = word[i] as string;
    if (c === '\u017f') c = 'S';
    else if (c === '\u212a') c = 'K';
    else if (c.charCodeAt(0) >= 0x80) return false;
    if (c.toUpperCase() !== keyword[i]) return false;
  }
  return true;
}

function tokenizeSql(s: string): SqlToken[] {
  const tokens: SqlToken[] = [];
  let i = 0;
  while (i < s.length) {
    const c = s.charCodeAt(i);
    if (c === 0x20) {
      i++;
    } else if (c === DOUBLE_QUOTE) {
      const end = Math.min(skipQuotedIdentifier(s, i), s.length);
      let inner = s.slice(i + 1, end);
      if (inner.endsWith('"')) inner = inner.slice(0, -1);
      tokens.push({ kind: QUOTED, text: inner.replaceAll('""', '"') });
      i = end;
    } else if (isIdentStart(c)) {
      let end = i + 1;
      while (end < s.length && isIdentPart(s.charCodeAt(end))) end++;
      tokens.push({ kind: WORD, text: s.slice(i, end) });
      i = end;
    } else {
      tokens.push({ kind: OTHER, text: s[i] as string });
      i++;
    }
  }
  return tokens;
}

/** Reads name(.name)* at `i`: the parts joined by dots, and the index after them. */
function readQualifiedName(tokens: readonly SqlToken[], i: number): [string, number] {
  const parts: string[] = [];
  for (;;) {
    const token = tokens[i];
    if (token === undefined || token.kind === OTHER) return ['', i];
    parts.push(token.text);
    i++;
    if (tokens[i]?.text === '.') {
      i++;
      continue;
    }
    return [parts.join('.'), i];
  }
}

/** The keywords that may follow a table name and are no alias. */
const ALIAS_STOPS = new Set([
  'CROSS',
  'DEFAULT',
  'EXCEPT',
  'FETCH',
  'FOR',
  'FROM',
  'FULL',
  'GROUP',
  'HAVING',
  'INNER',
  'INTERSECT',
  'JOIN',
  'LEFT',
  'LIMIT',
  'NATURAL',
  'OFFSET',
  'ON',
  'ORDER',
  'OVERRIDING',
  'RETURNING',
  'RIGHT',
  'SELECT',
  'SET',
  'TABLESAMPLE',
  'TO',
  'UNION',
  'USING',
  'VALUES',
  'WHERE',
  'WINDOW',
  'WITH',
]);

/** The index after the alias, [AS] name, that follows a table at `i`, or `i` without one. */
function skipAlias(tokens: readonly SqlToken[], i: number): number {
  const token = tokens[i];
  if (token === undefined) return i;
  if (isWord(token, 'AS')) return i + 2;
  if (token.kind === QUOTED || (token.kind === WORD && !ALIAS_STOPS.has(upper(token.text)))) return i + 1;
  return i;
}
