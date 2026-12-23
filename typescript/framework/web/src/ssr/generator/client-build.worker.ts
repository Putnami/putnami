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

import type { BunPlugin } from 'bun';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { robustRename } from '@putnami/runtime/robustio';
import { explainImportError } from '@putnami/utils';
import { canonicalPath } from './canonical-path';
import { installedOverBuiltinPlugin } from './installed-over-builtin';
import { localizedBuildDefine } from './localized-build';
import { productionBuildsPlugin } from './production-builds';
import {
  explainedByChains,
  formatServerImportError,
  linkErrorsOf,
  recordLoadedModules,
  serverImportChains,
  serverImportsOf,
} from './server-imports';
import { staticCssUrlsPlugin } from './static-css-urls';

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
  /** The React file the bundle imports React from; absent, the bundle holds React itself. */
  reactVendor?: ReactVendor;
  /** The `define` entries of the application's public settings (see `public-settings.ts`). */
  publicDefine?: Record<string, string>;
}

/**
 * The modules of React the React file holds, by specifier, with the name its entry exports each
 * one under. A bundle imports each of them from that file: one React runs on the page, whichever
 * bundles it loads.
 */
export const REACT_VENDOR_MODULES: Readonly<Record<string, string>> = {
  react: 'React',
  'react-dom': 'ReactDOM',
  'react-dom/client': 'ReactDOMClient',
  'react/jsx-runtime': 'JSXRuntime',
};

/** The React file the client bundles import. */
export interface ReactVendor {
  /** The URL the bundles import it from, such as `/react-vendor/react.<hash>.js`. */
  url: string;
  /** The names each module of {@link REACT_VENDOR_MODULES} exports, by specifier. */
  exports: Record<string, string[]>;
}

/** What `build.ts` asks for to build the React file. */
export interface ReactVendorRequest {
  kind: 'react-vendor';
  /** The folder the file goes in. */
  outdir: string;
  /** The folder of its entry, under the project, where React resolves as it does for the bundles. */
  entryDir: string;
  /** Where the report goes. */
  reportPath: string;
}

