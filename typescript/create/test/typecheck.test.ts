/**
 * A project `bun create @putnami` renders refuses a type error on the Bun-only
 * path: `bun run typecheck` and `bun run build` fail with the compiler's
 * diagnostic, where `bun test` would pass (Bun transpiles without checking
 * types), and both pass once the code is fixed.
 *
 * Nothing reaches a registry: the project is rendered outside any workspace
 * and its dependencies are linked from this repository, the framework sources
 * it is released with, as `bun install` would place them, bins included.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout } from 'bun:test';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { createProject } from '../src/create';
import { TEMPLATES } from '../src/templates';
import { pinnedFixture } from './fixtures';

// Each build generates the project and compiles it, on a loaded host.
setDefaultTimeout(600_000);

const SPEC = { feature: 'typescript/create-package', requirement: 'a-created-project-type-checks' } as const;
const projectDir = join(import.meta.dir, '..');

let scratch = '';

/** The environment of a shell with only Bun: no Putnami CLI, no workspace. */
function bunOnly(): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_') && key !== 'NODE_ENV') {
      env[key] = value;
    }
  }
  return env;
}

function bun(cwd: string, args: string[]): { code: number | null; output: string } {
  const result = Bun.spawnSync([process.execPath, ...args], {
    cwd,
    env: bunOnly(),
    stdout: 'pipe',
    stderr: 'pipe',
    timeout: 550_000,
  });
  return { code: result.exitCode, output: `${result.stdout.toString()}${result.stderr.toString()}` };
}

/**
 * The directory of the package `name` as a dependency of `from` resolves it,
 * following the links this workspace's install made.
 */
function packageDirectory(from: string, name: string): string {
  const manifest = createRequire(join(from, 'package.json')).resolve(`${name}/package.json`);
  return realpathSync(dirname(manifest));
}

/** Links the dependencies and the bins of the rendered project, as an install leaves them. */
function installByLinks(project: string): void {
  const manifest = JSON.parse(readFileSync(join(project, 'package.json'), 'utf8')) as {
    dependencies?: Record<string, string>;
    devDependencies?: Record<string, string>;
  };
  const names = Object.keys({ ...manifest.dependencies, ...manifest.devDependencies });
  // The framework packages come from this repository; the others are those the web package is tested with.
  const web = packageDirectory(projectDir, '@putnami/web');
  const bins = join(project, 'node_modules', '.bin');
  mkdirSync(bins, { recursive: true });
  for (const name of names) {
    // The framework packages resolve from this package; react and its types from the web package, which is tested with them.
    const source = name.startsWith('@putnami/')
      ? packageDirectory(projectDir, name)
      : packageDirectory(existsSync(join(web, 'node_modules', name)) ? web : projectDir, name);
    const link = join(project, 'node_modules', name);
    mkdirSync(dirname(link), { recursive: true });
    symlinkSync(source, link);
    const bin = (
      JSON.parse(readFileSync(join(source, 'package.json'), 'utf8')) as { bin?: string | Record<string, string> }
    ).bin;
    const entries = typeof bin === 'string' ? { [name.split('/').pop() as string]: bin } : (bin ?? {});
    for (const [command, file] of Object.entries(entries)) {
      symlinkSync(join(source, file), join(bins, command));
    }
  }
}

beforeAll(() => {
  scratch = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-create-typecheck-')));
});

afterAll(() => {
  rmSync(scratch, { recursive: true, force: true });
});

describe('a created project on the Bun-only path', () => {
  for (const template of Object.keys(TEMPLATES)) {
    specTest(
      `the ${template} template fails typecheck and build on a type error, and passes once it is fixed`,
      { ...SPEC, check: 'a-type-error-fails-typecheck-and-build' },
      () => {
        const { directory } = createProject({
          directory: join(scratch, template),
          template,
          versions: pinnedFixture(),
          putnamiVersion: '0.6.0',
        });
        installByLinks(directory);
        const scripts = JSON.parse(readFileSync(join(directory, 'package.json'), 'utf8')).scripts as Record<
          string,
          string
        >;
        expect(scripts['typecheck']).toBe('tsc --noEmit');

        // The template's tsconfig asks for process.env['X']: Bun runs the dot access, tsc refuses it.
        const source = join(directory, 'src', 'env.ts');
        writeFileSync(source, 'export const token = process.env.API_TOKENS;\n');
        const typecheck = bun(directory, ['run', 'typecheck']);
        expect(typecheck.code).not.toBe(0);
        expect(typecheck.output).toContain('src/env.ts');
        expect(typecheck.output).toContain('TS4111');
        const build = bun(directory, ['run', 'build']);
        expect(build.code).not.toBe(0);
        expect(build.output).toContain('TS4111');
        expect(build.output).toContain('the project does not type-check');
        expect(existsSync(join(directory, 'dist'))).toBe(false);

        writeFileSync(source, "export const token = process.env['API_TOKENS'];\n");
        expect(bun(directory, ['run', 'typecheck'])).toMatchObject({ code: 0 });
        const fixed = bun(directory, ['run', 'build']);
        expect({ code: fixed.code, tail: fixed.output.slice(-2000) }).toMatchObject({ code: 0 });
        expect(fixed.output).toContain('type-checked in ');
        expect(existsSync(join(directory, 'dist'))).toBe(true);
      },
      600_000,
    );
  }
});
