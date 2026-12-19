// The job context the CLI passes as `--putnamiContext <path>`, and the app
// the command reads.
import { readFileSync } from 'node:fs';
import { isAbsolute, join, relative, resolve, sep } from 'node:path';
import { findApps } from './core/files';

export interface JobContext {
  params?: Record<string, unknown>;
  workspaceRoot?: string;
}

export function jobContext(args: readonly string[]): JobContext {
  const at = args.indexOf('--putnamiContext');
  const path = at >= 0 ? args[at + 1] : undefined;
  return path ? (JSON.parse(readFileSync(path, 'utf8')) as JobContext) : {};
}

/** The value of a string flag, from the arguments, else from the params. */
export function stringFlag(args: readonly string[], context: JobContext, name: string): string | undefined {
  for (let i = 0; i < args.length; i++) {
    const arg = args[i] as string;
    if (arg === `--${name}` && args[i + 1] !== undefined && !(args[i + 1] as string).startsWith('-'))
      return args[i + 1];
    if (arg.startsWith(`--${name}=`)) return arg.slice(name.length + 3);
  }
  const param = context.params?.[name];
  return typeof param === 'string' && param !== '' ? param : undefined;
}

/** Every value of a flag that may repeat, each split on commas, from the
 * arguments, else from the params. */
export function stringFlags(args: readonly string[], context: JobContext, name: string): string[] {
  const values: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i] as string;
    if (arg === `--${name}` && args[i + 1] !== undefined && !(args[i + 1] as string).startsWith('-'))
      values.push(args[++i] as string);
    else if (arg.startsWith(`--${name}=`)) values.push(arg.slice(name.length + 3));
  }
  if (values.length === 0) {
    const param = context.params?.[name];
    if (typeof param === 'string') values.push(param);
    else if (Array.isArray(param)) values.push(...param.filter((v): v is string => typeof v === 'string'));
  }
  return values
    .flatMap((v) => v.split(','))
    .map((v) => v.trim())
    .filter(Boolean);
}

/** Whether a boolean flag is set, in the arguments or the params. */
export function booleanFlag(args: readonly string[], context: JobContext, name: string): boolean {
  return args.includes(`--${name}`) || context.params?.[name] === true;
}

/** The words of the arguments that are no flag nor a flag's value. */
export function positionals(args: readonly string[], valued: readonly string[]): string[] {
  const out: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const arg = args[i] as string;
    if (arg === '--putnamiContext' || (arg.startsWith('--') && valued.includes(arg.slice(2)))) {
      i++;
      continue;
    }
    if (!arg.startsWith('-')) out.push(arg);
  }
  return out;
}

/** The workspace-relative path a flag's value names: relative to the
 * workspace root, a leading / naming the root as in /apps/web, or absolute
 * inside the workspace. A path that leaves the workspace fails. */
export function workspacePath(root: string, flag: string, value: string): string {
  const base = resolve(root);
  const abs = isAbsolute(value) && (value === base || value.startsWith(`${base}${sep}`)) ? value : join(base, value);
  const rel = relative(base, resolve(abs)).split(sep).join('/');
  if (rel === '..' || rel.startsWith('../') || isAbsolute(rel))
    throw new Error(`--${flag} ${value} leaves the workspace: name a path inside it, such as apps/web`);
  return rel === '' ? '.' : rel;
}

/** The app the command reads: --app, else the only Next.js app of the
 * workspace. */
export function resolveApp(root: string, context: JobContext, args: readonly string[] = process.argv.slice(2)): string {
  const named = stringFlag(args, context, 'app');
  if (named) return workspacePath(root, 'app', named);
  const apps = findApps(root);
  if (apps.length === 1) return apps[0] as string;
  if (apps.length === 0)
    throw new Error('the workspace holds no Next.js app (a next.config beside a package.json that depends on next)');
  throw new Error(`the workspace holds several Next.js apps (${apps.join(', ')}): name one with --app`);
}
