/**
 * The agent corpus: a fixed list of tasks, each with a prompt, a starting
 * project and a checker that decides success without a model.
 *
 * A task is a directory under fixtures/corpus/ that holds:
 *
 * - task.json: its id, title, template (or `none`: the workspace starts
 *   with no project, and the agent creates it), the framework packages the project
 *   declares before the agent starts, the project files the agent must leave
 *   unchanged, and its time limit;
 * - prompt.md: what the agent is asked;
 * - setup/ (optional): files copied over the rendered project before the
 *   agent starts;
 * - solution/: a reference solution copied over the project by `--self-check`,
 *   which proves that the checker accepts a solved task and refuses the
 *   unsolved one.
 *
 * Its hidden check is check/<id>.check.ts, beside the helper every check
 * imports; the checker copies both into the project once the agent has
 * finished.
 */
import { createHash } from 'node:crypto';
import { cpSync, existsSync, readdirSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { PROJECT_EXTENSIONS } from './workspace';

/** The directory of the hidden checks and of the helper they import, in the corpus. */
export const CHECK_DIR = 'check';

/** The helper the hidden checks import. */
export const CHECK_HARNESS = 'harness.ts';

/**
 * The suffix of a hidden check in the corpus. It is no test file name, so the
 * benchmark's own `bun test` leaves the checks alone; the checker copies each
 * into the project as `<id>.check.test.ts`.
 */
export const CHECK_SUFFIX = '.check.ts';

export interface Task {
  id: string;
  title: string;
  /**
   * The template under typescript/templates the project starts from, or
   * `none`: the workspace starts with no project, and the agent creates it.
   */
  template: string;
  /** The framework packages the project's package.json declares before the agent starts. */
  dependencies: string[];
  /**
   * More projects of the workspace, by their path in the project, which the
   * task's setup writes, such as a generated client nested in it.
   */
  projects: string[];
  /** More extensions the workspace loads, by source path, among the ones the benchmark links. */
  extensions: string[];
  /** Project files, relative to the project, the agent must leave unchanged. */
  protected: string[];
  /** What the project's source must hold once the agent has finished, such as the guard a task names. */
  requires: Requirement[];
  timeoutMinutes: number;
  /** The task directory. */
  dir: string;
  prompt: string;
  /** The hidden check, check/<id>.check.ts in the corpus. */
  check: string;
}

/** A pattern a TypeScript file under `path` of the project must match. */
export interface Requirement {
  describe: string;
  path: string;
  pattern: string;
}

/** The template of a task whose workspace starts with no project. */
export const NO_TEMPLATE = 'none';

const TEMPLATES = ['typescript-server', 'typescript-web', NO_TEMPLATE];

/** Reads every task under `corpusDir`, in id order, and fails on a task that breaks the layout. */
export function loadCorpus(corpusDir: string, options: { solutions?: boolean } = {}): Task[] {
  const tasks: Task[] = [];
  for (const entry of readdirSync(corpusDir, { withFileTypes: true })) {
    if (entry.isDirectory() && existsSync(join(corpusDir, entry.name, 'task.json'))) {
      tasks.push(loadTask(join(corpusDir, entry.name), options));
    }
  }
  if (!existsSync(join(corpusDir, CHECK_DIR, CHECK_HARNESS))) {
    throw new Error(`the corpus has no ${CHECK_DIR}/${CHECK_HARNESS}`);
  }
  return tasks.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
}

export function loadTask(dir: string, options: { solutions?: boolean } = {}): Task {
  const raw = JSON.parse(readFileSync(join(dir, 'task.json'), 'utf8')) as Partial<Task>;
  const name = dir.split(/[\\/]/).pop() ?? dir;
  const fail = (reason: string): never => {
    throw new Error(`corpus task ${name}: ${reason}`);
  };
  if (raw.id !== name) {
    fail(`its id ${JSON.stringify(raw.id)} is not its directory name`);
  }
  if (typeof raw.title !== 'string' || raw.title === '') {
    fail('it has no title');
  }
  if (!TEMPLATES.includes(raw.template ?? '')) {
    fail(`its template ${JSON.stringify(raw.template)} is none of ${TEMPLATES.join(', ')}`);
  }
  if (!Array.isArray(raw.dependencies) || raw.dependencies.some((dep) => !dep.startsWith('@putnami/'))) {
    fail('its dependencies must be a list of @putnami/ packages');
  }
  const projects = raw.projects ?? [];
  if (!Array.isArray(projects) || projects.some((path) => typeof path !== 'string' || !isNestedPath(path))) {
    fail('its projects must be a list of paths inside the project');
  }
  const extensions = raw.extensions ?? [];
  if (!Array.isArray(extensions) || extensions.some((extension) => !PROJECT_EXTENSIONS.includes(extension))) {
    fail(`its extensions must be a list among ${PROJECT_EXTENSIONS.join(', ')}`);
  }
  if (!Array.isArray(raw.protected)) {
    fail('its protected files must be a list');
  }
  if (
    raw.template === NO_TEMPLATE &&
    ((raw.dependencies ?? []).length > 0 ||
      projects.length > 0 ||
      (raw.protected ?? []).length > 0 ||
      existsSync(join(dir, 'setup')))
  ) {
    fail('with no template, it has no project to declare dependencies, projects, protected files or setup/ on');
  }
  const requires = raw.requires ?? [];
  if (
    !Array.isArray(requires) ||
    requires.some((r) => typeof r.describe !== 'string' || typeof r.path !== 'string' || !isPattern(r.pattern))
  ) {
    fail('its requires must be a list of { describe, path, pattern } with a valid pattern');
  }
  if (typeof raw.timeoutMinutes !== 'number' || raw.timeoutMinutes <= 0) {
    fail('its timeoutMinutes must be above zero');
  }
  const promptPath = join(dir, 'prompt.md');
  if (!existsSync(promptPath)) {
    fail('it has no prompt.md');
  }
  const check = join(dir, '..', CHECK_DIR, `${name}${CHECK_SUFFIX}`);
  if (!existsSync(check)) {
    fail(`the corpus has no ${CHECK_DIR}/${name}${CHECK_SUFFIX}`);
  }
  if (options.solutions !== false && !existsSync(join(dir, 'solution'))) {
    fail('it has no solution/');
  }
  return {
    id: raw.id as string,
    title: raw.title as string,
    template: raw.template as string,
    dependencies: raw.dependencies as string[],
    projects,
    extensions,
    protected: raw.protected as string[],
    requires,
    timeoutMinutes: raw.timeoutMinutes as number,
    dir,
    prompt: readFileSync(promptPath, 'utf8').trim(),
    check,
  };
}

/** A relative path that stays inside the project and is not the project itself. */
function isNestedPath(path: string): boolean {
  const normalized = posix.normalize(path);
  return normalized !== '.' && !normalized.startsWith('/') && !normalized.startsWith('..');
}

function isPattern(value: unknown): boolean {
  if (typeof value !== 'string') {
    return false;
  }
  try {
    new RegExp(value);
    return true;
  } catch {
    return false;
  }
}

/**
 * The SHA-256 of every file of the corpus, its path and its content, which a
 * result records: two results with one digest ran the same tasks and checks.
 */
export function corpusDigest(corpusDir: string): string {
  const hash = createHash('sha256');
  hashTree(hash, corpusDir, '');
  return hash.digest('hex');
}

/**
 * The SHA-256 of what one task runs and is judged with: its directory, its
 * hidden check and the helper every check imports. Two results whose digests
 * of a task agree ran that task the same way, whatever else their corpora
 * held, so adding a task leaves the others comparable.
 */
export function taskDigest(corpusDir: string, id: string): string {
  const hash = createHash('sha256');
  if (existsSync(join(corpusDir, id))) {
    hashTree(hash, corpusDir, id);
  }
  for (const file of [`${CHECK_DIR}/${id}${CHECK_SUFFIX}`, `${CHECK_DIR}/${CHECK_HARNESS}`]) {
    if (existsSync(join(corpusDir, file))) {
      hash.update(`${file}\0`);
      hash.update(readFileSync(join(corpusDir, file)));
      hash.update('\0');
    }
  }
  return hash.digest('hex');
}

/** Hashes every file under `start` of `corpusDir`, its path and its content, in name order. */
function hashTree(hash: ReturnType<typeof createHash>, corpusDir: string, start: string): void {
  const walk = (rel: string) => {
    const entries = readdirSync(join(corpusDir, rel), { withFileTypes: true }).sort((a, b) =>
      a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
    );
    for (const entry of entries) {
      const child = rel === '' ? entry.name : `${rel}/${entry.name}`;
      if (entry.isDirectory()) {
        walk(child);
      } else {
        hash.update(`${child}\0`);
        hash.update(readFileSync(join(corpusDir, child)));
        hash.update('\0');
      }
    }
  };
  walk(start);
}

/**
 * Copies the corpus to `dest` for one run of the benchmark, without the
 * reference solutions unless `solutions` asks for them: a harness must not
 * find an answer it could copy.
 */
export function snapshotCorpus(corpusDir: string, dest: string, solutions: boolean): void {
  cpSync(corpusDir, dest, {
    recursive: true,
    filter: (source) => solutions || !/[\\/]solution([\\/]|$)/.test(source.slice(corpusDir.length)),
  });
}

/** How the agent works: with the Putnami CLI, or with Bun alone. */
export type Mode = 'cli' | 'bun';

/**
 * The prompt an agent gets: the mode's preamble, then the task's own text. A
 * task with no template starts in a workspace that holds no project yet.
 */
export function composePrompt(task: Pick<Task, 'prompt'> & Partial<Pick<Task, 'template'>>, mode: Mode): string {
  const empty = task.template === NO_TEMPLATE;
  const preamble =
    mode === 'cli'
      ? empty
        ? 'You work in the Putnami workspace in the current directory. It holds no project yet: the project you make lives in `app/`. The `putnami` command is on PATH.'
        : 'You work in the Putnami workspace in the current directory. Its one project is `app/`, created from a template, with its dependencies installed. The `putnami` command is on PATH.'
      : empty
        ? 'You work in the Bun workspace in the current directory. It holds no project yet: the project you make lives in `app/`. There is no `putnami` command: use `bun` directly.'
        : 'You work in the Bun workspace in the current directory. Its one project is `app/`, with its dependencies installed. There is no `putnami` command: use `bun` directly, for example `bun test` in `app/`.';
  return `${preamble} Finish the task on your own, without asking questions.\n\n${task.prompt}\n`;
}
