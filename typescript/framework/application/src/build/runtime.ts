/**
 * The runtime a project's workload runs on, `bun` or `node`, resolved as
 * `putnami build` resolves its `runtime` parameter: the workspace's option
 * layers, then the project's, each later layer replacing an earlier value.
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
 * The runtime the project declares: the last `runtime` the option layers set,
 * `bun` when none does. An unknown value fails as the CLI's
 * typescript.invalid_runtime does.
 */
export function resolveRuntime(workspaceRoot: string, projectRoot: string): Runtime {
  let value: unknown;
  const apply = (options: Record<string, unknown> | undefined, layers: readonly string[]): void => {
    for (const layer of layers) {
      const bag = options?.[layer];
      if (bag !== null && typeof bag === 'object' && !Array.isArray(bag) && 'runtime' in bag) {
        value = (bag as Record<string, unknown>)['runtime'];
      }
    }
  };
  // A legacy .putnamirc.json at the project's own root is the project's config, not a workspace's.
  const workspaceFiles =
    workspaceRoot === projectRoot ? ['putnami.workspace.json'] : ['putnami.workspace.json', '.putnamirc.json'];
  apply(readOptions(workspaceRoot, workspaceFiles), WORKSPACE_LAYERS);
  apply(readOptions(projectRoot, ['putnami.json', '.putnamirc.json']), PROJECT_LAYERS);
  if (value === undefined || value === null || value === '') return 'bun';
  if (value === 'bun' || value === 'node') return value;
  const shown = typeof value === 'string' ? value : JSON.stringify(value);
  throw new Error(
    `options["${EXTENSION}"].runtime is ${JSON.stringify(shown)}: declare "bun" or "node" in the project's putnami.json`,
  );
}
