/**
 * The bundled serve entry of a packaged workload: `.gen/src/serve.bundled.ts`
 * and the two modules beside it.
 *
 * `putnami build` writes these files from Go (the TypeScript extension's
 * `build.WriteBundledServe`); `putnami-build` writes them here. Both write the
 * same bytes for the same inputs: a corpus both test suites read
 * (`test/fixtures/bundled-serve-parity.json`) holds them to it.
 */
import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { dirname, isAbsolute, join, normalize, relative, sep } from 'node:path';
import { readConfigDefinitionPaths } from './config-definitions';

/** The packages the bundled serve entry imports. */
const APPLICATION = '@putnami/application';
const RUNTIME = '@putnami/runtime';

/** The modules the entry imports from its own directory. */
export const BUNDLED_SERVE_ENTRY = '.gen/src/serve.bundled.ts';
const CONFIG_FILE = 'serve.bundled.config.ts';
const LOADERS_FILE = 'serve.bundled.loaders.ts';

/**
 * The variable the start check of a compile sets on the executable: the start
 * guard exits with status 0 once the modules its start path imports have evaluated, before the
 * application prepares, migrates or listens.
 */
export const START_CHECK_VARIABLE = 'PUTNAMI_START_CHECK';

/** The serve entry a project writes by convention. */
const DEFAULT_SERVE_ENTRY = 'src/serve.ts';

/**
 * The environments whose `conf/.env.<env>.yaml` is a machine-local override,
 * which may hold credentials: never embedded.
 */
const MACHINE_LOCAL_ENVS = ['local', 'prod'];

const MODULE_EXTENSIONS = ['.ts', '.tsx', '.js', '.jsx', '.mts', '.cts', '.mjs', '.cjs'];

/** The extensions an import specifier drops, each once and in this order, as the Go writer drops them. */
const STRIPPED_EXTENSIONS = ['.tsx', '.ts', '.jsx', '.js', '.mts', '.cts', '.mjs', '.cjs'];

/** A generated server module the entry registers: its loader key and its absolute path. */
export interface BundledLoader {
  key: string;
  path: string;
}

/** What the bundled serve entry activates. */
export interface BundledActivation {
  /** The generated server modules, by loader key. */
  loaders: readonly BundledLoader[];
  /** The config definition paths the start guard asserts registered. */
  configPaths: readonly string[];
}

interface PackageJson {
  main?: unknown;
  exports?: unknown;
}

function readPackageJson(projectRoot: string): PackageJson | undefined {
  try {
    const parsed: unknown = JSON.parse(readFileSync(join(projectRoot, 'package.json'), 'utf8'));
    return parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed)
      ? (parsed as PackageJson)
      : undefined;
  } catch {
    return undefined;
  }
}

/** The path package.json's `exports` names for key: a string, or the default, bun or node condition. */
function resolveExportPath(exports: unknown, key: string): string {
  if (exports === null || typeof exports !== 'object' || Array.isArray(exports)) return '';
  const value = (exports as Record<string, unknown>)[key];
  if (typeof value === 'string') return value;
  if (value === null || typeof value !== 'object' || Array.isArray(value)) return '';
  const conditions = value as Record<string, unknown>;
  // Every condition must be a string, as for the Go reader.
  if (!Object.values(conditions).every((v) => typeof v === 'string')) return '';
  for (const condition of ['default', 'bun', 'node']) {
    if (condition in conditions) return conditions[condition] as string;
  }
  return '';
}

/** rel, cleaned, when it names an existing file inside the project and outside `.gen`; else ''. */
function projectFile(projectRoot: string, rel: string): string {
  if (rel === '' || isAbsolute(rel)) return '';
  const clean = normalize(rel).replace(/[\\/]+$/, '');
  if (clean === '.' || clean === '' || clean === '..' || clean.startsWith(`..${sep}`)) return '';
  if (clean === '.gen' || clean.startsWith(`.gen${sep}`)) return '';
  try {
    if (statSync(join(projectRoot, clean)).isDirectory()) return '';
  } catch {
    return '';
  }
  return clean.split(sep).join('/');
}

/**
 * The project's own serve entry, project-relative: the TypeScript file under
 * `src/` that package.json's `./serve` export names, else `src/serve.ts` when
 * it exists, else ''.
 */
