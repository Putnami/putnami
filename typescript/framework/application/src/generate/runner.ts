/**
 * The generate runner: a project's generate step, run with Bun alone.
 *
 * It runs every preBuild hook the project's dependencies declare in their
 * `putnami.extension.json`, in their declared order, and hands each one the
 * context file and environment the Putnami CLI hands it. The TypeScript
 * extension of the CLI runs its hooks through this module (`--hooks-only`), so
 * the two paths share one hook loop. Standalone, the runner also prepares
 * `.gen`, resets the route fragments and the infra scratch fragments, and
 * writes the route inventory the CLI writes, in `.gen` and committed, and the
 * committed `infra/requirements.json` the hooks' infra fragments declare.
 *
 * The rules mirror typescript/extension/internal/hooks/hooks.go, the loop an
 * older @putnami/application without this runner still runs through: the
 * same discovery, ordering, context, environment, timeout and error wording.
 */

import { spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import {
  existsSync,
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, dirname, isAbsolute, join, normalize, relative, resolve } from 'node:path';
import { robustRenameSync } from '@putnami/runtime/robustio';
import type { HttpRouteProvenance } from '../http-routes/index';
import { syncGeneratedRequirements } from './infra-requirements';

/**
 * The version of what `--hooks-only --jsonl` reports: its flags and its
 * summary. The CLI refuses a summary of another version.
 */
export const RUNNER_PROTOCOL = 1;

/** The hook kind the generate step runs. */
export const PRE_BUILD_HOOK = 'preBuild';

/** Default time a hook may run, as the CLI applies it. */
const DEFAULT_HOOK_TIMEOUT_MS = 120_000;

/** Largest hook event line the runner reads, as the CLI reads it. */
const MAX_HOOK_EVENT_BYTES = 16 * 1024 * 1024;

/** Generation modes a hook context accepts. */
export type GenerateMode = 'build' | 'test' | 'serve';

/** A preBuild hook as an extension manifest declares it. */
interface HookDefinition {
  kind?: string;
  command?: string;
  args?: (string | null)[];
  cwd?: string;
  timeoutMs?: number;
  order?: number;
}

/** A hook the discovery found, with the root of the package that declares it. */
export interface DiscoveredHook {
  name: string;
  extensionRoot: string;
  hook: HookDefinition;
}

/** What discovery found: the hooks in run order and the manifests it could not read. */
export interface HookDiscovery {
  hooks: DiscoveredHook[];
  unavailable: string[];
}

/** One log event a hook emitted, passed to the caller in order. */
export interface HookLogEvent {
  /** The JSONL line exactly as the hook wrote it. */
  line: string;
  level: string;
  message: string;
  extension: string;
}

export interface RunHooksOptions {
  workspaceRoot: string;
  projectRoot: string;
  projectName?: string;
  /** The mode each hook receives: build, test or serve, or the mode the CLI hands through. */
  mode?: string;
  debug?: boolean;
  /** The Bun binary a hook whose command is `bun` runs with. */
  bunBin?: string;
  /** Receives each log event of each hook once the hook has exited. */
  onLog?: (event: HookLogEvent) => void;
  /**
   * Ask the hooks for a development client, as putnami-dev does: the context
   * carries `devClient: true`, and a hook honors it in `serve` mode only.
   */
  devClient?: boolean;
}

/** The merged result of every hook, as the CLI reads it. */
export interface RunHooksResult {
  exports: Record<string, string>;
  assets: Record<string, string>;
  hookCount: number;
  statuses: string[];
  /**
   * Why the run cannot tell which routes the project serves: a manifest
   * discovery could not read, or a hook that reported no complete route
   * evaluation. Empty when every hook evaluated its routes.
   */
  unavailable: string[];
}

export interface GenerateOptions extends RunHooksOptions {
  /** Remove `.gen` before the run, as `putnami build --clear` does. */
  clear?: boolean;
}

export interface GenerateResult extends RunHooksResult {
  /** The `.gen` route inventory, or undefined when no hook wrote a route fragment. */
  httpRoutes?: string;
  /** The committed `infra/requirements.json`, or undefined when no hook declared a resource. */
  infraRequirements?: string;
  /** What the infra merge could not take: a fragment that does not parse, a conflicting value. */
  infraWarnings?: string[];
}

/** Thrown when the run cannot tell which routes the project serves. */
export class RoutesUnavailableError extends Error {
  constructor(readonly causes: string[]) {
    super(
      `cannot tell which routes the project serves: ${causes.join('; ')}. ` +
        'Generate changed nothing in schema/http-routes.json; resolve each cause, then generate again',
    );
    this.name = 'RoutesUnavailableError';
  }
}

// ---------------------------------------------------------------------------
// Roots

function isWorkspaceRoot(dir: string): boolean {
  return existsSync(join(dir, 'putnami.workspace.json')) || existsSync(join(dir, '.putnamirc.json'));
}

/**
 * The workspace root a run hands its hooks: `PUTNAMI_WORKSPACE_ROOT` when set,
 * otherwise the nearest directory at or above the project that holds a
 * `putnami.workspace.json`, otherwise the project itself. A project with no
 * workspace is its own root.
 */
export function resolveWorkspaceRoot(
  projectRoot: string,
  env: Readonly<Record<string, string | undefined>> = process.env,
): string {
  const fromEnv = env['PUTNAMI_WORKSPACE_ROOT'];
  if (fromEnv) return resolve(fromEnv);
  for (let dir = resolve(projectRoot); ; dir = dirname(dir)) {
    if (isWorkspaceRoot(dir)) return dir;
    if (dirname(dir) === dir) return resolve(projectRoot);
  }
}

function readJsonObject(path: string): Record<string, unknown> | undefined {
  try {
    const value = JSON.parse(readFileSync(path, 'utf8')) as unknown;
    return value !== null && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : undefined;
  } catch {
    return undefined;
  }
}

/**
 * The project name a run stamps on its route provenance: `PUTNAMI_PROJECT_NAME`
 * when set, then the `putnami.json` name, then the `package.json` name.
 */
export function resolveProjectName(
  projectRoot: string,
  env: Readonly<Record<string, string | undefined>> = process.env,
): string | undefined {
  const fromEnv = env['PUTNAMI_PROJECT_NAME'];
  if (fromEnv) return fromEnv;
  for (const file of ['putnami.json', '.putnamirc.json', 'package.json']) {
    const name = readJsonObject(join(projectRoot, file))?.['name'];
    if (typeof name === 'string' && name !== '') return name;
  }
  return undefined;
}

// ---------------------------------------------------------------------------
// Discovery

/** The errno text Go's os.PathError carries, which names no path. */
const ERRNO_TEXT: Record<string, string> = {
  EACCES: 'permission denied',
  EPERM: 'operation not permitted',
  EISDIR: 'is a directory',
  ENOTDIR: 'not a directory',
  ELOOP: 'too many levels of symbolic links',
  EMFILE: 'too many open files',
  EIO: 'input/output error',
};

/**
 * One sentence for a manifest that cannot be used. It names no absolute path,
 * so the cause reads the same in every checkout.
 */
function describeManifestGap(label: string, error: unknown): string {
  const code = (error as NodeJS.ErrnoException | undefined)?.code;
  if (code === 'ENOENT') return `${label} is missing`;
  if (typeof code === 'string') return `${label} cannot be read: ${ERRNO_TEXT[code] ?? code.toLowerCase()}`;
  return `${label} is malformed: ${error instanceof Error ? error.message : String(error)}`;
}

function isObject(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function readPackageDependencies(projectRoot: string): Record<string, string> {
  const parsed = JSON.parse(readFileSync(join(projectRoot, 'package.json'), 'utf8')) as unknown;
  if (parsed === null) throw new Error('the document is null, not an object');
  if (!isObject(parsed)) throw new Error('the document is not an object');
  const dependencies: Record<string, string> = {};
  for (const member of ['dependencies', 'devDependencies']) {
    const value = parsed[member];
    if (value === undefined) continue;
    if (value === null) throw new Error(`${member} is null, not an object`);
    if (!isObject(value)) throw new Error(`${member} is not an object`);
    for (const [name, version] of Object.entries(value)) {
      dependencies[name] = typeof version === 'string' ? version : '';
    }
  }
  return dependencies;
}

/** The directories whose node_modules a dependency resolves from: the project, then each ancestor up to the workspace root. */
function resolutionDirs(workspaceRoot: string, projectRoot: string): string[] {
  const project = resolve(projectRoot);
  const dirs = [project];
  const root = resolve(workspaceRoot);
  const rel = relative(root, project);
  if (rel === '' || rel.startsWith('..') || isAbsolute(rel)) return dirs;
  for (let dir = dirname(project); ; dir = dirname(dir)) {
    dirs.push(dir);
    if (dir === root || dirname(dir) === dir) return dirs;
  }
}

function installedDependencyRoot(dirs: string[], name: string, workspaceLink: boolean): string | undefined {
  for (const dir of dirs) {
    const candidate = join(dir, 'node_modules', ...name.split('/'));
    if (workspaceLink) {
      try {
        return realpathSync(candidate);
      } catch {
        continue;
      }
    }
    if (existsSync(candidate)) return candidate;
  }
  return undefined;
}

const HOOK_STRING_FIELDS = ['kind', 'command', 'cwd'] as const;
const HOOK_INTEGER_FIELDS = ['timeoutMs', 'order'] as const;

/**
 * Check one hook definition the way the CLI decodes it: every declared hook,
 * of any kind, must be an object (or null) whose known members have their
 * types, so a manifest the CLI refuses is refused here too.
 */
function checkHookDefinition(kind: string, hook: unknown): void {
  if (hook === null) return;
  if (!isObject(hook)) throw new Error(`hooks.${kind} is not an object`);
  for (const field of HOOK_STRING_FIELDS) {
    const value = hook[field];
    if (value !== undefined && value !== null && typeof value !== 'string') {
      throw new Error(`hooks.${kind}.${field} is not a string`);
    }
  }
  const args = hook['args'];
  // A null element decodes to an empty string, as the CLI decodes it.
  if (
    args !== undefined &&
    args !== null &&
    !(Array.isArray(args) && args.every((arg) => arg === null || typeof arg === 'string'))
  ) {
    throw new Error(`hooks.${kind}.args is not an array of strings`);
  }
  for (const field of HOOK_INTEGER_FIELDS) {
    const value = hook[field];
    if (value !== undefined && value !== null && !Number.isSafeInteger(value)) {
      throw new Error(`hooks.${kind}.${field} is not an integer`);
    }
  }
}

function parseManifestHook(text: string, hookKind: string): HookDefinition | undefined {
  const document = JSON.parse(text) as unknown;
  if (document === null) throw new Error('the document is null, not an object');
  if (!isObject(document)) throw new Error('the document is not an object');
  if (!('hooks' in document) || document['hooks'] === undefined) return undefined;
  const hooks = document['hooks'];
  if (hooks === null) throw new Error('hooks is null, not an object');
  if (!isObject(hooks)) throw new Error('hooks is not an object');
  for (const [kind, hook] of Object.entries(hooks)) checkHookDefinition(kind, hook);
  if (!(hookKind in hooks)) return undefined;
  const hook = hooks[hookKind];
  if (hook === null) throw new Error(`hooks.${hookKind} is null, not an object`);
  return hook as HookDefinition;
}

/**
 * Find the hooks of `hookKind` the project's dependencies and devDependencies
 * declare, sorted by name and then, stably, by their declared order.
 *
 * A dependency no node_modules holds fails the discovery: the hooks it would
 * contribute cannot run. A manifest that cannot be read is reported in
 * `unavailable` rather than thrown, so the caller can tell the run is
 * incomplete.
 */
export function discoverHooks(workspaceRoot: string, projectRoot: string, hookKind = PRE_BUILD_HOOK): HookDiscovery {
  let dependencies: Record<string, string>;
  try {
    dependencies = readPackageDependencies(projectRoot);
  } catch (error) {
    return { hooks: [], unavailable: [describeManifestGap('package.json', error)] };
  }

  const dirs = resolutionDirs(workspaceRoot, projectRoot);
  const hooks: DiscoveredHook[] = [];
  const unavailable: string[] = [];
  const missing: string[] = [];
  for (const name of Object.keys(dependencies).sort()) {
    const root = installedDependencyRoot(dirs, name, dependencies[name].startsWith('workspace:'));
    if (root === undefined) {
      missing.push(name);
      continue;
    }
    const label = `${name}: putnami.extension.json`;
    let text: string;
    try {
      text = readFileSync(join(root, 'putnami.extension.json'), 'utf8');
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOENT') unavailable.push(describeManifestGap(label, error));
      continue;
    }
    try {
      const hook = parseManifestHook(text, hookKind);
      if (hook) hooks.push({ name, extensionRoot: root, hook });
    } catch (error) {
      unavailable.push(describeManifestGap(label, error));
    }
  }

  if (missing.length > 0) {
    throw new Error(
      `${projectRoot} declares ${missing.join(', ')}, which no node_modules from the project up to the workspace root holds: ` +
        'the dependencies are not installed, so the hooks they contribute cannot run; run `putnami install`',
    );
  }

  // Array.prototype.sort is stable: equal orders keep the name order.
  hooks.sort((a, b) => (a.hook.order ?? 0) - (b.hook.order ?? 0));
  return { hooks, unavailable };
}

// ---------------------------------------------------------------------------
// Hook output

interface HookEventLine {
  type?: unknown;
  level?: unknown;
  message?: unknown;
  data?: unknown;
}

function parseLine(line: string): HookEventLine | undefined {
  try {
    const value = JSON.parse(line) as unknown;
    return isObject(value) ? (value as HookEventLine) : undefined;
  } catch {
    return undefined;
  }
}

function lines(output: string): string[] {
  return output.split('\n').map((line) => line.replace(/\r$/, ''));
}

function truncateTail(text: string, max: number): string {
  return text.length <= max ? text : text.slice(text.length - max);
}

function firstStackFrame(stack: string): string {
  for (const line of stack.split('\n')) {
    const trimmed = line.trim();
    if (trimmed.startsWith('at ')) return trimmed;
  }
  return '';
}

function errorMessages(stdout: string): string[] {
  const messages: string[] = [];
  for (const raw of lines(stdout)) {
    const line = raw.trim();
    if (!line.startsWith('{')) continue;
    const event = parseLine(line);
    if (event?.type !== 'error') continue;
    let message = typeof event.message === 'string' ? event.message : '';
    if (isObject(event.data) && typeof event.data['stack'] === 'string' && event.data['stack'] !== '') {
      const frame = firstStackFrame(event.data['stack']);
      if (frame !== '') message += ` (at ${frame})`;
    }
    messages.push(message);
  }
  return messages;
}

function formatFailure(stdout: string, stderr: string): string {
  const errors = errorMessages(stdout);
  const trimmed = stderr.trim();
  if (errors.length > 0 && trimmed !== '') return `${errors.join('; ')} | stderr: ${truncateTail(trimmed, 2000)}`;
  if (errors.length > 0) return errors.join('; ');
  if (trimmed !== '') return truncateTail(trimmed, 2000);
  return 'no diagnostic output (hook crashed without emitting an error event — try re-running with debug logging)';
}

const LOG_LEVELS = new Set(['trace', 'debug', 'info', 'warn', 'error']);

function logEvents(stdout: string, extension: string): HookLogEvent[] {
  const events: HookLogEvent[] = [];
  for (const raw of lines(stdout)) {
    const line = raw.trim();
    if (!line.startsWith('{')) continue;
    const event = parseLine(line);
    if (event?.type !== 'log' || typeof event.level !== 'string' || !LOG_LEVELS.has(event.level)) continue;
    events.push({
      line,
      level: event.level,
      message: typeof event.message === 'string' ? event.message : '',
      extension,
    });
  }
  return events;
}

interface HookSummary {
  exports: Record<string, string>;
  assets: Record<string, string>;
  status: string;
  httpRoutes: unknown;
  hasHttpRoutes: boolean;
}

function stringMap(value: unknown, member: string): Record<string, string> {
  if (value === undefined || value === null) return {};
  if (!isObject(value)) throw new Error(`summary event has malformed data: ${member} is not an object`);
  const out: Record<string, string> = {};
  for (const [key, entry] of Object.entries(value)) {
    if (typeof entry !== 'string')
      throw new Error(`summary event has malformed data: ${member}.${key} is not a string`);
    out[key] = entry;
  }
  return out;
}

function parseSummary(stdout: string): HookSummary {
  for (const line of lines(stdout)) {
    if (line === '') continue;
    if (Buffer.byteLength(line) > MAX_HOOK_EVENT_BYTES) {
      throw new Error('scanning hook output: bufio.Scanner: token too long');
    }
    let event: unknown;
    try {
      event = JSON.parse(line);
    } catch {
      if (line.includes('"type":"summary"')) {
        throw new Error(`summary event is not valid JSON (hook stdout truncated?): ${truncateTail(line, 200)}`);
      }
      continue;
    }
    if (!isObject(event) || event['type'] !== 'summary') continue;
    // Decoded as the CLI decodes it: a summary without data, or whose data or
    // status has the wrong type, is malformed; data null reads as empty.
    if (!('data' in event)) throw new Error('summary event has malformed data: unexpected end of JSON input');
    const data = event['data'];
    if (data !== null && !isObject(data)) {
      throw new Error('summary event has malformed data: data is not an object');
    }
    const members = isObject(data) ? data : {};
    const status = members['status'];
    if (status !== undefined && status !== null && typeof status !== 'string') {
      throw new Error('summary event has malformed data: status is not a string');
    }
    return {
      exports: stringMap(members['exports'], 'exports'),
      assets: stringMap(members['assets'], 'assets'),
      status: typeof status === 'string' ? status : '',
      httpRoutes: members['httpRoutes'],
      hasHttpRoutes: 'httpRoutes' in members && members['httpRoutes'] !== undefined,
    };
  }
  throw new Error('hook exited successfully but emitted no summary event');
}

// ---------------------------------------------------------------------------
// Route evaluation

function routeEvaluationGuidance(hook: string): string {
  return (
    `upgrade ${hook} together with @putnami/typescript to releases that report data.httpRoutes, ` +
    'or adapt a custom hook to return {"v":1,"state":"complete"} as data.httpRoutes once it has evaluated its routes'
  );
}

function parseRouteEvaluation(raw: unknown): { state: string; reason: string } {
  if (!isObject(raw)) throw new Error('is not an object');
  for (const name of Object.keys(raw).sort()) {
    if (name !== 'v' && name !== 'state' && name !== 'reason') {
      throw new Error(`has the member ${JSON.stringify(name)}, which version 1 does not define`);
    }
  }
  if (!('v' in raw)) throw new Error('has no v');
  if (raw['v'] !== 1) throw new Error(`has v ${JSON.stringify(raw['v'])}, and only version 1 is supported`);
  if (!('state' in raw)) throw new Error('has no state');
  const state = raw['state'];
  if (state !== 'complete' && state !== 'unavailable') {
    throw new Error(`has state ${JSON.stringify(state)}, not "complete" or "unavailable"`);
  }
  if (state === 'complete') {
    if ('reason' in raw) throw new Error('is complete and has a reason, which only an unavailable evaluation carries');
    return { state, reason: '' };
  }
  const reason = raw['reason'];
  if (typeof reason !== 'string' || reason.trim() === '') {
    throw new Error('is unavailable without a reason string that is not blank');
  }
  return { state, reason };
}

/** Why a hook's route evaluation leaves the run unable to tell its routes, or '' when it is complete. */
function routeEvaluationCause(hook: string, summary: HookSummary): string {
  if (!summary.hasHttpRoutes) {
    return `hook ${hook} reported no route evaluation: its summary has no data.httpRoutes; ${routeEvaluationGuidance(hook)}`;
  }
  let evaluation: { state: string; reason: string };
  try {
    evaluation = parseRouteEvaluation(summary.httpRoutes);
  } catch (error) {
    return (
      `hook ${hook} reported a malformed route evaluation: data.httpRoutes ${(error as Error).message}; ` +
      routeEvaluationGuidance(hook)
    );
  }
  return evaluation.state === 'unavailable' ? `hook ${hook} reported its routes unavailable: ${evaluation.reason}` : '';
}

// ---------------------------------------------------------------------------
// Invocation

function expandTemplates(value: string, workspaceRoot: string, projectRoot: string, extensionRoot: string): string {
  return value
    .replaceAll('{extensionRoot}', extensionRoot)
    .replaceAll('{projectRoot}', projectRoot)
    .replaceAll('{workspaceRoot}', workspaceRoot);
}

interface ProcessResult {
  exitCode: number;
  stdout: string;
  stderr: string;
}

/**
 * How long the output pipes may stay open once the process has exited, as the
 * CLI waits: a descendant that inherited them cannot hold the run open.
 */
const PIPE_WAIT_DELAY_MS = 5000;

/**
 * Run a command and collect its output. A command that outlives its timeout
 * is killed and reports exit code -1, as the CLI reports it.
 */
function runProcess(
  command: string,
  args: string[],
  cwd: string,
  env: NodeJS.ProcessEnv,
  timeoutMs: number,
): Promise<ProcessResult> {
  return new Promise((resolvePromise, reject) => {
    const child = spawn(command, args, { cwd, env, stdio: ['ignore', 'pipe', 'pipe'] });
    const stdout: Buffer[] = [];
    const stderr: Buffer[] = [];
    let timedOut = false;
    let settled = false;
    let exitCode = -1;
    // Set when the pipes outlived the wait delay: the CLI reports a process
    // that exited 0 as exit code -1 then, and keeps any other exit code.
    let pipesHeld = false;
    let pipeTimer: ReturnType<typeof setTimeout> | undefined;
    const timer = setTimeout(() => {
      timedOut = true;
      child.kill('SIGKILL');
    }, timeoutMs);
    const settle = (): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (pipeTimer) clearTimeout(pipeTimer);
      child.stdout.destroy();
      child.stderr.destroy();
      resolvePromise({
        exitCode: timedOut || (pipesHeld && exitCode === 0) ? -1 : exitCode,
        stdout: Buffer.concat(stdout).toString('utf8'),
        stderr: Buffer.concat(stderr).toString('utf8'),
      });
    };
    child.stdout.on('data', (chunk: Buffer) => stdout.push(chunk));
    child.stderr.on('data', (chunk: Buffer) => stderr.push(chunk));
    child.on('error', (error) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (pipeTimer) clearTimeout(pipeTimer);
      reject(error);
    });
    child.on('exit', (code) => {
      exitCode = code ?? -1;
      pipeTimer = setTimeout(() => {
        pipesHeld = true;
        settle();
      }, PIPE_WAIT_DELAY_MS);
    });
    child.on('close', settle);
  });
}

