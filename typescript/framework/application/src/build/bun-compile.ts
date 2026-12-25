/**
 * The compile of one Bun executable. `putnami build --compile` and
 * putnami-build both run this file: the TypeScript extension embeds a
 * byte-identical copy, `internal/build/bun-compile.ts`, and `compile.ts`
 * runs this one.
 *
 *   bun --no-install bun-compile.ts <entry> --outfile <file> --target <target> [--bytecode] [--splitting] [--config=<bunfig.toml>]
 *
 * It writes the executable `bun build --compile --env=disable [--bytecode
 * --format=esm] [--splitting] [--config=<bunfig.toml>] <entry> --outfile <file> --target
 * <target>` writes, with one plugin: reactValues. `bun build` loads no plugin,
 * so the compile calls Bun.build, with three settings that keep the bundle
 * the one `bun build` writes:
 *
 * - The define of `process.env.NODE_ENV` to itself. Bun.build inlines the
 *   builder's NODE_ENV even with `env: 'disable'`; `--env=disable` keeps it a
 *   run-time read.
 * - The ES module format, which `bun build --compile` uses without
 *   `--bytecode` and `--format=esm` keeps with it.
 * - The build keys of the bunfig.toml, which Bun.build does not read:
 *   bunfigBuildOptions applies them as `bun build --config` does.
 *
 * Bun.build drops the PURE annotation comments from a compiled bundle; the
 * code is the code `bun build` writes.
 *
 * `--splitting`, the project's compile-splitting option, splits the code as
 * `bun build --splitting` does. Without it, the bundle of a Bun older than
 * 1.5.0 can evaluate a module before a package it imports: when one module
 * imports a package through a subpath (`zod/v4`) and a module reached through
 * `import()` imports it through its root (`zod`), the package's modules are
 * wrapped in lazy initializers the first importer never calls, and the
 * executable fails at startup where `bun run` starts. Splitting keeps each dynamically imported
 * module in a chunk of its own, which the executable embeds. It is off by
 * default: a split executable is not byte-identical across compiles when a
 * module loaded through `import()` imports CSS.
 *
 * reactValues. In a bundle, an ES module reads a CommonJS module through the
 * copy that Bun's `__toESM` makes of its `module.exports`, with one getter per
 * export. Each `jsx`, `jsxs`, `useState` or `createElement` an ES module
 * calls is first a getter call: a JSX element is one, so a table of 1000 rows
 * is 4000. The plugin gives each ES module that imports react, react-dom or
 * react-router, or a subpath of one, a module of values in place of the
 * CommonJS module: it reads each export once, when it first runs. `bun run`
 * gives an ES module that imports a CommonJS module the same values, so the
 * executable reads what `bun run` reads.
 *
 * - An export that the CommonJS module assigns after it ran is not seen.
 *   These modules assign their exports once, when they run.
 * - The names are the own names of the module's exports under both NODE_ENV
 *   values, which a child bun reads by running the module. An import of
 *   another name reads undefined, as it does through Bun's getter, and Bun
 *   warns of it at build time.
 * - An importer that requires the specifier keeps Bun's import: `require()`
 *   gives the module itself.
 * - A module that sets `__esModule` and its own `default` keeps Bun's import:
 *   its default export depends on the importer.
 * - Other packages keep Bun's getters: their names are known only by running
 *   them, and some define their exports as getters themselves.
 */
import { dirname, extname, relative, resolve } from 'node:path';

/** The specifiers whose CommonJS modules an ES module reads as values. */
const REACT_SPECIFIER = /^(?:react|react-dom|react-router)(?:\/.*)?$/;

/** The namespace of the value modules. */
const VALUES_NAMESPACE = 'react-values';

/** The transpiler loader of each file extension the plugin reads. */
const SCAN_LOADERS: Record<string, 'js' | 'jsx' | 'ts' | 'tsx'> = {
  '.js': 'js',
  '.mjs': 'js',
  '.cjs': 'js',
  '.jsx': 'jsx',
  '.ts': 'ts',
  '.mts': 'ts',
  '.cts': 'ts',
  '.tsx': 'tsx',
};

