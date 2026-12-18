import type { SQL } from 'bun';
import { REDACTED, useLogger } from '@putnami/runtime';
import {
  type DatabaseSpanTarget,
  databaseErrorType,
  type QuerySpan,
  startQuerySpan,
  startTransactionSpan,
} from '../observability/database-tracing';
import type { MemberSharer, SharedMember } from './driver-pool';
import {
  readSelectedRows,
  Selection,
  type SelectionPlan,
  selectAlias,
  selectColumns,
  selectionPlan,
  selectNested,
} from './selection';
import { type CancelGate, cancelStatement, isDriverCancel } from './statement-cancel';
import type {
  ReservedSqlClient,
  SqlClient,
  SqlFragment,
  SqlListener,
  SqlQuery,
  TransactionSqlClient,
} from '../sql-client';

/**
 * The query machinery behind every {@link SqlClient} the package hands out
 * (requirement the-sql-client-is-putnami-owned of
 * specs/relational-persistence.json).
 *
 * A {@link CapturedQuery} records a template and runs only when first awaited
 * or executed: its client's dispatch picks the connection (a reserved one with
 * the datasource's `search_path`, a transaction's, …) and runs it there. A
 * captured query used as a value of another query's template is rebuilt on the
 * connection that query runs on. Builders (identifiers, row lists, `IN`
 * lists, JSON and array parameters) come from the driver pool and touch no
 * connection.
 *
 * The client keeps the naming the framework had on postgres.js with its
 * `camel` transform: row queries return camelCase keys, builders write
 * identifiers and row keys in snake_case and send an `undefined` field as
 * `NULL`. Server errors carry the SQLSTATE in `code`.
 */

/** The driver surface a query runs on: the pool, a reserved connection, a transaction or a savepoint. */
export type DriverSql = SQL;

/** The driver's query object, as far as the client drives it. */
export interface DriverQuery extends PromiseLike<unknown> {
  execute(): DriverQuery;
  values(): DriverQuery;
  raw(): DriverQuery;
  simple(): DriverQuery;
  cancel(): unknown;
}

/** What a captured query runs. */
export type QueryTemplate =
  | { readonly kind: 'template'; readonly strings: TemplateStringsArray; readonly values: readonly unknown[] }
  | { readonly kind: 'unsafe'; readonly text: string; readonly parameters: readonly unknown[] | undefined }
  | { readonly kind: 'file'; readonly path: string; readonly parameters: readonly unknown[] | undefined };

/**
 * `driver`: the result as the driver made it, see {@link CapturedQuery.driverRows};
 * `tracked`: the same, recorded for the Repository, see {@link asDriverRows}.
 */
type Mode = 'rows' | 'values' | 'raw' | 'driver' | 'tracked';

/** Runs a captured query on a connection the client chooses and settles with its result. */
export type Dispatch = (query: CapturedQuery) => Promise<unknown>;

/** The member of a client that holds its {@link Dispatch}. */
const DISPATCH: unique symbol = Symbol('putnami.database.dispatch');

/**
 * The {@link Dispatch} of a client of this package: where it runs a query it
 * did not build, as its own; a guarded client's checks its guard first.
 * `undefined` for any other object.
 */
export function dispatchOf(client: SqlClient): Dispatch | undefined {
  return (client as unknown as { [DISPATCH]?: Dispatch })[DISPATCH];
}

/**
 * What a statement sent through {@link RunNow} settles into. The client hands
 * it the member it was sent on with {@link RunSettle.hold}, then continues the
 * driver query with {@link RunSettle.onResult} and {@link RunSettle.onError}:
 * the statement gives the member back once the driver settled and settles
 * after it, so the client builds no callback of its own per statement.
 * None of its members may throw.
 */
export interface RunSettle {
  /** Takes the member `sharer` shared for the statement, and the span of the statement, if traced. */
  hold(sharer: MemberSharer, member: SharedMember, span: QuerySpan | undefined): void;
  /** Called with the driver's result, as the driver made it: rows unconverted. */
  readonly onResult: (result: unknown) => void;
  /** Called with the driver's error. */
  readonly onError: (error: unknown) => void;
}

/**
 * Sends a template statement in this turn, on a connection a datasource
 * client leases at once and whose session holds the datasource's
 * `search_path`, and hands `settle` the connection and the driver's outcome
 * (see {@link RunSettle}).
 *
 * It returns the driver query, which `cancel()` cancels, or undefined when
 * the statement takes the client's own path instead and nothing was sent: no
 * connection is free or shareable now, the connection's session needs its
 * path set, the client is closed, or it logs its statements (debug). What
 * leasing or building the statement throws, it throws, the connection given
 * back.
 */
export type RunNow = (
  strings: TemplateStringsArray,
  values: readonly unknown[],
  settle: RunSettle,
) => { cancel(): unknown } | undefined;

/**
 * Has `query`, a row query of the package's clients, settle with its rows as
 * the driver made them: no camelCase copy, typed arrays kept, `count` and
 * `command` as the driver set them (see {@link isDriverResult}). The
 * Repository reads the rows of its own statements into entities itself (see
 * EntityHelper.driverEntities), so a row is copied once. A query of another
 * client settles as it always does. Not part of the public API.
 */
export function asDriverRows(query: unknown): void {
  if (query instanceof CapturedQuery) query.trackedRows();
}

/** The results a query settled with in the `tracked` mode of {@link asDriverRows}. */
const driverResults = new WeakSet<object>();

/**
 * Whether `result` is the driver's result a query set with
 * {@link asDriverRows} settled with: its rows are the driver's. A client
 * whose dispatch does not run the query on a driver connection (a test
 * double) settles with its own rows, read as the client's.
 */