async function invokeHook(options: RunHooksOptions, discovered: DiscoveredHook): Promise<HookSummary> {
  const { workspaceRoot, projectRoot } = options;
  const context: Record<string, unknown> = {
    workspaceRoot,
    projectRoot,
    extensionRoot: discovered.extensionRoot,
    outputRoot: join(projectRoot, '.gen'),
    cacheRoot: join(workspaceRoot, '.putnami', 'hooks-cache', discovered.name),
    debug: options.debug ?? false,
    hook: PRE_BUILD_HOOK,
    extension: discovered.name,
  };
  if (options.projectName) context['projectName'] = options.projectName;
  if (options.mode) context['mode'] = options.mode;
  if (options.devClient) context['devClient'] = true;

  const contextPath = join(tmpdir(), `putnami-hook-${randomBytes(8).toString('hex')}.json`);
  writeFileSync(contextPath, JSON.stringify(context), { mode: 0o600, flag: 'wx' });
  try {
    const args = (discovered.hook.args ?? []).map((arg: string | null) =>
      expandTemplates(arg ?? '', workspaceRoot, projectRoot, discovered.extensionRoot),
    );
    args.push('--putnami-context', contextPath);
    const command =
      discovered.hook.command === 'bun' ? (options.bunBin ?? process.execPath) : (discovered.hook.command ?? '');
    const timeoutMs =
      discovered.hook.timeoutMs && discovered.hook.timeoutMs > 0 ? discovered.hook.timeoutMs : DEFAULT_HOOK_TIMEOUT_MS;

    let result: ProcessResult;
    try {
      result = await runProcess(
        command,
        args,
        projectRoot,
        {
          ...process.env,
          PUTNAMI_PROJECT_ROOT: projectRoot,
          PUTNAMI_WORKSPACE_ROOT: workspaceRoot,
          PUTNAMI_PREBUILD_CONTEXT: 'true',
        },
        timeoutMs,
      );
    } catch (error) {
      throw new Error(`executing hook: ${(error as Error).message}`);
    }
    for (const event of logEvents(result.stdout, discovered.name)) options.onLog?.(event);
    if (result.exitCode !== 0) {
      throw new Error(`hook exited with code ${result.exitCode}: ${formatFailure(result.stdout, result.stderr)}`);
    }
    try {
      return parseSummary(result.stdout);
    } catch (error) {
      throw new Error(`parsing hook output: ${(error as Error).message}`);
    }
  } finally {
    rmSync(contextPath, { force: true });
  }
}

