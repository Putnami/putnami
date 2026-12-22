/** The runtime putnami-build reads: the option layers `putnami build` merges for its runtime parameter. */
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { resolveCompileSplitting, resolveCompileStartCheck, resolveRuntime } from '../../src/build/runtime';

describe('runtime', () => {
  let workspace: string;
  let project: string;

  beforeEach(() => {
    workspace = mkdtempSync(join(tmpdir(), 'putnami-runtime-'));
    project = join(workspace, 'apps', 'api');
    mkdirSync(project, { recursive: true });
  });

  afterEach(() => {
    rmSync(workspace, { recursive: true, force: true });
  });

  const setWorkspace = (options: Record<string, unknown>): void =>
    writeFileSync(join(workspace, 'putnami.workspace.json'), JSON.stringify({ options }));
  const setProject = (options: Record<string, unknown>, file = 'putnami.json'): void =>
    writeFileSync(join(project, file), JSON.stringify({ options }));

  it('is bun when no layer declares one', () => {
    expect(resolveRuntime(workspace, project)).toBe('bun');
    setWorkspace({ build: { minify: false } });
    setProject({ '@putnami/typescript': { runtime: '' } });
    expect(resolveRuntime(workspace, project)).toBe('bun');
  });

  it('takes the last layer that sets it: workspace *, build, extension, extension:build, then the project', () => {
    setWorkspace({ '*': { runtime: 'node' } });
    expect(resolveRuntime(workspace, project)).toBe('node');
    setWorkspace({ '*': { runtime: 'node' }, build: { runtime: 'bun' } });
    expect(resolveRuntime(workspace, project)).toBe('bun');
    setWorkspace({ build: { runtime: 'bun' }, '@putnami/typescript': { runtime: 'node' } });
    expect(resolveRuntime(workspace, project)).toBe('node');
    setWorkspace({ '@putnami/typescript': { runtime: 'node' }, '@putnami/typescript:build': { runtime: 'bun' } });
    expect(resolveRuntime(workspace, project)).toBe('bun');
    setProject({ build: { runtime: 'node' } });
    expect(resolveRuntime(workspace, project)).toBe('node');
    setProject({ build: { runtime: 'node' }, '@putnami/typescript': { runtime: 'bun' } });
    expect(resolveRuntime(workspace, project)).toBe('bun');
    setProject({ '@putnami/typescript': { runtime: 'bun' }, '@putnami/typescript:build': { runtime: 'node' } });
    expect(resolveRuntime(workspace, project)).toBe('node');
  });

  it('reads a legacy config, and a project that is its own workspace', () => {
    setProject({ '@putnami/typescript': { runtime: 'node' } }, '.putnamirc.json');
    expect(resolveRuntime(workspace, project)).toBe('node');
    expect(resolveRuntime(project, project)).toBe('node');
  });

  it('refuses an unknown runtime as the CLI does', () => {
    setProject({ '@putnami/typescript': { runtime: 'deno' } });
    expect(() => resolveRuntime(workspace, project)).toThrow(
      'options["@putnami/typescript"].runtime is "deno": declare "bun" or "node" in the project\'s putnami.json',
    );
    setProject({ '@putnami/typescript': { runtime: 3 } });
    expect(() => resolveRuntime(workspace, project)).toThrow('runtime is "3"');
  });

  it('reads whether the compile splits code, off unless a layer turns it on', () => {
    expect(resolveCompileSplitting(workspace, project)).toBe(false);
    setWorkspace({ '@putnami/typescript': { compileSplitting: true } });
    expect(resolveCompileSplitting(workspace, project)).toBe(true);
    setProject({ '@putnami/typescript:build': { 'compile-splitting': false } });
    expect(resolveCompileSplitting(workspace, project)).toBe(false);
    // As the CLI reads it: the kebab spelling wins, and a string reads as a flag does.
    setWorkspace({ '*': { 'compile-splitting': true }, '@putnami/typescript': { compileSplitting: false } });
    setProject({});
    expect(resolveCompileSplitting(workspace, project)).toBe(true);
    setProject({ '@putnami/typescript': { compileSplitting: 'yes' } });
    setWorkspace({});
    expect(resolveCompileSplitting(workspace, project)).toBe(true);
  });

  it('reads whether the compile starts its executable once, on unless a layer turns it off', () => {
    expect(resolveCompileStartCheck(workspace, project)).toBe(true);
    setProject({ '@putnami/typescript': { compileStartCheck: false } });
    expect(resolveCompileStartCheck(workspace, project)).toBe(false);
    setProject({ '@putnami/typescript:build': { 'compile-start-check': 'off' } });
    expect(resolveCompileStartCheck(workspace, project)).toBe(false);
  });
});
