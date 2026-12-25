/**
 * Putnami-owned SQL client surface.
 *
 * `database()`, `Repository.conn()`, `useTxConnection()` and `reserve()` hand
 * out a {@link SqlClient}, never the driver's own object (requirement
 * the-sql-client-is-putnami-owned of specs/relational-persistence.json). The
 * client runs on `Bun.SQL`: a query it builds captures its template and runs
 * only when awaited or executed, on the connection the client chooses. The
 * high-level API (`Table`, `Repository`, `runInTransaction`, migrations, session
 * store) never exposed the driver in the first place.
 */

import type { InferPrimitive, SchemaPrimitive } from '@putnami/runtime';
import type { InferTable, TableDefinition } from './table';

/** A single result row, keyed by column name in camelCase. */
// biome-ignore lint/suspicious/noExplicitAny: a row's column values are untyped
export type SqlRow = Record<string, any>;

/**
 * A settled query result: the rows plus the result metadata the server
 * reported.
 */
// biome-ignore lint/suspicious/noExplicitAny: mirrors the row-tuple bound of the query
export type SqlResult<T extends readonly any[] = SqlRow[]> = T & {
  /** Rows the statement returned or affected, as the server reported it. */
  readonly count: number;
  /** The SQL command tag, such as `SELECT` or `INSERT`. */
  readonly command: string;
};

/**
 * What a builder makes: an identifier, a row list, an `IN` list, a JSON or
 * array parameter. It is meaningful only as a value of a query's template.
 */
export type SqlFragment = object;

/** The type of the row a selection contributes; it exists only for the compiler. */
declare const SELECTED_ROW: unique symbol;

/**
 * A selection built by `sql.columns`, `sql.nested` or `sql.alias`: a fragment
 * that writes a column list and types and decodes the columns it selects. A
 * row query whose template holds selections reads them as their tables read
 * their entities, and types its rows as the intersection of what they select.
 */
export interface SqlSelection<R extends object = object> {
  /** Never set: it brands the selection with its row type for the compiler. */
  readonly [SELECTED_ROW]: R;
}

/** Flatten an intersection to a clean object type. */
type Flatten<T> = { [K in keyof T]: T[K] } & {};

/** The row of a template whose values are `P`: what its selections select, or {@link SqlRow} without one. */
export type SelectedRow<P extends readonly unknown[], Row = unknown, Hit = false> = P extends readonly [
  infer Head,
  ...infer Rest,
]
  ? Head extends SqlSelection<infer R>
    ? SelectedRow<Rest, Row & R, true>
    : SelectedRow<Rest, Row, Hit>
  : Hit extends true
    ? Flatten<Row>
    : SqlRow;

/** Whether the values `P` of a template hold a selection. */
type HoldsSelection<P extends readonly unknown[]> = P extends readonly [infer Head, ...infer Rest]
  ? Head extends SqlSelection
    ? true
    : HoldsSelection<Rest>
  : false;

/**
 * The values of a template typed by its selections: `P` itself when it holds
 * one, else `never`, so that a template with no selection takes the untyped
 * signature, whose row type is {@link SqlRow} or the one given.
 */
export type SelectionValues<P extends readonly unknown[]> = HoldsSelection<P> extends true ? P : never;

/** The properties of a table a selection names: all of them by default. */
type TableProperty<T extends TableDefinition> = keyof InferTable<T> & string;

/** The rest of a column name after its first character: `toCamel` of `postgres/sql-query.ts`, for the compiler. */
type CamelTail<S extends string> = S extends `${infer Word}_${infer Rest}`
  ? Rest extends `${infer Letter}${infer Tail}`
    ? `${Word}${Uppercase<Letter>}${CamelTail<Tail>}`
    : Word
  : S;

/** The key a row query gives a column: `created_at` is `createdAt`. */
type ClientKey<S extends string> = string extends S
  ? S
  : S extends `${infer First}${infer Rest}`
    ? `${First}${CamelTail<Rest>}`
    : S;

/** A row typed by its column names, as a row query hands it out: with camelCase keys. An `any` row stays `any`. */
export type ClientRow<Row> = 0 extends 1 & Row
  ? Row
  : { [K in keyof Row as K extends string ? ClientKey<K> : K]: Row[K] };

