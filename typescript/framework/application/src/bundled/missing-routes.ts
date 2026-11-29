import { Glob } from 'bun';
import { fileExists, getProjectRoot, joinPath, relativePath } from '@putnami/utils';

/** The command that writes a project's generated route loaders without the Putnami CLI. */
export const GENERATE_COMMAND = 'bun run putnami-generate';

/**
 * Raised at start when a scanned route folder exists but its generated loader
 * does not: the application would otherwise start and answer none of those
 * routes. The message names the command that writes the loader.
 */
export class MissingGeneratedRoutesError extends Error {
  override readonly name = 'MissingGeneratedRoutesError';

  constructor(
    readonly kind: 'api' | 'react',
    readonly scanPath: string,
    readonly loaderPath: string,
  ) {
    const root = getProjectRoot();
    const scan = relativePath(root, scanPath) || '.';
    const loader = relativePath(root, loaderPath);
    super(
      `the ${kind === 'api' ? 'API' : 'page'} routes of ${scan} are not generated (${loader} is missing): ` +
        `run \`${GENERATE_COMMAND}\` in the project, or serve it with \`bun run putnami-dev\` or \`putnami serve\`, then start again`,
    );
  }
}

/** The files a scanned API folder registers routes from: the one glob the loader generation, OpenAPI, proto and this check share (a `routes.ts` is served when it exports a route). */
export const API_ROUTE_FILES = '**/{get,post,put,patch,delete,route,routes,ws}.ts';
/** The files a scanned page folder registers routes from. */
export const PAGE_ROUTE_FILES = '**/{page,layout}.tsx';

/**
 * Whether `dir` exists and holds at least one file `pattern` matches and,
 * with `serves`, that the scanner serves (a helper `routes.ts` is not one).
 */
export function holdsRouteFile(dir: string, pattern: string, serves?: (absolutePath: string) => boolean): boolean {
  if (!fileExists(dir)) return false;
  for (const file of new Glob(pattern).scanSync(dir)) {
    if (!serves || serves(joinPath(dir, file))) return true;
  }
  return false;
}

/** A plugin that knows, after warmup, that its scanned routes have no generated loader. */
export interface GeneratedRoutesOwner {
  readonly missingGeneratedRoutes?: MissingGeneratedRoutesError;
}

/**
 * The start guard of generated routes: throws the first plugin's
 * {@link MissingGeneratedRoutesError}. {@link Application.start} runs it once
 * prepare() has warmed the plugins up and before migrations run or any plugin
 * starts, so a start bound to fail has no side effect first. prepare() alone,
 * which serves no route, never runs it.
 *
 * @internal Called by Application.start().
 */
export function assertGeneratedRoutes(app: { collectPlugins(): Array<{ plugin: unknown }> }): void {
  for (const { plugin } of app.collectPlugins()) {
    const missing = (plugin as GeneratedRoutesOwner | undefined)?.missingGeneratedRoutes;
    if (missing instanceof Error) throw missing;
  }
}