/** The exports of a CommonJS module under both NODE_ENV values. */
interface ModuleExports {
  /** The own names of `module.exports`, less `default` and `__esModule`. */
  names: string[];
  /** Whether `module.exports` sets `__esModule` and its own `default`. */
  esModuleDefault: boolean;
}

/** Reads the exports of the module at `process.argv[1]`, in a child bun. */
const READ_EXPORTS = `
const path = process.argv[1];
const names = new Set();
let esModuleDefault = false;
for (const env of ['production', 'development']) {
  process.env.NODE_ENV = env;
  for (const key of Object.keys(require.cache)) delete require.cache[key];
  const exports = require(path);
  if (exports === null || (typeof exports !== 'object' && typeof exports !== 'function')) continue;
  for (const name of Object.getOwnPropertyNames(exports)) names.add(name);
  if (exports.__esModule && Object.prototype.hasOwnProperty.call(exports, 'default')) esModuleDefault = true;
}
names.delete('default');
names.delete('__esModule');
console.log(JSON.stringify({ names: [...names].sort(), esModuleDefault }));
`;

/** The source of the JavaScript or TypeScript module at path, else undefined. */
async function readSource(path: string): Promise<string | undefined> {
  if (!SCAN_LOADERS[extname(path)]) return undefined;
  try {
    return await Bun.file(path).text();
  } catch {
    return undefined;
  }
}

/**
 * Whether source passes specifier to `require()` or `require.resolve()`. It
 * reads the text: Bun's scan drops the require() calls of a CommonJS module.
 * A match in a comment or a string only keeps Bun's import.
 */
export function requiresSpecifier(source: string, specifier: string): boolean {
  const quoted = specifier.replace(/[.*+?^${}()|[\]\\/]/g, '\\$&');
  return new RegExp(`\\brequire(?:\\.resolve)?\\s*\\(\\s*(['"\`])${quoted}\\1\\s*[,)]`).test(source);
}

/** Whether a module's source has ES module syntax: an import statement or an export. */
function isEsModule(path: string, source: string): boolean {
  const scan = new Bun.Transpiler({ loader: SCAN_LOADERS[extname(path)] }).scan(source);
  return scan.exports.length > 0 || scan.imports.some((record) => record.kind === 'import-statement');
}

