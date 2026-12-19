/**
 * A pages folder outside the project, such as a workspace library's
 * `src/app`, named by `putnami.react.scanPath` in conf/.env.yaml. The route
 * module used to be written at `.gen/<project-relative pages folder>`, which
 * for such a folder climbs out of `.gen/` and out of the project, where
 * `@putnami/web` does not resolve. It now goes under `.gen/@external/`, where
 * the generate step writes it and the server loads it.
 *
 * It runs `bun test` on a copy of the 03-web sample whose pages live in a
 * library beside the project, so the pages come from the module the generate
 * step writes, as they do in an application.
 */
import {
  cpSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';

// The run bundles the client and spawns the hooks: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const SAMPLE = resolve(import.meta.dir, '../../../../samples/03-web');

const PAGES_OUTSIDE_TEST = `import { existsSync } from 'node:fs';
import { join } from 'node:path';
import { afterEach, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { react } from '@putnami/web';

let testApp: TestApp | undefined;
afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
});

it('serves the pages of a folder outside the project from a route module under .gen', async () => {
  testApp = await createTestApp({ plugins: [react()] });
  const project = process.cwd();
  // Outside the project: two levels up, then the library's path.
  const gen = join(project, '.gen', '@external', '2', 'lib', 'src', 'app');
  expect(existsSync(join(gen, '.react-application.gen.tsx'))).toBe(true);
  // The folder the project-relative path climbed to holds nothing.
  expect(existsSync(join(project, '..', 'lib'))).toBe(false);

  const res = await testApp.fetch('/');
  expect(res.status).toBe(200);
  expect(await res.text()).toContain('<html');
}, 120_000);
`;

/** The environment of a shell with no Putnami CLI: no PUTNAMI_* variable. */
function bareEnv(): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) env[key] = value;
  }
  return env;
}

describe('a pages folder outside the project', () => {
  let workspace: string;
  let project: string;

  beforeEach(() => {
    // The workspace holds the project and a library beside it, each with its
    // own node_modules: a route module written anywhere but under the project
    // cannot resolve the framework.
    workspace = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-pages-outside-')));
    project = join(workspace, 'apps', 'app');
    const library = join(workspace, 'lib');
    mkdirSync(join(library, 'src'), { recursive: true });
    cpSync(join(SAMPLE, 'src', 'app'), join(library, 'src', 'app'), { recursive: true });
    cpSync(join(SAMPLE, 'src', 'store.ts'), join(library, 'src', 'store.ts'));
    symlinkSync(join(SAMPLE, 'node_modules'), join(library, 'node_modules'));

    mkdirSync(project, { recursive: true });
    cpSync(join(SAMPLE, 'package.json'), join(project, 'package.json'));
    cpSync(join(SAMPLE, 'src'), join(project, 'src'), {
      recursive: true,
      filter: (source) => !source.startsWith(join(SAMPLE, 'src', 'app')),
    });
    symlinkSync(join(SAMPLE, 'node_modules'), join(project, 'node_modules'));
    mkdirSync(join(project, 'conf'));
    writeFileSync(join(project, 'conf', '.env.yaml'), 'putnami:\n  react:\n    scanPath: ../../lib/src/app\n');
    mkdirSync(join(project, 'test'));
    writeFileSync(join(project, 'test', 'pages-outside.test.ts'), PAGES_OUTSIDE_TEST);
  });

  afterEach(() => {
    rmSync(workspace, { recursive: true, force: true });
  });

  specTest(
    'the generate step writes the route module of a pages folder outside the project under .gen and the server serves it',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'pages-folder-from-configuration-files',
      check: 'a-pages-folder-outside-the-project-is-served-from-a-route-module-under-gen',
    },
    () => {
      const run = Bun.spawnSync([process.execPath, 'test'], { cwd: project, env: { ...bareEnv(), PWD: project } });
      const output = run.stderr.toString();
      expect({ exitCode: run.exitCode, output: output.slice(-4000) }).toMatchObject({ exitCode: 0 });
      expect(output).toContain('1 pass');
      // Nothing generated lands in the library.
      expect(readFileSync(join(workspace, 'lib', 'src', 'app', 'page.tsx'), 'utf8')).toBeTruthy();
      expect(new Bun.Glob('**/*.gen.*').scanSync({ cwd: join(workspace, 'lib', 'src'), dot: true }).next()).toEqual({
        done: true,
        value: undefined,
      });
    },
  );
  specTest(
    'under a cached task of the CLI, the generate step refuses an undeclared pages folder outside the project and builds a declared one',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'pages-folder-from-configuration-files',
      check: 'a-pages-folder-outside-the-project-is-served-from-a-route-module-under-gen',
    },
    () => {
      writeFileSync(join(workspace, 'putnami.workspace.json'), '{}\n');
      const env = { ...bareEnv(), PWD: project, PUTNAMI_CACHED_TASK: 'true', PUTNAMI_WORKSPACE_ROOT: workspace };
      const refused = Bun.spawnSync([process.execPath, 'test'], { cwd: project, env });
      const refusal = refused.stdout.toString() + refused.stderr.toString();
      expect(refused.exitCode).not.toBe(0);
      expect(refusal).toContain('no filePatterns declares it');
      expect(refusal).toContain('"filePatterns": ["../../lib/src/app/**"]');

      writeFileSync(
        join(project, 'putnami.json'),
        JSON.stringify({ options: { '@putnami/typescript': { filePatterns: ['../../lib/src/app/**'] } } }),
      );
      const built = Bun.spawnSync([process.execPath, 'test'], { cwd: project, env });
      const output = built.stderr.toString();
      expect({ exitCode: built.exitCode, output: output.slice(-4000) }).toMatchObject({ exitCode: 0 });
      expect(output).toContain('1 pass');
    },
  );
});