/** The rows a query typed by `T`, an array or a tuple, settles with: {@link ClientRow} of each. */
// biome-ignore lint/suspicious/noExplicitAny: mirrors the row-tuple bound of the query
export type ClientRows<T extends readonly any[]> = { -readonly [I in keyof T]: ClientRow<T[I]> };

/**
 * A pending tagged-template query. It runs when first awaited or executed;
 * it can be cancelled (see {@link import('./abort').abortableQuery}) and used
 * as a fragment of a larger query, where it runs on that query's connection.
 *
 * `T` types the rows it settles with, and `Columns` the ones
 * {@link driverRows} answers, which keep the column names of the statement.
 */
// biome-ignore lint/suspicious/noExplicitAny: mirrors the row-tuple bound of the query
export interface SqlQuery<T extends readonly any[] = SqlRow[], Columns extends readonly any[] = T>
  extends PromiseLike<SqlResult<T>> {
  catch<R = never>(onrejected?: ((reason: unknown) => R | PromiseLike<R>) | null): Promise<SqlResult<T> | R>;
  finally(onfinally?: (() => void) | null): Promise<SqlResult<T>>;
  /** Return each row as an array of column values, in column order, untransformed. */
  // biome-ignore lint/suspicious/noExplicitAny: a row's column values are untyped
  values(): SqlQuery<any[][]>;
  /** Return each row as an array of the raw column bytes, untransformed. */
  // biome-ignore lint/suspicious/noExplicitAny: a row's column values are untyped
  raw(): SqlQuery<any[][]>;
  /**
   * Settle with the driver's result as it is: the rows keep the column names
   * the statement returns, with no camelCase copy and no check of each value;
   * integer and float arrays stay typed arrays; `count` and `command` are the
   * driver's. Name each column as you want to read it (`created_at AS
   * "createdAt"`), or map the rows once yourself.
   */
  driverRows(): SqlQuery<Columns>;
  /** Send the statement over the simple protocol, which runs several statements and takes no parameter. */
  simple(): SqlQuery<T, Columns>;
  /** Start the query now instead of on its first await. */
  execute(): SqlQuery<T, Columns>;
  /**
   * Cancel the query: one not dispatched yet never runs and rejects with
   * SQLSTATE `57014`; a running one is cancelled at the protocol level.
   */
  cancel(): void;
}

/** A `LISTEN` registration; see {@link SqlClient.listen}. */
export interface SqlListener {
  /** Stop receiving the channel's notifications. */
  unlisten(): Promise<void>;
}

/** The settled value of a transaction callback: an array of queries settles to their results. */
export type SqlTransactionResult<T> = T extends readonly unknown[]
  ? { -readonly [K in keyof T]: Awaited<T[K]> }
  : Awaited<T>;

/**
 * The SQL client the public API hands out. Call it as a template tag
 * (`sql`SELECT 1``), or use `sql.unsafe(...)` for dynamic SQL.
 *
 * Called with a value instead of a template, it builds a fragment:
 * `sql('createdAt')` is the identifier `"created_at"`, `sql(row, ...columns)`
 * and `sql(rows, ...columns)` the column list and values of an `INSERT` (or
 * the assignments of an `UPDATE`), `sql([1, 2])` an `IN` list.
 *
 * A row type names the columns, in either case: the rows are typed with the
 * camelCase keys they come back with, so reading a `snake_case` one fails the
 * type check.
 */