function samePath(a: string, b: string): boolean {
  return normalize(a) === normalize(b);
}

/**
 * Run every preBuild hook of the project in order and merge what they report.
 *
 * Two hooks that report one export at two paths fail the run. A later asset
 * replaces an earlier one. A hook that fails, times out or emits no summary
 * fails the run with the hook's name and diagnostics.
 */
export async function runHooks(options: RunHooksOptions): Promise<RunHooksResult> {
  const discovery = discoverHooks(options.workspaceRoot, options.projectRoot, PRE_BUILD_HOOK);
  const result: RunHooksResult = {
    exports: {},
    assets: {},
    hookCount: discovery.hooks.length,
    statuses: [],
    unavailable: [...discovery.unavailable],
  };
  for (const hook of discovery.hooks) {
    let summary: HookSummary;
    try {
      summary = await invokeHook(options, hook);
    } catch (error) {
      throw new Error(`hook ${hook.name}: ${(error as Error).message}`);
    }
    for (const [key, path] of Object.entries(summary.exports)) {
      const existing = result.exports[key];
      if (existing !== undefined && !samePath(existing, path)) {
        throw new Error(
          `hook ${hook.name}: export ${JSON.stringify(key)} conflicts with another hook (${existing} != ${path})`,
        );
      }
      result.exports[key] = path;
    }
    Object.assign(result.assets, summary.assets);
    result.statuses.push(summary.status);
    const cause = routeEvaluationCause(hook.name, summary);
    if (cause !== '') result.unavailable.push(cause);
  }
  return result;
}

