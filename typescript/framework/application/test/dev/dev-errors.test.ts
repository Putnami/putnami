/**
 * The errors the dev server shows in the open page, read from a source that
 * does not parse, a failed generate step and a server that failed to start.
 */
import { afterAll, describe, expect, it } from 'bun:test';
import { mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { parseDevError, startupFailure, syntaxError } from '../../src/dev/dev-errors';

const project = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-dev-errors-')));

afterAll(() => {
  rmSync(project, { recursive: true, force: true });
});

describe('syntaxError', () => {
  it('names the file, relative to the project, and the line of a source that does not parse', () => {
    const file = join(project, 'loader.ts');
    writeFileSync(file, "export const a = 1;\nexport function load(: string {\n  return 'x';\n}\n");
    const error = syntaxError(project, file);
    expect(error?.code).toBe('dev.syntax-error');
    expect(error?.file).toBe('loader.ts');
    expect(error?.line).toBe(2);
    expect(error?.detail).toBe('export function load(: string {');
    expect(error?.message.length).toBeGreaterThan(0);
  });

  it('reports nothing for a source that parses, a file that is not a script, or a file that is gone', () => {
    const good = join(project, 'good.tsx');
    writeFileSync(good, 'export const A = () => <p>a</p>;\n');
    expect(syntaxError(project, good)).toBeUndefined();
    const css = join(project, 'style.css');
    writeFileSync(css, 'a {');
    expect(syntaxError(project, css)).toBeUndefined();
    expect(syntaxError(project, join(project, 'gone.ts'))).toBeUndefined();
  });
});

describe('parseDevError', () => {
  it('reads the file, line, fix and docs a framework mistake prints', () => {
    const text = [
      'An API route file name holds a dot: get.v2.ts',
      `  File: ${join(project, 'src/api/get.v2.ts')}:1`,
      '  Fix: Rename it get.ts in a folder named v2.',
      '  Docs: https://putnami.dev/docs/frameworks/typescript/file-based-routing',
    ].join('\n');
    expect(parseDevError(project, text, 'dev.generate-failed')).toEqual({
      code: 'dev.generate-failed',
      message: 'An API route file name holds a dot: get.v2.ts',
      file: 'src/api/get.v2.ts',
      line: 1,
      fix: 'Rename it get.ts in a folder named v2.',
      docs: 'https://putnami.dev/docs/frameworks/typescript/file-based-routing',
    });
  });

  it('reads the location Bun prints under an error', () => {
    const text = `error: Unexpected end of file\n    at ${join(project, 'src/main.ts')}:4:20\n12 | const x =`;
    expect(parseDevError(project, text)).toEqual({
      message: 'Unexpected end of file',
      file: 'src/main.ts',
      line: 4,
      column: 20,
      detail: '12 | const x =',
    });
  });

  it('keeps the first line as the message and the rest as detail', () => {
    expect(parseDevError(project, 'hook exited with code 1\nsomething went wrong')).toEqual({
      message: 'hook exited with code 1',
      detail: 'something went wrong',
    });
  });
});

describe('startupFailure', () => {
  it('reads the error a server that failed to start logs, and nothing else', () => {
    const line = JSON.stringify({
      severity: 'ERROR',
      message: '‼️ startup failed: no provider for Clock',
      error: {
        name: 'Error',
        message: `no provider for Clock\n  File: src/main.ts:3\n  Fix: Provide Clock.\n  Docs: https://putnami.dev/docs`,
      },
    });
    expect(startupFailure(project, line)).toEqual({
      code: 'dev.server-start',
      message: 'no provider for Clock',
      file: 'src/main.ts',
      line: 3,
      fix: 'Provide Clock.',
      docs: 'https://putnami.dev/docs',
    });
    expect(startupFailure(project, '{"severity":"INFO","message":"ready"}')).toBeUndefined();
  });
});
