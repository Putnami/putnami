import { existsSync, readFileSync, statSync } from 'node:fs';
import { dirname, join } from 'node:path';
import type { BunPlugin } from 'bun';

/**
 * The Node.js builtins Bun's browser build replaces with a polyfill, by the
 * bare name a module imports. Bun's own `builtinModules` also names packages
 * it ships, such as `ws` or `undici`, which are no polyfilled builtin: an
 * installed package of that name already resolves as a package.
 */
const POLYFILLED_BUILTINS = [
  'assert',
  'buffer',
  'console',
  'constants',
  'crypto',
  'domain',
  'events',
  'http',
  'https',
  'net',
  'os',
  'path',
  'process',
  'punycode',
  'querystring',
  'stream',
  'string_decoder',
  'sys',
  'timers',
  'tty',
  'url',
  'util',
  'zlib',
];

/** The folder of the installed package `name` nearest `fromDir`, or undefined. */
export function installedPackageDir(name: string, fromDir: string): string | undefined {
  for (let dir = fromDir; ; dir = dirname(dir)) {
    const candidate = join(dir, 'node_modules', name);
    if (existsSync(join(candidate, 'package.json'))) return candidate;
    if (dirname(dir) === dir) return undefined;
  }
}

function isFile(path: string): boolean {
  try {
    return statSync(path).isFile();
  } catch {
    return false;
  }
}

type ExportTarget = string | { [condition: string]: ExportTarget } | null | undefined;

/** The file an `exports` target names for a browser build under `conditions`, or undefined. */
function exportTarget(target: ExportTarget, conditions: readonly string[]): string | undefined {
  if (typeof target === 'string') return target;
  if (!target || typeof target !== 'object' || Array.isArray(target)) return undefined;
  for (const condition of conditions) {
    const file = exportTarget(target[condition], conditions);
    if (file) return file;
  }
  return undefined;
}

/**
 * The browser entry of the package in `dir` for an import, or for a
 * `require()` when `required`: its `exports` root under the `browser`
 * condition, then `import` and `module` for an import or `require` for a
 * `require()`, then `default`; then its `browser` field; then `module` for an
 * import; then `main`, then `index.js`. A `require()` gets the CommonJS entry
 * Bun gives it, whose default export holds every name. Undefined when the file
 * it names does not exist, as in a placeholder package with no entry.
 */
export function browserEntry(dir: string, required = false): string | undefined {
  let manifest: {
    exports?: ExportTarget | Record<string, ExportTarget>;
    browser?: unknown;
    module?: unknown;
    main?: unknown;
  };
  try {
    manifest = JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8'));
  } catch {
    return undefined;
  }
  const exportsField = manifest.exports as ExportTarget | Record<string, ExportTarget>;
  const root =
    exportsField && typeof exportsField === 'object' && !Array.isArray(exportsField) && '.' in exportsField
      ? (exportsField as Record<string, ExportTarget>)['.']
      : (exportsField as ExportTarget);
  const conditions = required ? ['browser', 'require', 'default'] : ['browser', 'import', 'module', 'default'];
  const candidates = [
    exportTarget(root, conditions),
    typeof manifest.browser === 'string' ? manifest.browser : undefined,
    !required && typeof manifest.module === 'string' ? manifest.module : undefined,
    typeof manifest.main === 'string' ? manifest.main : undefined,
    'index.js',
  ];
  for (const candidate of candidates) {
    if (!candidate) continue;
    for (const file of [candidate, `${candidate}.js`, join(candidate, 'index.js')]) {
      const path = join(dir, file);
      if (isFile(path)) return path;
    }
  }
  return undefined;
}

/** Escapes a package name for a regular expression. */
const escapeRegExp = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/**
 * Resolves a bare specifier that names a Node.js builtin Bun polyfills, such
 * as `punycode`, to the browser entry of the installed npm package of that
 * name, when the project, or a folder above it, installs one. The browser
 * build otherwise takes Bun's polyfill of the builtin, which lacks the
 * package's exports, and fails on an import the package answers. A
 * `node:`-prefixed specifier still names the builtin, a package with no entry
 * leaves the polyfill in place, and a builtin no package shadows never reaches
 * the plugin, so the build reports its server-only imports as before.
 * Undefined when the project installs no such package.
 */
export function installedOverBuiltinPlugin(projectRoot: string): BunPlugin | undefined {
  const shadowed = POLYFILLED_BUILTINS.filter((name) => installedPackageDir(name, projectRoot) !== undefined);
  if (shadowed.length === 0) return undefined;
  const filter = new RegExp(`^(?:${shadowed.map(escapeRegExp).join('|')})$`);
  return {
    name: 'putnami-installed-over-builtin',
    setup(build) {
      build.onResolve({ filter }, (args) => {
        const fromDir = args.importer ? dirname(args.importer) : projectRoot;
        const dir = installedPackageDir(args.path, fromDir) ?? installedPackageDir(args.path, projectRoot);
        const required = args.kind === 'require-call' || args.kind === 'require-resolve';
        const entry = dir ? browserEntry(dir, required) : undefined;
        return entry ? { path: entry } : undefined;
      });
    },
  };
}
