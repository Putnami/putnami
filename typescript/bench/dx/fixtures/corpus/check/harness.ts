/**
 * The helper every hidden check of the corpus imports. The benchmark copies it
 * with the checks into the project's test/dx-bench-check/ after the agent has
 * finished, and `putnami test` runs them with the project's own tests.
 */
import { afterAll, it } from 'bun:test';
import { rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { type application, HttpPlugin } from '@putnami/application';

type Application = ReturnType<typeof application>;

/** The project's application, as src/main.ts composes it, served on a free port. */
export interface ServedApp {
  fetch(path: string, init?: RequestInit): Promise<Response>;
  stop(): Promise<void>;
}

/** Starts the application src/main.ts exports as `app`, as `putnami serve` does, on a free port. */
export async function serveApp(): Promise<ServedApp> {
  const previousPort = process.env['PORT'];
  process.env['PORT'] = '0';
  const main = (await import('../../src/main')) as { app: () => Application };
  const instance = main.app();
  await instance.build({ publishCapabilityManifest: false, publishMigrationArtifacts: false });
  await instance.start();
  const port = instance.getPlugin(HttpPlugin).getServer()?.port;
  if (port === undefined) {
    throw new Error('the application serves no HTTP port');
  }
  const base = `http://127.0.0.1:${port}`;
  return {
    fetch: (path, init) => fetch(`${base}${path}`, { redirect: 'manual', ...init }),
    stop: async () => {
      await instance.stop();
      if (previousPort === undefined) {
        delete process.env['PORT'];
      } else {
        process.env['PORT'] = previousPort;
      }
    },
  };
}

/**
 * Registers one test per case, and writes the marker `.passed-<name>` beside
 * this file once every case has passed. The benchmark reads the marker: a
 * check that did not run, or that a test runner skipped, has not passed.
 */
export function checks(name: string, cases: Record<string, () => Promise<void>>): void {
  const marker = join(import.meta.dir, `.passed-${name}`);
  rmSync(marker, { force: true });
  const total = Object.keys(cases).length;
  let passed = 0;
  for (const [title, run] of Object.entries(cases)) {
    it(title, async () => {
      await run();
      passed++;
    });
  }
  afterAll(() => {
    if (passed === total) {
      writeFileSync(marker, '');
    }
  });
}
