import type { InferConfig } from '@putnami/runtime';
import {
  type AbortContext,
  AbortableStatement,
  abortableQueryIn,
  abortableRun,
  currentContext,
  throwIfAbortedIn,
} from '../abort';
import { effectiveConfig } from '../datasource-config';
import { classifyOutcome, RepositoryError, RepositoryErrorCode } from '../errors';
import { assertSafeIdentifier, type EntityHelper, entityHelper, quoteIdentifier } from '../metadata';
import { type QueryMetrics, recordQuery, recordQueryError, recordSlowQuery, type SqlOperation } from '../observability';
import { recordStatement } from '../observability/statement-record';
import { DEFAULT_MAX_ROW_LIMIT, type PostgresConfig } from '../postgres/config';
import { asDriverRows, CapturedQuery, isDriverResult, runNowOf } from '../postgres/sql-query';
import { resolveDatasourceName } from '../primary-datasource';
import type { SqlClient, SqlQuery, SqlRow } from '../sql-client';
import type { TableDefinition } from '../table';
import type { InferTable } from '../table/table-inference';
import { poolClientNow, txConnectionIn } from '../transaction';
import { Outcome } from '../transaction-outcome';
import { driverEntity } from './driver-entity';
import { repositorySql } from './repository-sql';
import { compiledCount, compiledFind } from './find-statement';
import type { QueryFilters } from './query-builder';
import { buildWhere, buildWhereFromColumnNames } from './repository-where';
import { hasSaveKey, type SaveShape, saveShape, saveTemplate } from './save-statement';

/**
 * Throws when a find read more rows than `maxRowLimit`. Its statement asks for
 * one row past that ceiling when the caller asked for more than the ceiling,
 * or for every row: the extra row says that the result would be cut.
 */
function assertWhole(read: number, maxRowLimit: number, table: string): void {
  if (read <= maxRowLimit) return;
  throw new RepositoryError(
    `find() on "${table}" matches more than ${maxRowLimit} rows, the datasource's maxRowLimit: ` +
      'read them in pages, with a limit and an orderBy on the key, or raise maxRowLimit',
    RepositoryErrorCode.TooManyRows,
  );
}

/** The row count of a find's result. */
const countOf = (entities: readonly unknown[]): number => entities.length;

/** The options of a find. */
type FindOptions = { limit?: number; offset?: number; orderBy?: string };

/** The options of the find of `findOne`: one object for every call, which no one changes. */
const FIND_ONE: FindOptions = Object.freeze({ limit: 1 });

/** A find's entities, as they are. */
const entitiesOf = <E>(entities: E[]): E[] => entities;

/**
 * The first entity of a find's result. A find that picks it reads its one
 * row into its entity, with no array of entities (see `FindStatement.read`).
 */
const firstOf = <E>(entities: readonly E[]): E | undefined => entities[0];

/** The row count of a find of one entity: one row, or none. */
const oneOrNone = (entity: unknown): number => (entity === undefined ? 0 : 1);

/** The row count of a save: the one row it wrote. */
const one = (): number => 1;

/** Whether `record` holds a property of its own: `Object.keys(record).length > 0`, with no array. */
function holdsOwnProperty(record: Record<string, unknown>): boolean {
  for (const key in record) {
    if (Object.hasOwn(record, key)) return true;
  }
  return false;
}

/** The row count recorded for a count: the total it read. */
const identity = (total: number): number => total;

/** Inferred entity type alias for a given TableDefinition */
type Entity<T extends TableDefinition> = InferTable<T>;

/**
 * RotateSpec describes an atomic predecessor→successor rotation for
 * {@link Repository.rotateRow}: the predecessor row to revoke (a compare-and-set
 * on `stateColumn`) and the successor row to insert once the revoke applies. It
 * mirrors the Go adapter's `RotateSpec` (`go/framework/database/cas.go`).
 */
export interface RotateSpec {
  /** Identifies the predecessor row (`keyColumn = predecessorKey`). */
  keyColumn: string;
  predecessorKey: unknown;
  /**
   * The predecessor column transitioned `expected` → `revoked` to retire it. The
   * revoke only applies while it currently equals `expected`, so a concurrent
   * rotation that already revoked it is reported as a conflict rather than
   * double-applied.
   */
  stateColumn: string;
  expected: unknown;
  revoked: unknown;
  /**
   * When set, confines the predecessor match to rows whose `scopeColumn` equals
   * `scopeValue`, such as a tenant column. A predecessor outside the scope is
   * reported as `NotFound`: it is not revoked, no successor is inserted, and the
   * outcome does not reveal that the key exists in another scope. The successor
   * row is not filtered: list the scope column among `successorColumns` to place
   * it in the scope.
   */
  scopeColumn?: string;
  scopeValue?: unknown;
  /**
   * The row inserted into the same table once the predecessor is revoked.
   * `successorColumns` and `successorValues` must be equal length.
   */
  successorColumns: string[];
  successorValues: unknown[];
}

/**
 * A statement of a Repository operation sent at once (see `Repository.findNow`),
 * and what the operation makes of it, in one object: the driver's result read
 * into the operation's result, the operation recorded, as `observe` records
 * it; a failure recorded as the operation's error. It is its own
 * {@link QueryMetrics} record: the operation builds no other object to be
 * recorded.
 */
abstract class RecordedStatement<R> extends AbortableStatement<R> implements QueryMetrics {
  duration = 0;
  rowCount: number | undefined = undefined;

  constructor(
    readonly operation: SqlOperation,
    private readonly start: number,
    readonly table: string,
    readonly datasource: string | undefined,
    private readonly slowQueryThresholdMs: number,
    private readonly context: AbortContext | undefined,
  ) {
    super();
  }

  /** Records the operation that read `rowCount` rows. */
  protected recorded(rowCount: number): void {
    this.rowCount = rowCount;
    recordStatement(this, this.start, this.slowQueryThresholdMs, this.context);
  }

  failed(error: unknown): void {
    recordQueryError(this.operation, this.table, performance.now() - this.start, error, this.datasource, this.context);
  }
}

/** The statement of a find sent at once: the driver's rows read into entities, and its result picked. */
class FindStatement<T extends TableDefinition, R> extends RecordedStatement<R> {
  constructor(
    private readonly helper: EntityHelper<T>,
    start: number,
    table: string,
    datasource: string | undefined,
    slowQueryThresholdMs: number,
    private readonly pick: (entities: Entity<T>[]) => R,
    private readonly maxRowLimit: number,
    context: AbortContext | undefined,
  ) {
    super('find', start, table, datasource, slowQueryThresholdMs, context);
  }

