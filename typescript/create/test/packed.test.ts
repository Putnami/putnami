/**
 * The bin as the published package runs it. The test transpiles the package
 * with the arguments the npm package job passes to bun build by default
 * (typescript/extension/internal/build/transpile.go: the bin and export entries
 * in one graph, minified, with code splitting, so shared chunks land at the
 * package root), stages a package.json whose .ts paths are rewritten to .js
 * and whose framework pins hold the exact versions a release set writes,
 * installs it in a consumer outside any workspace, and runs it there.
 *
 * It does not run `putnami build,package` itself: the CLI this test runs under
 * refuses a nested run from the test's process context.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout } from 'bun:test';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { renderTemplate } from '../src/render';
import { STANDALONE_TSCONFIG, TEMPLATES } from '../src/templates';
import { pinnedFixture } from './fixtures';

setDefaultTimeout(120_000);

const projectDir = join(import.meta.dir, '..');
const versions = pinnedFixture();

let scratch: string;
let packageDir: string;

/** The package.json path rewrite of the package job: a .ts or .tsx target becomes .js. */
function toJs(path: string): string {
  return path.replace(/\.tsx?$/, '.js');
}

beforeAll(() => {
  scratch = mkdtempSync(join(tmpdir(), 'putnami-create-packed-'));
  const lib = join(scratch, 'lib');
  const manifest = JSON.parse(readFileSync(join(projectDir, 'package.json'), 'utf8'));
  const entries = [manifest.bin.create, manifest.exports['.'].default].map((entry: string) => join(projectDir, entry));
  const build = Bun.spawnSync(
    [
      process.execPath,
      'build',
      '--outdir',
      lib,
      '--target',
      'bun',
      '--root',
      projectDir,
      '--env=disable',
      '--minify-syntax',
      '--minify-whitespace',
      '--minify-identifiers',
      '--splitting',
      '--format=esm',
      ...entries,
    ],
    { cwd: projectDir, stdout: 'pipe', stderr: 'pipe', timeout: 110_000 },
  );
  if (build.exitCode !== 0) {
    throw new Error(`bun build failed: ${build.stderr.toString()}`);
  }
  packageDir = join(scratch, 'node_modules', '@putnami', 'create');
  mkdirSync(packageDir, { recursive: true });
  cpSync(lib, packageDir, { recursive: true });
  manifest.version = '0.6.0';
  manifest.main = toJs(manifest.main);
  manifest.exports = { '.': { default: toJs(manifest.exports['.'].default) } };
  manifest.bin = { create: toJs(manifest.bin.create) };
  manifest.peerDependencies = versions;
  manifest.devDependencies = undefined;
  manifest.private = undefined;
  writeFileSync(join(packageDir, 'package.json'), JSON.stringify(manifest, null, 2));
});

afterAll(() => {
  rmSync(scratch, { recursive: true, force: true });
});

describe('the transpiled package', () => {
  specTest(
    'the transpiled bin creates a project outside the workspace',
    {
      feature: 'typescript/create-package',
      requirement: 'the-published-bin-runs-without-the-workspace',
      check: 'the-transpiled-bin-creates-a-project-outside-the-workspace',
    },
    () => {
      const published = JSON.parse(readFileSync(join(packageDir, 'package.json'), 'utf8'));
      const bin = join(packageDir, published.bin.create);
      expect(published.bin.create.endsWith('.js')).toBe(true);
      expect(readFileSync(bin, 'utf8').startsWith('#!/usr/bin/env bun')).toBe(true);
      // The templates are inlined: no published module reads a template directory.
      const modules = [...new Bun.Glob('**/*.js').scanSync(packageDir)];
      // A shared chunk at the package root, as the published tarball holds one.
      expect(modules.some((file) => !file.includes('/'))).toBe(true);
      // Bun reads the tsconfig as configuration: no published module is built from it.
      expect(modules.filter((file) => /(^|\/)tsconfig[^/]*\.js$/.test(file))).toEqual([]);
      for (const file of modules) {
        const code = readFileSync(join(packageDir, file), 'utf8');
        expect(code).not.toContain('readTemplateSource');
        expect(code).not.toContain('typescript/templates');
      }

      const cwd = join(scratch, 'consumer');
      mkdirSync(cwd);
      const created = Bun.spawnSync([process.execPath, bin, 'my-web', '--template', 'web'], {
        cwd,
        stdout: 'pipe',
        stderr: 'pipe',
        env: { PATH: process.env['PATH'] ?? '', HOME: scratch },
      });
      expect({ code: created.exitCode, stderr: created.stderr.toString() }).toEqual({ code: 0, stderr: '' });
      expect(created.stdout.toString()).toContain('bun dev');

      const project = join(cwd, 'my-web');
      const manifest = JSON.parse(readFileSync(join(project, 'package.json'), 'utf8'));
      expect(manifest.dependencies['@putnami/web']).toBe(versions['@putnami/web']);
      expect(manifest.dependencies['@putnami/application']).toBe(versions['@putnami/application']);
      const expected = renderTemplate(TEMPLATES.web, {
        projectName: 'my-web',
        projectPath: '.',
        projectModule: 'my_web',
        putnamiVersion: '0.6.0',
        workspaceRelativePath: '.',
      });
      for (const [path, content] of Object.entries(expected)) {
        expect(existsSync(join(project, path))).toBe(true);
        if (path === 'tsconfig.json') {
          expect(readFileSync(join(project, path), 'utf8')).toBe(STANDALONE_TSCONFIG);
        } else if (path !== 'package.json') {
          expect({ path, content: readFileSync(join(project, path), 'utf8') }).toEqual({ path, content });
        }
      }
    },
  );
});
