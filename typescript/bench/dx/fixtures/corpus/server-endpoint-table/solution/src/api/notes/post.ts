import { badRequest, endpoint, json, Optional } from '@putnami/application';
import { database } from '@putnami/database';

export default endpoint()
  .body({ title: Optional(String), body: Optional(String) })
  .handle(async (ctx) => {
    const { title, body } = await ctx.body();
    if (!title || title.length > 120) {
      return badRequest({ error: 'title must hold 1 to 120 characters' });
    }
    const db = await database('default');
    const [row] =
      await db`INSERT INTO notes (title, body) VALUES (${title}, ${body ?? null}) RETURNING id, title, body`;
    if (!row) {
      throw new Error('the insert returned no row');
    }
    return json({ note: { id: Number(row['id']), title: row['title'], body: row['body'] } }, { status: 201 });
  });
