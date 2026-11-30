/**
 * The errors the dev server shows in the open page: what failed, in which file
 * and on which line, and how to fix it when the framework knows. It reads them
 * from the sources it watches, from a failed generate step and from the served
 * application's output. Dev time only: a production request never reaches it.
 */
import { existsSync, readFileSync } from 'node:fs';
import { extname, isAbsolute, relative } from 'node:path';
import type { DevError } from './dev-front';

const LOADERS: Record<string, 'ts' | 'tsx' | 'js' | 'jsx'> = {
  '.ts': 'ts',
  '.mts': 'ts',
  '.cts': 'ts',
  '.tsx': 'tsx',
  '.js': 'js',
  '.mjs': 'js',
  '.cjs': 'js',
  '.jsx': 'jsx',
};

/** The longest text a page shows under an error. */
const DETAIL_MAX = 2000;

interface BuildPosition {
  file?: string;
  line?: number;
  column?: number;
  lineText?: string;
}

/** A path relative to the project when it lies inside it, else as given. */
function projectPath(projectRoot: string, file: string): string {
  if (!isAbsolute(file)) return file;
  const rel = relative(projectRoot, file);
  return rel.startsWith('..') ? file : rel;
}

/**
 * The syntax error of a source file, or undefined when it parses (or is not a
 * script). Every module the server or the client loads is checked the same
 * way, so a broken server module names its file and line too.
 */
export function syntaxError(projectRoot: string, file: string): DevError | undefined {
  const loader = LOADERS[extname(file)];
  if (!loader || !existsSync(file)) return undefined;
  const source = readFileSync(file, 'utf8');
  try {
    new Bun.Transpiler({ loader }).transformSync(source);
    return undefined;
  } catch (error) {
    const messages: Array<{ message?: string; position?: BuildPosition | null }> =
      error instanceof AggregateError ? (error.errors as never[]) : [error as never];
    const first = messages[0] ?? {};
    const position = first.position ?? undefined;
    const error_: DevError = {
      code: 'dev.syntax-error',
      message: String(first.message ?? (error as Error).message ?? 'syntax error'),
      file: projectPath(projectRoot, file),
    };
    if (position?.line) error_.line = position.line;
    if (position?.column !== undefined && position.line) error_.column = position.column;
    if (position?.lineText) error_.detail = position.lineText;
    return error_;
  }
}

/**
 * The error a failure's text reports. A framework mistake prints its message,
 * then `File: <file>:<line>`, `Fix: <fix>` and `Docs: <url>`; Bun prints
 * `error: <message>` then `at <file>:<line>:<column>`. Anything else is the
 * first line, with the rest as detail.
 */
export function parseDevError(projectRoot: string, text: string, code?: string): DevError {
  const lines = text
    .split('\n')
    .map((line) => line.replace(/\s+$/, ''))
    .filter((line) => line.trim() !== '');
  const error: DevError = { message: lines[0]?.trim() ?? 'unknown error' };
  if (code) error.code = code;
  const rest: string[] = [];
  for (const line of lines.slice(1)) {
    const trimmed = line.trim();
    const file = /^File: (.+?)(?::(\d+))?$/.exec(trimmed);
    const at = /^at (?:.* \()?(\/[^():]+|[A-Za-z]:\\[^():]+|[^\s():]+\.[cm]?[jt]sx?):(\d+)(?::(\d+))?\)?$/.exec(
      trimmed,
    );
    if (file?.[1]) {
      error.file = projectPath(projectRoot, file[1]);
      if (file[2]) error.line = Number(file[2]);
    } else if (trimmed.startsWith('Fix: ')) {
      error.fix = trimmed.slice(5);
    } else if (trimmed.startsWith('Docs: ')) {
      error.docs = trimmed.slice(6);
    } else if (at?.[1] && !error.file) {
      error.file = projectPath(projectRoot, at[1]);
      error.line = Number(at[2]);
      if (at[3]) error.column = Number(at[3]);
    } else {
      rest.push(line);
    }
  }
  const bun = /^error: (.+)$/.exec(error.message);
  if (bun?.[1]) error.message = bun[1];
  if (rest.length > 0) error.detail = rest.join('\n').slice(0, DETAIL_MAX);
  return error;
}

/**
 * The error a line of the served application's output reports when it failed
 * to start, or undefined: Putnami logs `‼️ startup failed: <message>` as JSON,
 * with the error it caught.
 */
export function startupFailure(projectRoot: string, line: string): DevError | undefined {
  if (!line.includes('startup failed')) return undefined;
  let text = line;
  try {
    const record = JSON.parse(line) as { message?: string; error?: { message?: string; stack?: string } };
    text = record.error?.message ?? record.message ?? line;
    if (record.error?.stack && !text.includes('\n'))
      text = `${text}\n${record.error.stack.split('\n').slice(1).join('\n')}`;
  } catch {
    // A line that is not JSON is read as text.
  }
  return parseDevError(projectRoot, text, 'dev.server-start');
}