export function isDriverResult(result: unknown): boolean {
  return typeof result === 'object' && result !== null && driverResults.has(result);
}

/** The key a client holds its {@link RunNow} under: only the datasource client has one. */
export const RUN_NOW: unique symbol = Symbol('putnami.database.runNow');

/** The {@link RunNow} of `client`, or undefined when it has none. */
export function runNowOf(client: SqlClient): RunNow | undefined {
  return (client as unknown as { [RUN_NOW]?: RunNow })[RUN_NOW];
}

/** The key a client holds the {@link DatabaseSpanTarget} of its spans under. */
export const SPAN_TARGET: unique symbol = Symbol('putnami.database.spanTarget');

/** The {@link DatabaseSpanTarget} of `client`, or undefined when it has none. */
export function spanTargetOf(client: SqlClient): DatabaseSpanTarget | undefined {
  return (client as unknown as { [SPAN_TARGET]?: DatabaseSpanTarget })[SPAN_TARGET];
}

const NOTIFY_SQL = 'SELECT pg_notify($1, $2)';

/** The error a query cancelled before it ran rejects with: SQLSTATE 57014, as the server reports a cancel. */
export function queryCancelledError(): Error {
  return Object.assign(new Error('canceling statement due to user request'), { code: '57014' });
}

const SQLSTATE = /^[0-9A-Z]{5}$/;

/**
 * Give a driver server error the SQLSTATE as `code`, keeping the driver's own
 * code as `driverCode`. `Bun.SQL` reports the SQLSTATE in `errno`. Any other
 * value is returned untouched; normalizing twice changes nothing.
 */
export function normalizeError(error: unknown): unknown {
  if (!(error instanceof Error)) return error;
  const fields = error as Error & { code?: unknown; errno?: unknown };
  if (typeof fields.errno === 'string' && SQLSTATE.test(fields.errno) && fields.code !== fields.errno) {
    const driverCode = fields.code;
    Object.defineProperty(error, 'code', { value: fields.errno, configurable: true, enumerable: true, writable: true });
    Object.defineProperty(error, 'driverCode', {
      value: driverCode,
      configurable: true,
      enumerable: false,
      writable: true,
    });
  }
  return error;
}

/**
 * A column name as postgres.js's `toCamel` wrote it: each character after an
 * underscore is upper-cased and the underscore dropped (`created_at` →
 * `createdAt`); the first character is kept as is.
 */
export function toCamel(name: string): string {
  let out = name[0] ?? '';
  for (let i = 1; i < name.length; i++) {
    if (name[i] === '_') {
      i++;
      out += (name[i] ?? '').toUpperCase();
    } else {
      out += name[i];
    }
  }
  return out;
}

/** An identifier as postgres.js's `fromCamel` wrote it: `createdAt` → `created_at`. */
export function fromCamel(name: string): string {
  return name.replace(/([A-Z])/g, '_$1').toLowerCase();
}

const CAMEL_CACHE_LIMIT = 4096;
const camelCache = new Map<string, string>();

function camelKey(name: string): string {
  let out = camelCache.get(name);
  if (out === undefined) {
    out = toCamel(name);
    if (camelCache.size < CAMEL_CACHE_LIMIT) camelCache.set(name, out);
  }
  return out;
}

type DriverResult = unknown[] & { count?: number | null; command?: string };

/**
 * A column value as the client hands it out: the driver reads integer and
 * float arrays of the binary protocol as typed arrays (`Int32Array`, …); they
 * become plain arrays, as text-protocol arrays already are. A byte buffer
 * (`bytea`) stays one.
 */
function plainValue(value: unknown): unknown {
  if (value === null || typeof value !== 'object') return value;
  if (ArrayBuffer.isView(value) && !(value instanceof Uint8Array) && !(value instanceof DataView)) {
    return Array.from(value as unknown as ArrayLike<unknown>);
  }
  if (Array.isArray(value) && value.length > 0 && ArrayBuffer.isView(value[0])) {
    return value.map(plainValue);
  }
  return value;
}

/**
 * One row as the client hands it out: `columns[j]` of `row` under `keys[j]`.
 * It relies on what `Bun.SQL` returns: the rows of one statement are plain
 * objects with the statement's columns, as own keys in one order. A row that
 * lacks one of them is converted on its own column names; a row with a column
 * the first row lacks, which no statement returns, would lose it here, where
 * {@link rowsNeedNothing} passes it through unconverted.
 */
function convertRow(
  row: Record<string, unknown>,
  columns: readonly string[],
  keys: readonly string[],
  camel: boolean,
): Record<string, unknown> {
  const record: Record<string, unknown> = {};
  for (let j = 0; j < columns.length; j++) {
    const column = columns[j] as string;
    if (!Object.hasOwn(row, column)) {
      const own = Object.keys(row);
      return convertRow(row, own, camel ? own.map(camelKey) : own, camel);
    }
    record[keys[j] as string] = plainValue(row[column]);
  }
  return record;
}

/** Whether the client converts `value`: a typed array, or an array of them (see {@link plainValue}). */
function convertsValue(value: unknown): boolean {
  if (value === null || typeof value !== 'object') return false;
  if (ArrayBuffer.isView(value)) return !(value instanceof Uint8Array) && !(value instanceof DataView);
  return Array.isArray(value) && value.length > 0 && ArrayBuffer.isView(value[0]);
}