  read(result: unknown): R {
    // A compiled find's rows hold the columns it selects: read in place by the reader of their shape.
    if (this.pick === firstOf) {
      // The find of findOne: its one row read into its entity, with no array.
      const entity = this.helper.selectedEntity<Entity<T>>(result);
      this.recorded(entity === undefined ? 0 : 1);
      return entity as R;
    }
    assertWhole((result as ArrayLike<unknown>).length, this.maxRowLimit, this.table);
    const entities = this.helper.selectedEntities<Entity<T>>(result);
    this.recorded(entities.length);
    return this.pick(entities);
  }
}

/** The statement of a count sent at once: the driver's row read into its total, recorded as its row count. */
class CountStatement extends RecordedStatement<number> {
  read(result: unknown): number {
    const rows = result as ArrayLike<Record<string, unknown> | undefined>;
    const total = Number(rows[0]?.['total'] ?? 0);
    this.recorded(total);
    return total;
  }
}

/**
 * The statement of a save sent at once: the driver's row read into the saved
 * entity, recorded as the one row it wrote. Every failure, the driver's, the
 * abort's or a statement that returned no row, rejects as the
 * `RepositoryError` the save on a connection rejects with, and is recorded as
 * that error.
 */
class SaveStatement<T extends TableDefinition> extends RecordedStatement<Entity<T>> {
  constructor(
    private readonly helper: EntityHelper<T>,
    start: number,
    table: string,
    datasource: string | undefined,
    slowQueryThresholdMs: number,
    context: AbortContext | undefined,
  ) {
    super('save', start, table, datasource, slowQueryThresholdMs, context);
  }

  read(result: unknown): Entity<T> {
    const saved = driverEntity<T, Entity<T>>(this.helper, result);
    if (saved === undefined) {
      throw new RepositoryError('Insert/Update failed: no row returned', 'SAVE_FAILED');
    }
    this.recorded(1);
    return saved;
  }

  override failed(error: unknown): void {
    const failure = RepositoryError.fromDatabaseError('Failed to save entity', error);
    super.failed(failure);
    throw failure;
  }
}

/**
 * Base repository class for database operations.
 * Parameterized by a TableDefinition — the entity type is inferred.
 */
export class Repository<T extends TableDefinition> {
  protected helper: EntityHelper<T>;
  private _slowQueryThresholdMs: number | undefined;
  private _maxRowLimit: number | undefined;
  private _sql: SqlClient | undefined;

  constructor(private tableDef: T) {
    this.helper = entityHelper(this.tableDef);
  }

  /** Lazily resolve and cache the slow query threshold — avoids a DI lookup on every query. */
  private get slowQueryThresholdMs(): number {
    if (this._slowQueryThresholdMs === undefined) this.tune();
    return this._slowQueryThresholdMs as number;
  }

  /** Lazily resolve and cache the most rows a `find()` returns. */
  private get maxRowLimit(): number {
    if (this._maxRowLimit === undefined) this.tune();
    return this._maxRowLimit as number;
  }

  /**
   * Resolves and caches the tuning this Repository reads of its datasource's
   * configuration, both values from one resolution: a Repository built per
   * request resolves its datasource's configuration once for them, not once
   * for each. A configuration that does not resolve leaves both at their
   * defaults.
   */
  private tune(): void {
    let conf: InferConfig<typeof PostgresConfig>;
    try {
      conf = this.useConfig();
    } catch {
      this._slowQueryThresholdMs ??= 0;
      this._maxRowLimit ??= DEFAULT_MAX_ROW_LIMIT;
      return;
    }
    this._slowQueryThresholdMs ??= conf.slowQueryThresholdMs;
    this._maxRowLimit ??= conf.maxRowLimit > 0 ? conf.maxRowLimit : DEFAULT_MAX_ROW_LIMIT;
  }

  /**
   * The datasource this repository's table targets: its explicit `db` when set,
   * otherwise the workload's declared primary datasource (`sql({ datasource })`),
   * otherwise `undefined` — which resolves to `default` downstream. This is where
   * a `Table()` with no `db` inherits the app's primary datasource, so reads and
   * writes follow the same named datasource as the migrations and health probe.
   */
  private datasourceName(): string | undefined {
    return resolveDatasourceName(this.helper.db);
  }

  conn(mode: 'read' | 'write' = 'write'): Promise<SqlClient> {
    try {
      return txConnectionIn(currentContext(), this.datasourceName(), mode);
    } catch (error) {
      return Promise.reject(error);
    }
  }

  /**
   * The SQL tag of this Repository, for the queries its methods write: it
   * builds a query with no await, and the query runs on the connection
   * {@link conn} answers, chosen when it runs: the request's transaction
   * connection, which its first query opens, or the pool's, at once. A query
   * built in a transaction that ended before it ran fails instead of running
   * outside it. Once the request signal aborted, a query rejects with
   * QueryAbortError unsent.
   *
   * ```ts nocheck
   * const rows = await this.sql`SELECT id FROM ${this.sql('orders')} WHERE total > ${min}`;
   * ```
   */
  get sql(): SqlClient {
    this._sql ??= repositorySql({
      datasource: () => this.datasourceName(),
      clientNow: (context) =>
        this.conn === Repository.prototype.conn ? poolClientNow(this.datasourceName(), context) : undefined,
      client: (context) => this.connIn(context),
    });
    return this._sql;
  }

  /**
   * {@link conn} in `context`, the caller's `tryContext()`: the operations of
   * the Repository read the async context once. A subclass that overrides
   * {@link conn} keeps it: its own connection is used.
   */
  private connIn(context: AbortContext | undefined, mode: 'read' | 'write' = 'write'): Promise<SqlClient> {
    try {
      if (this.conn !== Repository.prototype.conn) return this.conn(mode);
      return txConnectionIn(context, this.datasourceName(), mode);
    } catch (error) {
      return Promise.reject(error);
    }
  }

  /**
   * Get database config
   */
  private useConfig(): InferConfig<typeof PostgresConfig> {
    // The datasource's effective config: a binding or connection URL supplies
    // the connection fields, so the tuning keys of a section that sets only
    // `url` still resolve.
    return effectiveConfig(this.datasourceName()).conf;
  }

  /**
   * Observe a query operation: measure timing, emit telemetry metrics,
   * and produce structured log entries.
   *
   * Replaces the former `executeQuery` profiling wrapper.
   * All repository operations go through this method so that every
   * SQL interaction is visible to the logging and telemetry systems.
   */
  private async observe<R>(
    operation: SqlOperation,
    queryFn: (context: AbortContext | undefined) => Promise<R>,
    rowCount?: (result: R) => number,
  ): Promise<R> {
    // Read once: the abort check, the connection, the cancellation and the query log all read it.
    const context = currentContext();
    throwIfAbortedIn(context);

    // performance.now() rather than Date.now(): the log record carries both
    // durationMs and durationUs (sub-millisecond queries are the norm), and
    // Date.now()'s millisecond granularity would report every fast query as 0µs.
    const start = performance.now();
    const table = this.helper.tableName;
    const datasource = this.datasourceName();

    try {
      const result = await queryFn(context);
      this.recordSuccess(operation, start, table, datasource, result, rowCount, context);
      return result;
    } catch (error) {
      const duration = performance.now() - start;
      recordQueryError(operation, table, duration, error, datasource, context);
      throw error;
    }
  }

