import { database } from '@putnami/database';

export interface Book {
  id: number;
  title: string;
  author: string;
}

export async function listBooks(): Promise<Book[]> {
  const db = await database('default');
  const rows = await db`SELECT id, title, author FROM books ORDER BY id`;
  return rows.map((row) => ({ id: Number(row['id']), title: String(row['title']), author: String(row['author']) }));
}

export async function addBook(title: string, author: string): Promise<Book> {
  const db = await database('default');
  const [row] = await db`INSERT INTO books (title, author) VALUES (${title}, ${author}) RETURNING id`;
  return { id: Number(row?.['id']), title, author };
}