// ---------------------------------------------------------------------------
// The full generate step

const HTTP_ROUTES_FRAGMENT_DIR = 'http-routes.d';
const HTTP_ROUTES_PATH = 'schema/http-routes.json';

/** The `.json` files directly in `dir`, hidden ones included, as Go's `filepath.Glob(dir/*.json)` lists them. */
function jsonFiles(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true })
    .filter((entry) => !entry.isDirectory() && entry.name.endsWith('.json'))
    .map((entry) => entry.name);
}

function ensureRealDirectory(path: string, clear: boolean): void {
  try {
    const info = lstatSync(path);
    if (info.isSymbolicLink()) rmSync(path);
    else if (info.isDirectory() && clear) rmSync(path, { recursive: true, force: true });
    else if (info.isDirectory()) return;
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code !== 'ENOENT') throw error;
  }
  mkdirSync(path, { recursive: true });
}

function resetGeneratedFragments(projectRoot: string): void {
  const genDir = join(projectRoot, '.gen');
  rmSync(join(genDir, HTTP_ROUTES_FRAGMENT_DIR), { recursive: true, force: true });
  rmSync(join(genDir, ...HTTP_ROUTES_PATH.split('/')), { force: true });
  const infraDir = join(genDir, 'infra');
  if (existsSync(infraDir) && statSync(infraDir).isDirectory()) {
    // runtime.json is the build aggregator's, not a fragment: a second
    // generate run, such as the test verb's, keeps what build-infra wrote.
    for (const entry of jsonFiles(infraDir)) {
      if (entry !== 'runtime.json') rmSync(join(infraDir, entry), { force: true });
    }
  }
}