export function projectServeEntry(projectRoot: string): string {
  const pkg = readPackageJson(projectRoot);
  if (pkg) {
    const exported = projectFile(projectRoot, resolveExportPath(pkg.exports, './serve'));
    if (exported.startsWith('src/') && (exported.endsWith('.ts') || exported.endsWith('.tsx'))) return exported;
  }
  return projectFile(projectRoot, DEFAULT_SERVE_ENTRY);
}

/**
 * The project's conf/ files a compiled entry embeds, by environment ('' for
 * the base file): `conf/.env.yaml` and each `conf/.env.<env>.yaml` but the
 * machine-local ones. Secrets files are never embedded.
 */
export function embeddedConfigFiles(projectRoot: string): Map<string, string> {
  const confDir = join(projectRoot, 'conf');
  const files = new Map<string, string>();
  if (!existsSync(confDir)) return files;
  for (const entry of readdirSync(confDir, { withFileTypes: true })) {
    const name = entry.name;
    if (entry.isDirectory() || !name.startsWith('.env.') || !name.endsWith('.yaml')) continue;
    let env = name.slice('.env.'.length, -'.yaml'.length);
    if (name === '.env.yaml') env = '';
    else if (env === '' || MACHINE_LOCAL_ENVS.includes(env)) continue;
    files.set(env, join(confDir, name));
  }
  return files;
}

/** Compare by UTF-8 bytes, as Go's sort.Strings does. */
function byteCompare(a: string, b: string): number {
  const x = Buffer.from(a, 'utf8');
  const y = Buffer.from(b, 'utf8');
  return Buffer.compare(x, y);
}

/** The JSON escape of a code point Go's encoding/json writes escaped, or undefined when it writes it as is. */
function jsonEscape(cp: number): string | undefined {
  switch (cp) {
    case 0x22:
      return '\\"';
    case 0x5c:
      return '\\\\';
    case 0x08:
      return '\\b';
    case 0x0c:
      return '\\f';
    case 0x0a:
      return '\\n';
    case 0x0d:
      return '\\r';
    case 0x09:
      return '\\t';
  }
  // Control characters, the HTML-sensitive <, > and &, and the JavaScript line separators.
  if (cp < 0x20 || cp === 0x3c || cp === 0x3e || cp === 0x26 || cp === 0x20_28 || cp === 0x20_29) {
    return `\\u${cp.toString(16).padStart(4, '0')}`;
  }
  return undefined;
}

/**
 * Decode UTF-8 as Go does: each byte that starts no valid sequence decodes to
 * undefined, one byte at a time (utf8.DecodeRune's RuneError of width 1).
 */
function* decodeUtf8(bytes: Uint8Array): Generator<number | undefined> {
  let i = 0;
  while (i < bytes.length) {
    const b0 = bytes[i];
    let cp = -1;
    let size = 1;
    if (b0 < 0x80) {
      cp = b0;
    } else if (b0 >= 0xc2 && b0 <= 0xdf && i + 1 < bytes.length && (bytes[i + 1] & 0xc0) === 0x80) {
      cp = ((b0 & 0x1f) << 6) | (bytes[i + 1] & 0x3f);
      size = 2;
    } else if (b0 >= 0xe0 && b0 <= 0xef && i + 2 < bytes.length) {
      const b1 = bytes[i + 1];
      const b2 = bytes[i + 2];
      const lo = b0 === 0xe0 ? 0xa0 : 0x80;
      const hi = b0 === 0xed ? 0x9f : 0xbf;
      if (b1 >= lo && b1 <= hi && (b2 & 0xc0) === 0x80) {
        cp = ((b0 & 0x0f) << 12) | ((b1 & 0x3f) << 6) | (b2 & 0x3f);
        size = 3;
      }
    } else if (b0 >= 0xf0 && b0 <= 0xf4 && i + 3 < bytes.length) {
      const [b1, b2, b3] = [bytes[i + 1], bytes[i + 2], bytes[i + 3]];
      const lo = b0 === 0xf0 ? 0x90 : 0x80;
      const hi = b0 === 0xf4 ? 0x8f : 0xbf;
      if (b1 >= lo && b1 <= hi && (b2 & 0xc0) === 0x80 && (b3 & 0xc0) === 0x80) {
        cp = ((b0 & 0x07) << 18) | ((b1 & 0x3f) << 12) | ((b2 & 0x3f) << 6) | (b3 & 0x3f);
        size = 4;
      }
    }
    yield cp === -1 ? undefined : cp;
    i += size;
  }
}