/**
 * Whether the rows of a row query need no conversion, given `columns`, the
 * first row's own keys, already camelCase: every later row an object holding
 * them as own keys, and no value one the client converts. The rows are then
 * handed out as they are, with no copy of them.
 *
 * Like {@link convertRow}, it relies on every row of a statement having the
 * same columns: a row with a column beyond the first row's is not looked for
 * (finding it would cost a key list per row), so it keeps that column as the
 * driver named it where a copy would drop it. No statement returns such rows.
 * The check stops at the first value to convert, so a result whose last row
 * holds a typed array is scanned, then copied: the worst case costs the scan
 * on top of the copy.
 */
function rowsNeedNothing(source: DriverResult, columns: readonly string[]): boolean {
  const first = source[0] as Record<string, unknown>;
  for (let j = 0; j < columns.length; j++) {
    if (convertsValue(first[columns[j] as string])) return false;
  }
  for (let i = 1; i < source.length; i++) {
    const row = source[i];
    if (row === null || typeof row !== 'object' || Array.isArray(row)) return false;
    for (let j = 0; j < columns.length; j++) {
      const column = columns[j] as string;
      if (!Object.hasOwn(row, column) || convertsValue((row as Record<string, unknown>)[column])) return false;
    }
  }
  return true;
}

/** The columns of a row query's rows, their keys, and whether each key is its column's name. */
interface RowShape {
  readonly columns: readonly string[];
  readonly keys: readonly string[];
  readonly camelAlready: boolean;
}

/**
 * The row shape a template statement returned last, on its strings: the
 * rows of one statement hold the same columns, so their keys are camelCased
 * once per statement rather than once per result. Only a tagged template's
 * strings, frozen and kept by their call site, are a key: an array built per
 * call would add an entry per query.
 */
const rowShapes = new WeakMap<object, RowShape>();

/**
 * The shape of rows whose first row holds `columns`: the one `statement`
 * returned last when it holds the same columns. A statement whose values
 * change its columns (a fragment, an identifier) takes a new shape.
 */
function rowShape(columns: readonly string[], statement: object | undefined): RowShape {
  const memo = statement === undefined ? undefined : rowShapes.get(statement);
  if (memo !== undefined && sameColumns(memo.columns, columns)) return memo;
  const keys = columns.map(camelKey);
  let camelAlready = true;
  for (let j = 0; j < columns.length; j++) {
    if (keys[j] !== columns[j]) {
      camelAlready = false;
      break;
    }
  }
  const shape = { columns, keys, camelAlready };
  if (statement !== undefined && Object.isFrozen(statement)) rowShapes.set(statement, shape);
  return shape;
}

function sameColumns(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false;
  for (let j = 0; j < a.length; j++) {
    if (a[j] !== b[j]) return false;
  }
  return true;
}

/** `out` with the `count` and `command` of the driver result it stands for, a zero and an empty one when the driver set none. */
function withTally(out: DriverResult, source: DriverResult): DriverResult {
  out.count = source.count ?? 0;
  out.command = source.command ?? '';
  return out;
}

/**
 * A result as the client hands it out, its `count` and `command` kept: a row
 * query's rows get camelCase keys, a `values()` query's rows stay arrays;
 * nested results (a multi-statement simple query) too. A row query whose
 * rows need no conversion keeps the driver's rows themselves, in a new plain
 * array: every result has the same shape, whatever its data. `statement`, a
 * tagged template's strings, keeps the row shape for its next result.
 */
function clientResult(result: unknown, camel: boolean, statement?: object): unknown {
  if (!Array.isArray(result)) return result;
  const source = result as DriverResult;
  // The rows of one statement share its columns: their names are read once
  // per result rather than once per row, and camelCased once per statement.
  let columns: readonly string[] | undefined;
  let keys: readonly string[] | undefined;
  const first = source[0];
  if (camel && first !== null && typeof first === 'object' && !Array.isArray(first)) {
    const shape = rowShape(Object.keys(first), statement);
    columns = shape.columns;
    keys = shape.keys;
    if (shape.camelAlready && rowsNeedNothing(source, columns)) {
      const out = new Array(source.length) as DriverResult;
      for (let i = 0; i < source.length; i++) out[i] = source[i];
      return withTally(out, source);
    }
  }
  const out = new Array(source.length) as DriverResult;
  for (let i = 0; i < source.length; i++) {
    const row = source[i];
    if (Array.isArray(row)) {
      // A row query's rows are objects, so an array is a nested result (a
      // multi-statement simple query); a values() query's rows are arrays,
      // and its nested results carry their command tag.
      out[i] = camel || 'command' in row ? clientResult(row, camel) : row.map(plainValue);
    } else if (row !== null && typeof row === 'object') {
      if (columns === undefined) {
        columns = Object.keys(row);
        keys = camel ? columns.map(camelKey) : columns;
      }
      out[i] = convertRow(row as Record<string, unknown>, columns, keys as readonly string[], camel);
    } else {
      out[i] = row;
    }
  }
  return withTally(out, source);
}

/** The rows of a row query's driver result as the client hands them out: see {@link clientResult}. */
export function clientRows(result: unknown): unknown {
  return clientResult(result, true);
}

/**
 * One row of a row query's driver result as the client hands it out, given
 * `columns`, the column names of the result's first row: what
 * {@link clientResult} makes of it when the result is copied.
 */
export function clientRow(row: unknown, columns: readonly string[]): unknown {
  if (Array.isArray(row)) return clientResult(row, true);
  if (row === null || typeof row !== 'object') return row;
  return convertRow(row as Record<string, unknown>, columns, columns.map(camelKey), true);
}

/** The key the client gives a column of a row query's rows: its camelCase name. */
export const clientColumnKey: (column: string) => string = camelKey;

/** A column value as the client hands it out: see {@link plainValue}. */
export const clientValue: (value: unknown) => unknown = plainValue;

