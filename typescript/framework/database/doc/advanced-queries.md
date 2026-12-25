# Advanced Queries

The Repository covers CRUD and filtering. For JOINs, subqueries, CTEs, and aggregations, use the SQL client directly through `this.sql`, `this.conn()` or `database()`. This guide shows how to write these queries safely and idiomatically within the `@putnami/database` ecosystem.

## Table of contents

- [When to use raw SQL](#when-to-use-raw-sql)
- [Getting a connection](#getting-a-connection)
- [The SQL client](#the-sql-client)
- [JOINs](#joins)
- [Typed joins](#typed-joins)
- [Subqueries](#subqueries)
- [Common Table Expressions (CTEs)](#common-table-expressions-ctes)
- [Aggregations](#aggregations)
- [Mixing raw SQL with transactions](#mixing-raw-sql-with-transactions)
- [Abort-safe raw queries](#abort-safe-raw-queries)
- [Typing results](#typing-results)
- [Performance](#performance)

## When to use raw SQL

| Use case | Approach |
|---|---|
| CRUD on a single table | `Repository` methods (`find`, `save`, `delete`) |
| Filtering with operators | `QueryFilters` (`$or`, `$and`, `IN`, `LIKE`, etc.) |
| JOINs across tables | Raw SQL via `this.sql` or `database()` |
| Aggregations (COUNT, SUM, AVG) | Raw SQL |
| Subqueries, EXISTS, IN (select) | Raw SQL |
| CTEs / recursive queries | Raw SQL |
| Window functions | Raw SQL |

The rule of thumb: if it touches more than one table or uses SQL features beyond WHERE/ORDER BY/LIMIT, write raw SQL.

## Getting a connection

**Inside a custom repository method** — use `this.sql` for a write, and `this.conn('read')` for a read. Both are transaction-aware and abort-checked. `this.sql` needs no connection awaited first: each query runs on the request's transaction connection, which its first query opens, else on the pool; a query the request's abort finds unsent is never sent. `this.conn('read')` opens no transaction: it reads on the pool, or on the transaction's connection once the request opened it:

```ts
import { Repository } from '@putnami/database';

class OrderRepository extends Repository<typeof OrdersTable> {
  constructor() {
    super(OrdersTable);
  }

  async findWithItems(orderId: string) {
    const sql = await this.conn('read');
    return sql`
      SELECT o.*, i.product_id, i.quantity, i.price
      FROM orders o
      INNER JOIN order_items i ON i.order_id = o.id
      WHERE o.id = ${orderId}
    `;
  }

  async markShipped(orderId: string) {
    await this.sql`UPDATE orders SET status = ${'shipped'} WHERE id = ${orderId}`;
  }
}
```

**Outside a repository** — use `useTxConnection()` (transaction-aware, abort-checked) or `database()` (pool-level, no transaction):

```ts
import { useTxConnection, database } from '@putnami/database';

// Transaction-aware — participates in runInTransaction if active
const sql = await useTxConnection();

// Pool-level — always gets a fresh pool connection, ignores transactions
const sql = await database();
```

`useTxConnection(dbName?, mode?)` takes two optional arguments:

- `dbName` names the datasource. Left out, or `undefined`, it is the primary datasource.
- `mode` is `'write'` by default: inside a transaction, the first write call reserves a connection and sends `BEGIN`. `'read'` returns the pool's client until a write on the same datasource opened its transaction, then that transaction's connection, so a read-only path opens no transaction. Outside a transaction, both return the pool's client.

Use `useTxConnection()` when your code might run inside a transaction. Use `database()` for standalone scripts, migrations, or health checks where you explicitly want to bypass the transaction context.

## The SQL client

The connection is a `SqlClient`, the package's own client over Bun's native
PostgreSQL driver, `Bun.SQL`. Call it as a template tag: every interpolated
value is a bound parameter, and a query runs when you await it.

| You write | You get |
|---|---|
| ``sql`SELECT ...` `` | Rows with camelCase keys (`created_at` as `createdAt`), plus `count` and `command` |
| `sql('createdAt')` | The identifier `"created_at"` |
| `sql(row, ...columns)`, `sql(rows, ...columns)` | The column list and values of an `INSERT`, or the assignments of an `UPDATE`: keys in snake_case, an `undefined` field sent as `NULL` |
| `sql([1, 2, 3])` | An `IN` list |
| `sql.json(value)` | A parameter sent as JSON |
| `sql.columns(Table, 'a')`, `sql.nested('author', Table, 'u')`, `sql.alias('total', Int)` | Typed columns of a joined query, read as the table reads its entities: see [Typed joins](#typed-joins) |
| `sql.unsafe(text, parameters)` | A statement given as text, with `$1` parameters |
| ``sql`...`.values()`` | Each row as an array of its values, untransformed |
| ``sql`...`.driverRows()`` | The driver's rows as they are: no camelCase step |

A row query copies its rows to give them camelCase keys. When every column
already has its camelCase name, such as `created_at AS "createdAt"`, and no
column is an integer or float array, you get the driver's row objects as they
are, with no copy of them. The result is the same plain array with `count` and
`command` either way.

To skip the camelCase step, call `.driverRows()` on the query. You get the
driver's result as it is: the column names the statement returns, no copy of
the array, and no check of each value. Integer and float arrays stay typed
arrays. Map the rows once in your own code:

```ts
const rows = await sql<{ id: string; created_at: Date }[]>`SELECT id, created_at FROM tasks LIMIT 20`.driverRows();
return rows.map((row) => ({ id: row.id, createdAt: row.created_at.toISOString() }));
```

A query used inside another one runs as part of it, on the same connection.

```ts
import { database } from '@putnami/database';

const sql = await database();
const users = [
  { email: 'a@example.com', displayName: 'A' },
  { email: 'b@example.com', displayName: undefined },
];
await sql`INSERT INTO users ${sql(users, 'email', 'displayName')}`;

const recent = sql`created_at > now() - interval '1 day'`;
const rows = await sql<{ email: string; displayName: string | null }[]>`
  SELECT email, display_name FROM users
  WHERE ${recent} AND email IN ${sql(['a@example.com', 'b@example.com'])}
`;
```

**Values.** `bigint` reads as a JavaScript `BigInt`, `numeric` as a string
(no precision is lost), `date`, `timestamp` and `timestamptz` as `Date` (a
`timestamp` without time zone is read as UTC), `json` and `jsonb` as the
parsed document, keys as stored, and an array as a plain JavaScript array
(`bytea` stays a byte buffer). A type the driver does not know, such as a
pgvector `vector` or an array of an enum type, reads as its text form. A
`real` (`float4`) read with a bound parameter carries single precision: `0.1`
reads as `0.10000000149011612`; use `double precision` or `numeric` where it
matters. Write an enum array through text, and read it as text to get an
array:

```ts
import { database } from '@putnami/database';

const sql = await database();
const moods = ['happy', 'sad'];
await sql`UPDATE people SET moods = ${sql.array(moods, 'text')}::mood[] WHERE id = ${1}`;
const [row] = await sql<{ moods: string[] }[]>`SELECT moods::text[] AS moods FROM people WHERE id = ${1}`;
```

**Errors.** A server error's `code` is the PostgreSQL SQLSTATE (`23505` for a
unique violation); `driverCode` keeps the driver's own code. A connection
error keeps the driver's code, such as `ERR_POSTGRES_CONNECTION_REFUSED`.

**Not available.** `cursor()`, `forEach()`, `describe()`, COPY streams,
`sql.typed`, `sql.subscribe` and `sql.largeObject` were postgres.js members
and are not part of `SqlClient`. Page through a large result
with `LIMIT` and a keyset condition instead of a cursor. `unsafe()` and
`file()` take no options argument: call `.simple()` on the query for the
simple protocol. A builder does not read the keyword before it: `sql([...])`
is always an `IN` list, so build a column list from identifiers
(``sql`${sql('id')}, ${sql('email')}` ``).

## JOINs

### INNER JOIN

Return only rows that match in both tables:

```ts
async findUsersWithOrders() {
  const sql = await this.conn('read');
  return sql`
    SELECT u.id, u.name, u.email, o.id AS order_id, o.total
    FROM users u
    INNER JOIN orders o ON o.user_id = u.id
    WHERE o.status = ${'completed'}
    ORDER BY o.total DESC
  `;
}
```

### LEFT JOIN

Return all users, with order data when it exists:

```ts
async findUsersWithOrderCount() {
  const sql = await this.conn('read');
  return sql`
    SELECT u.id, u.name, COUNT(o.id) AS order_count
    FROM users u
    LEFT JOIN orders o ON o.user_id = u.id
    GROUP BY u.id, u.name
    ORDER BY order_count DESC
  `;
}
```

### Multiple JOINs

```ts
async findOrderDetails(orderId: string) {
  const sql = await this.conn('read');
  return sql`
    SELECT
      o.id,
      o.created_at,
      u.name AS customer_name,
      u.email AS customer_email,
      p.name AS product_name,
      i.quantity,
      i.price,
      (i.quantity * i.price) AS line_total
    FROM orders o
    INNER JOIN users u ON u.id = o.user_id
    INNER JOIN order_items i ON i.order_id = o.id
    INNER JOIN products p ON p.id = i.product_id
    WHERE o.id = ${orderId}
    ORDER BY p.name
  `;
}
```

### Self JOIN

```ts
async findEmployeesWithManagers() {
  const sql = await this.conn('read');
  return sql`
    SELECT
      e.id,
      e.name AS employee,
      m.name AS manager
    FROM employees e
    LEFT JOIN employees m ON m.id = e.manager_id
    ORDER BY m.name, e.name
  `;
}
```

## Typed joins

A join stays the SQL you write. Three builders type its columns from your
table definitions and read them back as the tables read their entities:

| Builder | Writes | Reads back |
|---|---|---|
| `sql.columns(Table, 'a', properties?)` | `"a"."created_at" AS "createdAt"`, for every property or the ones named | The table's columns at the top level of the row |
| `sql.nested('author', Table, 'u', properties?, { optional? })` | `"u"."username" AS "author.username"`, … | One object, the row's `author` field; with `optional: true`, `null` when the joined row is absent |
| `sql.alias('favorited', Boolean)` | `"favorited"`, the name of a column you compute | That column, typed by the schema type you give |

`'a'` and `'u'` are the aliases your `FROM` and `JOIN` give the tables, as
PostgreSQL folds them: write them in lowercase. Each
selected column is read the way a `Repository` reads it: a `DateIso` column as
an ISO string, a `fromDatabase` converter applied, a `NUMERIC` column declared
as a number as a number, and `NULL` as `null`. The rows are typed from the
tables, with no row interface to write and no prefixed columns to fold back:

```ts
import { Column, DateIso, Key, Optional, Table, database } from "@putnami/database";

const UsersTable = Table("users", {
  id: Key(String),
  username: Column(String),
  bio: Column(Optional(String)),
  image: Column(Optional(String)),
});

const ArticlesTable = Table("articles", {
  id: Key(String),
  slug: Column(String),
  title: Column(String),
  authorId: Column(String, { columnName: "author_id" }),
  createdAt: Column(DateIso, { columnName: "created_at" }),
});

export async function feed(viewerId: string) {
  const sql = await database();
  const rows = await sql`
    SELECT ${sql.columns(ArticlesTable, "a", ["slug", "title", "createdAt"])},
           ${sql.nested("author", UsersTable, "u", ["username", "bio", "image"])},
           EXISTS (
             SELECT 1 FROM favorites f WHERE f.article_id = a.id AND f.user_id = ${viewerId}
           ) AS ${sql.alias("favorited", Boolean)}
    FROM articles a
    INNER JOIN users u ON u.id = a.author_id
    ORDER BY a.created_at DESC, a.id
    LIMIT 20
  `;
  // rows[0].createdAt is an ISO string, rows[0].author.username a string,
  // rows[0].favorited a boolean.
  return rows;
}
```

For a `LEFT JOIN`, pass `{ optional: true }`: the nested field is typed
`| null` and reads `null` when the joined row is absent, that is when its
table's key is `NULL`, before any converter runs. It reads that key through
the alias, adds one boolean column to the query, the last of the group in a
`.values()` row, and a table with no key reads `null` when every selected
column is `NULL`. Without it, the nested object of a missing row holds each
field read from `NULL`.

A column the builders do not select, such as `count(*) AS total` written
without `sql.alias`, is in the row with its camelCase key, but not in the row
type. Two selections that give one row field, such as the `id` of both
tables, fail before the query is sent: name the columns you need, or nest one
of the tables. Put the builders in the template of the query you await: a
fragment built with them is written, not read. `.driverRows()` refuses a
query that holds them. The builders know no relation and load nothing: each
join, filter and order is in your SQL.

## Subqueries

### IN with subquery

```ts
async findUsersWithRecentOrders(since: string) {
  const sql = await this.conn('read');
  return sql`
    SELECT *
    FROM users
    WHERE id IN (
      SELECT DISTINCT user_id
      FROM orders
      WHERE created_at >= ${since}
    )
  `;
}
```

### EXISTS

More efficient than `IN` when the subquery could return many rows:

```ts
async findUsersWhoOrdered(productId: string) {
  const sql = await this.conn('read');
  return sql`
    SELECT u.*
    FROM users u
    WHERE EXISTS (
      SELECT 1
      FROM orders o
      INNER JOIN order_items i ON i.order_id = o.id
      WHERE o.user_id = u.id
        AND i.product_id = ${productId}
    )
  `;
}
```

### NOT EXISTS

```ts
async findUsersWithoutOrders() {
  const sql = await this.conn('read');
  return sql`
    SELECT u.*
    FROM users u
    WHERE NOT EXISTS (
      SELECT 1 FROM orders o WHERE o.user_id = u.id
    )
  `;
}
```

### Scalar subquery

```ts
async findUsersWithLatestOrder() {
  const sql = await this.conn('read');
  return sql`
    SELECT
      u.*,
      (
        SELECT MAX(o.created_at)
        FROM orders o
        WHERE o.user_id = u.id
      ) AS last_order_at
    FROM users u
    ORDER BY last_order_at DESC NULLS LAST
  `;
}
```

## Common Table Expressions (CTEs)

CTEs improve readability for multi-step queries and can be referenced multiple times.

### Basic CTE

```ts
async findTopCustomers(minSpent: number) {
  const sql = await this.conn('read');
  return sql`
    WITH customer_totals AS (
      SELECT
        user_id,
        SUM(total) AS total_spent,
        COUNT(*) AS order_count
      FROM orders
      WHERE status = 'completed'
      GROUP BY user_id
    )
    SELECT u.id, u.name, u.email, ct.total_spent, ct.order_count
    FROM users u
    INNER JOIN customer_totals ct ON ct.user_id = u.id
    WHERE ct.total_spent >= ${minSpent}
    ORDER BY ct.total_spent DESC
  `;
}
```

### Multiple CTEs

```ts
async findProductPerformance() {
  const sql = await this.conn('read');
  return sql`
    WITH product_sales AS (
      SELECT
        i.product_id,
        SUM(i.quantity) AS units_sold,
        SUM(i.quantity * i.price) AS revenue
      FROM order_items i
      INNER JOIN orders o ON o.id = i.order_id
      WHERE o.status = 'completed'
      GROUP BY i.product_id
    ),
    product_returns AS (
      SELECT
        product_id,
        COUNT(*) AS return_count
      FROM returns
      GROUP BY product_id
    )
    SELECT
      p.name,
      COALESCE(ps.units_sold, 0) AS units_sold,
      COALESCE(ps.revenue, 0) AS revenue,
      COALESCE(pr.return_count, 0) AS returns,
      CASE
        WHEN ps.units_sold > 0
        THEN ROUND(pr.return_count::numeric / ps.units_sold * 100, 2)
        ELSE 0
      END AS return_rate
    FROM products p
    LEFT JOIN product_sales ps ON ps.product_id = p.id
    LEFT JOIN product_returns pr ON pr.product_id = p.id
    ORDER BY revenue DESC
  `;
}
```

### Recursive CTE

Useful for hierarchical data (categories, org charts, threaded comments):

```ts
async findCategoryTree(rootId: string) {
  const sql = await this.conn('read');
  return sql`
    WITH RECURSIVE category_tree AS (
      -- Base case: the root category
      SELECT id, name, parent_id, 0 AS depth
      FROM categories
      WHERE id = ${rootId}

      UNION ALL

      -- Recursive case: children
      SELECT c.id, c.name, c.parent_id, ct.depth + 1
      FROM categories c
      INNER JOIN category_tree ct ON ct.id = c.parent_id
    )
    SELECT * FROM category_tree
    ORDER BY depth, name
  `;
}
```

## Aggregations

### COUNT, SUM, AVG

```ts
async getOrderStats() {
  const sql = await this.conn('read');
  const rows = await sql`
    SELECT
      COUNT(*) AS total_orders,
      COUNT(*) FILTER (WHERE status = 'completed') AS completed,
      COUNT(*) FILTER (WHERE status = 'pending') AS pending,
      COALESCE(SUM(total), 0) AS revenue,
      COALESCE(AVG(total), 0) AS avg_order_value
    FROM orders
  `;
  return rows[0];
}
```

### GROUP BY with HAVING

```ts
async findFrequentBuyers(minOrders: number) {
  const sql = await this.conn('read');
  return sql`
    SELECT
      u.id,
      u.name,
      COUNT(o.id) AS order_count,
      SUM(o.total) AS total_spent
    FROM users u
    INNER JOIN orders o ON o.user_id = u.id
    GROUP BY u.id, u.name
    HAVING COUNT(o.id) >= ${minOrders}
    ORDER BY total_spent DESC
  `;
}
```

### Window functions

```ts
async findOrdersWithRunningTotal(userId: string) {
  const sql = await this.conn('read');
  return sql`
    SELECT
      id,
      total,
      created_at,
      SUM(total) OVER (ORDER BY created_at) AS running_total,
      ROW_NUMBER() OVER (ORDER BY created_at) AS order_number
    FROM orders
    WHERE user_id = ${userId}
    ORDER BY created_at
  `;
}
```

## Mixing raw SQL with transactions

Raw queries through `this.sql`, `this.conn()` or `useTxConnection()` participate in the current transaction automatically. No extra work needed:

```ts
import { runInTransaction } from '@putnami/database';

await runInTransaction(async () => {
  // Repository call — uses the transaction connection
  await orderRepo.save({ id: orderId, status: 'shipped' });

  // Raw SQL — same transaction connection
  await orderRepo.sql`
    INSERT INTO audit_log (entity, entity_id, action, created_at)
    VALUES (${'order'}, ${orderId}, ${'shipped'}, NOW())
  `;

  // Another raw query — still the same transaction
  await orderRepo.sql`
    UPDATE inventory
    SET reserved = reserved - 1
    WHERE product_id IN (
      SELECT product_id FROM order_items WHERE order_id = ${orderId}
    )
  `;
});
// All three operations commit together or roll back together
```

This works because `this.sql` and `this.conn()` resolve their connection as `useTxConnection()` does, which returns the reserved transaction connection when one is active.

## Abort-safe raw queries

When writing raw queries outside the Repository, wrap them with `abortableQuery` so they get cancelled if the HTTP request is aborted:

```ts
import { abortableQuery, useTxConnection } from '@putnami/database';

async function heavyReport(filters: ReportFilters) {
  const sql = await useTxConnection(undefined, 'read');

  const rows = await abortableQuery(sql`
    SELECT
      date_trunc('month', created_at) AS month,
      COUNT(*) AS orders,
      SUM(total) AS revenue
    FROM orders
    WHERE created_at >= ${filters.since}
    GROUP BY month
    ORDER BY month
  `);

  return rows;
}
```

If the client disconnects or the request passes its timeout while this query runs, `abortableQuery` sends a PostgreSQL cancel request and throws `QueryAbortError`, even when the connection never answers: at once on the timeout; on a disconnect, within one 5 ms sweep interval (later while the event loop is saturated) until the query has run for 5 to 10 ms, and at once afterwards. The server ignores a cancel that arrives before it has read the query, so the cancel goes again, 50 ms later and then at doubling intervals up to one second, until the query settles, at most 16 times. Without it, the query runs to completion on the server even though nobody is waiting for the result.

Repository methods already use `abortableQuery` internally — you only need it for raw queries.

## Typing results

Queries return `SqlResult<SqlRow[]>` by default: the rows, with camelCase keys, plus `count` and `command`. For type safety, name the statement's columns in an interface and give it to the query. The rows are typed with the camelCase keys they come back with, so `row.order_count` fails the type check and `row.orderCount` reads:

```ts nocheck
interface UserWithStats {
  id: string;
  name: string;
  email: string;
  orderCount: number;
  totalSpent: number;
}

async findUsersWithStats(): Promise<UserWithStats[]> {
  const sql = await this.conn('read');
  return await sql<UserWithStats[]>`
    SELECT u.id, u.name, u.email,
           COUNT(o.id)::int AS order_count,
           COALESCE(SUM(o.total), 0)::numeric AS total_spent
    FROM users u
    LEFT JOIN orders o ON o.user_id = u.id
    GROUP BY u.id
    ORDER BY total_spent DESC
  `;
}
```

A row type may write the column names instead (`order_count`): the rows still read `orderCount`. `.driverRows()` keeps the names the statement returns, in the rows and in their type. A cast (`as`) skips this check.

For a join, type the rows from your tables with [typed joins](#typed-joins). For queries that return entities from a single table, `helper.toEntity()` maps rows back to the inferred type:

```ts
async findActiveByJoin(): Promise<User[]> {
  const sql = await this.conn('read');
  const rows = await sql`
    SELECT u.*
    FROM users u
    INNER JOIN subscriptions s ON s.user_id = u.id
    WHERE s.status = 'active'
  `;
  return rows.map(row => this.helper.toEntity<User>(row));
}
```

## Performance

### Use EXPLAIN to understand query plans

```ts
async explainQuery() {
  const sql = await this.conn('read');
  const plan = await sql`
    EXPLAIN ANALYZE
    SELECT u.*, COUNT(o.id) AS order_count
    FROM users u
    LEFT JOIN orders o ON o.user_id = u.id
    GROUP BY u.id
  `;
  for (const row of plan) {
    console.log(row['QUERY PLAN']);
  }
}
```

### Index the columns you JOIN and filter on

JOINs are only fast when the joined column is indexed. Foreign keys don't create indexes automatically in PostgreSQL:

```sql
-- Migration: add indexes for JOIN performance
CREATE INDEX idx_orders_user_id ON orders (user_id);
CREATE INDEX idx_order_items_order_id ON order_items (order_id);
CREATE INDEX idx_order_items_product_id ON order_items (product_id);
```

### Avoid N+1 queries

Instead of looping and querying per item:

```ts
// Bad: N+1 queries
const users = await userRepo.find({ status: 'active' });
for (const user of users) {
  const orders = await orderRepo.find({ userId: user.id });
  user.orders = orders;
}
```

Use a single JOIN or a batched IN query:

```ts
// Good: single query
async findUsersWithOrders() {
  const sql = await this.conn('read');
  const rows = await sql`
    SELECT
      u.id, u.name,
      COALESCE(
        json_agg(json_build_object('id', o.id, 'total', o.total))
        FILTER (WHERE o.id IS NOT NULL),
        '[]'
      ) AS orders
    FROM users u
    LEFT JOIN orders o ON o.user_id = u.id
    WHERE u.status = 'active'
    GROUP BY u.id, u.name
  `;
  return rows;
}
```

### Paginate with LIMIT/OFFSET or cursors

Always use LIMIT, and end ORDER BY with the key: rows that share a date have no order of their own, so a page could repeat one or miss it. A Repository `find()` fails past `maxRowLimit` rows — raw queries don't have this safety net:

```ts
// Always set a LIMIT on raw queries
const rows = await sql`
  SELECT * FROM large_table
  WHERE status = ${status}
  ORDER BY created_at DESC, id DESC
  LIMIT ${pageSize}
  OFFSET ${(page - 1) * pageSize}
`;
```

For large offsets (> 10k rows), consider cursor-based pagination:

```ts
// Cursor-based: faster for deep pages
const rows = await sql`
  SELECT * FROM large_table
  WHERE (created_at, id) < (${cursor.createdAt}, ${cursor.id})
    AND status = ${status}
  ORDER BY created_at DESC, id DESC
  LIMIT ${pageSize}
`;
```