/** Write `text` to `path` atomically, and only when its bytes change. */
function writeIfChanged(path: string, text: string): void {
  try {
    if (readFileSync(path, 'utf8') === text) return;
  } catch {
    // absent: write it
  }
  mkdirSync(dirname(path), { recursive: true });
  const staged = join(dirname(path), `.${basename(path)}.${randomBytes(6).toString('hex')}.tmp`);
  writeFileSync(staged, text, { mode: 0o644 });
  try {
    robustRenameSync(staged, path);
  } catch (error) {
    rmSync(staged, { force: true });
    throw error;
  }
}

/**
 * Aggregate the route fragments the hooks wrote into `.gen/schema/http-routes.json`
 * and commit its digest-free form at `schema/http-routes.json`, the bytes the
 * CLI writes. With no fragment, the committed inventory has no producer and is
 * removed.
 */
async function aggregateHttpRoutes(projectRoot: string): Promise<string | undefined> {
  const { canonicalHttpRouteOrder, serializeCanonicalHttpRoutes, serializeCommittedHttpRoutes } = await import(
    '../http-routes/index'
  );
  const fragmentDir = join(projectRoot, '.gen', HTTP_ROUTES_FRAGMENT_DIR);
  const committedPath = join(projectRoot, ...HTTP_ROUTES_PATH.split('/'));
  if (!existsSync(fragmentDir)) {
    rmSync(committedPath, { force: true });
    return undefined;
  }
  const routes: unknown[] = [];
  const names = jsonFiles(fragmentDir).sort();
  for (const name of names) {
    let fragment: unknown;
    try {
      fragment = JSON.parse(readFileSync(join(fragmentDir, name), 'utf8'));
    } catch (error) {
      throw new Error(`parse HTTP route fragment ${name}: ${(error as Error).message}`);
    }
    if (!isObject(fragment)) throw new Error(`parse HTTP route fragment ${name}: the fragment is not an object`);
    const fragmentRoutes = fragment['routes'];
    if (fragmentRoutes === undefined || fragmentRoutes === null) continue;
    if (!Array.isArray(fragmentRoutes)) throw new Error(`parse HTTP route fragment ${name}: routes is not an array`);
    routes.push(...fragmentRoutes);
  }
  const input = { routes } as Parameters<typeof serializeCanonicalHttpRoutes>[0];
  const canonical = serializeCanonicalHttpRoutes(input);
  if (canonical.text === undefined) {
    // A route's field names the source that produced it: an index alone points into a generated file.
    const ordered = canonicalHttpRouteOrder(input.routes);
    const details = canonical.diagnostics
      .map((d) => {
        if (!d.field) return `[${d.code}] ${d.message}`;
        const index = /^routes\[(\d+)\]/.exec(d.field)?.[1];
        const source = index === undefined ? undefined : routeSource(ordered[Number(index)]);
        return `[${d.code}] ${d.field}${source ? ` (${source})` : ''}: ${d.message}`;
      })
      .join('; ');
    throw new Error(`HTTP route inventory validation failed: ${details}`);
  }
  const generatedPath = join(projectRoot, '.gen', ...HTTP_ROUTES_PATH.split('/'));
  mkdirSync(dirname(generatedPath), { recursive: true });
  writeFileSync(generatedPath, canonical.text);
  const committed = serializeCommittedHttpRoutes(input);
  if (committed.text !== undefined) writeIfChanged(committedPath, committed.text);
  return generatedPath;
}