/** Runs the CommonJS module at path in a child bun and answers its exports. */
async function readExports(path: string, cwd: string): Promise<ModuleExports> {
  const child = Bun.spawn([process.execPath, '--no-install', '-e', READ_EXPORTS, path], {
    cwd,
    stdin: 'ignore',
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const [exitCode, stdout, stderr] = await Promise.all([
    child.exited,
    new Response(child.stdout).text(),
    new Response(child.stderr).text(),
  ]);
  if (exitCode !== 0) {
    throw new Error(`read the exports of ${relative(cwd, path)}: ${stderr.trim() || `exit code ${exitCode}`}`);
  }
  return JSON.parse(stdout) as ModuleExports;
}

/**
 * The plugin that gives ES modules the values of the React packages'
 * CommonJS modules. A value module is named by its CommonJS module's path
 * relative to cwd, as Bun names a module in its bundle, so the executable
 * does not depend on where the project lies. The name is URI-encoded: Bun
 * reads a module whose path holds `node_modules/react/` as React's own
 * CommonJS module.
 */
export function reactValues(cwd: string = process.cwd()): Bun.BunPlugin {
  const sources = new Map<string, Promise<string | undefined>>();
  const exports = new Map<string, Promise<ModuleExports>>();
  const sourceOf = (path: string) => {
    let source = sources.get(path);
    if (!source) {
      source = readSource(path);
      sources.set(path, source);
    }
    return source;
  };
  const exportsOf = (path: string) => {
    let read = exports.get(path);
    if (!read) {
      read = readExports(path, cwd);
      exports.set(path, read);
    }
    return read;
  };
  return {
    name: 'react-values',
    setup(build) {
      build.onResolve({ filter: REACT_SPECIFIER }, async (args) => {
        if (args.namespace !== 'file') return undefined;
        // Bun reports a require() to a plugin as an import statement, so the
        // importer's source tells a require() from an import.
        const importer = await sourceOf(args.importer);
        if (importer === undefined || requiresSpecifier(importer, args.path)) return undefined;
        let path: string;
        try {
          path = Bun.resolveSync(args.path, args.resolveDir || dirname(args.importer));
        } catch {
          return undefined;
        }
        const target = await sourceOf(path);
        if (target === undefined || isEsModule(path, target) || (await exportsOf(path)).esModuleDefault) {
          return undefined;
        }
        return { path: encodeURIComponent(relative(cwd, path)), namespace: VALUES_NAMESPACE };
      });
      // A value module's one import names its CommonJS module by absolute path.
      build.onResolve({ filter: /.*/, namespace: VALUES_NAMESPACE }, (args) => ({
        path: args.path,
        namespace: 'file',
      }));
      build.onLoad({ filter: /.*/, namespace: VALUES_NAMESPACE }, async (args) => {
        const path = resolve(cwd, decodeURIComponent(args.path));
        const { names } = await exportsOf(path);
        const lines = [`import * as m from ${JSON.stringify(path)};`, 'export default m.default;'];
        names.forEach((name, i) => {
          lines.push(`const v${i} = m[${JSON.stringify(name)}];`, `export { v${i} as ${JSON.stringify(name)} };`);
        });
        return { contents: `${lines.join('\n')}\n`, loader: 'js' };
      });
    },
  };
}

/**
 * Leaves a stylesheet's absolute `url()`, such as `url(/fonts/inter.woff2)`,
 * as written: it names a file the static folder serves at that path, which
 * the client build leaves as written too. Bun resolves it on disk otherwise,
 * and the compile fails with `Could not resolve`. An `@import` is still
 * resolved.
 */
export function staticCssUrls(): Bun.BunPlugin {
  return {
    name: 'putnami-static-css-urls',
    setup(build) {
      build.onResolve({ filter: /^\// }, (args) =>
        args.importer.endsWith('.css') && args.kind !== 'import-rule' ? { path: args.path, external: true } : undefined,
      );
    },
  };
}

/** The Bun.build options a bunfig.toml sets. */
export interface BunfigBuildOptions {
  define?: Record<string, string>;
  loader?: Record<string, Bun.Loader>;
  external?: string[];
  jsx?: NonNullable<Bun.BuildConfig['jsx']>;
  /** Only `false`: Bun.build reads it, its types do not declare it. */
  macros?: false;
}

const isTable = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * The build options of a bunfig.toml, as `bun build --config` applies them:
 * `define`, `loader`, `external`, `macros = false` and the `jsx` keys. A
 * table of `macros` and the `entryPoints` and `packages` of `[bundle]` fail
 * the compile: it does not apply them. Every other key changes no byte of the
 * executable, such as `logLevel`, `origin`, `[bundle] outdir` or `[install]`.
 */
export function bunfigBuildOptions(source: string, path = 'bunfig.toml'): BunfigBuildOptions {
  const bunfig = Bun.TOML.parse(source) as Record<string, unknown>;
  const options: BunfigBuildOptions = {};
  const invalid = (key: string, expected: string) => new Error(`${path}: ${key} must be ${expected}`);
  const unapplied = (key: string) => new Error(`${path}: the compile does not apply ${key}: remove it from ${path}`);
  const strings = (key: string, value: unknown): Record<string, string> => {
    if (!isTable(value) || Object.values(value).some((entry) => typeof entry !== 'string')) {
      throw invalid(key, 'a table of strings');
    }
    return value as Record<string, string>;
  };
  const jsx: NonNullable<BunfigBuildOptions['jsx']> = {};
  for (const [key, value] of Object.entries(bunfig)) {
    switch (key) {
      case 'define':
        options.define = strings(key, value);
        break;
      case 'loader':
        options.loader = strings(key, value) as Record<string, Bun.Loader>;
        break;
      case 'external':
        if (typeof value === 'string') options.external = [value];
        else if (Array.isArray(value) && value.every((entry) => typeof entry === 'string')) options.external = value;
        else throw invalid(key, 'a string or an array of strings');
        break;
      case 'jsx':
        if (value === 'react') jsx.runtime = 'classic';
        else if (value === 'react-jsx') Object.assign(jsx, { runtime: 'automatic', development: false });
        else if (value === 'react-jsxDEV') Object.assign(jsx, { runtime: 'automatic', development: true });
        else throw invalid(key, "'react', 'react-jsx' or 'react-jsxDEV'");
        break;
      case 'jsxImportSource':
      case 'jsxFactory':
      case 'jsxFragment':
        if (typeof value !== 'string') throw invalid(key, 'a string');
        jsx[key === 'jsxImportSource' ? 'importSource' : key === 'jsxFactory' ? 'factory' : 'fragment'] = value;
        break;
      case 'macros':
        if (value === false) options.macros = false;
        else if (value !== true) throw unapplied('a table of macros');
        break;
      case 'bundle':
        if (isTable(value)) {
          for (const bundleKey of ['entryPoints', 'packages']) {
            if (bundleKey in value) throw unapplied(`[bundle] ${bundleKey}`);
          }
        }
        break;
    }
  }
  if (Object.keys(jsx).length > 0) options.jsx = jsx;
  return options;
}

/** The arguments of one compile. */
export interface CompileArguments {
  entry: string;
  outfile: string;
  target: string;
  bytecode: boolean;
  /** Whether the code is split, as `bun build --splitting` splits it. */
  splitting?: boolean;
  /** The project's bunfig.toml. */
  config?: string;
}

/** Reads the command line: `<entry> --outfile <file> --target <target> [--bytecode] [--splitting] [--config=<file>]`. */
export function parseCompileArguments(argv: readonly string[]): CompileArguments {
  let entry: string | undefined;
  let outfile: string | undefined;
  let target: string | undefined;
  let bytecode = false;
  let splitting = false;
  let config: string | undefined;
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--outfile') outfile = argv[++i];
    else if (arg === '--target') target = argv[++i];
    else if (arg === '--bytecode') bytecode = true;
    else if (arg === '--splitting') splitting = true;
    else if (arg.startsWith('--config=')) config = arg.slice('--config='.length);
    else if (arg.startsWith('-') || entry !== undefined) throw new Error(`unexpected argument ${JSON.stringify(arg)}`);
    else entry = arg;
  }
  if (!entry || !outfile || !target) {
    throw new Error(
      'usage: bun-compile.ts <entry> --outfile <file> --target <target> [--bytecode] [--splitting] [--config=<bunfig.toml>]',
    );
  }
  return { entry, outfile, target, bytecode, ...(splitting ? { splitting } : {}), ...(config ? { config } : {}) };
}

/** The Bun.build configuration of a compile, less its compile options. */
export async function bundleConfig(args: Pick<CompileArguments, 'entry' | 'config'>): Promise<Bun.BuildConfig> {
  const bunfig = args.config ? bunfigBuildOptions(await Bun.file(args.config).text(), args.config) : {};
  return {
    entrypoints: [args.entry],
    target: 'bun',
    format: 'esm',
    env: 'disable',
    ...bunfig,
    define: { 'process.env.NODE_ENV': 'process.env.NODE_ENV', ...bunfig.define },
    plugins: [reactValues(), staticCssUrls()],
    throw: false,
  };
}

/** Compiles one executable. */
export async function compileExecutable(args: CompileArguments): Promise<Bun.BuildOutput> {
  return Bun.build({
    ...(await bundleConfig(args)),
    bytecode: args.bytecode,
    splitting: args.splitting === true,
    compile: { target: args.target as Bun.Build.CompileTarget, outfile: args.outfile },
  });
}

if (import.meta.main) {
  try {
    const result = await compileExecutable(parseCompileArguments(process.argv.slice(2)));
    for (const log of result.logs) process.stderr.write(`${String(log)}\n`);
    process.exit(result.success ? 0 : 1);
  } catch (error) {
    process.stderr.write(`${error instanceof Error ? error.message : String(error)}\n`);
    process.exit(1);
  }
}