  /** Records an operation {@link observe} saw succeed: its metrics, and the slow-query record past the threshold. */
  private recordSuccess<R>(
    operation: SqlOperation,
    start: number,
    table: string,
    datasource: string | undefined,
    result: R,
    rowCount: ((result: R) => number) | undefined,
    context: AbortContext | undefined,
  ): void {
    const duration = performance.now() - start;
    const metrics: QueryMetrics = {
      operation,
      table,
      duration,
      rowCount: rowCount?.(result),
      datasource,
    };
    recordQuery(metrics, context);

    if (this.slowQueryThresholdMs > 0) {
      recordSlowQuery(metrics, this.slowQueryThresholdMs, context);
    }
  }

  /**
   * Whether a row with the primary key of `partials` exists. Only the key
   * properties are read: every other property is ignored, a key property
   * left out is not matched, and one set to `null` matches no row
   * (`key IS NULL`, which a key never is). Without a key property, no query is sent and the
   * answer is `false`. To check a row by other columns, use {@link findOne}.
   */
  async exists(partials: Partial<Entity<T>>): Promise<boolean> {
    const keys = this.helper.extractKeys(partials as Record<string, unknown>);
    const hasKeys = Object.entries(keys).some(([, value]) => value !== undefined && value !== null);
    if (!hasKeys) {
      return false;
    }

    return this.observe(
      'exists',
      async (context) => {
        const sql = await this.connIn(context, 'read');
        const { fragment: where } = buildWhereFromColumnNames(sql, keys);

        const rows = await abortableQueryIn(
          sql`
          SELECT 1
          FROM ${sql(this.helper.tableName)}
          WHERE ${where}
          LIMIT 1
        `,
          context,
        );

        return rows.length > 0;
      },
      (found) => (found ? 1 : 0),
    );
  }

  /**
   * Get an entity by its primary key(s)
   */
  get(keys: Partial<Entity<T>>): Promise<Entity<T> | undefined> {
    return this.findOne(keys);
  }

  /**
   * Save an entity (insert or update).
   * Use `{ strict: true }` to validate all required fields (recommended for inserts).
   */
  save(entity: Partial<Entity<T>>, options?: { strict?: boolean }): Promise<Entity<T>> {
    // What observe('save', …) does, in this frame, with one read of the
    // context. Not an async function: a compiled save on the pool's client
    // settles from the driver's row with no frame of its own (see saveNow);
    // any failure still rejects.
    let record: Record<string, unknown>;
    let context: AbortContext | undefined;
    let start: number;
    let table: string;
    let datasource: string | undefined;
    try {
      record = entity as Record<string, unknown>;
      if (!entity || !holdsOwnProperty(record)) {
        throw new RepositoryError('Cannot save an empty entity', 'EMPTY_ENTITY');
      }
      if (!hasSaveKey(this.helper, record)) {
        throw new RepositoryError('Cannot save an entity without primary key', 'MISSING_PRIMARY_KEY');
      }

      // Validate entity against schema constraints
      const validationErrors = options?.strict
        ? this.helper.validateFullEntity(record)
        : this.helper.validateEntity(record);
      if (validationErrors.length > 0) {
        const messages = validationErrors.map((e) => `${e.field}: ${e.message}`).join('; ');
        throw new RepositoryError(`Validation failed: ${messages}`, 'VALIDATION_ERROR');
      }

      context = currentContext();
      throwIfAbortedIn(context);
      start = performance.now();
      table = this.helper.tableName;
      datasource = this.datasourceName();
    } catch (error) {
      return Promise.reject(error);
    }

    try {
      // Each property's column is resolved and its value converted here,
      // once, in order, whichever path sends the statement.
      const values: unknown[] = [];
      const shape = saveShape(this.helper, record, values);
      const strings = saveTemplate(shape, values);
      return (
        (strings === undefined ? undefined : this.saveNow(strings, values, start, table, datasource, context)) ??
        this.saveOnConnection(shape, values, strings, start, table, datasource, context)
      );
    } catch (error) {
      recordQueryError('save', table, performance.now() - start, error, datasource, context);
      return Promise.reject(error);
    }
  }

  /**
   * A compiled save sent in this turn, as {@link findNow} sends a find: on a
   * member of the pool the datasource's client leases at once, outside a
   * transaction, its driver row read into the saved entity with no frame
   * between them. `undefined` when the save takes
   * {@link saveOnConnection}: a subclass that overrides {@link conn}, in a
   * transaction, a datasource not open yet, no member free or shareable now.
   */
  private saveNow(
    strings: TemplateStringsArray,
    values: readonly unknown[],
    start: number,
    table: string,
    datasource: string | undefined,
    context: AbortContext | undefined,
  ): Promise<Entity<T>> | undefined {
    if (this.conn !== Repository.prototype.conn) {
      return undefined;
    }
    const sql = poolClientNow(datasource, context);
    const run = sql === undefined ? undefined : runNowOf(sql);
    if (run === undefined) {
      return undefined;
    }
    return abortableRun(
      run,
      strings,
      values,
      new SaveStatement(this.helper, start, table, datasource, this.slowQueryThresholdMs, context),
      context,
    );
  }

  /** A save on the connection `conn()` resolves: inside a transaction, its connection. */
  private async saveOnConnection(
    shape: SaveShape,
    values: unknown[],
    strings: TemplateStringsArray | undefined,
    start: number,
    table: string,
    datasource: string | undefined,
    context: AbortContext | undefined,
  ): Promise<Entity<T>> {
    try {
      const sql = await this.connIn(context);
      const query = strings !== undefined ? sql(strings, ...values) : this.composedSaveQuery(sql, shape, values);
      asDriverRows(query);
      let saved: Entity<T>;
      try {
        const rows = await abortableQueryIn(query, context);

        if (rows.length === 0) {
          throw new RepositoryError('Insert/Update failed: no row returned', 'SAVE_FAILED');
        }

        saved = isDriverResult(rows)
          ? (this.helper.driverEntities<Entity<T>>(rows, 1)[0] as Entity<T>)
          : this.helper.toEntity<Entity<T>>(rows[0]);
      } catch (error) {
        throw RepositoryError.fromDatabaseError('Failed to save entity', error);
      }
      this.recordSuccess('save', start, table, datasource, saved, one, context);
      return saved;
    } catch (error) {
      const duration = performance.now() - start;
      recordQueryError('save', table, duration, error, datasource, context);
      throw error;
    }
  }

