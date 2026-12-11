/**
 * The users table, its migration and the endpoints the bench measures: the
 * three `users` routes mirror those of `typescript/samples/06-database`, and
 * `health` and `check` are the two shapes without a database. The bench owns
 * them: a change to the sample never moves the baseline, and a change here is
 * a change of the measured subject, quoted as such. `plain.ts` serves the same
 * routes on `Bun.serve` alone.
 */

import { endpoint, json, notFound } from '@putnami/application';
import { Column, Key, Repository, Table } from '@putnami/database';
import { Email, Int, Optional, Uuid } from '@putnami/runtime';

export const Users = Table('users', {
  id: Key(Uuid),
  email: Column(Email),
  name: Column(String),
  age: Column(Int),
  createdAt: Column(String, { columnName: 'created_at', default: 'NOW()' }),
});

export { usersMigration } from './users-migration';

/** GET /health: a compiled route that answers a constant JSON value, no database. */
export const health = endpoint().handle(() => ({ status: 'ok' }));

/** A service the application provides as a singleton: no provider of the subject is request-scoped. */
export class Greeting {
  readonly text = 'hello';
}

/** GET /inject: a handler that injects a singleton, answered without a database. */
export const inject = endpoint()
  .inject({ greeting: Greeting })
  .handle(async (ctx) => ({ greeting: ctx.deps.greeting.text }));

/** POST /check: a validated body, answered without a database. */
export const check = endpoint()
  .body({
    email: Email,
    name: String,
    age: Int,
  })
  .handle(async (ctx) => {
    const body = await ctx.body();
    return { valid: true, name: body.name };
  });

/** GET /users: a page of users and their count. */
export const listUsers = endpoint()
  .query({
    limit: Optional(Number),
    offset: Optional(Number),
    orderBy: Optional(String),
  })
  .handle(async (ctx) => {
    const query = ctx.queryParams();
    const repo = new Repository(Users);
    const users = await repo.find(
      {},
      {
        limit: query.limit || 50,
        offset: query.offset || 0,
        orderBy: query.orderBy || 'createdAt',
      },
    );
    const total = await repo.count({});
    return { users, total, limit: query.limit || 50, offset: query.offset || 0 };
  });

/** POST /users: one insert. */
export const createUser = endpoint()
  .body({
    email: Email,
    name: String,
    age: Int,
  })
  .handle(async (ctx) => {
    const body = await ctx.body();
    const repo = new Repository(Users);
    const user = await repo.save({
      id: crypto.randomUUID(),
      email: body.email,
      name: body.name,
      age: body.age,
    });
    return json({ user }, { status: 201 });
  });

/** GET /users/[id]: one point read. */
export const getUser = endpoint()
  .params({ id: Uuid })
  .handle(async (ctx) => {
    const repo = new Repository(Users);
    const user = await repo.get({ id: ctx.params.id });
    if (!user) {
      return notFound({ error: 'User not found' });
    }
    return { user };
  });
