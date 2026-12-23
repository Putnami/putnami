import { Config, Default, Int, Optional, Sensitive } from '@putnami/runtime';

/** The `maxRowLimit` of a datasource that sets none. */
export const DEFAULT_MAX_ROW_LIMIT = 10_000;

/**
 * Database connectivity configuration.
 *
 * `host` accepts both a regular TCP hostname (e.g. `localhost`) and a Unix
 * socket directory (e.g. `/cloudsql/<project>:<region>:<instance>`). When
 * `host` starts with `/`, the driver connects through the socket and `port`
 * is ignored.
 *
 * `user` is optional: when omitted, the active GCP IAM principal is
 * resolved at startup — the metadata server's service-account email on
 * Cloud Run / GCE / Cloud Build, or `gcloud config get-value account` on
 * a dev laptop.
 *
 * `password` is optional: when omitted on a Unix socket host, an IAM
 * access token from the metadata server is used per-connection. On a
 * regular TCP host, leaving it unset is fine when the local
 * `cloud-sql-proxy` (or any other auth-managing proxy) handles login.
 *
 * `url` is the whole connection in one `postgres://` URL. When set, its host,
 * port, database, user, password and `sslmode` win over the fields of the
 * same section, and `database` may be omitted. The primary datasource also
 * reads the `DATABASE_URL` environment variable when its section sets no
 * `url` (see resolveDatabaseUrl).
 */
export const PostgresConfig = Config('database', {
  url: Sensitive(Optional(String)),
  host: Default(String, 'localhost'),
  port: Default(Int, 5432),
  database: String,
  user: Optional(String),
  password: Optional(String),
  // SSL defaults on for remote TCP hosts and off for unix-socket / loopback
  // hosts (see resolveSsl in options.ts). Set explicitly to force on or off.
  ssl: Optional(Boolean),
  poolSize: Default(Int, 10),
  debug: Default(Boolean, false),
  /**
   * The most rows a `find()` returns, with no `limit` or with a larger one, so
   * no result set is unbounded. A find that matches more fails with
   * `TOO_MANY_ROWS`: it never returns a part of the rows it was asked for.
   */
  maxRowLimit: Default(Int, DEFAULT_MAX_ROW_LIMIT),
  queryProfiling: Optional(Boolean),
  /** Queries slower than this threshold (ms) are logged at warn level. 0 disables. */
  slowQueryThresholdMs: Default(Int, 0),
  /** PostgreSQL statement_timeout in ms. Aborts any statement exceeding this duration. 0 disables. */
  statementTimeoutMs: Default(Int, 30_000),
  /** PostgreSQL idle_in_transaction_session_timeout in ms. Terminates idle transactions. 0 disables. */
  idleInTransactionTimeoutMs: Default(Int, 300_000),
  /** Connection establishment timeout in seconds. */
  connectTimeout: Default(Int, 10),
  /** Close idle connections after this many seconds. 0 disables. */
  idleTimeout: Default(Int, 60),
  /**
   * Maximum connection lifetime in seconds. 0 draws one between 45 and 90
   * minutes for each connection. A negative value turns it off: a connection
   * never retires, as with `Bun.SQL`'s default.
   */
  maxLifetime: Default(Int, 0),
});
