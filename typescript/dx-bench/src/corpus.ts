/**
 * The agent corpus: a fixed list of tasks, each with a prompt, a starting
 * project and a checker that decides success without a model.
 *
 * A task is a directory under fixtures/corpus/ that holds:
 *
 * - task.json: its id, title, template, the framework packages the project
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
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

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
  /** The template under typescript/templates the project starts from. */
  template: string;
  /** The framework packages the project's package.json declares before the agent starts. */
  dependencies: string[];
  /** Project files, relative to the project, the agent must leave unchanged. */
  protected: string[];
  timeoutMinutes: number;
  /** The task directory. */
  dir: string;
  prompt: string;
  /** The hidden check, check/<id>.check.ts in the corpus. */
  check: string;
}

const TEMPLATES = ['typescript-server', 'typescript-web'];

/** Reads every task under `corpusDir`, in id order, and fails on a task that breaks the layout. */
export function loadCorpus(corpusDir: string): Task[] {
  const tasks: Task[] = [];
  for (const entry of readdirSync(corpusDir, { withFileTypes: true })) {
    if (entry.isDirectory() && existsSync(join(corpusDir, entry.name, 'task.json'))) {
      tasks.push(loadTask(join(corpusDir, entry.name)));
    }
  }
  if (!existsSync(join(corpusDir, CHECK_DIR, CHECK_HARNESS))) {
    throw new Error(`the corpus has no ${CHECK_DIR}/${CHECK_HARNESS}`);
  }
  return tasks.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
}

export function loadTask(dir: string): Task {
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
  if (!Array.isArray(raw.protected)) {
    fail('its protected files must be a list');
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
  if (!existsSync(join(dir, 'solution'))) {
    fail('it has no solution/');
  }
  return {
    id: raw.id as string,
    title: raw.title as string,
    template: raw.template as string,
    dependencies: raw.dependencies as string[],
    protected: raw.protected as string[],
    timeoutMinutes: raw.timeoutMinutes as number,
    dir,
    prompt: readFileSync(promptPath, 'utf8').trim(),
    check,
  };
}

/** How the agent works: with the Putnami CLI, or with Bun alone. */
export type Mode = 'cli' | 'bun';

/** The prompt an agent gets: the mode's preamble, then the task's own text. */
export function composePrompt(task: Pick<Task, 'prompt'>, mode: Mode): string {
  const preamble =
    mode === 'cli'
      ? 'You work in the Putnami workspace in the current directory. Its one project is `app/`, created from a template, with its dependencies installed. The `putnami` command is on PATH.'
      : 'You work in the Bun workspace in the current directory. Its one project is `app/`, with its dependencies installed. There is no `putnami` command: use `bun` directly, for example `bun test` in `app/`.';
  return `${preamble} Finish the task on your own, without asking questions.\n\n${task.prompt}\n`;
}
