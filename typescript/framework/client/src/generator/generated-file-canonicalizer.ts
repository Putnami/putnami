import { spawnSync } from 'node:child_process';
import { accessSync, constants, existsSync, realpathSync } from 'node:fs';
import { createRequire } from 'node:module';
import { dirname, relative, resolve } from 'node:path';
import { joinPath } from '@putnami/utils';
import type { GeneratedFile } from './ts/ts-generator';

const clientRequire = createRequire(import.meta.url);
const BIOME_PACKAGE = '@biomejs/biome';
const BIOME_PHASE_TIMEOUT_MS = 30_000;
const MIN_OUTPUT_BUFFER_BYTES = 1024 * 1024;
type ProcessEnvironment = Record<string, string | undefined> & {
  RAYON_NUM_THREADS?: string;
  PUTNAMI_CPU_BUDGET?: string;
};

export type GeneratedFileCanonicalizationErrorCode =
  | 'clientgen_formatter_unavailable'
  | 'clientgen_format_config_missing'
  | 'clientgen_format_failed';

/** A formatter failure whose message is safe for the standalone CLI to print. */
export class GeneratedFileCanonicalizationError extends Error {
  constructor(
    readonly code: GeneratedFileCanonicalizationErrorCode,
    detail: string,
  ) {
    super(`${code}: ${detail}`);
    this.name = 'GeneratedFileCanonicalizationError';
  }
}

/**
 * Apply the writer phases of `putnami lint --unsafe-fixes` to generated files
 * before callers expose any bytes on disk. The stdin path is each file's final
 * path, so Biome evaluates overrides and EditorConfig against its real identity.
 *
 * Unlike a default `putnami lint`, which writes only Biome's safe fixes, this
 * also applies the unsafe ones: the emitted bytes must already satisfy the
 * consumer's rules, including those whose only fix is unsafe (an `Array<T>`
 * under useConsistentArrayType), since nobody edits generated code by hand.
 * A safe-only lint then leaves them unchanged, and so does a lint that asks
 * for the unsafe fixes.
 */
export function canonicalizeGeneratedFiles(
  projectRoot: string,
  outputDir: string,
  files: readonly GeneratedFile[],
): GeneratedFile[] {
  const resolvedProjectRoot = resolve(projectRoot);
  const canonicalProjectRoot = realpathSync(resolvedProjectRoot);
  const canonicalOutputDir = resolve(canonicalProjectRoot, relative(resolvedProjectRoot, resolve(outputDir)));
  const configPath = resolveBiomeConfig(canonicalProjectRoot);
  const biome = biomeCommand(resolveBiomeCli(canonicalProjectRoot));

  return files.map((file) => {
    const finalPath = resolve(canonicalOutputDir, file.path);
    const configRoot = dirname(configPath);
    const stdinPath = relative(configRoot, finalPath).replaceAll('\\', '/');
    const formatted = runBiome(biome, configPath, configRoot, file.path, stdinPath, file.content, 'format', [
      '--write',
    ]);
    const linted = runBiome(biome, configPath, configRoot, file.path, stdinPath, formatted, 'lint', [
      '--write',
      '--unsafe',
    ]);
    return { path: file.path, content: linted };
  });
}

/**
 * Resolve the provider's Biome package first, searching up through its
 * workspace, then the one installed where @putnami/client is. @putnami/client
 * declares no Biome dependency: the workspace's lint already installs it.
 */
export function resolveBiomeCli(projectRoot: string): string {
  const projectRequire = createRequire(resolve(projectRoot, 'package.json'));
  const projectBiome = resolveInstalledBiomeCli(projectRequire);
  if (projectBiome) return projectBiome;

  const clientBiome = resolveInstalledBiomeCli(clientRequire);
  if (clientBiome) return clientBiome;

  throw new GeneratedFileCanonicalizationError(
    'clientgen_formatter_unavailable',
    '@biomejs/biome is not installed for the provider or its workspace; add it as a devDependency and run `putnami deps install`',
  );
}

