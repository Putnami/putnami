import { describe, expect } from 'bun:test';
import { cpSync, existsSync, mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { unpack } from './fixture';

const requirement = {
  feature: 'migration/next-migration',
  requirement: 'plan-and-migrate-read-with-the-app-typescript',
};
const app = 'apps/chatbot';
const compiler = Bun.resolveSync('typescript', import.meta.dir);

/** Installs under `dir` a typescript package that writes `loaded <name>` when it loads. */
function installTypescript(dir: string, name: string, version: string): void {
  const at = join(dir, 'typescript');
  mkdirSync(at, { recursive: true });
  writeFileSync(join(at, 'package.json'), JSON.stringify({ name: 'typescript', version, main: 'index.js' }));
  writeFileSync(
    join(at, 'index.js'),
    `process.stderr.write('loaded ${name}\\n');\nmodule.exports = require(${JSON.stringify(compiler)});\n`,
  );
}

/** The engine as the extension installs it, outside this workspace, with a
 * typescript beside it and another on NODE_PATH. */
function installedExtension() {
  const root = mkdtempSync(join(tmpdir(), 'next-extension-'));
  const tools = join(root, 'extension', 'tools');
  for (const entry of ['bin', 'src', 'next.ts', 'package.json'])
    cpSync(join(import.meta.dir, '..', entry), join(tools, entry), { recursive: true });
  installTypescript(join(tools, 'node_modules'), 'the typescript beside the extension', '6.0.3');
  installTypescript(join(root, 'global'), 'the typescript on NODE_PATH', '6.0.3');
  const cache = join(root, 'bun-cache');
  return {
    cache,
    /** Runs `putnami next <args>` in the workspace `cwd`. */
    async next(cwd: string, ...args: string[]) {
      const run = Bun.spawn([join(tools, 'bin', 'next'), ...args], {
        cwd,
        env: {
          PATH: [dirname(process.execPath), process.env['PATH']].join(delimiter),
          HOME: root,
          PUTNAMI_HOME: join(root, 'putnami'),
          NODE_PATH: join(root, 'global'),
          BUN_INSTALL_CACHE_DIR: cache,
        },
        stdout: 'pipe',
        stderr: 'pipe',
      });
      const [stdout, stderr, code] = await Promise.all([
        new Response(run.stdout).text(),
        new Response(run.stderr).text(),
        run.exited,
      ]);
      return { stdout, stderr, code };
    },
  };
}

describe('the entry point of putnami next', () => {
  for (const [layout, at] of [
    ['its own node_modules', `${app}/node_modules`],
    ['the node_modules of its workspace', 'node_modules'],
  ] as const) {
    specTest(
      `reads the app with the typescript in ${layout}`,
      { ...requirement, check: 'the-engine-loads-the-typescript-the-app-resolves' },
      async () => {
        const root = unpack('chatbot.txtar', app);
        installTypescript(join(root, at), 'the typescript of the app', '5.9.3');
        const extension = installedExtension();
        const plan = await extension.next(root, 'plan');
        expect(plan.stderr).toBe('loaded the typescript of the app\n');
        expect(plan.stdout).toContain(`# Migration plan of ${app}`);
        expect(plan.code).toBe(0);
        expect(existsSync(extension.cache)).toBe(false);
      },
    );
  }

  specTest(
    'fails for an app that resolves no typescript, and downloads none',
    { ...requirement, check: 'an-app-without-typescript-fails-with-no-download' },
    async () => {
      // Bun installs a missing package only where no node_modules is in reach.
      const root = unpack('chatbot.txtar', app, null);
      const extension = installedExtension();
      const plan = await extension.next(root, 'plan');
      expect(plan.stderr).toBe(
        `putnami next: ${app} does not resolve the typescript package: putnami next reads the app with the app's own TypeScript, so install the app's dependencies first\n`,
      );
      expect(plan.code).toBe(1);
      expect(existsSync(extension.cache)).toBe(false);
    },
  );
});
