/**
 * Compile the bundled serve entry into one executable with `bun-compile.ts`,
 * with the arguments and environment `putnami build --compile` uses (the
 * TypeScript extension's `build.RunCompile`, which runs a byte-identical copy
 * of `bun-compile.ts`).
 */
import { existsSync, mkdirSync, mkdtempSync, rmSync, statSync } from 'node:fs';
import { arch, platform, tmpdir } from 'node:os';
import { basename, extname, isAbsolute, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

/** The script that compiles one executable: `bun build --compile` with the reactValues plugin. */
export const COMPILE_SCRIPT = fileURLToPath(new URL('./bun-compile.ts', import.meta.url));

/** The earliest Bun release that writes byte-identical `--bytecode` output. */
const REPRODUCIBLE_BYTECODE_BUN: readonly [number, number, number] = [1, 4, 5];

/** How long one compile may run, as under `putnami build`. */
const COMPILE_TIMEOUT_MS = 5 * 60_000;

/** How long the Bun version probe may run. */
const VERSION_TIMEOUT_MS = 30_000;

/** The image platform assumed when none is named. */
export const DEFAULT_IMAGE_PLATFORM = 'linux/amd64';

/** Bun's spelling of a Docker or Node architecture name. */
function bunArch(name: string): string {
  switch (name) {
    case 'amd64':
    case 'x86_64':
      return 'x64';
    case 'aarch64':
      return 'arm64';
    default:
      return name;
  }
}

/** The bun compile target of this machine, such as `bun-linux-x64`. */
export function hostCompileTarget(): string {
  const os = platform() === 'win32' ? 'windows' : platform();
  return `bun-${os}-${bunArch(arch())}`;
}

/** The bun compile target an image of a Docker platform (`linux/amd64`) runs: `bun-linux-x64`. */
export function imageCompileTarget(dockerPlatform: string = DEFAULT_IMAGE_PLATFORM): string {
  const [os, cpu, ...rest] = dockerPlatform.split('/');
  if (!os || !cpu || rest.length > 0) {
    throw new Error(
      `invalid platform format ${JSON.stringify(dockerPlatform)}: expected an "os/arch" pair (e.g. ${DEFAULT_IMAGE_PLATFORM})`,
    );
  }
  return `bun-${os}-${bunArch(cpu)}`;
}

/** The file name suffix of a compiled target: `-linux-x64`, `-windows-x64.exe`. */
export function targetSuffix(target: string): string {
  const suffix = target.replace('bun-', '-');
  return target.startsWith('bun-windows-') ? `${suffix}.exe` : suffix;
}

/** The executable a compile of entrypoint for target writes into outdir. */
export function compileOutputFile(outdir: string, entrypoint: string, target: string): string {
  const name = basename(entrypoint);
  return join(outdir, name.slice(0, name.length - extname(name).length) + targetSuffix(target));
}

/** Whether the Bun at bunVersion (`1.4.5`) writes reproducible bytecode. */
export function compilesReproducibleBytecode(bunVersion: string): boolean {
  const parts = bunVersion.trim().split('.', 3);
  if (parts.length !== 3) throw new Error(`unreadable Bun version ${JSON.stringify(bunVersion)}`);
  const numbers = parts.map((part) => Number.parseInt(part, 10));
  if (numbers.some((n) => !Number.isInteger(n) || n < 0)) {
    throw new Error(`unreadable Bun version ${JSON.stringify(bunVersion)}`);
  }
  for (let i = 0; i < 3; i++) {
    if (numbers[i] !== REPRODUCIBLE_BYTECODE_BUN[i]) return numbers[i] > REPRODUCIBLE_BYTECODE_BUN[i];
  }
  return true;
}

/**
 * The bun arguments of a compile: `script`, a copy of `bun-compile.ts`, writes
 * what `bun build --compile --env=disable` writes, with the reactValues
 * plugin. `--env=disable` keeps every `process.env` read, NODE_ENV included,
 * a run-time read; with bytecode the executable starts without parsing its
 * bundle. `--no-install` keeps the script from installing a package.
 * `--splitting` splits the code, on the project's request (see bun-compile.ts).
 */
export function compileArgs(
  script: string,
  config: string | undefined,
  entrypoint: string,
  outputFile: string,
  target: string,
  bytecode: boolean,
  splitting = false,
): string[] {
  const args = ['--no-install', script, entrypoint, '--outfile', outputFile, '--target', target];
  if (bytecode) args.push('--bytecode');
  if (splitting) args.push('--splitting');
  if (config) args.push(`--config=${config}`);
  return args;
}

/**
 * The environment of the compile. It is a production build whatever the shell
 * exports: the compile picks its JSX runtime from the builder's NODE_ENV even
 * with `--env=disable`, and anything but `production` emits jsxDEV calls an
 * image, which runs with NODE_ENV=production, cannot resolve.
 */
export function compileEnv(base: NodeJS.ProcessEnv = process.env): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(base)) if (value !== undefined) env[key] = value;
  env['NODE_ENV'] = 'production';
  return env;
}

export interface CompileOptions {
  projectRoot: string;
  /** The entry to compile, project-relative or absolute. */
  entrypoint: string;
  outdir: string;
  target: string;
  /** The Bun executable. Default: the one running this process. */
  bun?: string;
  /** Split the executable's code, as `bun build --splitting` does (see bun-compile.ts). Default: false. */
  splitting?: boolean;
}

