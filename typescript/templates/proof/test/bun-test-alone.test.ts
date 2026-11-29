/**
 * A project rendered from the typescript-web template passes its tests with
 * `bun test` alone: no Putnami CLI, no preBuild hook run beforehand and no
 * `PUTNAMI_*` variable. createTestApp generates the pages the tests fetch, in
 * process, through the putnami-generate runner.
 *
 * templates.test.ts proves the same tests the way `putnami test` runs them,
 * after the hooks; this file proves the path a user without the CLI takes.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { existsSync } from 'node:fs';
import { dirname, join } from 'node:path';
import {
  discoverTemplates,
  disposeProject,
  findWorkspaceRoot,
  prepareProject,
  type RenderedProject,
  TYPESCRIPT_EXTENSION,
} from './harness';

// The run compiles the framework from source and bundles the client on a loaded host.
setDefaultTimeout(300_000);

const proofDir = dirname(import.meta.dir);
const root = findWorkspaceRoot(proofDir);
const template = discoverTemplates(dirname(proofDir), TYPESCRIPT_EXTENSION).find(
  (candidate) => candidate.name === 'typescript-web',
);

/** The environment of a shell with no Putnami CLI: no PUTNAMI_* variable, the project as working directory. */
function bareEnv(project: string): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) {
      env[key] = value;
    }
  }
  env['PWD'] = project;
  return env;
}

describe('the typescript-web template without the Putnami CLI', () => {
  let rendered: RenderedProject | undefined;

  beforeAll(() => {
    if (!template) {
      throw new Error('the typescript-web template is not beside the proof');
    }
    rendered = prepareProject(root, proofDir, template);
  });

  afterAll(() => {
    disposeProject(rendered);
  });

  test('passes the tests it ships with bun test alone', async () => {
    const project = rendered?.project ?? '';
    expect(existsSync(join(project, '.gen'))).toBe(false);
    const proc = Bun.spawn([process.execPath, 'test'], {
      cwd: project,
      env: bareEnv(project),
      stdin: 'ignore',
      stdout: 'pipe',
      stderr: 'pipe',
    });
    const [stdout, stderr, exitCode] = await Promise.all([
      new Response(proc.stdout).text(),
      new Response(proc.stderr).text(),
      proc.exited,
    ]);
    if (exitCode !== 0) {
      throw new Error(`bun test exited ${exitCode}:\n${`${stdout}${stderr}`.slice(-8000)}`);
    }
    expect(existsSync(join(project, '.gen', 'src', 'app', '.react-application.gen.tsx'))).toBe(true);
  });
});