  /**
   * The statement of a save whose shape has no compiled template (see
   * save-statement.ts), composed from fragments: a value that is a query of
   * the client. Identifiers are asserted safe and written as the client's
   * `sql(...)` helpers write them, values are bound as parameters — no
   * `sql.unsafe`.
   */
  private composedSaveQuery(sql: SqlClient, shape: SaveShape, values: readonly unknown[]): SqlQuery {
    // The insert row keyed by column name, for the client's row builder.
    const row: Record<string, unknown> = {};
    for (let i = 0; i < shape.columns.length; i++) {
      row[shape.columns[i] as string] = values[i];
    }
    const setClause = this.upsertSetClause(sql, shape.updates, shape.keys);
    const conflictTarget = this.identList(sql, shape.keys);

    return sql`
            INSERT INTO ${sql(this.helper.tableName)} ${sql(row, ...shape.columns)}
            ON CONFLICT (${conflictTarget}) DO UPDATE
            SET ${setClause}
            RETURNING *
          `;
  }

  /**
   * Build the `ON CONFLICT ... DO UPDATE SET` clause as a safe fragment.
   * Non-key columns are set from `EXCLUDED`; for key-only entities (nothing to
   * update) it degrades to a no-op self-assignment of the first key column so
   * the upsert still returns the existing row.
   */
  private upsertSetClause(
    sql: SqlClient,
    updateColumns: readonly string[],
    keyColumnNames: readonly string[],
  ): SqlQuery {
    if (updateColumns.length === 0) {
      const keyCol = keyColumnNames[0];
      assertSafeIdentifier(keyCol, 'conflict key column');
      return sql`${sql(keyCol)} = ${sql(this.helper.tableName)}.${sql(keyCol)}`;
    }

    let clause: SqlQuery | undefined;
    for (const col of updateColumns) {
      assertSafeIdentifier(col, 'update column');
      const assignment = sql`${sql(col)} = EXCLUDED.${sql(col)}`;
      clause = clause ? sql`${clause}, ${assignment}` : assignment;
    }
    return clause as SqlQuery;
  }

  /**
   * Build a comma-separated identifier list (e.g. an `ON CONFLICT` target) as a
   * fragment. Each name is emitted via `sql(name)`, which the client renders as
   * a quoted identifier regardless of the surrounding keywords — unlike passing
   * a string array, which the driver would treat as a `VALUES`/insert builder.
   */
  private identList(sql: SqlClient, names: readonly string[]): SqlQuery {
    let list: SqlQuery | undefined;
    for (const name of names) {
      assertSafeIdentifier(name, 'identifier list');
      const ident = sql`${sql(name)}`;
      list = list ? sql`${list}, ${ident}` : ident;
    }
    return (list ?? sql``) as SqlQuery;
  }

  /**
   * Delete an entity by its primary key(s)
   */
  async delete(filters: Partial<Entity<T>>): Promise<{ success: boolean; item?: Entity<T> }> {
    // Restrict to primary-key columns to match the documented "by its primary
    // key(s)" contract, and require at least one — symmetric with deleteMany,
    // which throws on an empty filter rather than silently no-op'ing.
    const keys = this.helper.extractKeys(filters as Record<string, unknown>);
    const hasKeys = Object.entries(keys).some(([, value]) => value !== undefined && value !== null);
    if (!hasKeys) {
      throw new RepositoryError('Cannot delete without a primary key for safety', 'DELETE_WITHOUT_FILTERS');
    }

    return this.observe(
      'delete',
      async (context) => {
        const sql = await this.connIn(context);
        const { fragment: where } = buildWhereFromColumnNames(sql, keys);

        const query = sql`
          DELETE FROM ${sql(this.helper.tableName)}
          WHERE ${where}
          RETURNING *
        `;
        asDriverRows(query);
        const deleted = await abortableQueryIn(query, context);

        if (deleted.length === 0) {
          return { success: false };
        }

        return {
          success: true,
          item: isDriverResult(deleted)
            ? (this.helper.driverEntities<Entity<T>>(deleted, 1)[0] as Entity<T>)
            : this.helper.toEntity<Entity<T>>(deleted[0]),
        };
      },
      (result) => (result.success ? 1 : 0),
    );
  }

  /**
   * Save multiple entities (bulk insert/update).
   * Builds multi-row INSERT ... ON CONFLICT DO UPDATE statements for efficiency.
   * Entities are grouped by their property set (column list) and batched to
   * stay within PostgreSQL's parameter limit (~65 535).
   */
  async saveMany(entities: Partial<Entity<T>>[]): Promise<Entity<T>[]> {
    if (!entities || entities.length === 0) {
      throw new RepositoryError('Cannot save empty array of entities', 'EMPTY_ENTITIES');
    }

    return this.observe(
      'saveMany',
      async (context) => {
        const keyProperties = this.helper.keyProperties;

        // Validate all entities upfront
        for (const entity of entities) {
          if (!entity || Object.keys(entity as Record<string, unknown>).length === 0) {
            throw new RepositoryError('Cannot save an empty entity', 'EMPTY_ENTITY');
          }
          const keys = this.helper.extractKeys(entity as Record<string, unknown>);
          const hasKeys = Object.entries(keys).some(([, v]) => v !== undefined && v !== null);
          if (!hasKeys) {
            throw new RepositoryError('Cannot save an entity without primary key', 'MISSING_PRIMARY_KEY');
          }
          const errors = this.helper.validateEntity(entity as Record<string, unknown>);
          if (errors.length > 0) {
            const messages = errors.map((e) => `${e.field}: ${e.message}`).join('; ');
            throw new RepositoryError(`Validation failed: ${messages}`, 'VALIDATION_ERROR');
          }
        }

        // Group entities by their property key set for consistent column lists
        const groups = new Map<string, { props: string[]; entities: Partial<Entity<T>>[] }>();
        for (const entity of entities) {
          const props = Object.keys(entity as Record<string, unknown>).sort();
          const groupKey = props.join(',');
          let group = groups.get(groupKey);
          if (!group) {
            group = { props, entities: [] };
            groups.set(groupKey, group);
          }
          group.entities.push(entity);
        }

        const sql = await this.connIn(context);
        const results: Entity<T>[] = [];

        for (const { props, entities: groupEntities } of groups.values()) {
          // Build column metadata once per group. Identifiers are asserted safe;
          // The client's `sql(rows, ...columns)` builder emits the column list
          // and parameterized VALUES tuples.
          const columns = props.map((prop) => {
            const columnName = this.helper.columnName(prop);
            assertSafeIdentifier(columnName, 'insert column');
            return { prop, columnName, isKey: keyProperties.has(prop) };
          });

          const insertColumns = columns.map((c) => c.columnName);
          const keyColumnNames = columns.filter((c) => c.isKey).map((c) => c.columnName);
          const updateColumns = columns.filter((c) => !c.isKey).map((c) => c.columnName);
          const setClause = this.upsertSetClause(sql, updateColumns, keyColumnNames);
          const conflictTarget = this.identList(sql, keyColumnNames);

          // Batch to stay within PostgreSQL's ~65 535 parameter limit
          const maxBatchSize = Math.max(1, Math.floor(60_000 / props.length));

          for (let i = 0; i < groupEntities.length; i += maxBatchSize) {
            const batch = groupEntities.slice(i, i + maxBatchSize);

            const rows = batch.map((entity) => {
              const record = entity as Record<string, unknown>;
              const row: Record<string, unknown> = {};
              for (const col of columns) {
                row[col.columnName] = this.helper.toDatabaseValue(col.prop, record[col.prop]);
              }
              return row;
            });

            try {
              const query = sql`
                INSERT INTO ${sql(this.helper.tableName)} ${sql(rows, ...insertColumns)}
                ON CONFLICT (${conflictTarget}) DO UPDATE
                SET ${setClause}
                RETURNING *
              `;
              asDriverRows(query);
              const saved = await abortableQueryIn(query, context);
              if (isDriverResult(saved)) {
                for (const entity of this.helper.driverEntities<Entity<T>>(saved)) {
                  results.push(entity);
                }
              } else {
                for (const row of saved) {
                  results.push(this.helper.toEntity<Entity<T>>(row));
                }
              }
            } catch (error) {
              throw RepositoryError.fromDatabaseError('Failed to save entities', error);
            }
          }
        }

        return results;
      },
      (results) => results.length,
    );
  }