/**
 * Compile one executable and answer its path. Bun runs from a directory of its
 * own under outdir, never from the project, so its temporary files never land
 * in the source tree; the project's bunfig.toml is passed with --config, and
 * the script applies its build keys.
 */
export async function compile(options: CompileOptions): Promise<string> {
  const bun = options.bun ?? process.execPath;
  const outdir = resolve(options.outdir);
  mkdirSync(outdir, { recursive: true });
  const workDir = mkdtempSync(join(outdir, '.bun-compile-'));
  try {
    const entry = isAbsolute(options.entrypoint) ? options.entrypoint : join(options.projectRoot, options.entrypoint);
    const bunfig = join(options.projectRoot, 'bunfig.toml');
    const config = existsSync(bunfig) && !statSync(bunfig).isDirectory() ? bunfig : undefined;
    const version = Bun.spawnSync([bun, '--version'], { cwd: workDir, env: compileEnv(), timeout: VERSION_TIMEOUT_MS });
    if (version.exitCode !== 0) {
      const detail = version.exitedDueToTimeout
        ? `timed out after ${VERSION_TIMEOUT_MS}ms`
        : version.stderr.toString().trim();
      throw new Error(`read the version of ${bun}: ${detail}`);
    }
    const bytecode = compilesReproducibleBytecode(version.stdout.toString());
    const outputFile = compileOutputFile(outdir, options.entrypoint, options.target);
    const proc = Bun.spawn(
      [bun, ...compileArgs(COMPILE_SCRIPT, config, entry, outputFile, options.target, bytecode, options.splitting)],
      {
        cwd: workDir,
        env: compileEnv(),
        stdout: 'ignore',
        stderr: 'pipe',
        timeout: COMPILE_TIMEOUT_MS,
      },
    );
    const [exitCode, stderr] = await Promise.all([proc.exited, new Response(proc.stderr).text()]);
    if (proc.signalCode !== null && exitCode !== 0) {
      throw new Error(
        `Compile failed for ${options.entrypoint} [${options.target}]: ended by ${proc.signalCode}, timeout ${COMPILE_TIMEOUT_MS}ms`,
      );
    }
    if (exitCode !== 0) {
      throw new Error(
        `Compile failed for ${options.entrypoint} [${options.target}]${stderr.trim() ? `:\n${stderr.trim()}` : ''}`,
      );
    }
    return outputFile;
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
}

/** How long one start check may run: an executable still running then has not crashed. */
const START_CHECK_TIMEOUT_MS = 30_000;

/** How many of the executable's last output lines a failed start check reports. */
const START_CHECK_OUTPUT_LINES = 40;

/** The published page on the start check and compileSplitting. */
export const START_CHECK_DOCS =
  'https://putnami.dev/docs/frameworks/typescript/extension/build-test-lint#the-start-check';

/** The errors of a module evaluated before what it imports, as Bun's bundle evaluates a package reached two ways. */
const OUT_OF_ORDER_EVALUATION =
  /is not a constructor|is not a function|before initialization|undefined is not an object/;

/**
 * Start the executable of the bundled serve entry once, as `putnami build
 * --compile` does: with `variable` set, from an empty directory. Its start
 * guard exits with status 0 once the modules its start path imports have
 * evaluated, before the application listens. An executable that exits with a
 * failure first throws an error that holds its last output lines, names
 * compileSplitting when they read as a module evaluated out of order, and
 * names compileStartCheck to skip the check. It answers a warning when the
 * executable does not start at all, or still runs after the timeout.
 */
export async function checkCompiledStart(executable: string, variable: string): Promise<string | undefined> {
  const cwd = mkdtempSync(join(tmpdir(), 'putnami-start-check-'));
  const name = basename(executable);
  try {
    let proc: Bun.Subprocess<'ignore', 'pipe', 'pipe'>;
    try {
      proc = Bun.spawn([executable], { cwd, env: { ...process.env, [variable]: '1' }, stdout: 'pipe', stderr: 'pipe' });
    } catch (error) {
      return `the start check of ${name} was skipped: this machine cannot run it (${(error as Error).message})`;
    }
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      proc.kill();
    }, START_CHECK_TIMEOUT_MS);
    const [exitCode, stdout, stderr] = await Promise.all([
      proc.exited,
      new Response(proc.stdout).text(),
      new Response(proc.stderr).text(),
    ]).finally(() => clearTimeout(timer));
    if (timedOut) {
      return `the start check of ${name} passed on its ${START_CHECK_TIMEOUT_MS / 1000}s timeout: the executable did not reach its start guard, so no Application of @putnami/application started`;
    }
    if (exitCode === 0) return undefined;
    const output = `${stdout}${stderr}`;
    const lines = output.trimEnd().split('\n').slice(-START_CHECK_OUTPUT_LINES);
    const cause = OUT_OF_ORDER_EVALUATION.test(output)
      ? 'If `putnami serve` runs the same code, the bundle of a Bun older than 1.5.0 may evaluate a package before it is initialized: ' +
        'one module imports it through a subpath, such as zod/v4, and a module loaded through import() through its root. ' +
        "Set compileSplitting in the project's putnami.json, or load that package with import() on first use. "
      : 'A module the start path imports may read a variable the build does not set: read it when a request runs. ';
    throw new Error(
      `the compiled executable ${name} exited with status ${exitCode ?? proc.signalCode} at start, before its application started:\n` +
        `  ${lines.join('\n  ')}\n${cause}Set compileStartCheck to false to skip this check; see ${START_CHECK_DOCS}`,
    );
  } finally {
    rmSync(cwd, { recursive: true, force: true });
  }
}
