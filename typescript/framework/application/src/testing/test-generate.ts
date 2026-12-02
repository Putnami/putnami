import { createHash } from 'node:crypto';
import { existsSync, readdirSync, readFileSync, readlinkSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { getProjectRoot } from '@putnami/utils';
import { generate, type HookLogEvent, resolveProjectName, resolveWorkspaceRoot } from '../generate/runner';
import { acquireLock } from './project-lock';

/**
 * What a plugin reads from the project's generate step: the files it imports
 * at warmup, and the sources they are generated from.
 *
 * A plugin declares them with a `generatedOutputs()` method. `createTestApp`
 * reads it, and only there: a production start never calls it. A test helper
 * that reads a generated output, as `provision()` of `@putnami/database` reads
 * the migration bundle, passes such a declaration to
 * {@link ensureGeneratedForTest} itself.
 */
export interface GeneratedOutputs {
  /** Absolute paths of the generated files the plugin reads. */
  outputs: readonly string[];
  /** Absolute paths, files or directories, the outputs are generated from. */
  inputs: readonly string[];
  /**
   * The generate step writes these outputs only when the project has
   * something to put in them, as the migration bundle of a project without
   * migrations: their absence does not make the step stale. Default: false.
   */
  optional?: boolean;
}

/** A plugin that reads generated outputs. */
export interface ReadsGeneratedOutputs {
  generatedOutputs(): GeneratedOutputs | undefined;
}

/** Whether a plugin declares the generated outputs it reads. */
export function readsGeneratedOutputs(plugin: unknown): plugin is ReadsGeneratedOutputs {
  return (
    typeof plugin === 'object' &&
    plugin !== null &&
    typeof (plugin as Partial<ReadsGeneratedOutputs>).generatedOutputs === 'function'
  );
}

/** The stamp a generate run of `createTestApp` leaves, under `.gen`. */
export const TEST_GENERATE_STAMP = '.test-generate.json';

/** The lock concurrent test processes of one project take turns on, under `.gen`. */
export const TEST_GENERATE_LOCK = '.test-generate.lock';

/**
 * How long a test process waits for another one's generate run: shorter than
 * the 120-second hook timeout the documentation recommends, so the error that
 * names the lock shows before the test runner's own timeout.
 */
const DEFAULT_LOCK_WAIT_MS = 90_000;

/** The mode the generate step runs in, part of the fingerprint. */
const MODE = 'test';

/** Files of the project, besides the plugins' own inputs, that every hook reads. */
const PROJECT_INPUTS = ['src', 'locales', 'package.json', 'putnami.json', '.putnamirc.json'];

/** Directories never walked: dependencies, outputs and hidden trees. */
const SKIPPED_DIRS = new Set(['node_modules', 'dist', 'coverage', '__tests__']);

/** A test file, which no generate step reads. */
const TEST_FILE = /\.(test|spec)\.[cm]?[jt]sx?$/;

export interface TestGenerateOptions {
  /** The project directory. Default: the project root of the process. */
  projectRoot?: string;
  /** The process environment. Default: `process.env`. */
  env?: Readonly<Record<string, string | undefined>>;
  /** Where hook logs go. Default: warnings and errors to stderr. */
  onLog?: (event: HookLogEvent) => void;
  /** How long to wait for another process's generate run. Default: 90 seconds. */
  lockWaitMs?: number;
}

/** What {@link ensureGeneratedForTest} did. */
export type TestGenerateOutcome = 'none-needed' | 'cli' | 'fresh' | 'generated';

/** One generate run per project and process, shared by the suites of a file. */
const inFlight = new Map<string, Promise<TestGenerateOutcome>>();

/**
 * Run the project's generate step, in test mode, when a plugin reads a
 * generated output that is missing or stale.
 *
 * - No plugin declares an output: nothing to do (`none-needed`).
 * - Under a Putnami CLI task, which exports `PUTNAMI_PROJECT_ROOT`, and every
 *   output exists: `putnami test` generated before the tests (`cli`).
 * - Every output exists and the stamp of the last run here matches the
 *   fingerprint of the inputs: nothing to do (`fresh`).
 * - Otherwise it runs the `putnami-generate` runner in process and writes the
 *   stamp (`generated`). A failed run throws with the runner's message.
 *
 * Concurrent test processes of one project take turns through a lock under
 * `.gen` (see acquireLock), and the second one finds the stamp fresh. The
 * stamp keeps one fingerprint per set of inputs, so callers that declare
 * different inputs, such as `createTestApp` and `provision()` in one suite,
 * do not make each other stale.
 */
export function ensureGeneratedForTest(
  plugins: readonly unknown[],
  options: TestGenerateOptions = {},
): Promise<TestGenerateOutcome> {
  const declared = plugins.filter(readsGeneratedOutputs).flatMap((plugin) => {
    const generated = plugin.generatedOutputs();
    return generated ? [generated] : [];
  });
  const outputs = declared.flatMap((generated) => generated.outputs);
  if (outputs.length === 0) {
    return Promise.resolve('none-needed');
  }
  // The outputs that must exist for the step to be fresh: an optional one may
  // legitimately be absent after a run.
  const required = declared.flatMap((generated) => (generated.optional ? [] : generated.outputs));
  const env = options.env ?? process.env;
  if (env['PUTNAMI_PROJECT_ROOT'] && required.every((output) => existsSync(output))) {
    return Promise.resolve('cli');
  }
  const projectRoot = resolve(options.projectRoot ?? getProjectRoot());
  const inputs = [
    ...PROJECT_INPUTS.map((name) => join(projectRoot, name)),
    ...declared.flatMap((generated) => generated.inputs),
  ];
  const key = `${projectRoot}\0${outputs.join('\0')}`;
  const running = inFlight.get(key);
  if (running) {
    return running;
  }
  const run = generateWhenStale(projectRoot, required, inputs, env, options).finally(() => inFlight.delete(key));
  inFlight.set(key, run);
  return run;
}

async function generateWhenStale(
  projectRoot: string,
  outputs: readonly string[],
  inputs: readonly string[],
  env: Readonly<Record<string, string | undefined>>,
  options: TestGenerateOptions,
): Promise<TestGenerateOutcome> {
  const genDir = join(projectRoot, '.gen');
  const stampPath = join(genDir, TEST_GENERATE_STAMP);
  const slot = inputsKey(inputs);
  const extra = (): string[] => [`mode=${MODE}`, ...putnamiVersions(projectRoot)];
  const current = () => fingerprint(inputs, extra());
  if (isFresh(stampPath, slot, inputs, outputs, current, extra)) {
    return 'fresh';
  }
  const lockPath = join(genDir, TEST_GENERATE_LOCK);
  const release = await acquireLock(lockPath, {
    waitMs: options.lockWaitMs ?? DEFAULT_LOCK_WAIT_MS,
    onWait: (holder) => {
      const by = holder ? `process ${holder.pid} on ${holder.host}` : 'another process';
      process.stderr.write(`test generation: waiting for ${by}, which holds the generate lock ${lockPath}\n`);
    },
  });
  try {
    // Another process may have generated while this one waited.
    if (isFresh(stampPath, slot, inputs, outputs, current, extra)) {
      return 'fresh';
    }
    // A run that fails leaves no stamp, so every caller generates again.
    const kept = { ...readStamp(stampPath), [slot]: { inputs: [...inputs], fingerprint: '' } };
    rmSync(stampPath, { force: true });
    await generate({
      workspaceRoot: resolveWorkspaceRoot(projectRoot, env),
      projectRoot,
      projectName: resolveProjectName(projectRoot, env),
      mode: MODE,
      onLog: options.onLog ?? logToStderr,
    });
    // The run regenerated every output, so every caller recorded here is
    // fresh again: refresh each entry against its own inputs, so a suite that
    // calls createTestApp and provision() generates once per change.
    const versions = extra();
    const entries = Object.fromEntries(
      Object.entries(kept).map(([key, entry]) => [
        key,
        { inputs: entry.inputs, fingerprint: fingerprint(entry.inputs, versions) },
      ]),
    );
    writeFileSync(stampPath, `${JSON.stringify({ entries }, null, 2)}\n`);
    return 'generated';
  } finally {
    release();
  }
}

function logToStderr(event: HookLogEvent): void {
  if (event.level === 'warn' || event.level === 'error') {
    process.stderr.write(`${event.extension}: ${event.message}\n`);
  }
}

function isFresh(
  stampPath: string,
  slot: string,
  inputs: readonly string[],
  outputs: readonly string[],
  current: () => string,
  extra: () => string[],
): boolean {
  if (!outputs.every((output) => existsSync(output))) {
    return false;
  }
  const stamp = readStamp(stampPath);
  const recorded = stamp[slot];
  if (recorded !== undefined) {
    return recorded.fingerprint === current();
  }
  // A caller not recorded yet is fresh when a recorded run covered all of its
  // inputs and none changed since: createTestApp's run covers provision().
  return Object.values(stamp).some(
    (entry) =>
      inputs.every((input) => entry.inputs.includes(input)) && entry.fingerprint === fingerprint(entry.inputs, extra()),
  );
}

/** One caller's record in the stamp: the inputs it declared and their fingerprint after the last run. */
interface StampEntry {
  inputs: string[];
  fingerprint: string;
}

/** The entries the stamp records, by set of inputs; empty when it holds none. */
function readStamp(stampPath: string): Record<string, StampEntry> {
  try {
    const stamp = JSON.parse(readFileSync(stampPath, 'utf8')) as { entries?: unknown };
    const entries = stamp.entries;
    if (typeof entries !== 'object' || entries === null || Array.isArray(entries)) return {};
    return Object.fromEntries(
      Object.entries(entries).filter(
        (entry): entry is [string, StampEntry] =>
          typeof entry[1]?.fingerprint === 'string' &&
          Array.isArray(entry[1]?.inputs) &&
          entry[1].inputs.every((input: unknown) => typeof input === 'string'),
      ),
    );
  } catch {
    return {};
  }
}

/** The key of a set of inputs in the stamp: the digest of its sorted paths. */
function inputsKey(inputs: readonly string[]): string {
  return createHash('sha256')
    .update([...new Set(inputs)].sort().join('\0'))
    .digest('hex')
    .slice(0, 16);
}

/**
 * The fingerprint of the inputs: the path, size and modification time of every
 * file under them, and the `extra` entries (the mode, the framework versions).
 * Test files, hidden entries and skipped directories are left out. A symbolic
 * link counts by its target path, and a link to a file by that file's content
 * too; a link to a directory is never followed, so a link loop ends.
 * It reads no file content: a large source tree costs one `stat` per file.
 */
export function fingerprint(inputs: readonly string[], extra: readonly string[] = []): string {
  const entries = new Set<string>(extra.map((entry) => `extra\t${entry}`));
  for (const input of inputs) {
    let stats: ReturnType<typeof statSync>;
    try {
      stats = statSync(input);
    } catch {
      continue;
    }
    if (stats.isFile()) entries.add(`${input}\t${stats.size}\t${stats.mtimeMs}`);
    else if (stats.isDirectory()) collect(input, entries);
  }
  const hash = createHash('sha256');
  for (const entry of [...entries].sort()) {
    hash.update(entry).update('\n');
  }
  return hash.digest('hex');
}

function collect(dir: string, entries: Set<string>): void {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.name.startsWith('.') || TEST_FILE.test(entry.name)) {
      continue;
    }
    const path = join(dir, entry.name);
    if (entry.isSymbolicLink()) {
      entries.add(`${path}\tlink\t${readlinkSync(path)}\t${linkedFileDigest(path)}`);
    } else if (entry.isDirectory()) {
      if (!SKIPPED_DIRS.has(entry.name)) collect(path, entries);
    } else if (entry.isFile()) {
      const stats = statSync(path);
      entries.add(`${path}\t${stats.size}\t${stats.mtimeMs}`);
    }
  }
}