  /**
   * Delete multiple entities matching filters
   */
  async deleteMany(filters: Partial<Entity<T>> | QueryFilters<Entity<T>>): Promise<number> {
    return this.observe(
      'deleteMany',
      async (context) => {
        const sql = await this.connIn(context);
        const { fragment: where, hasConditions } = buildWhere(sql, filters, (prop) => this.helper.columnName(prop));

        if (!hasConditions) {
          throw new RepositoryError('Cannot delete without filters for safety', 'DELETE_WITHOUT_FILTERS');
        }

        const deletedRows = await abortableQueryIn(
          sql`
          DELETE FROM ${sql(this.helper.tableName)}
          WHERE ${where}
          RETURNING *
        `,
          context,
        );

        return Array.isArray(deletedRows) ? deletedRows.length : 0;
      },
      (count) => count,
    );
  }

  /**
   * Find a single entity matching filters
   */
  findOne(filters: Partial<Entity<T>>): Promise<Entity<T> | undefined> {
    // Not an async function: any failure still rejects.
    try {
      if (this.find === BASE_FIND) {
        // The find's own continuation reads the first entity: no promise of its own.
        return this.findAs(filters, FIND_ONE, firstOf);
      }
      // A fresh object: `find` is overridable, and an override may change its options.
      return Promise.resolve(this.find(filters, { limit: 1 })).then(firstOf);
    } catch (error) {
      return Promise.reject(error);
    }
  }

  /**
   * Count entities matching the filters with `SELECT count(*)` — use this
   * alongside paginated `find()` instead of loading every row to measure
   * a total. A count outside a transaction leases its connection in the
   * turn it is called, as a find does.
   */
  count(filters: Partial<Entity<T>> | QueryFilters<Entity<T>> = {} as Partial<Entity<T>>): Promise<number> {
    // What observe('count', …) does, in this frame, with one read of the
    // context. Not an async function: a compiled count on the pool's client
    // settles from the driver's result with no frame of its own; any failure
    // still rejects.
    let context: AbortContext | undefined;
    let start: number;
    let table: string;
    let datasource: string | undefined;
    try {
      context = currentContext();
      throwIfAbortedIn(context);
      start = performance.now();
      table = this.helper.tableName;
      datasource = this.datasourceName();
    } catch (error) {
      return Promise.reject(error);
    }
    try {
      return (
        this.countNow(filters, start, table, datasource, context) ??
        this.countOnConnection(filters, start, table, datasource, context)
      );
    } catch (error) {
      recordQueryError('count', table, performance.now() - start, error, datasource, context);
      return Promise.reject(error);
    }
  }

  /**
   * A compiled count sent in this turn, as {@link findNow} sends a find: on
   * a member of the pool the datasource's client leases at once, outside a
   * transaction. `undefined` when the count takes {@link countOnConnection}.
   */
  private countNow(
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>>,
    start: number,
    table: string,
    datasource: string | undefined,
    context: AbortContext | undefined,
  ): Promise<number> | undefined {
    if (this.conn !== Repository.prototype.conn) {
      return undefined;
    }
    const sql = poolClientNow(datasource, context);
    const run = sql === undefined ? undefined : runNowOf(sql);
    if (run === undefined) {
      return undefined;
    }
    const values: unknown[] = [];
    const strings = compiledCount(this.helper, filters, values);
    if (strings === undefined) {
      return undefined;
    }
    for (let i = 0; i < values.length; i++) {
      if (values[i] instanceof CapturedQuery) return undefined;
    }
    return abortableRun(
      run,
      strings,
      values,
      new CountStatement('count', start, table, datasource, this.slowQueryThresholdMs, context),
      context,
    );
  }

  /** A count on the connection `conn('read')` resolves: inside a transaction, its connection. */
  private async countOnConnection(
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>>,
    start: number,
    table: string,
    datasource: string | undefined,
    context: AbortContext | undefined,
  ): Promise<number> {
    try {
      const sql = await this.connIn(context, 'read');
      const rows = await abortableQueryIn(this.countQuery(sql, filters), context);
      const total = Number(rows[0]?.['total'] ?? 0);
      this.recordSuccess('count', start, table, datasource, total, identity, context);
      return total;
    } catch (error) {
      recordQueryError('count', table, performance.now() - start, error, datasource, context);
      throw error;
    }
  }

  /**
   * The statement of a count: compiled once per filter shape when each filter
   * property is compared to a value (see find-statement.ts), else composed
   * from fragments.
   */
  private countQuery(sql: SqlClient, filters: Partial<Entity<T>> | QueryFilters<Entity<T>>): SqlQuery {
    const values: unknown[] = [];
    const strings = compiledCount(this.helper, filters, values);
    if (strings !== undefined) {
      return sql(strings, ...values);
    }
    const { fragment: where, hasConditions } = buildWhere(sql, filters, (prop) => this.helper.columnName(prop));
    const whereClause: SqlQuery = hasConditions ? sql`WHERE ${where}` : sql``;
    return sql`
          SELECT count(*)::int AS total
          FROM ${sql(this.helper.tableName)}
          ${whereClause}
        `;
  }