/**
 * A row a row builder converts: any object but an array, a date or binary
 * data — a class instance too, as postgres.js converted it.
 */
function isRowObject(value: unknown): value is Record<string, unknown> {
  return (
    value !== null &&
    typeof value === 'object' &&
    !Array.isArray(value) &&
    !(value instanceof Date) &&
    !(value instanceof ArrayBuffer) &&
    !ArrayBuffer.isView(value)
  );
}

function driverRow(row: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const key of Object.keys(row)) {
    const value = row[key];
    out[fromCamel(key)] = value === undefined ? null : value;
  }
  return out;
}

/**
 * Build a fragment on the driver pool: an identifier and the keys and columns
 * of a row builder in snake_case, an `undefined` field as `NULL`; an `IN` list
 * and anything else untouched.
 */
function buildFragment(pool: DriverSql, first: unknown, rest: readonly unknown[]): SqlFragment {
  const call = pool as unknown as (...args: unknown[]) => SqlFragment;
  if (typeof first === 'string') {
    return call(fromCamel(first));
  }
  const columns = rest.flat().map((column) => fromCamel(String(column)));
  if (Array.isArray(first) && first.length > 0 && first.every(isRowObject)) {
    return call(first.map(driverRow), ...columns);
  }
  if (isRowObject(first)) {
    return call(driverRow(first), ...columns);
  }
  return call(first, ...rest);
}

export function isTemplateStringsArray(value: unknown): value is TemplateStringsArray {
  return Array.isArray(value) && Array.isArray((value as { raw?: unknown }).raw);
}

/**
 * The statement shape the debug log shows: a template's strings with `$n`
 * for each parameter, a nested query inlined. It never holds a value.
 */
export function statementText(template: QueryTemplate, counter = { n: 0 }): string {
  switch (template.kind) {
    case 'unsafe':
      return template.text;
    case 'file':
      return `-- file ${template.path}`;
    case 'template': {
      let text = template.strings[0] ?? '';
      for (let i = 0; i < template.values.length; i++) {
        const value = template.values[i];
        text +=
          value instanceof CapturedQuery
            ? statementText(value.template, counter)
            : value instanceof Selection
              ? value.text
              : `$${++counter.n}`;
        text += template.strings[i + 1] ?? '';
      }
      return text;
    }
  }
}

function parameterCount(template: QueryTemplate): number {
  if (template.kind === 'template') {
    let n = 0;
    for (const value of template.values) {
      n += value instanceof CapturedQuery ? parameterCount(value.template) : value instanceof Selection ? 0 : 1;
    }
    return n;
  }
  return template.parameters?.length ?? 0;
}

/**
 * Log a statement before it runs, every parameter value redacted: a bound
 * value may be a password, a token or a `Sensitive()` field. `debug` is a
 * dev-only switch.
 */
function logStatement(template: QueryTemplate): void {
  useLogger().debug('postgres query', {
    query: statementText(template),
    parameters: Array.from({ length: parameterCount(template) }, () => REDACTED),
  });
}

/**
 * Calls the driver's template function `conn` with `strings` then each of
 * `values` as its arguments, as `conn(strings, ...values)` does: up to four
 * values are passed one by one, which costs no spread.
 */
export function templateCall(conn: unknown, strings: TemplateStringsArray, values: readonly unknown[]): DriverQuery {
  const call = conn as (...args: unknown[]) => DriverQuery;
  switch (values.length) {
    case 0:
      return call(strings);
    case 1:
      return call(strings, values[0]);
    case 2:
      return call(strings, values[0], values[1]);
    case 3:
      return call(strings, values[0], values[1], values[2]);
    case 4:
      return call(strings, values[0], values[1], values[2], values[3]);
    default:
      return call(strings, ...values);
  }
}

/**
 * The statement text of each template {@link driverQuery} sent, as the
 * driver's query builder writes it: built once per template object.
 */
const templateTexts = new WeakMap<TemplateStringsArray, string>();

/**
 * The text the driver's query builder writes for `strings` when each value is
 * one parameter: each string but the last followed by its placeholder and a
 * space (`$1 `, `$2 `, …).
 */
function templateText(strings: TemplateStringsArray): string {
  let text = templateTexts.get(strings);
  if (text === undefined) {
    text = strings[0] ?? '';
    for (let i = 1; i < strings.length; i++) {
      text += `$${i} ${strings[i]}`;
    }
    templateTexts.set(strings, text);
  }
  return text;
}

/**
 * Whether the driver's template call binds `value` as one parameter, as it
 * is: any primitive but `undefined`, `null`, a date or bytes. `undefined`
 * (which the driver's transform may replace), a driver query or helper (which
 * the driver writes into the text) and any other object are not.
 */
function boundAsIs(value: unknown): boolean {
  if (typeof value !== 'object') return value !== undefined;
  return value === null || value instanceof Date || ArrayBuffer.isView(value);
}

/**
 * The driver query of `strings` and `values`, as {@link templateCall} builds
 * it, with its text built once: when every value is bound as it is, the
 * statement goes to the driver as its text and its parameters, the text the
 * driver's query builder would write again on each call, and the same
 * parameters. A template with no value, with any other value, or with a value
 * count its strings do not match takes {@link templateCall}: sent as text, a
 * statement with no parameter would take the simple protocol, which its
 * template call does not.
 */
export function driverQuery(conn: unknown, strings: TemplateStringsArray, values: readonly unknown[]): DriverQuery {
  if (values.length === 0 || values.length !== strings.length - 1) return templateCall(conn, strings, values);
  for (let i = 0; i < values.length; i++) {
    if (!boundAsIs(values[i])) return templateCall(conn, strings, values);
  }
  return (conn as { unsafe(text: string, parameters: readonly unknown[]): DriverQuery }).unsafe(
    templateText(strings),
    values,
  );
}