/**
 * The content digest of the file a link points to, so editing the linked file
 * marks the outputs stale. A link to a directory, or a broken one, counts by
 * its target path alone and is never followed.
 */
function linkedFileDigest(path: string): string {
  try {
    if (!statSync(path).isFile()) return '';
    return createHash('sha256').update(readFileSync(path)).digest('hex');
  } catch {
    return '';
  }
}

/**
 * The `@putnami/*` packages the project declares, with the version installed
 * for it: a framework upgrade changes what the hooks generate.
 */
export function putnamiVersions(projectRoot: string): string[] {
  let manifest: { dependencies?: Record<string, string>; devDependencies?: Record<string, string> };
  try {
    manifest = JSON.parse(readFileSync(join(projectRoot, 'package.json'), 'utf8'));
  } catch {
    return [];
  }
  const names = Object.keys({ ...manifest.dependencies, ...manifest.devDependencies })
    .filter((name) => name.startsWith('@putnami/'))
    .sort();
  return names.map((name) => `${name}@${installedVersion(projectRoot, name) ?? '?'}`);
}

function installedVersion(from: string, name: string): string | undefined {
  for (let dir = from; ; dir = dirname(dir)) {
    try {
      const pkg = JSON.parse(readFileSync(join(dir, 'node_modules', name, 'package.json'), 'utf8'));
      return typeof pkg.version === 'string' ? pkg.version : undefined;
    } catch {
      // Not installed here: look in the parent directory.
    }
    if (dirname(dir) === dir) return undefined;
  }
}
