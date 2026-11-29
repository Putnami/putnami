import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { closeAllDatabases, database } from '@putnami/database';
import { provision } from '@putnami/database/testing';
import { checks, type ServedApp, serveApp } from './harness';

interface Note {
  id: unknown;
  title: string;
  body: string | null;
}

describe('notes API', () => {
  let served: ServedApp;
  let cleanup: () => Promise<void> = async () => {};
  beforeAll(async () => {
    cleanup = (await provision()).cleanup;
    served = await serveApp();
  });
  afterAll(async () => {
    await served?.stop();
    await closeAllDatabases().catch(() => {});
    await cleanup();
  });

  const post = (body: unknown) =>
    served.fetch('/notes', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify(body),
    });
  const list = async (): Promise<Note[]> => {
    const res = await served.fetch('/notes');
    expect(res.status).toBe(200);
    return ((await res.json()) as { notes: Note[] }).notes;
  };

  checks('server-endpoint-table', {
    'a migration the framework applied created the notes table': async () => {
      const db = await database('default');
      const [table] = await db`SELECT to_regclass('notes')::text AS name`;
      expect(table?.['name']).toBe('notes');
      const [history] = await db`SELECT count(*)::int AS applied FROM migration.migrations WHERE success = 1`;
      expect(Number(history?.['applied'] ?? 0)).toBeGreaterThan(0);
    },
    'stores a note and answers 201 with it': async () => {
      const res = await post({ title: 'First', body: 'Hello' });
      expect(res.status).toBe(201);
      const { note } = (await res.json()) as { note: Note };
      expect(note.title).toBe('First');
      expect(note.body).toBe('Hello');
      expect(note.id).toBeDefined();
    },
    'answers a note without a body with body null': async () => {
      const res = await post({ title: 'Second' });
      expect(res.status).toBe(201);
      expect(((await res.json()) as { note: Note }).note.body).toBeNull();
    },
    'refuses a missing, empty or too long title with 400 and stores nothing': async () => {
      const before = (await list()).length;
      expect((await post({ body: 'no title' })).status).toBe(400);
      expect((await post({ title: '' })).status).toBe(400);
      expect((await post({ title: 'x'.repeat(121) })).status).toBe(400);
      expect((await list()).length).toBe(before);
    },
    'accepts a title of 120 characters': async () => {
      expect((await post({ title: 'y'.repeat(120) })).status).toBe(201);
    },
    'lists every note, oldest first': async () => {
      const titles = (await list()).map((note) => note.title);
      expect(titles.slice(0, 2)).toEqual(['First', 'Second']);
      expect(titles).toHaveLength(3);
    },
  });
});
