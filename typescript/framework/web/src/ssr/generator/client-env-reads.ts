import { warnMistakes } from '@putnami/application';
import { type FrameworkMistake, frameworkDocs } from '@putnami/runtime';

/**
 * The `process.env` reads a client bundle keeps, which throw in the browser.
 *
 * The client build replaces only `process.env.NODE_ENV` and the public
 * settings of `putnami.react.public`; any other read stays
 * as written and throws `process is not defined` once the page hydrates. The
 * build reports each one it can place: a variable the bundle still reads, in a
 * module of the project (not a package of `node_modules`) whose bytes are in
 * the bundle, on a line that no `typeof process` guards, neither on the line
 * nor by the block it opens. A read in a module the bundle drops is not
 * reported unless another module keeps the same variable.
 */

/** A `process.env` read a client bundle keeps: the variable, and where the source reads it. */
export interface ClientEnvRead {
  variable: string;
  /** The module, relative to the workspace root. */
  file: string;
  /** The 1-based line of the read. */
  line: number;
  /**
   * How the line reads it: `member` (`process.env.NAME` or `process.env['NAME']`), which a build
   * inlines for a public setting, `optional` (`?.`), which it inlines when its Bun does
   * ({@link inlinesOptionalReads}), and `destructuring`, which it never does.
   */
  form?: EnvReadForm;
}

/** How a line reads a variable through `process.env`. */
export type EnvReadForm = 'member' | 'optional' | 'destructuring';

/** The page that explains which environment variables a client bundle reads. */
export const CLIENT_ENV_DOCS = frameworkDocs('configuration', 'in-client-code');

