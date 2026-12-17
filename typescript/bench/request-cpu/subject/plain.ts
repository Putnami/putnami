/**
 * The floor the bench compares the framework with: the subject's routes
 * written by hand on `Bun.serve` and Bun's own SQL client, with no framework
 * module loaded. Each route answers what the framework's answers in `bare`
 * (`users.ts`, `serve.ts`) on success: the same paths, statuses and JSON bodies, the
 * same table, the same pool size, and its validation written by hand.
 * `/livez` answers as `health` does, and `/healthz` tells the bench the
 * server is ready.
 */

import { SQL } from 'bun';
import { PORT_LINE_PREFIX } from './port-line';
import { usersMigration } from './users-migration';

const sql = new SQL(process.env['DATABASE_URL'] as string, { max: 10 });
await sql.unsafe(usersMigration.sql);

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

interface UserBody {
  email: string;
  name: string;
  age: number;
}

/** The body `check` and `insert` take, validated by hand, or undefined. */
async function userBody(request: Request): Promise<UserBody | undefined> {
  let body: unknown;
  try {
    body = await request.json();
  } catch {
    return undefined;
  }
  const value = body as Partial<UserBody> | null;
  if (
    typeof value?.email !== 'string' ||
    !EMAIL.test(value.email) ||
    typeof value.name !== 'string' ||
    typeof value.age !== 'number' ||
    !Number.isInteger(value.age)
  ) {
    return undefined;
  }
  return { email: value.email, name: value.name, age: value.age };
}

const invalid = () => Response.json({ error: 'Invalid input' }, { status: 400 });
const health = () => Response.json({ status: 'ok' });
const greeting = { text: 'hello' };

/** A query parameter as a number, the default when absent, or NaN when it is not one. */
function numberParam(params: URLSearchParams, name: string, fallback: number): number {
  const raw = params.get(name);
  return raw === null ? fallback : Number(raw);
}

const server = Bun.serve({
  port: Number(process.env['PORT']),
  hostname: '127.0.0.1',
  routes: {
    '/healthz': () => new Response('ok'),
    '/livez': health,
    '/health': { GET: health },
    // The same answer as the framework's `inject` route, from a module-level instance.
    '/inject': { GET: async () => Response.json({ greeting: greeting.text }) },
    '/check': {
      POST: async (request) => {
        const body = await userBody(request);
        return body ? Response.json({ valid: true, name: body.name }) : invalid();
      },
    },
    '/users': {
      GET: async (request) => {
        const params = new URL(request.url).searchParams;
        const limit = numberParam(params, 'limit', 50);
        const offset = numberParam(params, 'offset', 0);
        if (!Number.isFinite(limit) || !Number.isFinite(offset)) return invalid();
        const users =
          await sql`SELECT id, email, name, age, created_at AS "createdAt" FROM users ORDER BY created_at LIMIT ${limit} OFFSET ${offset}`;
        const [{ total }] = await sql`SELECT count(*)::int AS total FROM users`;
        return Response.json({ users, total, limit, offset });
      },
      POST: async (request) => {
        const body = await userBody(request);
        if (!body) return invalid();
        const [user] = await sql`
          INSERT INTO users (id, email, name, age)
          VALUES (${crypto.randomUUID()}, ${body.email}, ${body.name}, ${body.age})
          RETURNING id, email, name, age, created_at AS "createdAt"`;
        return Response.json({ user }, { status: 201 });
      },
    },
    '/users/:id': {
      GET: async (request) => {
        if (!UUID.test(request.params.id)) return invalid();
        const [user] =
          await sql`SELECT id, email, name, age, created_at AS "createdAt" FROM users WHERE id = ${request.params.id}`;
        return user ? Response.json({ user }) : Response.json({ error: 'User not found' }, { status: 404 });
      },
    },
  },
  fetch: () => new Response('Not Found', { status: 404 }),
});
// The bench starts it on PORT=0 and reads the port it got.
process.stderr.write(`${PORT_LINE_PREFIX}${server.port}\n`);
