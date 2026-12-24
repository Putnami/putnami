import type { SqlClient, SqlRow } from './sql-client';

/**
 * Compile-time regression gate (requirement raw-rows-are-typed-by-their-keys
 * of specs/typed-sql-selections.json): the rows of a raw query are typed with
 * the camelCase keys they come back with, whatever case its row type writes.
 * This file fails `build~types` when a snake_case key reads again. It is
 * type-only coverage: nothing here runs, and nothing is re-exported from the
 * package index.
 */
type Equals<A, B> = (<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;

interface ArticleRow {
  article_id: string;
  createdAt: string;
  line_2_text?: string;
}

export async function rawRowChecks(sql: SqlClient): Promise<void> {
  const [article] = await sql<ArticleRow[]>`SELECT article_id, created_at, line_2_text FROM articles`;
  const exact: Equals<typeof article, { articleId: string; createdAt: string; line2Text?: string }> = true;
  void exact;
  // @ts-expect-error the row's key is articleId
  void article.article_id;

  const [unsafe] = await sql.unsafe<ArticleRow[]>('SELECT article_id FROM articles').simple().execute();
  void unsafe.articleId;
  // @ts-expect-error the row's key is articleId
  void unsafe.article_id;

  // The driver's rows keep the names of the columns.
  const [driver] = await sql<ArticleRow[]>`SELECT article_id FROM articles`.execute().driverRows();
  void driver.article_id;
  // @ts-expect-error the driver's row has no articleId
  void driver.articleId;

  // A tuple keeps its length, and an `any` row stays one.
  const [count] = await sql<[{ row_count: number }]>`SELECT count(*)::int AS row_count FROM articles`;
  const rowCount: number = count.rowCount;
  void rowCount;
  // biome-ignore lint/suspicious/noExplicitAny: the case under check
  const loose: ArticleRow[] = await sql<any[]>`SELECT article_id FROM articles`;
  void loose;

  const untyped: SqlRow[] = await sql`SELECT 1 AS one`;
  void untyped;
}