/** Discover only packages already present on disk, so Bun cannot auto-install a missing provider dependency. */
function resolveInstalledBiomeCli(requireFrom: ReturnType<typeof createRequire>): string | undefined {
  for (const searchPath of requireFrom.resolve.paths(BIOME_PACKAGE) ?? []) {
    const packageRoot = resolve(searchPath, BIOME_PACKAGE);
    const packageJson = resolve(packageRoot, 'package.json');
    const biomeCli = resolve(packageRoot, 'bin/biome');
    if (!existsSync(packageJson) || !existsSync(biomeCli)) continue;
    try {
      return createRequire(packageJson).resolve('./bin/biome');
    } catch {
      // An incomplete installation is not a usable candidate; continue through the normal search order.
    }
  }
  return undefined;
}

/**
 * The native binary of each platform, as Biome's own launcher (`bin/biome`)
 * names it. The launcher is a Node script that detects the C library, then
 * spawns this binary: running the binary directly spares, per call, the runtime
 * that runs the launcher and the shell and `ldd` it starts, three processes, with
 * the same arguments and input, so the same bytes.
 */
const BIOME_NATIVE_BINARIES: Readonly<Record<string, Readonly<Record<string, string>>>> = {
  win32: { x64: '@biomejs/cli-win32-x64/biome.exe', arm64: '@biomejs/cli-win32-arm64/biome.exe' },
  darwin: { x64: '@biomejs/cli-darwin-x64/biome', arm64: '@biomejs/cli-darwin-arm64/biome' },
  linux: { x64: '@biomejs/cli-linux-x64/biome', arm64: '@biomejs/cli-linux-arm64/biome' },
  'linux-musl': { x64: '@biomejs/cli-linux-x64-musl/biome', arm64: '@biomejs/cli-linux-arm64-musl/biome' },
};

/**
 * The command that runs Biome: the native binary its launcher would run, when
 * that binary resolves from the launcher and is executable; otherwise the
 * launcher itself under this runtime, which decides as before. On Linux the C
 * library is told apart as the launcher does, once per process instead of once
 * per call.
 */
export function biomeCommand(
  biomeCli: string,
  platform: string = process.platform,
  arch: string = process.arch,
  musl: () => boolean | undefined = isMusl,
): string[] {
  const launcher = [process.execPath, biomeCli];
  const libc = platform === 'linux' ? musl() : false;
  // A host whose C library cannot be told leaves the choice to the launcher.
  if (libc === undefined) return launcher;
  const name = BIOME_NATIVE_BINARIES[libc ? 'linux-musl' : platform]?.[arch];
  if (!name) return launcher;
  try {
    const binary = createRequire(biomeCli).resolve(name);
    if (platform !== 'win32') accessSync(binary, constants.X_OK);
    return [binary];
  } catch {
    return launcher;
  }
}

let muslHost: boolean | null | undefined;

/**
 * Whether this Linux host runs musl, read as Biome's launcher reads it: from
 * the output of `ldd --version`, its standard output when it succeeds and its
 * error output when it fails, as musl's ldd does. Undefined when `ldd` cannot
 * run.
 */
function isMusl(): boolean | undefined {
  if (muslHost === undefined) {
    const ldd = spawnSync('ldd', ['--version'], { encoding: 'utf8' });
    const output = ldd.status === 0 ? ldd.stdout : ldd.stderr;
    // No ldd to run: undefined, and the launcher decides.
    muslHost = ldd.error ? null : typeof output === 'string' && output.includes('musl');
  }
  return muslHost ?? undefined;
}

/**
 * The environment Biome runs with: the scheduler's CPU budget applied exactly as
 * the TypeScript lint extension applies it, and without `BIOME_BINARY`, so the
 * launcher runs the Biome it ships beside.
 */
export function resolveBiomeEnvironment(inherited: ProcessEnvironment): ProcessEnvironment {
  const { BIOME_BINARY: _ignored, ...environment } = inherited;
  if (environment.RAYON_NUM_THREADS !== undefined) return environment;
  const rawBudget = environment.PUTNAMI_CPU_BUDGET;
  if (!rawBudget || !/^[+-]?\d+$/.test(rawBudget)) return environment;
  const budget = Number(rawBudget);
  if (!Number.isSafeInteger(budget) || budget <= 0) return environment;
  return { ...environment, RAYON_NUM_THREADS: String(budget) };
}

/**
 * The names of a Biome configuration file, in the order Biome itself prefers
 * them in one directory: the TypeScript lint resolves the same files.
 */
const BIOME_CONFIG_NAMES = ['biome.json', 'biome.jsonc'];

