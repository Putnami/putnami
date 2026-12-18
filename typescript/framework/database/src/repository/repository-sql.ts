import { SQL } from 'bun';
import { type AbortContext, currentContext, followAbort, throwIfAbortedIn } from '../abort';
import { openClient } from '../datasource-registry';
import {
  CapturedQuery,
  createSqlClient,
  type Dispatch,
  type DriverSql,
  dispatchOf,
  isTemplateStringsArray,
  type QueryTemplate,
} from '../postgres/sql-query';
import { selectAlias, selectColumns, selectNested } from '../postgres/selection';
import type { SqlClient, TransactionSqlClient } from '../sql-client';
import { activeTransactionOf, assertTransactionOpen } from '../transaction';

/** What the sql tag of a Repository needs of it. */
export interface RepositoryConnections {
  /** The datasource the Repository's table targets, resolved. */
  datasource(): string | undefined;
  /** The client a query of the Repository runs on in this turn, when it is the pool's; else undefined. */
  clientNow(context: AbortContext | undefined): SqlClient | undefined;
  /** The client a query of the Repository runs on, as `conn()` resolves it, in `context`. */
  client(context: AbortContext | undefined): Promise<SqlClient>;
}

/**
 * A query of the sql tag: the async context it was built in, read once, and
 * the transaction active then, which it runs in or fails.
 */
class RepositoryQuery extends CapturedQuery {
  constructor(
    dispatch: Dispatch,
    template: QueryTemplate,
    readonly context: AbortContext | undefined,
    readonly transaction: object | undefined,
  ) {
    super(dispatch, template);
  }
}

let fragments: SqlClient | undefined;

/** A client that only builds fragments: a query on it rejects. */
function fragmentBuilder(): SqlClient {
  fragments ??= createSqlClient({
    // A PostgreSQL instance of its own, whatever DATABASE_URL holds: it never connects.
    pool: new SQL({ adapter: 'postgres', hostname: 'localhost' }) as unknown as DriverSql,
    dispatch: () => Promise.reject(new Error('database: a fragment builder runs no query')),
    reserve: () => Promise.reject(new Error('database: a fragment builder reserves no connection')),
    begin: () => Promise.reject(new Error('database: a fragment builder begins no transaction')),
    end: async () => {},
  });
  return fragments;
}

/** A query a client of this package did not build runs through that client's dispatch. */
function run(client: SqlClient, query: CapturedQuery): Promise<unknown> {
  const dispatch = dispatchOf(client);
  if (dispatch === undefined) {
    return Promise.reject(
      new Error('database: the connection of this Repository is not a client of @putnami/database'),
    );
  }
  return dispatch(query);
}

/**
 * The sql tag of a Repository: a {@link SqlClient} whose queries are built at
 * once and choose their connection when they run, on their first await or
 * `execute()`. A query reads the async context once, when it is built. It
 * runs on the client `conn()` answers: the request's transaction connection,
 * which its first query opens, or the pool's, sent in that turn with no await
 * of its own. A transaction active when it was built that ended since rejects
 * it. Once the request ended, before it is sent, while it waits for its
 * connection or for a pool member, it rejects with QueryAbortError and is
 * never sent; a query already sent is not cancelled: `abortableQuery` cancels
 * it in flight.
 *
 * The builders (`sql(name)`, `sql(rows, ...columns)`, `json`, `array`) build
 * at once, whether the datasource is open or not; the members that are not a
 * query (`reserve`, `begin`, `listen`, `notify`, `end`) go through the client
 * `conn()` answers. Like `conn()`, a query opens the request's transaction:
 * read on the pool in a transactional request with `conn('read')`.
 */
export function repositorySql(connections: RepositoryConnections): SqlClient {
  const dispatch: Dispatch = (captured) => {
    const query = captured as RepositoryQuery;
    const context = query.context;
    const cancel = (): void => query.cancel();
    // Sent in this turn: the request decided before. Not sent yet (a pool
    // lease to wait for): the abort cancels it, and it is never sent.
    const send = (client: SqlClient): Promise<unknown> => {
      const sent = run(client, query);
      return query.dispatched ? sent : followAbort(sent, context, cancel);
    };
    try {
      throwIfAbortedIn(context);
      if (query.transaction !== undefined) {
        assertTransactionOpen(query.transaction);
      } else {
        const now = connections.clientNow(context);
        if (now !== undefined) return send(now);
      }
    } catch (error) {
      return Promise.reject(error);
    }
    // The connection to wait for (a transaction's reservation and BEGIN, a
    // datasource to open): the abort rejects the query at once, unsent.
    return followAbort(connections.client(context), context, cancel).then((client) => {
      throwIfAbortedIn(context);
      return send(client);
    });
  };
  const capture = (template: QueryTemplate): RepositoryQuery => {
    const context = currentContext();
    return new RepositoryQuery(dispatch, template, context, activeTransactionOf(context));
  };
  // The builders of the datasource's client once it is open, else of a client
  // over a PostgreSQL instance that builds the same fragments and never connects.
  const open = (): SqlClient => openClient(connections.datasource()) ?? fragmentBuilder();
  const viaConnection = <R>(use: (client: SqlClient) => R | Promise<R>): Promise<R> =>
    connections.client(currentContext()).then(use);
  const tag = (first: unknown, ...rest: unknown[]): unknown =>
    isTemplateStringsArray(first)
      ? capture({ kind: 'template', strings: first, values: rest })
      : (open() as unknown as (...args: unknown[]) => unknown)(first, ...rest);
  return Object.assign(tag, {
    unsafe: (text: string, parameters?: readonly unknown[]) => capture({ kind: 'unsafe', text, parameters }),
    file: (path: string, parameters?: readonly unknown[]) => capture({ kind: 'file', path, parameters }),
    json: (value: unknown) => open().json(value),
    array: (values: readonly unknown[], type?: string | number) => open().array(values, type),
    columns: selectColumns,
    nested: selectNested,
    alias: selectAlias,
    notify: (channel: string, payload: string) => viaConnection((client) => client.notify(channel, payload)),
    listen: (channel: string, onnotify: (payload: string) => void, onlisten?: () => void) =>
      viaConnection((client) => client.listen(channel, onnotify, onlisten)),
    reserve: () => viaConnection((client) => client.reserve()),
    begin: (first: unknown, second?: unknown) =>
      viaConnection((client) =>
        typeof first === 'function'
          ? client.begin(first as (sql: TransactionSqlClient) => unknown)
          : client.begin(first as string, second as (sql: TransactionSqlClient) => unknown),
      ),
    end: (options?: { timeout?: number }) => viaConnection((client) => client.end(options)),
    close: (options?: { timeout?: number }) => viaConnection((client) => client.close(options)),
  }) as unknown as SqlClient;
}
