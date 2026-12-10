/**
 * The users table, its migration and the three endpoints the bench measures.
 * They mirror the `users` routes of `typescript/samples/06-database`, but the
 * bench owns them: a change to the sample never moves the baseline, and a
 * change here is a change of the measured subject, quoted as such.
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

export const usersMigration = {
  name: '20260211194151_create_users',
  sql: `
    CREATE TABLE IF NOT EXISTS users (
      id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
      email VARCHAR(255) UNIQUE NOT NULL,
      name VARCHAR(255) NOT NULL,
      age INTEGER,
      created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
    );

    CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);
  `,
  down: `
    DROP INDEX IF EXISTS idx_users_email;
    DROP TABLE IF EXISTS users;
  `,
};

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