function biomeConfigIn(dir: string): string | undefined {
  return BIOME_CONFIG_NAMES.map((name) => joinPath(dir, name)).find((path) => existsSync(path));
}

function resolveBiomeConfig(projectRoot: string): string {
  const projectConfig = biomeConfigIn(projectRoot);
  if (projectConfig) return projectConfig;

  const workspaceRoot = findWorkspaceRoot(projectRoot);
  const workspaceConfig = workspaceRoot ? biomeConfigIn(workspaceRoot) : undefined;
  if (workspaceConfig) return workspaceConfig;

  throw new GeneratedFileCanonicalizationError(
    'clientgen_format_config_missing',
    'no project or workspace biome.json or biome.jsonc was found; create one or run `putnami deps install`',
  );
}

function findWorkspaceRoot(start: string): string | undefined {
  let current = resolve(start);
  while (true) {
    if (['putnami.workspace.json', '.putnamirc.json'].some((file) => existsSync(joinPath(current, file)))) {
      return current;
    }
    const parent = dirname(current);
    if (parent === current) return undefined;
    current = parent;
  }
}

function runBiome(
  biome: readonly string[],
  configPath: string,
  configRoot: string,
  relativePath: string,
  stdinPath: string,
  source: string,
  phase: 'format' | 'lint',
  writeArgs: string[],
): string {
  const sourceBytes = Buffer.byteLength(source);
  const [command, ...launcher] = biome as [string, ...string[]];
  // Biome's files.maxSize for this call is one byte over the file, so Biome skips no generated file for its size.
  const maxSize = sourceBytes + 1;
  const result = spawnSync(
    command,
    [
      ...launcher,
      phase,
      ...writeArgs,
      `--files-max-size=${maxSize}`,
      `--config-path=${configPath}`,
      `--stdin-file-path=${stdinPath}`,
    ],
    {
      cwd: configRoot,
      encoding: 'utf8',
      env: resolveBiomeEnvironment(process.env),
      input: source,
      maxBuffer: Math.max(MIN_OUTPUT_BUFFER_BYTES, sourceBytes * 2 + 65_536),
      timeout: BIOME_PHASE_TIMEOUT_MS,
    },
  );
  if (result.error || result.signal || result.status !== 0 || typeof result.stdout !== 'string') {
    const exit = result.status === null ? 'unavailable' : String(result.status);
    // Biome fails on the emitted bytes as often as on the configuration — a
    // parse error in generated source lands here too. Its own diagnostic is the
    // only thing that tells the two apart, so it is reported instead of a guess.
    throw new GeneratedFileCanonicalizationError(
      'clientgen_format_failed',
      `Biome ${phase} failed for ${relativePath} (exit ${exit}): ${biomeDiagnostic(result)}`,
    );
  }
  // An empty answer for a file with content is a failure, never a file.
  if (result.stdout.length === 0 && source.trim().length > 0) {
    throw new GeneratedFileCanonicalizationError(
      'clientgen_format_failed',
      `Biome ${phase} answered an empty file for ${relativePath} (${sourceBytes} bytes, files.maxSize ${maxSize})`,
    );
  }
  return result.stdout;
}

const BIOME_DIAGNOSTIC_MAX_CHARS = 500;

/**
 * Biome's own summary of what it refused, without the code frames it prints
 * around it.
 *
 * The summary says which of the two possible causes fired — the emitted bytes
 * or the provider's configuration — and that is the whole question a
 * `clientgen_format_failed` has to answer. The frames are dropped because they
 * quote provider source and provider configuration verbatim, and this message
 * is printed by the standalone CLI, which must not echo either.
 */
function biomeDiagnostic(result: { error?: Error; signal?: string | null; stderr?: string; stdout?: string }): string {
  if (result.error) return result.error.message;
  const summary = [result.stderr, result.stdout]
    .filter((stream): stream is string => typeof stream === 'string')
    .join('\n')
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line.startsWith('\u00d7'))
    .map((line) => line.slice(1).trim())
    .filter((line) => line.length > 0)
    .join(' ');
  if (!summary) {
    return result.signal ? `Biome was terminated by ${result.signal}` : 'Biome reported no diagnostic';
  }
  return summary.length > BIOME_DIAGNOSTIC_MAX_CHARS
    ? `${summary.slice(0, BIOME_DIAGNOSTIC_MAX_CHARS)}\u2026 (truncated)`
    : summary;
}
