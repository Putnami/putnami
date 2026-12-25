// The strictness of the app in the project's tsconfig.json: the workspace
// checks more than an app that turned some checks off, or than Next.js did, so
// code that did not change would fail the first build.
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, posix } from 'node:path';
import type { CodemodContext } from './codemods/context';
import { ts } from './core/ast';
import { Editor } from './core/edits';
import { readJSON } from './core/files';
import { addMember, member } from './core/json';

/** The checks `strict` turns on, but alwaysStrict: a module is always strict,
 * and TypeScript 6 refuses to turn it off. */
const STRICT = [
  'noImplicitAny',
  'strictNullChecks',
  'strictFunctionTypes',
  'strictBindCallApply',
  'strictPropertyInitialization',
  'strictBuiltinIteratorReturn',
  'noImplicitThis',
  'useUnknownInCatchVariables',
];

/** The checks the workspace adds to them. */
const ADDED = [
  'noImplicitOverride',
  'noPropertyAccessFromIndexSignature',
  'noImplicitReturns',
  'noFallthroughCasesInSwitch',
];

/** Turns off in the project's tsconfig.json each check the project has on and
 * the app has off; one the file sets already stays as it is. */
export function carryStrictness(root: string, app: string, ctx: CodemodContext): void {
  const file = posix.join(ctx.project, 'tsconfig.json');
  const theirs = join(root, app, 'tsconfig.json');
  if (!ctx.exists(file) || !existsSync(theirs)) return;
  const text = ctx.read(file);
  const before = checksOf(theirs, readFileSync(theirs, 'utf8'), typescriptOf(root, app));
  const now = checksOf(join(root, file), text, typescriptOf(root, ctx.project));
  const json = ts.parseJsonText(file, text);
  const object = json.statements[0]?.expression;
  const options = member(object, 'compilerOptions');
  const off = [...STRICT, ...ADDED].filter((c) => now.has(c) && !before.has(c) && !member(options, c));
  if (off.length === 0 || !object) return;
  const entries = off.map((c) => `"${c}": false`).join(', ');
  const editor = new Editor(text);
  if (!addMember(editor, json, options ?? object, options ? entries : `"compilerOptions": { ${entries} }`)) return;
  ctx.write(file, editor.apply());
  ctx.did(
    `${file}: turned off ${off.join(', ')}, as in the app: set one to true once the code passes it: tooling.md#typescript`,
  );
}

/** The major version of the TypeScript a project of the workspace compiles
 * with: the one installed for it, else the one it declares, else ours. */
function typescriptOf(root: string, dir: string): number {
  const pkg = readJSON(join(root, dir, 'package.json')) ?? {};
  let version = ['devDependencies', 'dependencies']
    .map((section) => (pkg[section] as Record<string, string> | undefined)?.['typescript'])
    .find(Boolean);
  for (let at = dir; ; at = posix.dirname(at)) {
    const installed = readJSON(join(root, at, 'node_modules/typescript/package.json'))?.['version'];
    if (typeof installed === 'string') version = installed;
    if (typeof installed === 'string' || at === '.') break;
  }
  return Number.parseInt(/\d+/.exec(version ?? '')?.[0] ?? ts.version, 10);
}

/** The checks a tsconfig turns on for a major version of TypeScript, those it
 * extends included. */
function checksOf(path: string, text: string, typescript: number): Set<string> {
  const { options } = ts.parseJsonConfigFileContent(
    ts.parseConfigFileTextToJson(path, text).config ?? {},
    ts.sys,
    dirname(path),
    undefined,
    path,
  );
  // TypeScript 6 made strict the default
  const strict = options.strict ?? typescript >= 6;
  return new Set([...STRICT.filter((c) => options[c] ?? strict), ...ADDED.filter((c) => options[c])]);
}
