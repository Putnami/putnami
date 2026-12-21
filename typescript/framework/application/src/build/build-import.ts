/**
 * Build-time imports of application modules. `putnami build` imports each
 * route module to list its methods and its input checks, and the generated
 * loaders to collect what the modules register when they load, such as their
 * configuration definitions. The build does not set the variables the
 * application reads at run time: a module that needs one when it loads, such
 * as a database client created at module level, fails the build. The failure
 * names the unset variables the project's own code read, and the fix: read
 * them when a request runs.
 */
import { realpathSync } from 'node:fs';
import { resolve } from 'node:path';
import { frameworkDocs, mistakeOf } from '@putnami/runtime';
import { getProjectRoot } from '@putnami/utils';

/** The marker of the line the child prints its answer on, after anything the module printed. */
const ANSWER = '@putnami/build-import:';

/**
 * Imports the module at `path`. When the import throws, the error gains a
 * sentence that names the environment variables the project's code read while
 * the module loaded that the build does not set, if any, and how to read them
 * instead.
 */
export async function importAtBuild(path: string): Promise<unknown> {
  try {
    return await import(path);
  } catch (error) {
    // A framework mistake names its own fix.
    if (mistakeOf(error)) throw error;
    const root = getProjectRoot();
    const unset = await unsetVariablesRead(path, [...new Set([realRoot(root), givenRoot(root)])]);
    if (unset.length === 0) throw error;
    const message = error instanceof Error ? error.message : String(error);
    throw new Error(`${message}${unsetVariablesHint(unset)}`, { cause: error });
  }
}

/** The project root as given, resolved, with no trailing separator: stacks keep it under NODE_PRESERVE_SYMLINKS. */
function givenRoot(root: string): string {
  const given = resolve(root);
  return given.length > 1 ? given.replace(/[\\/]+$/, '') : given;
}

/**
 * The project root as call stacks name it: its real path, links resolved, with no trailing
 * separator. Stays as given when it cannot be resolved.
 */
function realRoot(root: string): string {
  let real = resolve(root);
  try {
    real = realpathSync.native(real);
  } catch {
    // A root that does not resolve keeps its given form.
  }
  return real.length > 1 ? real.replace(/[\\/]+$/, '') : real;
}

/**
 * Imports the module at `path` again in a child Bun, with the same
 * environment, and answers the unset variables that code under one of `projectRoots`,
 * outside its `node_modules`, read while the import ran, sorted; none when the
 * child's import does not throw or the child cannot tell. The child watches its
 * own `process.env`: the build's is never replaced. A read by a dependency or
 * by the framework is not the project's to move, and is left out.
 */
async function unsetVariablesRead(path: string, projectRoots: readonly string[]): Promise<string[]> {
  const script = `
const fold = (text) => (process.platform === 'win32' ? text.toLowerCase() : text);
const roots = ${JSON.stringify(projectRoots.map((root) => root.replaceAll('\\', '/')))}.map(fold);
const env = process.env;
const unset = new Set();
const byProject = () => {
  // The frame that read the variable: the first below this function and the getter that names a file.
  const reader = (new Error().stack ?? '')
    .split('\\n')
    .slice(3)
    .map((line) => fold(line.replaceAll('\\\\', '/')))
    .find((line) => /\\/[^\\s]+:\\d+/.test(line));
  return roots.some((root) => {
    const index = reader === undefined ? -1 : reader.indexOf(root + '/');
    return index >= 0 && !reader.slice(index + root.length).includes('/node_modules/');
  });
};
process.env = new Proxy(env, {
  get(target, key, receiver) {
    const value = Reflect.get(target, key, receiver);
    if (typeof key === 'string' && value === undefined && byProject()) unset.add(key);
    return value;
  },
});
let threw = false;
try { await import(${JSON.stringify(path)}); } catch { threw = true; }
process.env = env;
process.stdout.write('\\n' + ${JSON.stringify(ANSWER)} + JSON.stringify(threw ? [...unset].sort() : []) + '\\n');
process.exit(0);
`;
  try {
    const child = Bun.spawn([process.execPath, '--no-install', '-e', script], {
      env: process.env,
      stdout: 'pipe',
      stderr: 'ignore',
      timeout: 30_000,
    });
    const [output] = await Promise.all([new Response(child.stdout).text(), child.exited]);
    const line = output
      .split('\n')
      .reverse()
      .find((entry) => entry.startsWith(ANSWER));
    const names: unknown = line ? JSON.parse(line.slice(ANSWER.length)) : [];
    return Array.isArray(names) ? names.filter((name): name is string => typeof name === 'string') : [];
  } catch {
    return [];
  }
}

/** The sentence that names the unset variables a module read at build time, and the fix. */
export function unsetVariablesHint(names: readonly string[]): string {
  const which = names.length === 1 ? 'a variable' : 'variables';
  return (
    ` (while it loaded, the module read ${which} the build does not set: ${names.join(', ')}. ` +
    'The build imports each route module but does not set the variables the application reads at run time: ' +
    'read a variable when a request runs, in the handler or in a client created on first use, not when the module loads; ' +
    `see ${frameworkDocs('api', 'route-modules-load-at-build-time')})`
  );
}