type OnFulfilled = ((value: unknown) => unknown) | null | undefined;
type OnRejected = ((reason: unknown) => unknown) | null | undefined;

/**
 * The query whose first `then` runs its dispatch now, and that call's
 * callbacks: {@link CapturedQuery.runOn} continues its driver query with them
 * when the dispatch runs it in that call. One slot for the process, since a
 * dispatch that runs the query at once does so before `then` returns.
 */
let offered: CapturedQuery | undefined;
let offeredFulfilled: OnFulfilled;
let offeredRejected: OnRejected;

/** Whether runOn continued a query's first `then`, and where that query stands: see {@link CapturedQuery.runOn}. */
type Fused = 'no' | 'pending' | 'fulfilled' | 'rejected';

/** A query that captures its template and runs, when first awaited or executed, through its client's dispatch. */
export class CapturedQuery implements SqlQuery {
  #mode: Mode = 'rows';
  #simple = false;
  /** How its rows are read when its template holds selections; set when its driver query is built. */
  #selections: SelectionPlan | undefined;
  #cancelled = false;
  #driver: DriverQuery | undefined;
  /** The cancel gate of the pool member its driver query runs on, when it runs on one. */
  #gate: CancelGate | undefined;
  #promise: Promise<unknown> | undefined;
  /** Whether runOn continued the first `then` with its callbacks, and the outcome once settled. */
  #fused: Fused = 'no';
  /** The value or the reason the query settled with, once {@link #fused} is settled. */
  #outcome: unknown;
  /** A later `then` that came while the continued query ran: settled with its outcome. */
  #waiter: { resolve(value: unknown): void; reject(reason: unknown): void } | undefined;

  constructor(
    readonly dispatch: Dispatch,
    readonly template: QueryTemplate,
  ) {}

  /** Whether {@link cancel} was called. */
  get cancelled(): boolean {
    return this.#cancelled;
  }

  /** Whether its driver query was built and sent. */
  get dispatched(): boolean {
    return this.#driver !== undefined;
  }

  // biome-ignore lint/suspicious/noExplicitAny: a row's column values are untyped
  values(): SqlQuery<any[][]> {
    this.#mode = 'values';
    // biome-ignore lint/suspicious/noExplicitAny: a row's column values are untyped
    return this as unknown as SqlQuery<any[][]>;
  }

  // biome-ignore lint/suspicious/noExplicitAny: a row's column values are untyped
  raw(): SqlQuery<any[][]> {
    this.#mode = 'raw';
    // biome-ignore lint/suspicious/noExplicitAny: a row's column values are untyped
    return this as unknown as SqlQuery<any[][]>;
  }

  simple(): this {
    this.#simple = true;
    return this;
  }

  /** See {@link SqlQuery.driverRows}. */
  driverRows(): this {
    this.#mode = 'driver';
    return this;
  }

  /** @internal See {@link asDriverRows}. */
  trackedRows(): this {
    this.#mode = 'tracked';
    return this;
  }

  execute(): this {
    // The caller settles it through a later await; a rejection nobody awaits
    // is not an unhandled one.
    this.#start().catch(() => {});
    return this;
  }

  /**
   * Drops the query before it is sent, or cancels it on the server: the
   * cancel goes again while the sent statement has not settled, see
   * {@link cancelStatement}. Later calls do nothing.
   */
  cancel(): void {
    if (this.#cancelled) return;
    this.#cancelled = true;
    cancelStatement(this.#driver, this.#gate);
  }

  // biome-ignore lint/suspicious/noThenProperty: a query is awaitable by contract
  then<A = never, B = never>(
    onfulfilled?: ((value: never) => A | PromiseLike<A>) | null,
    onrejected?: ((reason: unknown) => B | PromiseLike<B>) | null,
  ): Promise<A | B> {
    if (this.#promise === undefined && this.#fused === 'no' && !this.#cancelled) {
      // The first then, an await most often: a dispatch that runs the query
      // now continues its driver query with these callbacks (see runOn).
      const previous = offered;
      const previousFulfilled = offeredFulfilled;
      const previousRejected = offeredRejected;
      offered = this;
      offeredFulfilled = onfulfilled as OnFulfilled;
      offeredRejected = onrejected;
      let started: Promise<unknown>;
      try {
        started = this.dispatch(this);
      } finally {
        offered = previous;
        offeredFulfilled = previousFulfilled;
        offeredRejected = previousRejected;
      }
      if (this.#fused !== 'no') return started as Promise<A | B>;
      this.#promise = started;
      return started.then(onfulfilled as (value: unknown) => A | PromiseLike<A>, onrejected);
    }
    return this.#start().then(onfulfilled as (value: unknown) => A | PromiseLike<A>, onrejected);
  }

  catch<R = never>(onrejected?: ((reason: unknown) => R | PromiseLike<R>) | null): Promise<never> {
    return this.#start().catch(onrejected) as Promise<never>;
  }

  finally(onfinally?: (() => void) | null): Promise<never> {
    return this.#start().finally(onfinally) as Promise<never>;
  }

  get [Symbol.toStringTag](): string {
    return 'SqlQuery';
  }

  #start(): Promise<unknown> {
    if (!this.#promise) {
      if (this.#fused === 'no') {
        this.#promise = this.#cancelled ? Promise.reject(queryCancelledError()) : this.dispatch(this);
      } else if (this.#fused === 'pending') {
        // runOn continued the first then: a later one waits for its outcome.
        this.#promise = new Promise((resolve, reject) => {
          this.#waiter = { resolve, reject };
        });
      } else {
        this.#promise = this.#fused === 'fulfilled' ? Promise.resolve(this.#outcome) : Promise.reject(this.#outcome);
      }
    }
    return this.#promise;
  }

