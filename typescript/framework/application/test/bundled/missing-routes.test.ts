/**
 * A start whose scanned route folder exists but whose generated loader does
 * not fails, and names the command that writes the loader, instead of serving
 * none of those routes.
 */
import { afterAll, afterEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { api, application, GENERATE_COMMAND, http, MissingGeneratedRoutesError } from '../../src';

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'missing-generated-routes' } as const;
const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
const roots: string[] = [];

function project(): string {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-missing-routes-')));
  roots.push(root);
  process.env['PUTNAMI_PROJECT_ROOT'] = root;
  return root;
}

afterEach(() => {
  if (originalProjectRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
  else process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
});

afterAll(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

describe('a start without generated routes', () => {
  specTest(
    'a scanned API folder without its generated loader fails start and names the command',
    { ...SPEC, check: 'a-missing-api-loader-fails-start-and-names-the-command' },
    async () => {
      const root = project();
      const scanPath = join(root, 'src', 'api');
      mkdirSync(scanPath, { recursive: true });
      writeFileSync(join(scanPath, 'get.ts'), 'export default () => ({ ok: true });\n');

      const app = application()
        .use(http({ port: 0 }))
        .use(api({ scanPath }));
      const started = app.start();
      await expect(started).rejects.toBeInstanceOf(MissingGeneratedRoutesError);
      const error = (await started.catch((e: unknown) => e)) as Error;
      expect(error.message).toContain(GENERATE_COMMAND);
      expect(error.message).toContain('src/api');
      expect(error.message).toContain('.gen/src/api/.api-application.gen.ts');
    },
  );

  specTest(
    'prepare() succeeds on a scanned API folder without its generated loader',
    { ...SPEC, check: 'prepare-without-a-generated-loader-succeeds' },
    async () => {
      // prepare() alone is the migration CLI path: it serves no route.
      const root = project();
      const scanPath = join(root, 'src', 'api');
      mkdirSync(scanPath, { recursive: true });
      writeFileSync(join(scanPath, 'get.ts'), 'export default () => ({ ok: true });\n');
      const app = application()
        .use(http({ port: 0 }))
        .use(api({ scanPath }));
      await app.prepare();
    },
  );

  specTest(
    'starts when the API folder holds no route file',
    { ...SPEC, check: 'a-route-folder-without-route-files-starts' },
    async () => {
      const root = project();
      const scanPath = join(root, 'src', 'api');
      mkdirSync(join(scanPath, 'shared'), { recursive: true });
      writeFileSync(join(scanPath, 'shared', 'schema.ts'), 'export const x = 1;\n');
      const app = application()
        .use(http({ port: 0 }))
        .use(api({ scanPath }));
      await app.start();
      await app.stop();
    },
  );

  it('fails before migrations run or any plugin starts', async () => {
    const root = project();
    const scanPath = join(root, 'src', 'api');
    mkdirSync(scanPath, { recursive: true });
    writeFileSync(join(scanPath, 'get.ts'), 'export default () => ({ ok: true });\n');
    const reached: string[] = [];
    const app = application()
      .use(http({ port: 0 }))
      .use(api({ scanPath }))
      .use({
        migrate: () => {
          reached.push('migrate');
        },
        start: () => {
          reached.push('start');
        },
      });
    await expect(app.start()).rejects.toBeInstanceOf(MissingGeneratedRoutesError);
    expect(reached).toEqual([]);
  });

  specTest(
    'an application whose route folder does not exist starts',
    { ...SPEC, check: 'an-application-without-a-route-folder-starts' },
    async () => {
      const root = project();
      const app = application()
        .use(http({ port: 0 }))
        .use(api({ scanPath: join(root, 'src', 'api') }))
        .use(api({ autoScan: false }));
      await app.start();
      await app.stop();
    },
  );
});
