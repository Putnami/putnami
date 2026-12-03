export const migration = {
  name: '20261202100000_create_books',
  sql: `
    CREATE TABLE IF NOT EXISTS books (
      id BIGSERIAL PRIMARY KEY,
      title VARCHAR(200) NOT NULL,
      author TEXT NOT NULL,
      created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
    );
  `,
  down: 'DROP TABLE IF EXISTS books;',
};