  /**
   * Keeps the outcome of a query runOn continued, settles a later then that
   * waits for it, and hands it to the first then's callbacks.
   */
  #settle(fulfilled: boolean, outcome: unknown, onfulfilled: OnFulfilled, onrejected: OnRejected): unknown {
    this.#fused = fulfilled ? 'fulfilled' : 'rejected';
    this.#outcome = outcome;
    const waiter = this.#waiter;
    if (waiter !== undefined) {
      this.#waiter = undefined;
      if (fulfilled) waiter.resolve(outcome);
      else waiter.reject(outcome);
    }
    if (fulfilled) return onfulfilled ? onfulfilled(outcome) : outcome;
    if (onrejected) return onrejected(outcome);
    throw outcome;
  }

  /** Build the driver query on `conn` without running it; a nested captured query becomes a fragment built on `conn`. */
  build(conn: DriverSql): DriverQuery {
    const template = this.template;
    let query: DriverQuery;
    switch (template.kind) {
      case 'template': {
        let values = template.values;
        for (let i = 0; i < values.length; i++) {
          const value = values[i];
          if (value instanceof CapturedQuery || value instanceof Selection) {
            // Two selections that give one row field fail here, unsent.
            this.#selections = selectionPlan(values);
            if (this.#selections !== undefined && this.#mode === 'driver') {
              throw new Error("database: driverRows() does not read selections; read the query's rows, or drop them");
            }
            values = values.map((each) =>
              each instanceof CapturedQuery
                ? each.build(conn)
                : each instanceof Selection
                  ? (conn.unsafe(each.text) as unknown)
                  : each,
            );
            break;
          }
        }
        query = templateCall(conn, template.strings, values);
        break;
      }
      case 'unsafe':
        query = conn.unsafe(template.text, template.parameters ? [...template.parameters] : undefined) as never;
        break;
      case 'file':
        query = conn.file(template.path, template.parameters ? [...template.parameters] : undefined) as never;
        break;
    }
    if (this.#mode === 'values') query = query.values();
    if (this.#mode === 'raw') query = query.raw();
    if (this.#simple) query = query.simple();
    return query;
  }

  /**
   * Run this query on `conn` and settle with its result: rows camelCased for
   * a row query, a server error normalized. The driver query is built and
   * executed synchronously, so a statement the caller executed on `conn`
   * just before runs first. A `member` goes back before the query settles,
   * whatever its outcome; a release that throws settles it with what it threw.
   *
   * Run within the first `then` of this query, the driver query continues
   * with that call's callbacks: the promise that call returns, one promise
   * and one job fewer than a promise of the result continued by them.
   *
   * A cancel of the query reads `gate`, the cancel gate of the pool member
   * `conn` belongs to: by default the one of `member`'s session.
   *
   * In a sampled trace, the query records its span, the child of the active
   * one, with the attributes `target` gives (see database-tracing.ts).
   */
  runOn(
    conn: DriverSql,
    debug = false,
    member?: Releasable,
    target?: DatabaseSpanTarget,
    gate: CancelGate | undefined = member?.session?.cancelGate,
  ): Promise<unknown> {
    if (this.#cancelled) {
      return releasedRejection(member, queryCancelledError());
    }
    if (debug) logStatement(this.template);
    const span = startQuerySpan(target, () => statementText(this.template));
    let query: DriverQuery;
    try {
      query = this.build(conn);
      this.#driver = query;
      this.#gate = gate;
      query.execute();
    } catch (error) {
      const reason = normalizeError(error);
      span?.fail(reason);
      return releasedRejection(member, reason);
    }
    const mode = this.#mode;
    const template = this.template;
    const statement = template.kind === 'template' ? template.strings : undefined;
    const fused = offered === this;
    const onfulfilled = offeredFulfilled;
    const onrejected = offeredRejected;
    if (fused) {
      offered = undefined;
      this.#fused = 'pending';
    }
    // The driver query is a promise: continuing it directly skips the job a
    // Promise.resolve of a thenable adds. The member goes back in the same
    // step that reads the result: no promise of its own.
    return (query as unknown as Promise<unknown>).then(
      (result) => {
        span?.end(result);
        let value: unknown;
        try {
          member?.release();
          value = queryResult(result, mode, statement);
          if (this.#selections !== undefined && mode === 'rows') value = readSelectedRows(this.#selections, value);
        } catch (error) {
          if (!fused) throw error;
          return this.#settle(false, error, onfulfilled, onrejected);
        }
        return fused ? this.#settle(true, value, onfulfilled, onrejected) : value;
      },
      (error) => {
        let reason: unknown;
        try {
          // A query the driver dropped unanswered may still run on the
          // connection: its member never serves another statement.
          member?.release(isDriverCancel(error));
          reason = normalizeError(error);
        } catch (releaseError) {
          reason = releaseError;
        }
        span?.fail(reason);
        if (!fused) throw reason;
        return this.#settle(false, reason, onfulfilled, onrejected);
      },
    );
  }
}

/** A driver result as a query of `mode` settles with it: see {@link CapturedQuery.runOn}. */
function queryResult(result: unknown, mode: Mode, statement: object | undefined): unknown {
  if (mode === 'raw' || mode === 'driver') return result;
  if (mode !== 'tracked') return clientResult(result, mode === 'rows', statement);
  if (typeof result === 'object' && result !== null) driverResults.add(result);
  return result;
}

/** What {@link CapturedQuery.runOn} gives back once its query settled: the pool member it ran on. */
export interface Releasable {
  /** Gives the member back; with `discard`, its connection may still run a statement, and it retires. */
  release(discard?: boolean): void;
  /** The member's session, whose cancel gate a cancel of the query reads. */
  readonly session?: { readonly cancelGate?: CancelGate };
}

/**
 * Gives `member` back and rejects with `error`. A release that throws
 * rejects with what it threw, as a release after the query does.
 */
function releasedRejection(member: Releasable | undefined, error: unknown): Promise<never> {
  try {
    member?.release();
  } catch (releaseError) {
    return Promise.reject(releaseError);
  }
  return Promise.reject(error);
}

/** What a client is made of: where its queries run, and the members that do not run a query. */
export interface ClientParts {
  /** The driver pool: builders, JSON and array parameters, `LISTEN`. */
  readonly pool: DriverSql;
  /** Runs a query this client built. */
  readonly dispatch: Dispatch;
  readonly reserve: () => Promise<ReservedSqlClient>;
  readonly begin: (options: string | undefined, fn: (sql: TransactionSqlClient) => unknown) => Promise<unknown>;
  readonly end: (options?: { timeout?: number }) => Promise<void>;
  /** Members a reserved or transaction client adds. */
  readonly extra?: Readonly<Record<string, unknown>>;
}

/** Build a {@link SqlClient} from its parts. */
export function createSqlClient<C extends SqlClient = SqlClient>(parts: ClientParts): C {
  const capture = (template: QueryTemplate): CapturedQuery => new CapturedQuery(parts.dispatch, template);
  const client = (first: unknown, ...rest: unknown[]): unknown =>
    isTemplateStringsArray(first)
      ? capture({ kind: 'template', strings: first, values: rest })
      : buildFragment(parts.pool, first, rest);
  const members: Record<PropertyKey, unknown> = {
    unsafe: (text: string, parameters?: readonly unknown[]) => capture({ kind: 'unsafe', text, parameters }),
    file: (path: string, parameters?: readonly unknown[]) => capture({ kind: 'file', path, parameters }),
    json: (value: unknown) => (parts.pool as unknown as { json(value: unknown): SqlFragment }).json(value),
    array: (values: readonly unknown[], type?: string | number) =>
      (parts.pool as unknown as { array(values: unknown[], type?: unknown): SqlFragment }).array([...values], type),
    columns: selectColumns,
    nested: selectNested,
    alias: selectAlias,
    notify: async (channel: string, payload: string): Promise<void> => {
      await capture({ kind: 'unsafe', text: NOTIFY_SQL, parameters: [channel, `${payload}`] });
    },
    listen: async (
      channel: string,
      onnotify: (payload: string) => void,
      onlisten?: () => void,
    ): Promise<SqlListener> => {
      try {
        return await parts.pool.listen(channel, onnotify, onlisten);
      } catch (error) {
        throw normalizeError(error);
      }
    },
    reserve: () => parts.reserve(),
    begin: (first: unknown, second?: unknown) =>
      typeof first === 'function'
        ? parts.begin(undefined, first as (sql: TransactionSqlClient) => unknown)
        : parts.begin(first as string, second as (sql: TransactionSqlClient) => unknown),
    end: (options?: { timeout?: number }) => parts.end(options),
    close: (options?: { timeout?: number }) => parts.end(options),
    [DISPATCH]: parts.dispatch,
    ...parts.extra,
  };
  return Object.assign(client, members) as unknown as C;
}

/**
 * Run a transaction callback with its client: an array of queries the
 * callback returns settles to their results, as the driver does.
 */
async function runCallback(fn: (sql: TransactionSqlClient) => unknown, client: TransactionSqlClient): Promise<unknown> {
  const result = await fn(client);
  return Array.isArray(result) ? Promise.all(result) : result;
}

/** What a client over one pinned driver connection needs besides the connection. */
export interface PinnedOptions {
  /** The driver pool the connection belongs to. */
  readonly pool: DriverSql;
  /** Reserves another connection, with the same setup as this one. */
  readonly reserve: () => Promise<ReservedSqlClient>;
  /** Log each statement, values redacted. */
  readonly debug: boolean;
  /** What the spans of its queries and transactions record of the database. */
  readonly target?: DatabaseSpanTarget;
}

/**
 * Begin a transaction on `conn` and run `fn` with its client; driver errors
 * normalized. In a sampled trace, the transaction records its span, the
 * parent of the spans of the queries its client runs. `fn` itself runs in
 * the caller's context: what it writes there, such as a cookie or a
 * session, stays after the transaction.
 */
export async function beginOn(
  conn: DriverSql,
  options: string | undefined,
  fn: (sql: TransactionSqlClient) => unknown,
  pinned: PinnedOptions,
  setup?: (tx: DriverSql) => Promise<unknown>,
  connection?: Releasable,
): Promise<unknown> {
  const span = startTransactionSpan(pinned.target);
  const around = span ? <T>(dispatch: () => T): T => span.run(dispatch) : undefined;
  const run = async (tx: DriverSql) => {
    await setup?.(tx);
    return runCallback(fn, transactionClient(tx, pinned, around, connection));
  };
  try {
    const result = await (options === undefined ? conn.begin(run as never) : conn.begin(options, run as never));
    span?.end('commit');
    return result;
  } catch (error) {
    const reason = normalizeError(error);
    span?.end('rollback', databaseErrorType(reason));
    throw reason;
  }
}

/** Runs a dispatch, such as under the span of a transaction. */
type Around = <T>(dispatch: () => T) => T;

/**
 * The parts of a client over the one connection `conn`. A query on it tells
 * `connection`, the reservation `conn` runs on, when the driver gave it up
 * unanswered: `connection.release(true)` only marks it, and the reservation
 * retires its member once released.
 */
function pinnedParts(
  conn: DriverSql,
  pinned: PinnedOptions,
  extra: Record<string, unknown>,
  around?: Around,
  connection?: Releasable,
): ClientParts {
  const dispatch = (query: CapturedQuery): Promise<unknown> =>
    query.runOn(conn, pinned.debug, connection, pinned.target);
  return {
    pool: pinned.pool,
    dispatch: around ? (query) => around(() => dispatch(query)) : dispatch,
    reserve: pinned.reserve,
    begin: (options, fn) => beginOn(conn, options, fn, pinned, undefined, connection),
    end: async () => {},
    extra: { ...extra, [SPAN_TARGET]: pinned.target },
  };
}

/**
 * A client whose queries all run on the reserved connection `conn`, in order.
 * A statement the driver gave up on unanswered may still run on it: its
 * release then discards the connection, `conn.release(true)`.
 */
export function reservedClient(
  conn: DriverSql & { release(discard?: boolean): void },
  pinned: PinnedOptions,
): ReservedSqlClient {
  let released = false;
  let discard = false;
  const connection: Releasable = {
    release: (dropped) => {
      if (dropped) discard = true;
    },
  };
  return createSqlClient<ReservedSqlClient>(
    pinnedParts(
      conn,
      pinned,
      {
        release: () => {
          if (!released) {
            released = true;
            conn.release(discard);
          }
        },
      },
      undefined,
      connection,
    ),
  );
}

/**
 * A client whose queries all run in the transaction (or savepoint) `tx`,
 * each dispatch through `around` when given.
 */
export function transactionClient(
  tx: DriverSql,
  pinned: PinnedOptions,
  around?: Around,
  connection?: Releasable,
): TransactionSqlClient {
  const savepoint = (first: unknown, second?: unknown): Promise<unknown> => {
    const fn = (typeof first === 'function' ? first : second) as (sql: TransactionSqlClient) => unknown;
    const run = (sp: DriverSql) => runCallback(fn, transactionClient(sp, pinned, around, connection));
    const driver = tx as unknown as {
      savepoint(nameOrFn: unknown, fn?: unknown): Promise<unknown>;
    };
    const pending = typeof first === 'function' ? driver.savepoint(run) : driver.savepoint(first, run);
    return pending.catch((error: unknown) => {
      throw normalizeError(error);
    });
  };
  return createSqlClient<TransactionSqlClient>(pinnedParts(tx, pinned, { savepoint }, around, connection));
}

/**
 * A client whose queries check `guard` when built and again when dispatched,
 * so a query held across awaits cannot run once the guard fails. Builders
 * check it when called; every other member is the client's own. `around`,
 * when given, runs each dispatch, such as under the span of a transaction.
 */
export function guardClient<C extends SqlClient>(
  client: C,
  guard: () => void,
  around?: <T>(dispatch: () => T) => T,
): C {
  const guardedDispatch =
    (dispatch: Dispatch): Dispatch =>
    (query) => {
      try {
        guard();
      } catch (error) {
        return Promise.reject(error);
      }
      return around ? around(() => dispatch(query)) : dispatch(query);
    };
  const guarded = (result: unknown): unknown => {
    if (!(result instanceof CapturedQuery)) {
      return result;
    }
    return new CapturedQuery(guardedDispatch(result.dispatch), result.template);
  };
  let ownDispatch: Dispatch | undefined;
  return new Proxy(client, {
    apply(target, thisArg, args) {
      guard();
      return guarded(Reflect.apply(target, thisArg, args));
    },
    get(target, property, receiver) {
      const value = Reflect.get(target, property, receiver);
      if (property === DISPATCH && typeof value === 'function') {
        ownDispatch ??= guardedDispatch(value as Dispatch);
        return ownDispatch;
      }
      if ((property === 'unsafe' || property === 'file') && typeof value === 'function') {
        return (...args: unknown[]) => {
          guard();
          return guarded(Reflect.apply(value, target, args));
        };
      }
      return value;
    },
  });
}

/**
 * A client over the driver pool itself, bound to no datasource: each query
 * reserves a pooled connection, runs on it and releases it. The test
 * provider's admin connection uses it; datasources use datasource-client.ts.
 */
export function poolClient(pool: DriverSql, debug = false): SqlClient {
  const pinned: PinnedOptions = {
    pool,
    debug,
    reserve: async (): Promise<ReservedSqlClient> => {
      let reserved: DriverSql & { release(): void };
      try {
        reserved = (await pool.reserve()) as DriverSql & { release(): void };
      } catch (error) {
        throw normalizeError(error);
      }
      return reservedClient(reserved, pinned);
    },
  };
  return createSqlClient({
    pool,
    dispatch: async (query) => {
      if (query.cancelled) {
        throw queryCancelledError();
      }
      let reserved: DriverSql & { release(discard?: boolean): void };
      try {
        reserved = (await pool.reserve()) as DriverSql & { release(discard?: boolean): void };
      } catch (error) {
        throw normalizeError(error);
      }
      let discard = false;
      try {
        return await query.runOn(reserved, debug);
      } catch (error) {
        // A query the driver dropped unanswered may still run on the connection.
        discard = isDriverCancel(error);
        throw error;
      } finally {
        reserved.release(discard);
      }
    },
    reserve: pinned.reserve,
    begin: (mode, fn) => beginOn(pool, mode, fn, pinned),
    end: (options) => pool.end(options),
  });
}