  /**
   * Finds every entity matching `filters`, or the first `limit` of them. It
   * returns at most the datasource's `maxRowLimit` rows, 10,000 by default:
   * with no `limit`, or with a larger one, a find that matches more fails with
   * `TOO_MANY_ROWS` instead of returning a part of them. A find outside a transaction leases
   * its connection in the turn it is called, as a count does, while the other
   * operations of the Repository wait a turn for theirs: operations that are not awaited one
   * after another have no order, as before.
   */
  find(
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>> = {} as Partial<Entity<T>>,
    options: FindOptions = {},
  ): Promise<Entity<T>[]> {
    return this.findAs(filters, options, entitiesOf);
  }

  /**
   * The find of {@link find}, settled with what `pick` makes of its entities,
   * in the continuation that reads them: {@link findOne} picks the first.
   */
  private findAs<R>(
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>> = {} as Partial<Entity<T>>,
    options: FindOptions,
    pick: (entities: Entity<T>[]) => R,
  ): Promise<R> {
    // What observe('find', …) does, in this frame: a read is the common call.
    // Not an async function: a compiled find on the pool's client goes from
    // the driver's result to its entities with no frame of its own; any
    // failure still rejects.
    let context: AbortContext | undefined;
    let start: number;
    let table: string;
    let datasource: string | undefined;
    try {
      // Read once: the abort check, the transaction and the statement's cancellation all read it.
      context = currentContext();
      throwIfAbortedIn(context);
      start = performance.now();
      table = this.helper.tableName;
      datasource = this.datasourceName();
    } catch (error) {
      return Promise.reject(error);
    }

    try {
      // No find reads an unbounded result set (memory-exhaustion DoS), whatever
      // limit a request asks for: it stops one row past the ceiling, and that
      // row fails it (see assertWhole).
      const requested = Math.max(0, Math.floor(Number(options.limit ?? 0))) || Number.POSITIVE_INFINITY;
      const limit = Math.min(requested, this.maxRowLimit + 1);
      const offset = Math.max(0, Math.floor(Number(options.offset ?? 0)));
      return (
        this.findNow(filters, limit, offset, options.orderBy, start, table, datasource, context, pick) ??
        this.findOnConnection(filters, limit, offset, options.orderBy, start, table, datasource, context, pick)
      );
    } catch (error) {
      const duration = performance.now() - start;
      recordQueryError('find', table, duration, error, datasource, context);
      return Promise.reject(error);
    }
  }

  /**
   * A find on the connection `conn('read')` resolves: inside a transaction,
   * its connection; the statement compiled or composed. A query of the
   * package's clients hands out the driver's rows, read into entities once.
   */
  private async findOnConnection<R>(
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>>,
    limit: number,
    offset: number,
    orderBy: string | undefined,
    start: number,
    table: string,
    datasource: string | undefined,
    context: AbortContext | undefined,
    pick: (entities: Entity<T>[]) => R,
  ): Promise<R> {
    try {
      const sql = await this.connIn(context, 'read');
      const query = this.findQuery(sql, filters, limit, offset, orderBy);
      asDriverRows(query);
      const rows = await abortableQueryIn(query, context);
      assertWhole(rows.length, this.maxRowLimit, table);
      if (pick === firstOf && isDriverResult(rows)) {
        // The find of findOne: its one row read into its entity, with no array.
        const entity = driverEntity<T, Entity<T>>(this.helper, rows);
        this.recordSuccess('find', start, table, datasource, entity, oneOrNone, context);
        return entity as R;
      }
      let entities: Entity<T>[];
      if (isDriverResult(rows)) {
        entities = this.helper.driverEntities<Entity<T>>(rows);
      } else {
        entities = new Array<Entity<T>>(rows.length);
        for (let i = 0; i < rows.length; i++) {
          entities[i] = this.helper.toEntity<Entity<T>>(rows[i] as SqlRow);
        }
      }
      this.recordSuccess('find', start, table, datasource, entities, countOf, context);
      return pick(entities);
    } catch (error) {
      const duration = performance.now() - start;
      recordQueryError('find', table, duration, error, datasource, context);
      throw error;
    }
  }

  /**
   * A compiled find sent in this turn, outside a transaction, on a member of
   * the pool the datasource's client leases at once and whose session holds
   * its path: the compiled template goes to the driver with no captured
   * query to replay, as its text built once (see driverQuery), and each
   * driver row is read into its entity once, with no client copy before it
   * (see EntityHelper.driverEntities).
   * The cancellation is abortableQuery's. `undefined` when the find takes
   * {@link findOnConnection}: a subclass that overrides {@link conn}, in a
   * transaction, a datasource not open yet, a filter that is not compiled or
   * compares a query of the client, no member free or shareable now, a member
   * whose path must be set. It throws what the statement throws when built.
   * It leases its member in the turn of the call: operations that are not
   * awaited one after another have no order.
   */
  private findNow<R>(
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>>,
    limit: number,
    offset: number,
    orderBy: string | undefined,
    start: number,
    table: string,
    datasource: string | undefined,
    context: AbortContext | undefined,
    pick: (entities: Entity<T>[]) => R,
  ): Promise<R> | undefined {
    if (this.conn !== Repository.prototype.conn) {
      return undefined;
    }
    const sql = poolClientNow(datasource, context);
    const run = sql === undefined ? undefined : runNowOf(sql);
    if (run === undefined) {
      return undefined;
    }
    const values: unknown[] = [];
    const strings = compiledFind(this.helper, filters, orderBy, offset > 0, values);
    if (strings === undefined) {
      return undefined;
    }
    for (let i = 0; i < values.length; i++) {
      // A query of the client compared as a value is replayed as a fragment
      // on the connection: the client's path builds it.
      if (values[i] instanceof CapturedQuery) return undefined;
    }
    values.push(limit);
    if (offset > 0) values.push(offset);
    return abortableRun(
      run,
      strings,
      values,
      new FindStatement(
        this.helper,
        start,
        table,
        datasource,
        this.slowQueryThresholdMs,
        pick,
        this.maxRowLimit,
        context,
      ),
      context,
    );
  }

  /**
   * The statement of a find: compiled once per filter and option shape when
   * each filter property is compared to a value (see find-statement.ts),
   * else composed from fragments.
   */
  private findQuery(
    sql: SqlClient,
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>>,
    limit: number,
    offset: number,
    orderBy: string | undefined,
  ): SqlQuery {
    const values: unknown[] = [];
    const strings = compiledFind(this.helper, filters, orderBy, offset > 0, values);
    if (strings === undefined) {
      return this.composedFindQuery(sql, filters, limit, offset, orderBy);
    }
    values.push(limit);
    if (offset > 0) values.push(offset);
    return sql(strings, ...values);
  }