export interface SqlClient {
  <P extends readonly unknown[]>(
    strings: TemplateStringsArray,
    ...parameters: SelectionValues<P>
  ): SqlQuery<SelectedRow<P>[]>;
  // biome-ignore lint/suspicious/noExplicitAny: mirrors the row-tuple bound of the query
  <T extends readonly any[] = SqlRow[]>(
    strings: TemplateStringsArray,
    ...parameters: readonly unknown[]
  ): SqlQuery<ClientRows<T>, T>;
  (identifierOrList: string | readonly unknown[]): SqlFragment;
  (rows: object | readonly object[], ...columns: readonly (string | readonly string[])[]): SqlFragment;
  /** A statement given as text, with `$1`-style parameters. Without parameters it may hold several statements. */
  // biome-ignore lint/suspicious/noExplicitAny: mirrors the row-tuple bound of the query
  unsafe<T extends readonly any[] = SqlRow[]>(
    query: string,
    parameters?: readonly unknown[],
  ): SqlQuery<ClientRows<T>, T>;
  /** A statement read from a file, with `$1`-style parameters. */
  // biome-ignore lint/suspicious/noExplicitAny: mirrors the row-tuple bound of the query
  file<T extends readonly any[] = SqlRow[]>(path: string, parameters?: readonly unknown[]): SqlQuery<ClientRows<T>, T>;
  /**
   * The columns of `table` under the query's alias `alias` (`"a"."created_at"
   * AS "createdAt"`), all of them or the `properties` named, read as the table
   * reads its entities: dates as ISO strings, `fromDatabase` converters applied.
   */
  columns<T extends TableDefinition, K extends TableProperty<T> = TableProperty<T>>(
    table: T,
    alias: string,
    properties?: readonly K[],
  ): SqlSelection<Pick<InferTable<T>, K>>;
  /**
   * The columns of `table` under `alias`, read as {@link columns} reads them
   * into one object, the row's `name` field: a joined row in the same query.
   * With `optional`, for a `LEFT JOIN`, the field is `null` when the joined
   * row is absent: its first key is NULL (every selected column, for a table
   * with no key).
   */
  nested<
    N extends string,
    T extends TableDefinition,
    K extends TableProperty<T> = TableProperty<T>,
    O extends boolean = false,
  >(
    name: N,
    table: T,
    alias: string,
    properties?: readonly K[],
    options?: { readonly optional?: O },
  ): SqlSelection<{ [F in N]: Flatten<Pick<InferTable<T>, K>> | (O extends true ? null : never) }>;
  /**
   * The name of a computed column (`count(*) AS ${sql.alias('total', Int)}`),
   * typed and read as a table column of `type` is.
   */
  alias<N extends string, P extends SchemaPrimitive>(name: N, type: P): SqlSelection<{ [F in N]: InferPrimitive<P> }>;
  /** A parameter sent as JSON, whatever its JavaScript type. */
  json(value: unknown): SqlFragment;
  /** A parameter sent as a PostgreSQL array of the given element type. */
  array(values: readonly unknown[], type?: string | number): SqlFragment;
  /** `NOTIFY` a channel through `pg_notify`. */
  notify(channel: string, payload: string): Promise<void>;
  /** `LISTEN` on a channel, on a connection the pool dedicates to notifications. */
  listen(channel: string, onnotify: (payload: string) => void, onlisten?: () => void): Promise<SqlListener>;
  /** Reserve one connection for exclusive use; `release()` it when done. */
  reserve(): Promise<ReservedSqlClient>;
  /** Run `fn` in a transaction on one connection: it commits when `fn` settles, and rolls back when it throws. */
  begin<T>(fn: (sql: TransactionSqlClient) => T | Promise<T>): Promise<SqlTransactionResult<T>>;
  begin<T>(options: string, fn: (sql: TransactionSqlClient) => T | Promise<T>): Promise<SqlTransactionResult<T>>;
  /** Close this client; see `closeDatabase()`. */
  end(options?: { timeout?: number }): Promise<void>;
  /** Alias of {@link end}. */
  close(options?: { timeout?: number }): Promise<void>;
}

/**
 * A connection reserved out of the pool for exclusive use. The transaction
 * machinery holds one per enrolled datasource between `BEGIN` and
 * `COMMIT`/`ROLLBACK`; callers must `release()` it when done.
 */
export interface ReservedSqlClient extends SqlClient {
  release(): void;
}

/** The client a transaction callback receives. */
export interface TransactionSqlClient extends SqlClient {
  /** Run `fn` inside a savepoint of the transaction. */
  savepoint<T>(fn: (sql: TransactionSqlClient) => T | Promise<T>): Promise<SqlTransactionResult<T>>;
  savepoint<T>(name: string, fn: (sql: TransactionSqlClient) => T | Promise<T>): Promise<SqlTransactionResult<T>>;
}