/** A JSON string literal of these UTF-8 bytes, as Go's encoding/json writes it. */
function goJsonBytes(bytes: Uint8Array): string {
  let out = '"';
  for (const cp of decodeUtf8(bytes)) {
    if (cp === undefined) out += '\\ufffd';
    else out += jsonEscape(cp) ?? String.fromCodePoint(cp);
  }
  return `${out}"`;
}

/** A JSON string literal of value, as Go's encoding/json writes it. */
function goJsonString(value: string): string {
  return goJsonBytes(Buffer.from(value, 'utf8'));
}

/**
 * A JavaScript string literal in ASCII alone, as the Go writer's
 * quoteSpecifier writes it: printable ASCII as is, and every other code point
 * escaped with an escape JavaScript reads (\xHH, \uHHHH, a surrogate pair
 * beyond the BMP). It depends on no Unicode table, so Bun and Go write the
 * same bytes whatever Unicode version each knows.
 */
function quote(value: string): string {
  const escapes: Record<number, string> = {
    34: '\\"',
    92: '\\\\',
    8: '\\b',
    12: '\\f',
    10: '\\n',
    13: '\\r',
    9: '\\t',
    11: '\\v',
  };
  const hex4 = (n: number): string => `\\u${n.toString(16).padStart(4, '0')}`;
  let out = '"';
  for (const char of value) {
    let cp = char.codePointAt(0) as number;
    // A lone surrogate is no code point Go can hold: it reads U+FFFD.
    if (cp >= 0xd8_00 && cp <= 0xdf_ff) cp = 0xff_fd;
    const escaped = escapes[cp];
    if (escaped !== undefined) out += escaped;
    else if (cp >= 0x20 && cp < 0x7f) out += char;
    else if (cp < 0x80) out += `\\x${cp.toString(16).padStart(2, '0')}`;
    else if (cp < 0x1_00_00) out += hex4(cp);
    else out += hex4(0xd8_00 + ((cp - 0x1_00_00) >> 10)) + hex4(0xdc_00 + ((cp - 0x1_00_00) & 0x3_ff));
  }
  return `${out}"`;
}

function embeddedConfigModule(projectRoot: string): string {
  const files = embeddedConfigFiles(projectRoot);
  const envs = [...files.keys()].sort(byteCompare);
  const lines = [
    `import { registerEmbeddedConfig } from '${RUNTIME}';`,
    '',
    "// The project's conf/ files, embedded so the executable resolves its base and",
    '// environment config wherever it runs.',
    'registerEmbeddedConfig({',
  ];
  const envLines: string[] = [];
  for (const env of envs) {
    const text = goJsonBytes(readFileSync(files.get(env) as string));
    if (env === '') lines.push(`  base: ${text},`);
    else envLines.push(`    ${goJsonString(env)}: ${text},`);
  }
  if (envLines.length > 0) lines.push('  envs: {', ...envLines, '  },');
  lines.push('});', '');
  return lines.join('\n');
}

/** A relative import specifier with no module extension, as the Go writer spells it. */
function importPath(from: string, to: string): string {
  let p = relative(from, to).replaceAll('\\', '/');
  for (const ext of STRIPPED_EXTENSIONS) if (p.endsWith(ext)) p = p.slice(0, -ext.length);
  return p.startsWith('./') || p.startsWith('../') ? p : `./${p}`;
}

/** The app entrypoint: package.json's `main`, else `src/main.ts`. */
export function appEntrypoint(projectRoot: string): string {
  const main = readPackageJson(projectRoot)?.main;
  return typeof main === 'string' && main !== '' ? main : 'src/main.ts';
}

/**
 * Write the bundled serve entry and its two modules for the project's app
 * entrypoint, and answer the entry's path, or undefined when the project has
 * no app entrypoint.
 */