/** `process.env.NAME`, `process.env['NAME']` or `process.env["NAME"]`, through `?.` too. */
const ENV_READ = /\bprocess\.env(?:\??\.([A-Za-z_$][\w$]*)|(?:\?\.)?\[\s*(['"])([A-Za-z_$][\w$]*)\2\s*\])/g;

/** A destructuring of `process.env` on one line: `{ NAME, OTHER: alias = '' } = process.env`. */
const ENV_DESTRUCTURING = /\{([^{}]*)\}\s*=\s*process\.env\b(?!\s*(?:\?\.|\.|\[))/g;

/** The variables a line reads through `process.env`, each with the form of its read, `NODE_ENV` aside. */
function envReadsOf(code: string): { variable: string; form: EnvReadForm }[] {
  const reads: { variable: string; form: EnvReadForm }[] = [];
  for (const match of code.matchAll(ENV_READ)) {
    const variable = match[1] ?? match[3];
    if (variable && variable !== REPLACED)
      reads.push({ variable, form: match[0].includes('?.') ? 'optional' : 'member' });
  }
  for (const match of code.matchAll(ENV_DESTRUCTURING)) {
    // A default's call or nested braces hold no property name: `{ a = f(x, y) }` names `a` alone.
    const properties = (match[1] ?? '').replace(/\([^()]*\)/g, '()').split(',');
    for (const property of properties) {
      if (property.trim().startsWith('...')) continue;
      const variable = /^\s*([A-Za-z_$][\w$]*)/.exec(property)?.[1];
      if (variable && variable !== REPLACED) reads.push({ variable, form: 'destructuring' });
    }
  }
  return reads;
}

/** The variable the client build replaces. */
const REPLACED = 'NODE_ENV';

/** The modules whose reads the build can name a fix for: source files outside `node_modules`. */
const PROJECT_SOURCE = /\.(?:[cm]?[jt]sx?)$/;

/** The variables a bundle's code still reads through `process.env`, `NODE_ENV` aside. */
export function bundledEnvVariables(code: string): Set<string> {
  return new Set(envReadsOf(code).map((read) => read.variable));
}

/**
 * The `process.env` reads of a source file that throw in a browser: every one
 * but `NODE_ENV`, a read in a comment, and a read a `typeof process` test
 * guards, on its line or as the block that line opens. Braces are counted
 * outside comments, strings and regular expressions, as {@link codeLines} sees
 * them: a heuristic, not a parser.
 */
export function unguardedEnvReads(source: string): { variable: string; line: number; form: EnvReadForm }[] {
  const reads: { variable: string; line: number; form: EnvReadForm }[] = [];
  let depth = 0;
  // The depth a guarded block closes back to, while inside one.
  let guardedUntil: number | undefined;
  codeLines(source).forEach((code, index) => {
    const before = depth;
    for (const char of code) {
      if (char === '{') depth++;
      else if (char === '}') depth--;
    }
    const guardsLine = /\btypeof\s+process\b/.test(code);
    const guarded = guardsLine || guardedUntil !== undefined;
    if (guardsLine && guardedUntil === undefined && depth > before) guardedUntil = before;
    else if (guardedUntil !== undefined && depth <= guardedUntil) guardedUntil = undefined;
    if (guarded) return;
    for (const read of envReadsOf(code)) reads.push({ ...read, line: index + 1 });
  });
  return reads;
}

/**
 * The lines of a source with its comments and the text of its quoted strings
 * blanked, so that neither a `//` in a URL nor a brace in a string misleads
 * the scan. A bracket read keeps its quoted name (`process.env['NAME']`), and
 * a template literal keeps its `${}` holes, which are code.
 */
function codeLines(source: string): string[] {
  let out = '';
  let state: 'code' | 'line' | 'block' | "'" | '"' | '`' = 'code';
  for (let i = 0; i < source.length; i++) {
    const char = source[i] as string;
    const next = source[i + 1];
    if (char === '\n') {
      if (state === 'line' || state === "'" || state === '"') state = 'code';
      out += char;
      continue;
    }
    if (state === 'code') {
      // A regular expression literal stays as written: a quote or a backtick in it opens nothing.
      const regex = char === '/' && next !== '/' && next !== '*' ? regexEnd(source, i, out) : undefined;
      if (regex !== undefined) {
        out += source.slice(i, regex + 1);
        i = regex;
        continue;
      }
      // A quote that does not close on its line, such as an apostrophe in JSX text, is no string.
      if ((char === "'" || char === '"') && closingQuote(source, i) === undefined) {
        out += char;
        continue;
      }
      if (char === '/' && next === '/') state = 'line';
      else if (char === '/' && next === '*') {
        state = 'block';
        out += '  ';
        i++;
        continue;
      } else if (char === "'" || char === '"') {
        // The quoted name of a bracket read stays, quotes included.
        const end = source.indexOf(char, i + 1);
        if (/process\.env\[\s*$/.test(out) && end > i && !source.slice(i, end).includes('\n')) {
          out += source.slice(i, end + 1);
          i = end;
          continue;
        }
        state = char;
      } else if (char === '`') state = char;
      out += state === 'line' ? ' ' : char;
      continue;
    }
    if (state === 'block') {
      if (char === '*' && next === '/') {
        state = 'code';
        out += '  ';
        i++;
      } else out += ' ';
      continue;
    }
    if (state === 'line') {
      out += ' ';
      continue;
    }
    // A template's `${}` hole is code, copied as written up to its closing brace.
    if (state === '`' && char === '$' && next === '{') {
      let depth = 0;
      let end = i + 1;
      for (; end < source.length; end++) {
        if (source[end] === '{') depth++;
        else if (source[end] === '}' && --depth === 0) break;
      }
      out += source.slice(i, end + 1);
      i = end;
      continue;
    }
    // Inside a quoted string: an escape takes the next character, the quote closes it.
    if (char === '\\') {
      out += next === '\n' || next === undefined ? ' ' : '  ';
      if (next !== '\n' && next !== undefined) i++;
      continue;
    }
    if (char === state) {
      state = 'code';
      out += char;
      continue;
    }
    out += ' ';
  }
  return out.split('\n');
}

/** The index of the quote that closes the one at `start` on its line, or `undefined`. */
function closingQuote(source: string, start: number): number | undefined {
  const quote = source[start];
  for (let i = start + 1; i < source.length && source[i] !== '\n'; i++) {
    if (source[i] === '\\') i++;
    else if (source[i] === quote) return i;
  }
  return undefined;
}

/**
 * The index of the slash that closes a regular expression literal opening at
 * `start`, or `undefined` when the slash there divides: a literal follows an
 * operator, an opening bracket, a comma or the start of a line, and closes on
 * its line.
 */
function regexEnd(source: string, start: number, before: string): number | undefined {
  const previous = before.trimEnd().at(-1);
  if (previous !== undefined && previous !== '\n' && !'(,=:[!&|?{};+-*%<>~^'.includes(previous)) return undefined;
  let inClass = false;
  for (let i = start + 1; i < source.length && source[i] !== '\n'; i++) {
    const char = source[i];
    if (char === '\\') i++;
    else if (char === '[') inClass = true;
    else if (char === ']') inClass = false;
    else if (char === '/' && !inClass) return i;
  }
  return undefined;
}

/**
 * The reads of a client bundle that throw in a browser.
 *
 * @param modules - The modules with bytes in the bundle, relative to the workspace root.
 * @param bundles - The code of the bundle's scripts.
 * @param readSource - Reads a module's source; `undefined` when it cannot.
 */
export function clientEnvReads(
  modules: readonly string[],
  bundles: readonly string[],
  readSource: (module: string) => string | undefined,
): ClientEnvRead[] {
  const kept = new Set<string>();
  for (const code of bundles) for (const variable of bundledEnvVariables(code)) kept.add(variable);
  if (kept.size === 0) return [];
  const reads: ClientEnvRead[] = [];
  for (const file of modules) {
    if (file.includes('node_modules/') || !PROJECT_SOURCE.test(file)) continue;
    const source = readSource(file);
    if (source === undefined) continue;
    for (const read of unguardedEnvReads(source)) {
      if (kept.has(read.variable)) reads.push({ file, ...read });
    }
  }
  return reads;
}

/**
 * Whether the build's Bun replaces a public setting read as `process.env?.NAME` or
 * `process.env?.['NAME']`, as it does `process.env.NAME`: Bun 1.5.0 and later do.
 */
export function inlinesOptionalReads(version: string = Bun.version): boolean {
  return Bun.semver.order(version, '1.5.0') >= 0;
}

/** The mistake a build warns of for the reads of a client bundle, or `undefined` when there is none. */
export function clientEnvMistake(
  reads: readonly ClientEnvRead[],
  publicNames: ReadonlySet<string> = new Set(),
  optionalInlined: boolean = inlinesOptionalReads(),
): FrameworkMistake | undefined {
  // A public setting read in a form the build inlines is no read: `process.env.NAME`, and `process.env?.NAME` when its Bun inlines it.
  const inlined = (read: ClientEnvRead) => read.form === 'member' || (optionalInlined && read.form === 'optional');
  const [first, ...others] = reads.filter((read) => !(publicNames.has(read.variable) && inlined(read)));
  if (!first) return undefined;
  const mistake = (read: ClientEnvRead): FrameworkMistake => ({
    code: 'web.client-env-read',
    message:
      `The client bundle reads process.env.${read.variable}, which the browser does not have: ` +
      'the page fails to hydrate with "process is not defined".',
    fix: publicNames.has(read.variable)
      ? `${read.variable} is a public setting, which the build inlines where code reads it as process.env.${read.variable}: ` +
        `write the read (line ${read.line}) in that form, not as a destructuring of process.env` +
        (optionalInlined ? '.' : ` nor as process.env?.${read.variable}.`)
      : `To read a public value, declare it under putnami.react.public in conf/.env.yaml: the build inlines process.env.${read.variable} (line ${read.line}). ` +
        'To read a server value, read it in a loader and pass it to the page as data, ' +
        "or guard the read with `typeof process !== 'undefined'`.",
    docs: CLIENT_ENV_DOCS,
    file: read.file,
    line: read.line,
  });
  return { ...mistake(first), ...(others.length > 0 ? { also: others.map(mistake) } : {}) };
}

/**
 * Warns of the reads of a client bundle as one hook log event, which the build
 * prints: a build forwards a hook log's level and message, never the logger's
 * output of a hook that succeeds.
 */
export function warnClientEnvReads(reads: readonly ClientEnvRead[], publicNames?: ReadonlySet<string>): void {
  const mistake = clientEnvMistake(reads, publicNames);
  if (mistake) warnMistakes([mistake]);
}