/** The source a route came from, as a diagnostic names it: its evidence file, else its package and kind. */
function routeSource(route: { path: string; provenance: HttpRouteProvenance } | undefined): string | undefined {
  if (route === undefined) return undefined;
  const { evidencePath, package: owner, sourceKind } = route.provenance;
  return evidencePath ?? [owner, sourceKind, route.path].filter(Boolean).join(' ');
}

/**
 * Run the project's generate step: prepare `.gen`, run every preBuild hook,
 * and write the route inventory. A run that cannot tell which routes the
 * project serves throws {@link RoutesUnavailableError} before it writes the
 * inventory, so the committed copy keeps its bytes.
 */
export async function generate(options: GenerateOptions): Promise<GenerateResult> {
  ensureRealDirectory(join(options.projectRoot, '.gen'), options.clear ?? false);
  resetGeneratedFragments(options.projectRoot);
  const result = await runHooks(options);
  if (result.unavailable.length > 0) throw new RoutesUnavailableError(result.unavailable);
  const httpRoutes = await aggregateHttpRoutes(options.projectRoot);
  if (httpRoutes !== undefined) result.assets[HTTP_ROUTES_PATH] = httpRoutes;
  // The infra fragments the hooks wrote become the committed declaration, as
  // `putnami build` commits it: without it, a Bun-only project declares no
  // database and its tests get none.
  const infra = syncGeneratedRequirements(options.projectRoot);
  return { ...result, httpRoutes, infraRequirements: infra.path, infraWarnings: infra.warnings };
}