  /** The statement of a find, composed from fragments: any filter. */
  private composedFindQuery(
    sql: SqlClient,
    filters: Partial<Entity<T>> | QueryFilters<Entity<T>>,
    limit: number,
    offset: number,
    orderByOption: string | undefined,
  ): SqlQuery {
    const { fragment: where, hasConditions } = buildWhere(sql, filters, (prop) => this.helper.columnName(prop));
    const whereClause: SqlQuery = hasConditions ? sql`WHERE ${where}` : sql``;
    const orderBy = this.buildOrderBy(sql, orderByOption);
    const offsetClause: SqlQuery = offset > 0 ? sql`OFFSET ${offset}` : sql``;

    return sql`
          SELECT * FROM ${sql(this.helper.tableName)}
          ${whereClause}
          ${orderBy}
          LIMIT ${limit}
          ${offsetClause}
        `;
  }

  /**
   * Build an ORDER BY fragment from a comma-separated `prop [ASC|DESC]` string.
   *
   * Each property is validated against the schema (unknown names throw, which
   * blocks identifier injection through user input) and emitted via `sql(name)`.
   * The direction is constrained to the `ASC`/`DESC` literals.
   */
  private buildOrderBy(sql: SqlClient, orderBy?: string): SqlQuery {
    if (!orderBy) {
      return sql``;
    }

    const columns = orderBy
      .split(',')
      .map((col) => col.trim())
      .filter(Boolean);

    let clause: SqlQuery | undefined;
    for (const col of columns) {
      const parts = col.split(/\s+/);
      const columnOrProp = parts[0];
      const direction = parts[1]?.toUpperCase() || '';

      if (!this.helper.hasProperty(columnOrProp)) {
        throw new RepositoryError(
          `Unknown property "${columnOrProp}" in orderBy. Valid properties: ${[...this.helper.columnNames].join(', ')}`,
          'UNKNOWN' as RepositoryErrorCode,
        );
      }

      const columnName = this.helper.columnName(columnOrProp);
      assertSafeIdentifier(columnName, 'orderBy column');
      const ident = sql(columnName);
      // ASC is SQL's default; emitting it explicitly when no (or an invalid)
      // direction is given keeps every branch's fragment well-formed.
      const part = direction === 'DESC' ? sql`${ident} DESC` : sql`${ident} ASC`;
      clause = clause ? sql`${clause}, ${part}` : part;
    }

    return clause ? sql`ORDER BY ${clause}` : sql``;
  }

  // ---------------------------------------------------------------------------
  // Optimistic-concurrency primitives (CAS / consume-once / rotation).
  //
  // These helpers mirror the Go adapter (go/framework/database/cas.go) so both
  // languages return the identical transaction {@link Outcome} code for the same
  // scenario. Each returns a typed Outcome — applied / already-consumed-conflict
  // / not-found / retryable-serialization-failure — rather than a bare row count,
  // and a genuine I/O failure still surfaces as a raw RepositoryError.
  //
  // # Atomicity contract
  //
  // Every helper routes its writes through `this.conn()` (useTxConnection), so
  // inside an active `withTransaction` / request-scoped `UnitOfWork` they all
  // join that one transaction. The consume-once safety property — at most one
  // caller ever observes `Outcome.Applied` for a given row — is enforced by the
  // UPDATE's WHERE predicate and Postgres row locking, and therefore holds even
  // in autocommit: two racing claims serialize on the row, and only the first
  // matches the still-unclaimed predicate. The follow-up existence check that
  // distinguishes already-consumed from not-found is snapshot-consistent with the
  // UPDATE only when both run in the same transaction; run these helpers inside
  // `withTransaction` / `UnitOfWork` when that distinction must be exact.
  // `rotateRow` performs two writes and is atomic ONLY inside a transaction —
  // outside one, the revoke would commit even if the successor insert fails.

  /**
   * Apply the SET assignments to every row matching the WHERE predicate and
   * return the number of rows affected. `set` and `where` are raw SQL fragments
   * sharing one positional-parameter space (`$1, $2, …`) across the whole
   * statement, with the SET args listed before the WHERE args in `args`. It joins
   * an active transaction when one is open. Mirrors Go's `UpdateWhere`.
   */
  async updateWhere(set: string, where: string, ...args: unknown[]): Promise<number> {
    const context = currentContext();
    const sql = await this.connIn(context);
    const table = quoteIdentifier(this.helper.tableName, 'table');
    const query = `UPDATE ${table} SET ${set} WHERE ${where}`;
    try {
      const result = await abortableQueryIn(sql.unsafe(query, args), context);
      return result.count;
    } catch (error) {
      throw RepositoryError.fromDatabaseError('Update where failed', error);
    }
  }

  /**
   * Atomically transition `column` from `expected` to `next` for the row
   * identified by `keyColumn = key`, reporting the typed {@link Outcome}:
   * `Applied` when the row matched and moved; `AlreadyConsumedConflict` when the
   * row exists but `column != expected`; `NotFound` when no row has
   * `keyColumn = key`; `RetryableSerializationFailure` on a serialization/deadlock
   * abort. Value-equality CAS: a nullish `expected` does NOT match a SQL NULL
   * (`col = NULL` is never true) — use {@link consumeOnce} with an explicit
   * `IS NULL` guard for that. `keyColumn`/`column` are developer-supplied
   * identifiers; an invalid one throws. Mirrors Go's `CompareAndSet`.
   */
  async compareAndSet(
    keyColumn: string,
    key: unknown,
    column: string,
    expected: unknown,
    next: unknown,
  ): Promise<Outcome> {
    return this.scopedCompareAndSet(keyColumn, key, column, expected, next, undefined, undefined);
  }

  /**
   * `compareAndSet` with an optional equality scope. When `scopeColumn` is set,
   * both the transition and the existence check that tells a conflict from
   * not-found also require `scopeColumn = scopeValue`, so a row outside the
   * scope is neither transitioned nor reported as existing. Mirrors Go's
   * `compareAndSet`.
   */
  private async scopedCompareAndSet(
    keyColumn: string,
    key: unknown,
    column: string,
    expected: unknown,
    next: unknown,
    scopeColumn: string | undefined,
    scopeValue: unknown,
  ): Promise<Outcome> {
    const qKey = quoteIdentifier(keyColumn, 'compareAndSet key column');
    const qCol = quoteIdentifier(column, 'compareAndSet column');
    const table = quoteIdentifier(this.helper.tableName, 'table');
    let query = `UPDATE ${table} SET ${qCol} = $1 WHERE ${qKey} = $2 AND ${qCol} = $3`;
    const args: unknown[] = [next, key, expected];
    let existsWhere = `${qKey} = $1`;
    const existsArgs: unknown[] = [key];
    if (scopeColumn !== undefined && scopeColumn !== '') {
      const qScope = quoteIdentifier(scopeColumn, 'rotate scope column');
      query += ` AND ${qScope} = $4`;
      args.push(scopeValue);
      existsWhere += ` AND ${qScope} = $2`;
      existsArgs.push(scopeValue);
    }
    return this.resolveTransition(query, args, existsWhere, existsArgs);
  }

