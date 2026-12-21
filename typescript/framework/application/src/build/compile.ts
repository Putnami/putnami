/**
 * Compile the bundled serve entry into one executable with `bun-compile.ts`,
 * with the arguments and environment `putnami build --compile` uses (the
 * TypeScript extension's `build.RunCompile`, which runs a byte-identical copy
 * of `bun-compile.ts`).
 */
import { existsSync, mkdirSync, mkdtempSync, rmSync, statSync } from 'node:fs';
import { arch, platform } from 'node:os';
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