export function writeBundledServe(projectRoot: string, activation: BundledActivation): string | undefined {
  const appEntryPath = join(projectRoot, appEntrypoint(projectRoot));
  if (!existsSync(appEntryPath)) return undefined;

  const targetPath = join(projectRoot, BUNDLED_SERVE_ENTRY);
  const targetDir = dirname(targetPath);
  mkdirSync(targetDir, { recursive: true });

  const loaders = activation.loaders
    .map((loader) => ({ key: loader.key, importPath: importPath(targetDir, loader.path) }))
    .sort((a, b) => byteCompare(a.key, b.key));
  const configPaths = [...activation.configPaths].sort(byteCompare);

  writeFileSync(join(targetDir, CONFIG_FILE), embeddedConfigModule(projectRoot));

  // The loader module registers the generated server modules and the start
  // guard, in a module of its own so they are registered before the
  // project's serve entry starts the application.
  const loaderLines = [
    `import { registerBundledStartGuard, registerModuleLoader } from '${APPLICATION}';`,
    `import { assertRegisteredConfigDefinitions } from '${RUNTIME}';`,
    ...loaders.map((loader, i) => `import * as loaderModule${i} from ${quote(loader.importPath)};`),
    '',
    '// Activate the generated server modules declared by capabilities.json.',
    ...loaders.map(
      (loader, i) => `registerModuleLoader(${quote(loader.key)}, () => Promise.resolve(loaderModule${i}));`,
    ),
    '',
    'registerBundledStartGuard((workload) => {',
    '  workload.registerContributedConfigs();',
    `  assertRegisteredConfigDefinitions([${configPaths.map(goJsonString).join(',')}]);`,
    // The compile's start check stops here: the start path has evaluated, nothing has listened.
    '  // `putnami build --compile` starts the executable once: its start path has evaluated.',
    `  if (process.env['${START_CHECK_VARIABLE}'] === '1') process.exit(0);`,
    '});',
    '',
  ];
  writeFileSync(join(targetDir, LOADERS_FILE), loaderLines.join('\n'));

  const serveEntry = projectServeEntry(projectRoot);
  const modules = ['embeddedConfig'];
  const lines = [`import * as embeddedConfig from ${quote(`./${CONFIG_FILE.replace(/\.ts$/, '')}`)};`];
  lines.push(
    serveEntry !== ''
      ? `import { reportPendingBundledStartGuard } from '${APPLICATION}';`
      : `import { bootstrapServe, reportPendingBundledStartGuard } from '${APPLICATION}';`,
    '// The app entrypoint evaluates first so its static activation (src/activate.ts)',
    '// registers config sources before any generated module reads config.',
  );
  const appImport = importPath(targetDir, appEntryPath);
  if (serveEntry !== '') {
    lines.push(`import * as appEntry from ${quote(appImport)};`);
    modules.push('appEntry');
  } else {
    lines.push(`import { app } from ${quote(appImport)};`);
  }
  lines.push(`import * as loaders from ${quote(`./${LOADERS_FILE.replace(/\.ts$/, '')}`)};`);
  modules.push('loaders');
  if (serveEntry !== '') {
    lines.push(
      "// The project's serve entry starts the application, as under `putnami serve`.",
      `import * as serveEntry from ${quote(importPath(targetDir, join(projectRoot, serveEntry)))};`,
    );
    modules.push('serveEntry');
  }
  lines.push(
    '',
    '// Using each module keeps it in a package marked "sideEffects": false.',
    `export const bundledModules = [${modules.join(', ')}];`,
  );
  if (serveEntry === '') lines.push('await bootstrapServe(app);');
  lines.push('reportPendingBundledStartGuard();', '');
  writeFileSync(targetPath, lines.join('\n'));
  return targetPath;
}

/** Whether a generate export names a generated server module the entry registers. */
export function isImportableServerLoader(name: string, path: string): boolean {
  if (!name.endsWith('-loader') || name.endsWith('client-loader')) return false;
  const dot = path.lastIndexOf('.');
  return dot !== -1 && MODULE_EXTENSIONS.includes(path.slice(dot).toLowerCase());
}

/**
 * The activation of a build without the CLI: the generated server modules the
 * generate step exported, and the config definitions it wrote in place of the
 * capability manifest, which `@putnami/application` publishes only from the
 * CLI's build stamp: `.gen/config-definitions.json`.
 */
export function activationFromGenerate(
  projectRoot: string,
  exports: Readonly<Record<string, string>>,
): BundledActivation {
  const loaders = Object.entries(exports)
    .filter(([name, path]) => isImportableServerLoader(name, path))
    .map(([key, path]) => ({ key, path: isAbsolute(path) ? path : join(projectRoot, path) }));
  return { loaders, configPaths: readConfigDefinitionPaths(projectRoot) };
}