  /**
   * Atomically claim a once-only row identified by `keyColumn = key`. It applies
   * the SET transition `set` only while the still-unclaimed condition
   * `claimGuard` holds (e.g. `"consumed = false"` or `"consumed_at IS NULL"`); the
   * key match is appended automatically. Reports `Applied` when this call claimed
   * the row; `AlreadyConsumedConflict` when the row exists but `claimGuard` no
   * longer holds; `NotFound` when no row has `keyColumn = key`;
   * `RetryableSerializationFailure` on a serialization/deadlock abort. Positional
   * params in `set` and `claimGuard` share one space, numbered `$1..$N` in the
   * order they appear (SET first, then claimGuard); `args` must list the SET args
   * before the guard args. The key is bound as the final parameter — callers must
   * not reference it in `set` or `claimGuard`. Mirrors Go's `ConsumeOnce`.
   */
  async consumeOnce(
    keyColumn: string,
    key: unknown,
    claimGuard: string,
    set: string,
    ...args: unknown[]
  ): Promise<Outcome> {
    const qKey = quoteIdentifier(keyColumn, 'consumeOnce key column');
    const table = quoteIdentifier(this.helper.tableName, 'table');
    // The key is bound as the parameter after the caller's set/guard args, so its
    // placeholder index is args.length + 1.
    const keyParam = args.length + 1;
    const query = `UPDATE ${table} SET ${set} WHERE (${claimGuard}) AND ${qKey} = $${keyParam}`;
    return this.resolveTransition(query, [...args, key], `${qKey} = $1`, [key]);
  }

  /**
   * Atomically retire a predecessor and install its successor as one unit of
   * work: it first compare-and-set-transitions the predecessor's `stateColumn`
   * from `expected` to `revoked`; only when that applies does it INSERT the
   * successor row. Returns `Applied` when the predecessor was revoked and the
   * successor inserted; `AlreadyConsumedConflict` / `NotFound` when the
   * predecessor could not be revoked (already rotated, absent, or outside
   * `scopeColumn = scopeValue` when the spec sets a scope — the successor is NOT
   * inserted); `AlreadyConsumedConflict` when the successor insert hits a
   * unique violation; `RetryableSerializationFailure` on a serialization/deadlock
   * abort. `rotateRow` joins the ambient transaction rather than opening its
   * own, so callers MUST wrap it in `withTransaction` / `UnitOfWork` for the
   * revoke and the insert to commit or roll back together. Mirrors Go's
   * `Rotate` — named `rotateRow` here because a TypeScript base-class member
   * would collide with the domain-specific `rotate` methods subclasses commonly
   * define (e.g. an ApiKeyRepository's `rotate(id, prefix, tokenHash)`), which
   * Go's embedding-based shadowing tolerates but a TS override cannot.
   */
  async rotateRow(spec: RotateSpec): Promise<Outcome> {
    if (spec.successorColumns.length !== spec.successorValues.length) {
      throw new Error(
        `Repository.rotateRow: successor columns/values length mismatch: ${spec.successorColumns.length} != ${spec.successorValues.length}`,
      );
    }
    if (spec.successorColumns.length === 0) {
      throw new Error('Repository.rotateRow: successor row has no columns');
    }

    // Revoke the predecessor, within the scope when one is set. Any non-applied
    // outcome (conflict, not-found, retryable) short-circuits without touching
    // the successor.
    const outcome = await this.scopedCompareAndSet(
      spec.keyColumn,
      spec.predecessorKey,
      spec.stateColumn,
      spec.expected,
      spec.revoked,
      spec.scopeColumn,
      spec.scopeValue,
    );
    if (outcome !== Outcome.Applied) {
      return outcome;
    }

    // Insert the successor; both writes share the ambient transaction, so a
    // failure here rolls the revoke back with it.
    const context = currentContext();
    const sql = await this.connIn(context);
    const table = quoteIdentifier(this.helper.tableName, 'table');
    const columns = spec.successorColumns.map((c) => quoteIdentifier(c, 'rotate successor column')).join(', ');
    const placeholders = spec.successorValues.map((_, i) => `$${i + 1}`).join(', ');
    const insertQuery = `INSERT INTO ${table} (${columns}) VALUES (${placeholders})`;
    try {
      await abortableQueryIn(sql.unsafe(insertQuery, spec.successorValues), context);
      return Outcome.Applied;
    } catch (error) {
      // A unique violation on the successor is a conflict, not an I/O error.
      const classified = classifyOutcome(error);
      if (classified) return classified;
      throw RepositoryError.fromDatabaseError('Rotate insert successor failed', error);
    }
  }

  /**
   * Run a conditional-transition UPDATE and map the result to a typed
   * {@link Outcome}. When the UPDATE transitions a row it is `Applied`. When it
   * transitions nothing it disambiguates already-consumed from not-found with an
   * existence check on `existsWhere` (the key predicate, plus the scope
   * predicate of a scoped rotation) bound to `existsArgs`: an existing row is
   * `AlreadyConsumedConflict`, an absent row is `NotFound`. Both statements route
   * through `this.conn()`, so inside a transaction the disambiguation is atomic
   * with the transition. A serialization/deadlock (or unique) failure surfaced by
   * either statement is classified into its typed outcome; any other error is
   * wrapped and thrown so genuine I/O failures are never masked as a business
   * outcome. Mirrors Go's `resolveTransition`.
   */
  private async resolveTransition(
    query: string,
    args: unknown[],
    existsWhere: string,
    existsArgs: unknown[],
  ): Promise<Outcome> {
    const context = currentContext();
    const sql = await this.connIn(context);

    let count: number;
    try {
      const result = await abortableQueryIn(sql.unsafe(query, args), context);
      count = result.count;
    } catch (error) {
      const outcome = classifyOutcome(error);
      if (outcome) return outcome;
      throw RepositoryError.fromDatabaseError('Conditional update failed', error);
    }
    if (count > 0) {
      return Outcome.Applied;
    }

    const table = quoteIdentifier(this.helper.tableName, 'table');
    const existsQuery = `SELECT EXISTS(SELECT 1 FROM ${table} WHERE ${existsWhere}) AS present`;
    try {
      const rows = await abortableQueryIn(sql.unsafe<{ present: boolean }[]>(existsQuery, existsArgs), context);
      return rows[0]?.present ? Outcome.AlreadyConsumedConflict : Outcome.NotFound;
    } catch (error) {
      const outcome = classifyOutcome(error);
      if (outcome) return outcome;
      throw RepositoryError.fromDatabaseError('Conditional update existence check failed', error);
    }
  }
}

/**
 * The find of {@link Repository}, captured once: {@link Repository.findOne} compares
 * against it, so a patched or spied `Repository.prototype.find` is still reached.
 */
const BASE_FIND = Repository.prototype.find;
