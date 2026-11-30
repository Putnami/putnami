/**
 * The type check `putnami-build` runs before it compiles, with the scope and
 * the compiler options of the `build~types` step of `putnami build` (the
 * TypeScript extension's `build.RunTypes`): the project's own tsconfig, its
 * `src`, `bin` and `.gen` sources without the tests, and the same command-line
 * compiler options. Bun transpiles without checking types, so without this
 * step a type error compiles into the executable.
 *
 * The check emits nothing, so it writes none of the declarations that step
 * writes. It differs from `build~types` in these ways:
 * - A project with no tsconfig is skipped, where the extension checks its
 *   `src` and `bin` files with the compiler options alone.
 * - `--rootDir` is the filesystem root, where `build~types` passes `.`: a
 *   source outside the project that `build~types` refuses with TS6059 passes.
 * - The scratch tsconfig always sets the default `typeRoots` of the project,
 *   where the extension keeps the ones of the tsconfig chain.
 * - An inherited option or `files` list written with `${configDir}` is not
 *   re-anchored on the project.
 * - The fallback tsconfig is the one at the workspace root, where the
 *   extension reads the one in the project's parent directory.
 * - `typescript` is the nearest `node_modules/typescript` up to the
 *   filesystem root, where the extension stops at the workspace root.
 * - It runs `bun <tsc>` where the extension runs `bun x tsc`, which uses the
 *   `node` on the PATH when there is one.
 */
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, parse, resolve } from 'node:path';

/** How long the check may run, as under `putnami build`. */
const TYPE_CHECK_TIMEOUT_MS = 5 * 60_000;

/** The project files the check reads: `createTypesTsConfig` of the extension. */
const INCLUDE = ['src/**/*.ts', 'src/**/*.tsx', 'bin/**/*.ts', '.gen/**/*.ts', '.gen/**/*.tsx'];

/** The tests the check leaves out, as `build~types` does. */
const EXCLUDE = ['**/*.test.ts', '**/*.spec.ts', '**/*.test.tsx', '**/*.spec.tsx'];

/** The directories whose TypeScript files make a project worth checking. */
const SOURCE_DIRECTORIES = ['src', 'bin'];

/**
 * The `--ignoreDeprecations` value each TypeScript major accepts: a compiler
 * rejects a value newer than itself (`ignoreDeprecationsByMajor` of the extension).
 */
const IGNORE_DEPRECATIONS: Readonly<Record<number, string>> = { 5: '5.0', 6: '6.0' };

/** The tsconfig of a project, as the extension resolves it (`project.ResolveTsConfig`), or undefined. */
export function resolveTsconfig(projectRoot: string, workspaceRoot: string): string | undefined {
  const candidates = [
    join(projectRoot, 'tsconfig.app.json'),
    join(projectRoot, 'tsconfig.lib.json'),
    join(projectRoot, 'tsconfig.json'),
    join(workspaceRoot, 'tsconfig.json'),
  ];
  return candidates.find((candidate) => existsSync(candidate));
}

/** The TypeScript a project resolves: its compiler script and major version. */
export interface TypeScriptInstall {
  tsc: string;
  major: number | undefined;
}

/**
 * The `typescript` package of the project: the nearest `node_modules/typescript`
 * at or above it, as the extension finds the compiler (`installedTsc`). A
 * global install on NODE_PATH is not the project's. Undefined when none is found.
 */
export function resolveTypeScript(projectRoot: string): TypeScriptInstall | undefined {
  for (let dir = resolve(projectRoot); ; dir = dirname(dir)) {
    const manifest = join(dir, 'node_modules', 'typescript', 'package.json');
    const tsc = join(dir, 'node_modules', 'typescript', 'bin', 'tsc');
    if (existsSync(manifest) && existsSync(tsc)) {
      const version = (JSON.parse(readFileSync(manifest, 'utf8')) as { version?: unknown }).version;
      const major = typeof version === 'string' ? Number.parseInt(version.split('.')[0] ?? '', 10) : Number.NaN;
      return { tsc, major: Number.isInteger(major) ? major : undefined };
    }
    if (dirname(dir) === dir) return undefined;
  }
}

/** The compiler options every tsc run of the extension sets (`tscCompilerFlags`). */
export function compilerFlags(major: number | undefined): string[] {
  const flags = [
    '--experimentalDecorators',
    '--strict',
    'true',
    '--target',
    'esnext',
    '--module',
    'esnext',
    '--types',
    'bun',
    '--moduleResolution',
    'bundler',
    '--jsx',
    'react-jsx',
    '--lib',
    'ESNext,DOM',
    '--skipLibCheck',
    'true',
    '--skipDefaultLibCheck',
    'true',
    '--forceConsistentCasingInFileNames',
    'true',
  ];
  const ignoreDeprecations = major === undefined ? undefined : IGNORE_DEPRECATIONS[major];
  if (ignoreDeprecations !== undefined) flags.push('--ignoreDeprecations', ignoreDeprecations);
  // Plain diagnostics: tsc prints colors and context lines in a terminal otherwise.
  return [...flags, '--pretty', 'false'];
}

