/**
 * The client build, run in a Bun process of its own by `build.ts`.
 *
 * It bundles one entry with the `Bun.build` API rather than the `bun build`
 * command line, so it can load a bundler plugin: Tailwind's, when the project
 * installs `bun-plugin-tailwind`. It writes the bundle into `outdir` and a
 * report beside the metafile: the outputs, the metafile, and the class names
 * Bun gave each CSS Module, which the server adopts so a page renders the same
 * class names on both sides.
 *
 * It runs from the workspace root, as the command line did: Bun derives a CSS
 * Module class name from the module's path relative to the working directory,
 * so the class names of the bundle and of the report agree only when both
 * builds run from the same directory, which this process guarantees.
 *
 * The package ships it as the `putnami-web-client-build` bin
 * (`bin/client-build.ts`), so the published package holds it as an entry of
 * its own: `putnami-web-client-build <request.json>`.
 */
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join, resolve } from 'node:path';
import type { BunPlugin } from 'bun';
import { canonicalPath } from './canonical-path';
import { localizedBuildDefine } from './localized-build';
import { productionBuildsPlugin } from './production-builds';
import {
  formatServerImportError,
  explainedByChains,
  linkErrorsOf,
  recordLoadedModules,
  serverImportChains,
  serverImportsOf,
} from './server-imports';

/** What `build.ts` asks for. */
export interface ClientBuildRequest {
  entrypoint: string;
  outdir: string;
  /** The entry file name pattern, such as `hydrate.main.[hash].[ext]`. */
  entryNaming: string;
  /** Where the report goes. */
  reportPath: string;
  /** The project whose `bun-plugin-tailwind`, when it installs one, compiles Tailwind. */
  projectRoot: string;
  /** Whether the application serves locales; absent, the bundle keeps the locale code. */
  localized?: boolean;
}

/** What the worker answers. */
export interface ClientBuildReport {
  metafile: unknown;
  /** Each CSS Module of the bundle, by absolute path: its class names. */
  cssModules: Record<string, Record<string, string>>;
  /** The stylesheets of the CSS the entry imports itself, in order, by file name in `outdir`. */
  eagerStylesheets: string[];
  /**
   * The modules the entry imports statically, by absolute path: their CSS is in the eager
   * stylesheets, so a route that loads one of them links none of its own for it.
   */
  eagerModules: string[];
  /** Whether Tailwind's plugin compiled the bundle's CSS. */
  tailwind: boolean;
}

/** The project's Tailwind plugin, when it installs one. */
async function tailwindPlugin(projectRoot: string): Promise<BunPlugin | undefined> {
  let path: string;
  try {
    path = Bun.resolveSync('bun-plugin-tailwind', projectRoot);
  } catch {
    return undefined;
  }
  const mod = (await import(path)) as { default?: BunPlugin };
  return mod.default;
}

/**
 * The class names of each CSS Module, read from a second build of a module
 * that re-exports them all. It runs in this process, from the same working
 * directory as the bundle, so the names are the bundle's.
 */
