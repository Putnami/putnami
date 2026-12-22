/**
 * The build options `putnami-build` reads as `putnami build` reads them: the
 * runtime a project's workload runs on, `bun` or `node`, and whether its
 * compile splits code. The workspace's option layers come first, then the
 * project's, each later layer replacing an earlier value.
 */
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const EXTENSION = '@putnami/typescript';
const COMMAND = 'build';

/** The option layers of `putnami build` for the TypeScript extension, lowest priority first. */
const WORKSPACE_LAYERS = ['*', COMMAND, EXTENSION, `${EXTENSION}:${COMMAND}`];
const PROJECT_LAYERS = [COMMAND, EXTENSION, `${EXTENSION}:${COMMAND}`];

export type Runtime = 'bun' | 'node';

/** The `options` of the first of files that exists in dir, or undefined. */
function readOptions(dir: string, files: readonly string[]): Record<string, unknown> | undefined {
  for (const name of files) {
    const path = join(dir, name);
    if (!existsSync(path)) continue;
    const options = (JSON.parse(readFileSync(path, 'utf8')) as { options?: unknown }).options;
    return options !== null && typeof options === 'object' && !Array.isArray(options)
      ? (options as Record<string, unknown>)
      : undefined;
  }
  return undefined;
}

/**
 * The last value the option layers set for one of `keys`, the workspace's
 * layers first, then the project's; undefined when none does.
 */
function buildOption(workspaceRoot: string, projectRoot: string, keys: readonly string[]): unknown {
  let value: unknown;
  const apply = (options: Record<string, unknown> | undefined, layers: readonly string[]): void => {
    for (const layer of layers) {
      const bag = options?.[layer];
      if (bag === null || typeof bag !== 'object' || Array.isArray(bag)) continue;
      for (const key of keys) {
        if (key in bag) value = (bag as Record<string, unknown>)[key];
      }
    }
  };
  // A legacy .putnamirc.json at the project's own root is the project's config, not a workspace's.
  const workspaceFiles =
    workspaceRoot === projectRoot ? ['putnami.workspace.json'] : ['putnami.workspace.json', '.putnamirc.json'];
  apply(readOptions(workspaceRoot, workspaceFiles), WORKSPACE_LAYERS);
  apply(readOptions(projectRoot, ['putnami.json', '.putnamirc.json']), PROJECT_LAYERS);
  return value;
}

/**
 * The runtime the project declares: the last `runtime` the option layers set,
 * `bun` when none does. An unknown value fails as the CLI's
 * typescript.invalid_runtime does.
 */
export function resolveRuntime(workspaceRoot: string, projectRoot: string): Runtime {
  const value = buildOption(workspaceRoot, projectRoot, ['runtime']);
  if (value === undefined || value === null || value === '') return 'bun';
  if (value === 'bun' || value === 'node') return value;
  const shown = typeof value === 'string' ? value : JSON.stringify(value);
  throw new Error(
    `options["${EXTENSION}"].runtime is ${JSON.stringify(shown)}: declare "bun" or "node" in the project's putnami.json`,
  );
}

/**
 * Whether the project asks the compile to split its code, as `putnami build`
 * reads its `compile-splitting` parameter: `compile-splitting` in the option
 * layers, else `compileSplitting`, false when none sets it.
 */
export function resolveCompileSplitting(workspaceRoot: string, projectRoot: string): boolean {
  // As the CLI reads it: the kebab spelling wins when any layer sets it, a string reads as a flag does.
  const kebab = buildOption(workspaceRoot, projectRoot, ['compile-splitting']);
  const value = kebab !== undefined ? kebab : buildOption(workspaceRoot, projectRoot, ['compileSplitting']);
  return value === true || (typeof value === 'string' && ['true', '1', 'yes', 'on'].includes(value));
}

/**
 * Whether the compile starts its executable once, as `putnami build` reads its
 * `compile-start-check` parameter: `compile-start-check` in the option layers,
 * else `compileStartCheck`, true when none sets it.
 */
export function resolveCompileStartCheck(workspaceRoot: string, projectRoot: string): boolean {
  const kebab = buildOption(workspaceRoot, projectRoot, ['compile-start-check']);
  const value = kebab !== undefined ? kebab : buildOption(workspaceRoot, projectRoot, ['compileStartCheck']);
  return !(value === false || (typeof value === 'string' && ['false', '0', 'no', 'off'].includes(value)));
}
