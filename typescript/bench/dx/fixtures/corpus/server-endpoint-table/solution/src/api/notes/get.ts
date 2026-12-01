import { endpoint } from '@putnami/application';
import { database } from '@putnami/database';

export default endpoint().handle(async () => {
  const db = await database('default');
  const rows = await db`SELECT id, title, body FROM notes ORDER BY created_at, id`;
  return { notes: rows.map((row) => ({ id: Number(row['id']), title: row['title'], body: row['body'] })) };
});