async function cssModuleClassNames(paths: string[]): Promise<Record<string, Record<string, string>>> {
  if (paths.length === 0) return {};
  const source = paths.map((path, i) => `export { default as m${i} } from ${JSON.stringify(path)};`).join('\n');
  const virtual: BunPlugin = {
    name: 'putnami-css-module-names',
    setup(build) {
      build.onResolve({ filter: /^putnami:css-module-names$/ }, () => ({
        path: 'putnami:css-module-names',
        namespace: 'putnami-css-module-names',
      }));
      build.onLoad({ filter: /.*/, namespace: 'putnami-css-module-names' }, () => ({ contents: source, loader: 'js' }));
    },
  };
  const result = await Bun.build({ entrypoints: ['putnami:css-module-names'], target: 'browser', plugins: [virtual] });
  if (!result.success) throw failure(result.logs, 'reading the CSS Module class names failed');
  const entry = result.outputs.find((output) => output.kind === 'entry-point');
  if (!entry) throw new Error('reading the CSS Module class names produced no module');
  const dir = mkdtempSync(join(tmpdir(), 'putnami-css-modules-'));
  try {
    const file = join(dir, 'names.js');
    writeFileSync(file, await entry.text());
    const names = (await import(file)) as Record<string, Record<string, string>>;
    return Object.fromEntries(paths.map((path, i) => [path, { ...names[`m${i}`] }]));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

interface Metafile {
  inputs?: Record<string, { imports?: { path: string; kind: string; external?: boolean }[] }>;
  outputs?: Record<string, { inputs?: Record<string, unknown>; entryPoint?: string }>;
}

/** A build message with its location, as the `bun build` command line printed it. */
export function formatBuildLog(log: unknown): string {
  const message = log as {
    message?: string;
    level?: string;
    position?: { file?: string; line?: number; column?: number; lineText?: string } | null;
  };
  const text = `${message.level ?? 'error'}: ${message.message ?? String(log)}`;
  const position = message.position;
  if (!position?.file) return text;
  const at = `${position.file}:${position.line ?? 0}:${position.column ?? 0}`;
  return position.lineText ? `${text}\n    at ${at}\n    ${position.lineText}` : `${text}\n    at ${at}`;
}

function failure(logs: readonly unknown[], what: string): AggregateError {
  return new AggregateError(logs, `${what}:\n${logs.map(formatBuildLog).join('\n')}`);
}

/**
 * The stylesheets the entry imports itself, statically: what an error or not-found page the
 * entry imports eagerly needs on every page. In import order, each once, without the CSS a lazily
 * loaded route brings, which its own chunk's stylesheet holds.
 */
export function eagerStylesheetInputs(
  metafile: Metafile,
  entryInput: string,
): { stylesheets: string[]; modules: string[] } {
  const inputs = metafile.inputs ?? {};
  const seen = new Set<string>();
  const stylesheets: string[] = [];
  const modules: string[] = [];
  const visit = (path: string) => {
    if (seen.has(path)) return;
    seen.add(path);
    if (path.endsWith('.css')) {
      stylesheets.push(path);
      return;
    }
    modules.push(path);
    for (const imported of inputs[path]?.imports ?? []) {
      if (imported.external || imported.kind === 'dynamic-import') continue;
      visit(imported.path);
    }
  };
  visit(entryInput);
  return { stylesheets, modules };
}

/**
 * The error of a failed client build. When Bun refused a Node.js builtin, it names the module of
 * a package that imports it, far from the page that started the chain; when a package's browser
 * entry lacks a name its server module exports, it names a missing export and no builtin. A second
 * build of the same entry, for Bun's own target, finds the chains from the pages, and a third for
 * the browser records the modules it takes, so a chain is one the browser follows. They run only
 * here, on a failure, so a build that succeeds costs nothing more.
 */
async function clientBuildFailure(
  logs: readonly unknown[],
  request: ClientBuildRequest,
  analyse: () => Promise<{ graph: Metafile; loaded: Set<string> } | undefined>,
): Promise<AggregateError> {
  const what = 'the client build failed';
  const found = serverImportsOf(logs);
  const through = linkErrorsOf(logs);
  if (found.length === 0 && through.length === 0) return failure(logs, what);
  try {
    const analysis = await analyse();
    const chains = analysis
      ? serverImportChains(analysis.graph, request.entrypoint, found, process.cwd(), through, analysis.loaded)
      : [];
    if (chains.length === 0) return failure(logs, what);
    const others = logs.filter((log) => !explainedByChains(log, chains));
    const text = [formatServerImportError(chains, request.projectRoot), ...others.map(formatBuildLog)].join('\n\n');
    return new AggregateError(logs, text);
  } catch {
    // The analysis is a courtesy: Bun's own messages stand when it cannot run.
    return failure(logs, what);
  }
}

export async function runClientBuild(request: ClientBuildRequest): Promise<ClientBuildReport> {
  const tailwind = await tailwindPlugin(request.projectRoot);
  const plugins = tailwind ? [tailwind] : [];
  const config: Bun.BuildConfig & { metafile: true } = {
    entrypoints: [request.entrypoint],
    outdir: request.outdir,
    // The project bounds what a plugin reads, such as the sources Tailwind scans for classes.
    root: request.projectRoot,
    target: 'browser',
    format: 'esm',
    // What `bun build --production` did: minified, with NODE_ENV folded to production.
    minify: true,
    define: { 'process.env.NODE_ENV': '"production"', ...localizedBuildDefine(request.localized) },
    banner: '"use client"',
    splitting: true,
    sourcemap: 'none',
    naming: { entry: request.entryNaming, chunk: 'chunk.[hash].[ext]' },
    external: ['bun'],
    conditions: ['browser'],
    metafile: true,
    // A package whose exports name only its development build gets its production build.
    plugins: [productionBuildsPlugin(), ...plugins],
  };
  // The browser build fails at its link step too when a server module imports a name the browser
  // export of a package lacks, so the analysis builds for Bun, whose builtins are no error, without
  // the browser condition. The framework's client API stays external: its server entry would reach
  // every builtin, and a page's import of it is no way to server code.
  const analyse = async () => {
    // What the browser build takes, from a build of its own that fails the same way.
    const loaded = new Set<string>();
    try {
      await Bun.build({
        ...config,
        outdir: undefined,
        minify: false,
        banner: undefined,
        plugins: [...(config.plugins ?? []), recordLoadedModules(loaded)],
      });
    } catch (error) {
      if (!(error instanceof AggregateError)) throw error;
    }
    const analysis = await Bun.build({
      ...config,
      outdir: undefined,
      minify: false,
      banner: undefined,
      target: 'bun',
      conditions: undefined,
      external: ['bun', '@putnami/web', '@putnami/web/*'],
    });
    return analysis.success ? { graph: analysis.metafile as Metafile, loaded } : undefined;
  };
  let result: Bun.BuildOutput;
  try {
    result = await Bun.build(config);
  } catch (error) {
    // Bun throws its messages as an AggregateError when a build cannot start or finish.
    if (error instanceof AggregateError) throw await clientBuildFailure(error.errors, request, analyse);
    throw error;
  }
  if (!result.success) throw await clientBuildFailure(result.logs, request, analyse);
  const metafile = result.metafile as Metafile;
  // The CSS Modules with bytes in a stylesheet of the bundle.
  const modules = new Set<string>();
  for (const [name, output] of Object.entries(metafile.outputs ?? {})) {
    if (!name.endsWith('.css')) continue;
    for (const input of Object.keys(output.inputs ?? {})) {
      if (input.endsWith('.module.css')) modules.add(resolve(input));
    }
  }
  // Bun's stylesheet of the entry holds every CSS of the bundle; the entry's own goes apart.
  // Bun names the entry by its resolved path, the request by the path under the project root.
  const entrypoint = canonicalPath(request.entrypoint);
  const entryInput = Object.values(metafile.outputs ?? {}).find((output) =>
    output.entryPoint ? canonicalPath(output.entryPoint) === entrypoint : false,
  )?.entryPoint;
  const { stylesheets: eager, modules: eagerModules } = entryInput
    ? eagerStylesheetInputs(metafile, entryInput)
    : { stylesheets: [], modules: [] };
  const eagerStylesheets: string[] = [];
  // One build per input: two inputs with the same content would share one output path. A sheet
  // with the content of an earlier one is the same file, linked once.
  for (const path of eager) {
    const sheet = await Bun.build({
      entrypoints: [resolve(path)],
      outdir: request.outdir,
      root: request.projectRoot,
      target: 'browser',
      minify: true,
      naming: { entry: 'eager.[hash].[ext]', asset: '[name]-[hash].[ext]' },
      plugins,
    });
    if (!sheet.success) throw failure(sheet.logs, 'a stylesheet the entry imports failed to build');
    // Bun reports a CSS entry's output as an asset.
    const output = sheet.outputs.find((o) => o.path.endsWith('.css'));
    if (!output) continue;
    if (output.size === 0) {
      // A stylesheet with no rule (only comments) is not worth a request.
      rmSync(output.path, { force: true });
      continue;
    }
    const name = basename(output.path);
    if (!eagerStylesheets.includes(name)) eagerStylesheets.push(name);
  }
  return {
    metafile,
    cssModules: await cssModuleClassNames([...modules].sort()),
    eagerStylesheets,
    eagerModules: eagerModules.map((path) => resolve(path)),
    tailwind: tailwind !== undefined,
  };
}

/**
 * Run the client build the request file describes and write its report: the
 * `putnami-web-client-build` command. It answers the exit code: 0 once the
 * report is written, 1 when the build fails, with its messages on stderr, and 2
 * without a request.
 */
export async function clientBuildCommand(requestPath: string | undefined): Promise<number> {
  if (!requestPath) {
    process.stderr.write('usage: putnami-web-client-build <request.json>\n');
    return 2;
  }
  const request = JSON.parse(readFileSync(requestPath, 'utf8')) as ClientBuildRequest;
  try {
    const report = await runClientBuild(request);
    writeFileSync(request.reportPath, JSON.stringify(report));
    return 0;
  } catch (error) {
    // Bun.build throws its messages as an AggregateError: keep each one's location.
    const text =
      error instanceof AggregateError && !(error.message.includes('\n') && error.errors.length > 0)
        ? error.errors.map(formatBuildLog).join('\n')
        : error instanceof Error
          ? error.message
          : String(error);
    process.stderr.write(`${text}\n`);
    return 1;
  }
}
