export const migration = {
  name: '20261129100000_create_notes',
  sql: `
    CREATE TABLE IF NOT EXISTS notes (
      id BIGSERIAL PRIMARY KEY,
      title VARCHAR(120) NOT NULL,
      body TEXT,
      created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
    );
  `,
  down: 'DROP TABLE IF EXISTS notes;',
};
