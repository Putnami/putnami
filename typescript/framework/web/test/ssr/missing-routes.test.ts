/**
 * A start whose page folder exists but whose generated loader does not fails,
 * and names the command that writes the loader, instead of serving no page.
 */
import { afterAll, afterEach, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { application, GENERATE_COMMAND, http, MissingGeneratedRoutesError } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { react } from '../../src';

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'missing-generated-routes' } as const;
const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
const roots: string[] = [];

function project(): string {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-missing-pages-')));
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

describe('a start without generated pages', () => {
  specTest(
    'a page folder without its generated loader fails start and names the command',
    { ...SPEC, check: 'a-missing-react-loader-fails-start-and-names-the-command' },
    async () => {
      const root = project();
      const scanPath = join(root, 'src', 'app');
      mkdirSync(scanPath, { recursive: true });
      writeFileSync(join(scanPath, 'page.tsx'), 'export default function Page() { return null; }\n');

      const app = application()
        .use(http({ port: 0 }))
        .use(react({ scanPath }));
      const error = (await app.start().catch((e: unknown) => e)) as Error;
      expect(error).toBeInstanceOf(MissingGeneratedRoutesError);
      expect(error.message).toContain(GENERATE_COMMAND);
      expect(error.message).toContain('page routes of src/app');
    },
  );

  it('prepare() succeeds on a page folder without its generated loader', async () => {
    const root = project();
    const scanPath = join(root, 'src', 'app');
    mkdirSync(scanPath, { recursive: true });
    writeFileSync(join(scanPath, 'page.tsx'), 'export default function Page() { return null; }\n');
    await application()
      .use(http({ port: 0 }))
      .use(react({ scanPath }))
      .prepare();
  });

  it('starts when the page folder holds no page or layout', async () => {
    const root = project();
    const scanPath = join(root, 'src', 'app');
    mkdirSync(scanPath, { recursive: true });
    writeFileSync(join(scanPath, 'util.ts'), 'export const x = 1;\n');
    const app = application()
      .use(http({ port: 0 }))
      .use(react({ scanPath }));
    await app.start();
    await app.stop();
  });

  it('starts when the page folder does not exist', async () => {
    const root = project();
    const app = application()
      .use(http({ port: 0 }))
      .use(react({ scanPath: join(root, 'src', 'app') }));
    await app.start();
    await app.stop();
  });
});