/** What the worker answers for the React file. */
export interface ReactVendorReport {
  /** The file's name in `outdir`: `react.<hash>.js`, the hash of its bytes alone. */
  fileName: string;
  /** The names each module of {@link REACT_VENDOR_MODULES} exports, by specifier. */
  exports: Record<string, string[]>;
  metafile: unknown;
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
  const result = await Bun.build({
    entrypoints: ['putnami:css-module-names'],
    target: 'browser',
    plugins: [virtual, staticCssUrlsPlugin()],
  });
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
  const text = `${message.level ?? 'error'}: ${explainImportError(log) ?? message.message ?? String(log)}`;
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
  const missingReactExport = request.reactVendor ? missingReactExportError(logs) : undefined;
  if (missingReactExport) return missingReactExport;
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

/** The length of the hash in the React file's name, in hexadecimal digits. */
const VENDOR_HASH_LENGTH = 12;

/**
 * Build the React file: the production builds of React's client modules, in one file the client
 * bundles import. Its name is a hash of its bytes alone, so a build of the same React gives the
 * same URL, which a browser keeps in its cache across the application's deploys.
 */
export async function runReactVendorBuild(request: ReactVendorRequest): Promise<ReactVendorReport> {
  const specifiers = Object.keys(REACT_VENDOR_MODULES);
  mkdirSync(request.entryDir, { recursive: true });
  const entry = join(request.entryDir, 'react-vendor.entry.js');
  const imports = specifiers.map((spec) => `import ${REACT_VENDOR_MODULES[spec]} from ${JSON.stringify(spec)};`);
  writeFileSync(
    entry,
    `${imports.join('\n')}\nexport { ${specifiers.map((s) => REACT_VENDOR_MODULES[s]).join(', ')} };\n`,
  );
  let result: Bun.BuildOutput;
  try {
    result = await Bun.build({
      entrypoints: [entry],
      outdir: request.outdir,
      root: request.entryDir,
      target: 'browser',
      format: 'esm',
      minify: true,
      define: { 'process.env.NODE_ENV': '"production"' },
      sourcemap: 'none',
      naming: { entry: 'react.build.[ext]' },
      conditions: ['browser'],
      metafile: true,
      plugins: [productionBuildsPlugin()],
    });
  } finally {
    rmSync(entry, { force: true });
  }
  if (!result.success) throw failure(result.logs, 'the React file failed to build');
  const output = result.outputs.find((o) => o.kind === 'entry-point');
  if (!output) throw new Error('the React file build produced no file');
  // Bun's [hash] reads the entry's path too: the name hashes the bytes alone.
  const hash = new Bun.CryptoHasher('sha256')
    .update(readFileSync(output.path))
    .digest('hex')
    .slice(0, VENDOR_HASH_LENGTH);
  const fileName = `react.${hash}.js`;
  await robustRename(output.path, join(request.outdir, fileName));
  const exports: Record<string, string[]> = {};
  for (const spec of specifiers) exports[spec] = reactModuleExports(spec, request.entryDir);
  return { fileName, exports, metafile: result.metafile };
}

/**
 * The names a React module exports in its production build or its development build. A bundle
 * that held React bound a name only the development build exports, such as `act`, to `undefined`
 * in production; the module that stands for React's exports it too, so that import still builds.
 * Each build is read from its own file, which the module's entry names, so the modules this
 * process already loaded stay as they are. A development build defines its exports only when
 * `NODE_ENV` is not `production`, as in the client build's worker, so its names are read from
 * its `exports.<name> =` assignments, not from loading it.
 */
export function reactModuleExports(spec: string, fromDir: string): string[] {
  const entry = Bun.resolveSync(spec, fromDir);
  const builds = [
    ...readFileSync(entry, 'utf8').matchAll(/require\((['"])(\.\/cjs\/[^'"]+\.(?:production|development)\.js)\1\)/g),
  ].map((match) => resolve(dirname(entry), match[2] as string));
  const names = new Set<string>();
  for (const path of builds.length > 0 ? builds : [entry]) {
    const found = path.endsWith('.development.js')
      ? [...readFileSync(path, 'utf8').matchAll(/^\s*exports\.([A-Za-z_$][\w$]*)\s*=/gm)].map(
          (match) => match[1] as string,
        )
      : Object.keys(require(path) as Record<string, unknown>);
    for (const name of found) {
      if (name !== 'default' && /^[A-Za-z_$][\w$]*$/.test(name)) names.add(name);
    }
  }
  return [...names].sort();
}

/** A build message that a bundle imports a name the React file does not export. */
const MISSING_REACT_EXPORT = /No matching export in "putnami-react-vendor:([^"]+)\.mjs" for import "([^"]+)"/;

/**
 * The error of a client build that imports a name no build of React exports, such as
 * `findDOMNode`, which React 19 removed: the bundle imports React's modules from the React file,
 * which exports what React exports. It names the module, the import and the way out.
 */
export function missingReactExportError(logs: readonly unknown[]): AggregateError | undefined {
  const missing = logs.flatMap((log) => {
    const match = MISSING_REACT_EXPORT.exec(String((log as { message?: string }).message ?? log));
    return match ? [{ log, spec: match[1] as string, name: match[2] as string }] : [];
  });
  if (missing.length === 0) return undefined;
  const lines = missing.map(({ log, spec, name }) => {
    const at = formatBuildLog(log).split('\n').slice(1).join('\n');
    return `"${name}" is not an export of ${spec} in this React's builds${at ? `\n${at}` : ''}`;
  });
  const others = logs.filter((log) => !missing.some((entry) => entry.log === log)).map(formatBuildLog);
  const text = [
    'the client build failed: a module imports from React a name React does not export.',
    ...lines,
    'The client bundles import React from one file of its own, which exports what React exports. Import the ' +
      'module by namespace (import * as ReactDOM from "react-dom"), update the package that imports the name, ' +
      'or keep React in each bundle with options["@putnami/web:generate"].react.vendorChunk: false.',
    ...others,
  ].join('\n');
  return new AggregateError(logs, text);
}

/** The namespace of the modules that stand for React's in a bundle that imports the React file. */
const VENDOR_NAMESPACE = 'putnami-react-vendor';

/**
 * Point each React module a bundle imports at the React file: the bundle gets a module that
 * re-exports what the file exports for it, and imports the file at its URL, left external.
 */
export function reactVendorPlugin(vendor: ReactVendor): BunPlugin {
  const escapeRegExp = (text: string) => text.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&');
  const specifiers = Object.keys(vendor.exports);
  const modules = new RegExp(`^(${specifiers.map(escapeRegExp).join('|')})$`);
  return {
    name: VENDOR_NAMESPACE,
    setup(build) {
      // An .mjs path: Bun reads a module named like a CommonJS package as CommonJS, and drops its exports.
      build.onResolve({ filter: modules }, (args) => ({ path: `${args.path}.mjs`, namespace: VENDOR_NAMESPACE }));
      build.onResolve({ filter: new RegExp(`^${escapeRegExp(vendor.url)}$`) }, (args) => ({
        path: args.path,
        external: true,
      }));
      build.onLoad({ filter: /.*/, namespace: VENDOR_NAMESPACE }, (args) => {
        const spec = args.path.slice(0, -'.mjs'.length);
        const names = vendor.exports[spec] ?? [];
        const named = names.length > 0 ? `export const { ${names.join(', ')} } = M;\n` : '';
        return {
          loader: 'js',
          contents: `import { ${REACT_VENDOR_MODULES[spec]} as M } from ${JSON.stringify(vendor.url)};\nexport default M;\n${named}`,
        };
      });
    },
  };
}

export async function runClientBuild(request: ClientBuildRequest): Promise<ClientBuildReport> {
  const tailwind = await tailwindPlugin(request.projectRoot);
  // A stylesheet's absolute url() names a file of the static folder.
  const plugins = [staticCssUrlsPlugin(), ...(tailwind ? [tailwind] : [])];
  // An installed package wins over Bun's browser polyfill of the builtin it is named after.
  const installed = installedOverBuiltinPlugin(request.projectRoot);
  // The React file goes first: React's modules resolve to it before any other plugin reads them.
  const vendor = request.reactVendor ? [reactVendorPlugin(request.reactVendor)] : [];
  const config: Bun.BuildConfig & { metafile: true } = {
    entrypoints: [request.entrypoint],
    outdir: request.outdir,
    // The project bounds what a plugin reads, such as the sources Tailwind scans for classes.
    root: request.projectRoot,
    target: 'browser',
    format: 'esm',
    // What `bun build --production` did: minified, with NODE_ENV folded to production.
    minify: true,
    define: {
      ...request.publicDefine,
      'process.env.NODE_ENV': '"production"',
      ...localizedBuildDefine(request.localized),
    },
    banner: '"use client"',
    splitting: true,
    sourcemap: 'none',
    naming: { entry: request.entryNaming, chunk: 'chunk.[hash].[ext]' },
    external: ['bun'],
    conditions: ['browser'],
    metafile: true,
    // A package whose exports name only its development build gets its production build.
    plugins: [...vendor, ...(installed ? [installed] : []), productionBuildsPlugin(), ...plugins],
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
  const request = JSON.parse(readFileSync(requestPath, 'utf8')) as ClientBuildRequest | ReactVendorRequest;
  try {
    const report = 'kind' in request ? await runReactVendorBuild(request) : await runClientBuild(request);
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