/** The `node_modules/@types` of a directory and of each ancestor, nearest first: tsc's default type roots. */
function defaultTypeRoots(dir: string): string[] {
  const roots: string[] = [];
  for (let current = resolve(dir); ; current = dirname(current)) {
    roots.push(join(current, 'node_modules', '@types').replaceAll('\\', '/'));
    if (dirname(current) === current) return roots;
  }
}

function isCheckedSource(name: string): boolean {
  if (name.endsWith('.d.ts') || /\.(test|spec)\./.test(name)) return false;
  return name.endsWith('.ts') || name.endsWith('.tsx');
}

/** Whether `dir` holds a TypeScript file the check reads, at any depth. */
function holdsSource(dir: string): boolean {
  if (!existsSync(dir)) return false;
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory() ? holdsSource(join(dir, entry.name)) : isCheckedSource(entry.name)) return true;
  }
  return false;
}

/**
 * The tsconfig the check runs: it extends the project's and restricts the
 * files to the project's sources, with absolute patterns, because a tsconfig
 * resolves `include` from the directory of the file that declares it, and the
 * project's may extend a workspace root's. It lives in `scratchDir`, never in
 * the project.
 */
export function writeScratchTsconfig(scratchDir: string, projectRoot: string, tsconfig: string): string {
  const inProject = (patterns: readonly string[]): string[] =>
    patterns.map((pattern) => join(projectRoot, pattern).replaceAll('\\', '/'));
  const path = join(scratchDir, 'tsconfig.typecheck.json');
  writeFileSync(
    path,
    JSON.stringify(
      {
        extends: tsconfig.replaceAll('\\', '/'),
        compilerOptions: { typeRoots: defaultTypeRoots(projectRoot) },
        include: inProject(INCLUDE),
        exclude: inProject(EXCLUDE),
      },
      null,
      2,
    ),
  );
  return path;
}

/** What a type check of a project found. */
export type TypeCheckOutcome =
  | { kind: 'skipped'; reason: string }
  | { kind: 'passed'; tsconfig: string }
  | { kind: 'failed'; tsconfig: string; diagnostics: string };

/** A project whose type check cannot run: the message names the fix. */
export class TypeScriptMissingError extends Error {}

/**
 * Type-checks the project: `tsc --noEmit` on its tsconfig and sources.
 *
 * Skipped, with the reason, when the project has no tsconfig or no source to
 * check. Throws {@link TypeScriptMissingError} when it has a tsconfig and
 * `typescript` does not resolve from it.
 */
export function typeCheck(projectRoot: string, workspaceRoot: string): TypeCheckOutcome {
  const tsconfig = resolveTsconfig(projectRoot, workspaceRoot);
  if (tsconfig === undefined) {
    return { kind: 'skipped', reason: 'no tsconfig.json in the project or its workspace root' };
  }
  if (!SOURCE_DIRECTORIES.some((dir) => holdsSource(join(projectRoot, dir)))) {
    return { kind: 'skipped', reason: 'no TypeScript source under src/ or bin/' };
  }
  const install = resolveTypeScript(projectRoot);
  if (install === undefined) {
    throw new TypeScriptMissingError(
      'the type check needs typescript, which does not resolve from the project: add it to the devDependencies ' +
        '(bun add --dev typescript) and run bun install',
    );
  }
  const scratchDir = mkdtempSync(join(tmpdir(), 'putnami-typecheck-'));
  try {
    const scratch = writeScratchTsconfig(scratchDir, resolve(projectRoot), tsconfig);
    // rootDir only places emitted files, and the check emits none.
    const rootDir = parse(resolve(projectRoot)).root;
    const proc = Bun.spawnSync(
      [
        process.execPath,
        install.tsc,
        '--noEmit',
        '--rootDir',
        rootDir,
        ...compilerFlags(install.major),
        '--project',
        scratch,
      ],
      { cwd: projectRoot, stdout: 'pipe', stderr: 'pipe', timeout: TYPE_CHECK_TIMEOUT_MS },
    );
    const diagnostics = `${proc.stdout.toString()}${proc.stderr.toString()}`.trim();
    if (proc.exitCode === 0) return { kind: 'passed', tsconfig };
    return {
      kind: 'failed',
      tsconfig,
      diagnostics:
        diagnostics === '' ? `tsc exited ${proc.exitCode ?? 'abnormally'} without a diagnostic` : diagnostics,
    };
  } finally {
    rmSync(scratchDir, { recursive: true, force: true });
  }
}
