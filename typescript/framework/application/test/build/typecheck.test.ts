/**
 * The pieces of the type check `putnami-build` runs before it compiles. The
 * command's own test, test/bin/putnami-build.test.ts, runs the whole check.
 */
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { compilerFlags, resolveTsconfig, resolveTypeScript, writeScratchTsconfig } from '../../src/build/typecheck';

describe('the putnami-build type check', () => {
  let root: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-typecheck-'));
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  it('resolves the tsconfig the way the extension does: the project first, then the workspace root', () => {
    const project = join(root, 'app');
    mkdirSync(project);
    expect(resolveTsconfig(project, root)).toBeUndefined();
    writeFileSync(join(root, 'tsconfig.json'), '{}');
    expect(resolveTsconfig(project, root)).toBe(join(root, 'tsconfig.json'));
    writeFileSync(join(project, 'tsconfig.json'), '{}');
    expect(resolveTsconfig(project, root)).toBe(join(project, 'tsconfig.json'));
    writeFileSync(join(project, 'tsconfig.app.json'), '{}');
    expect(resolveTsconfig(project, root)).toBe(join(project, 'tsconfig.app.json'));
  });

  it('finds the nearest typescript package at or above the project, and its major version', () => {
    const project = join(root, 'packages', 'app');
    mkdirSync(project, { recursive: true });
    expect(resolveTypeScript(project)).toBeUndefined();
    const dir = join(root, 'node_modules', 'typescript');
    mkdirSync(join(dir, 'bin'), { recursive: true });
    writeFileSync(join(dir, 'package.json'), JSON.stringify({ version: '6.0.2' }));
    expect(resolveTypeScript(project)).toBeUndefined();
    writeFileSync(join(dir, 'bin', 'tsc'), '');
    expect(resolveTypeScript(project)).toEqual({ tsc: join(dir, 'bin', 'tsc'), major: 6 });
  });

  it('passes --ignoreDeprecations only for a major whose value is known, as build~types does', () => {
    expect(compilerFlags(6)).toContain('6.0');
    expect(compilerFlags(5)).toContain('5.0');
    expect(compilerFlags(7)).not.toContain('--ignoreDeprecations');
    expect(compilerFlags(undefined)).not.toContain('--ignoreDeprecations');
    expect(compilerFlags(6).slice(-2)).toEqual(['--pretty', 'false']);
  });

  it('writes a scratch tsconfig that extends the project and reads its sources, not its tests', () => {
    const project = join(root, 'app');
    mkdirSync(project);
    const path = writeScratchTsconfig(root, project, join(project, 'tsconfig.json'));
    const config = JSON.parse(readFileSync(path, 'utf8')) as {
      extends: string;
      include: string[];
      exclude: string[];
      compilerOptions: { typeRoots: string[] };
    };
    expect(config.extends).toBe(join(project, 'tsconfig.json'));
    expect(config.include).toContain(join(project, 'src/**/*.ts'));
    expect(config.include).toContain(join(project, '.gen/**/*.ts'));
    expect(config.exclude).toContain(join(project, '**/*.test.ts'));
    expect(config.compilerOptions.typeRoots[0]).toBe(join(project, 'node_modules', '@types'));
  });
});
