/**
 * What an agent run did, read from its harness's transcript: the tool calls
 * by kind, the distinct files it read and their bytes, the commands it ran
 * and their exit status, and the turn of its first passing test command.
 *
 * The harness is a run-time parameter, so the benchmark reads its transcript
 * through a reader the run names with `--transcript`:
 *
 * - `none` (the default): no transcript is read, and the run records no
 *   activity;
 * - `jsonl`: a stream of JSON objects, one per line, on the harness's
 *   standard output, or in the file at `DX_BENCH_TRANSCRIPT_FILE` when the
 *   harness writes one there. A line whose `type` is `assistant` carries a
 *   `message` with an optional `id` and a `content` array; each block of it
 *   whose `type` is `tool_use` is a tool call with an `id`, a `name` and an
 *   `input`. A line whose `type` is `user` carries the tool results the same
 *   way: blocks whose `type` is `tool_result`, with the `tool_use_id` they
 *   answer, a `content` (text, or an array of text blocks) and an optional
 *   `is_error`, true when the call failed. Every other line, such as system
 *   lines, partial stream events or the result, is skipped. Several lines with one message
 *   `id` are one turn, the shape a streaming harness prints.
 *
 * The transcript itself never enters a result, since it can name the
 * harness and the model: only the aggregated activity does, which holds no
 * text of the transcript but the paths of the files read in the workspace
 * and in the Putnami packages. Tool calls are counted by kind, not by the
 * harness's tool names: a `read` is a call whose input names a `file_path`
 * or a `path` and whose name says it reads (read, view, open, cat) or whose
 * `command` is `view`; a `command` is a call whose input has a `command`
 * string and no path; a `search` or an `edit` is a call whose name says so;
 * the rest is `other`. A file a shell command prints (see `shellReads`)
 * also counts as read, and the command still counts as a command.
 *
 * What learning the framework costs is what the agent did before it wrote
 * its first source file (see `learningOf`): the tool calls, the bytes of
 * tool output they put in its context, and the documents it read.
 */
import { existsSync, readFileSync, realpathSync, statSync } from 'node:fs';
import { homedir } from 'node:os';
import { isAbsolute, join, relative, resolve } from 'node:path';

export const TRANSCRIPT_READERS = ['none', 'jsonl'] as const;
export type TranscriptReader = (typeof TRANSCRIPT_READERS)[number];

/**
 * The version of the activity a run records. It changes when what the
 * activity counts changes, apart from the agent benchmark's version: two
 * activities of different versions are not printed side by side.
 */
export const ACTIVITY_VERSION = 3;

/** Where a file read lies. */
export const FILE_AREAS = ['workspace', 'putnamiAiMd', 'putnamiOther', 'other'] as const;
export type FileArea = (typeof FILE_AREAS)[number];

export const COMMAND_KINDS = ['test', 'build', 'install', 'other'] as const;
export type CommandKind = (typeof COMMAND_KINDS)[number];

export const TOOL_KINDS = ['read', 'edit', 'search', 'command', 'other'] as const;
export type ToolKind = (typeof TOOL_KINDS)[number];

export interface FileRead {
  /**
   * The path relative to the task's workspace, or from `@putnami/` for a
   * Putnami package file; none for a file elsewhere, whose path could name
   * the harness or the user.
   */
  path?: string;
  area: FileArea;
  /** The file's size at the end of the run, or the length of what the tool returned when it is gone. */
  bytes: number;
  /** How many calls read it. */
  reads: number;
}

export interface CommandRun {
  /** The turn that ran it, from 1. */
  turn: number;
  kind: CommandKind;
  /**
   * The exit code the result states, else 1 for a result marked as an error
   * and 0 for another; null for a call without a result.
   */
  exitCode: number | null;
  /**
   * Where the exit code comes from: `stated` when the result gives it, `flag`
   * when it is read from the result's error flag alone; absent without a result.
   */
  exitFrom?: 'stated' | 'flag';
  /**
   * For a test command, whether its tests passed: known only when the exit
   * code is the test's, so null when a later command of a pipe or a `;`
   * list, such as `bun test | tail`, sets it.
   */
  testPassed?: boolean | null;
}

export interface Activity {
  version: number;
  /** The assistant turns of the transcript. */
  turns: number;
  /** The tool calls by kind. */
  toolCalls: Record<ToolKind, number>;
  files: FileRead[];
  /** The distinct files read and their bytes, by area. */
  filesByArea: Record<FileArea, { files: number; bytes: number }>;
  commands: CommandRun[];
  /** The commands run, by kind. */
  commandsByKind: Record<CommandKind, number>;
  /** The turn of the first test command whose tests passed, or null when none did. */
  firstPassingTestTurn: number | null;
  /**
   * The turns spent on regenerating a generated client: a turn that runs
   * `client-generate`, or a command whose output reports that a build
   * refreshed a generated output, such as the committed contract, and stopped
   * on its drift. `tokens` adds up the usage of those turns' messages, or is
   * null when the transcript gives no usage for one of them.
   */
  regeneration: { turns: number; tokens: number | null };
  /**
   * What the agent did before it wrote its first source file: the turn of
   * the call that wrote it, or null when no call did, and the tool calls
   * before that one and the bytes of their results, or of every call of the
   * run when none wrote a source file.
   */
  learning: { firstSourceTurn: number | null; toolCalls: number; outputBytes: number };
  /**
   * The documents the agent read: the distinct Markdown and text files, and
   * the calls that fetched a URL, with the bytes of each.
   */
  documents: { files: number; bytes: number; fetches: number; fetchBytes: number };
}

/** The files a source write names: code, styles and SQL, not documents or manifests. */
export const SOURCE_FILE = /\.(ts|tsx|js|jsx|mjs|cjs|css|sql)$/;

/** A shell command that fetches a URL: `curl` or `wget` with an http(s) address. */
export const FETCH_COMMAND = /(^|[\s;&|(])(curl|wget)\s[^\n;|&]*https?:\/\//;

/** The files a document read names. */
export const DOCUMENT_FILE = /\.(md|mdx|txt)$/i;

/** What a build prints when it refreshed a generated output and stopped on its drift (generated-output-drift). */
export const DRIFT = /generated-output-drift|differs from the bytes present before the task ran/;

/** A command that regenerates a client: the client generator's own command. */
const REGENERATE = /\bclient-generate\b/;

const READ_TOOL = /read|view|open|^cat$/i;
const SEARCH_TOOL = /grep|glob|search|find|list|^ls$/i;
const EDIT_TOOL = /edit|write|replace|patch|create|insert/i;

/**
 * Reads the activity of a run from its transcript, or none when the reader
 * is `none` or the transcript holds no assistant turn. `workspace` is the
 * task's workspace directory, which relative paths resolve against.
 */
export function readActivity(
  reader: TranscriptReader,
  stdout: string,
  transcriptFile: string,
  workspace: string,
): Activity | null {
  if (reader === 'none') {
    return null;
  }
  const text = existsSync(transcriptFile) ? readFileSync(transcriptFile, 'utf8') : stdout;
  return summarizeTranscript(text, workspace);
}

interface Call {
  turn: number;
  name: string;
  input: Record<string, unknown>;
  result?: { text: string; isError: boolean; exitCode: number | null };
}

/** The activity of a JSONL transcript, or null when it holds no assistant turn. */
export function summarizeTranscript(text: string, workspace: string): Activity | null {
  const calls = new Map<string, Call>();
  const order: Call[] = [];
  const turnIds = new Map<string, number>();
  const turnTokens = new Map<number, number>();
  let turns = 0;
  for (const line of text.split('\n')) {
    const event = parseLine(line);
    const message = event && object(event['message']);
    // A sub-agent's lines name the tool call that started it: its turns and calls are not the agent's.
    if (!event || !message || (typeof event['parent_tool_use_id'] === 'string' && event['parent_tool_use_id'] !== '')) {
      continue;
    }
    const blocks = Array.isArray(message['content']) ? message['content'].map(object) : [];
    if (event['type'] === 'assistant') {
      const id = typeof message['id'] === 'string' ? message['id'] : undefined;
      let turn = id === undefined ? undefined : turnIds.get(id);
      if (turn === undefined) {
        turn = ++turns;
        if (id !== undefined) {
          turnIds.set(id, turn);
        }
      }
      const tokens = usageTokens(message['usage']);
      if (tokens !== null) {
        // A streaming harness prints a message again as it grows: its last usage is the message's.
        turnTokens.set(turn, tokens);
      }
      for (const block of blocks) {
        if (block?.['type'] !== 'tool_use' || typeof block['name'] !== 'string') {
          continue;
        }
        const input = object(block['input']) ?? {};
        const known = typeof block['id'] === 'string' ? calls.get(block['id']) : undefined;
        if (known) {
          // A harness that prints a message again as it grows repeats its tool calls: one call, the latest input.
          known.input = input;
          continue;
        }
        const call: Call = { turn, name: block['name'], input };
        order.push(call);
        if (typeof block['id'] === 'string') {
          calls.set(block['id'], call);
        }
      }
    } else if (event['type'] === 'user') {
      for (const block of blocks) {
        if (block?.['type'] !== 'tool_result' || typeof block['tool_use_id'] !== 'string') {
          continue;
        }
        const call = calls.get(block['tool_use_id']);
        if (call) {
          const resultText = contentText(block['content']);
          call.result = {
            text: resultText,
            isError: block['is_error'] === true,
            exitCode: statedExitCode(block, event, resultText, block['is_error'] === true),
          };
        }
      }
    }
  }
  if (turns === 0) {
    return null;
  }
  return aggregate(order, turns, workspace, turnTokens);
}

/** The tokens a message's `usage` counts, input, output and cache, or null without one. */
function usageTokens(value: unknown): number | null {
  const usage = object(value);
  if (!usage) {
    return null;
  }
  const keys = ['input_tokens', 'output_tokens', 'cache_read_input_tokens', 'cache_creation_input_tokens'];
  let total = 0;
  let any = false;
  for (const key of keys) {
    if (typeof usage[key] === 'number') {
      total += usage[key] as number;
      any = true;
    }
  }
  return any ? total : null;
}

/** The kind of a tool call, from its input and its name, never from the name alone when the input says more. */
export function toolKind(name: string, input: Record<string, unknown>): ToolKind {
  const path = input['file_path'] ?? input['path'];
  const command = input['command'];
  if (typeof path === 'string' && (READ_TOOL.test(name) || command === 'view')) {
    return 'read';
  }
  if (typeof command === 'string' && typeof path !== 'string') {
    return 'command';
  }
  if (SEARCH_TOOL.test(name)) {
    return 'search';
  }
  if (EDIT_TOOL.test(name) || typeof path === 'string') {
    return 'edit';
  }
  return 'other';
}

function aggregate(
  order: readonly Call[],
  turns: number,
  given: string,
  turnTokens: ReadonlyMap<number, number>,
): Activity {
  // The harness may see the workspace through its real path or through the link the benchmark made it under.
  const workspace = realPath(resolve(given));
  const locate = (path: string, cwd: string) => normalizePath(path, cwd, resolve(given), workspace);
  const toolCalls = Object.fromEntries(TOOL_KINDS.map((kind) => [kind, 0])) as Record<ToolKind, number>;
  const files = new Map<string, FileRead>();
  const commands: CommandRun[] = [];
  const regenerationTurns = new Set<number>();
  const firstSource = order.findIndex((call) => writesSource(call, resolve(given), workspace, locate));
  const before = firstSource === -1 ? order : order.slice(0, firstSource);
  const learning = {
    firstSourceTurn: firstSource === -1 ? null : (order[firstSource] as Call).turn,
    toolCalls: before.length,
    outputBytes: before.reduce((sum, call) => sum + Buffer.byteLength(call.result?.text ?? ''), 0),
  };
  const fetches = order.filter(
    (call) =>
      typeof call.input['url'] === 'string' ||
      (toolKind(call.name, call.input) === 'command' && FETCH_COMMAND.test(call.input['command'] as string)),
  );
  const documents = { files: 0, bytes: 0, fetches: fetches.length, fetchBytes: 0 };
  for (const call of fetches) {
    documents.fetchBytes += Buffer.byteLength(call.result?.text ?? '');
  }
  for (const call of order) {
    const kind = toolKind(call.name, call.input);
    toolCalls[kind]++;
    if (kind === 'command') {
      const command = call.input['command'] as string;
      const exitCode = call.result ? (call.result.exitCode ?? (call.result.isError ? 1 : 0)) : null;
      const run: CommandRun = { turn: call.turn, kind: classifyCommand(command), exitCode };
      if (call.result) {
        run.exitFrom = call.result.exitCode === null ? 'flag' : 'stated';
      }
      if (run.kind === 'test') {
        // A test started in the background has not finished when its call returns.
        const background = call.input['run_in_background'] === true;
        run.testPassed = exitCode === null || background || !testStatusKnown(command) ? null : exitCode === 0;
      }
      commands.push(run);
      if (REGENERATE.test(command) || DRIFT.test(call.result?.text ?? '')) {
        regenerationTurns.add(call.turn);
      }
      for (const path of shellReads(command, resolve(given))) {
        // A file the shell printed counts only while it exists: the output mixes it with the rest.
        const absolute = locate(path, workspace);
        readFile(absolute, () => fileBytes(absolute, undefined));
      }
    } else if (kind === 'read' && call.result?.isError !== true) {
      // A read that failed read nothing.
      const absolute = locate((call.input['file_path'] ?? call.input['path']) as string, workspace);
      readFile(absolute, () => fileBytes(absolute, call));
    }
  }
  function readFile(absolute: string, size: (absolute: string) => number | null): void {
    const known = files.get(absolute);
    if (known) {
      known.reads++;
      return;
    }
    const bytes = size(absolute);
    if (bytes !== null) {
      const area = fileArea(absolute, workspace);
      const shown = displayPath(absolute, workspace, area);
      files.set(absolute, { ...(shown === undefined ? {} : { path: shown }), area, bytes, reads: 1 });
      if (DOCUMENT_FILE.test(absolute)) {
        documents.files++;
        documents.bytes += bytes;
      }
    }
  }
  const filesByArea = Object.fromEntries(FILE_AREAS.map((area) => [area, { files: 0, bytes: 0 }])) as Record<
    FileArea,
    { files: number; bytes: number }
  >;
  for (const file of files.values()) {
    filesByArea[file.area].files++;
    filesByArea[file.area].bytes += file.bytes;
  }
  const commandsByKind = Object.fromEntries(COMMAND_KINDS.map((kind) => [kind, 0])) as Record<CommandKind, number>;
  for (const command of commands) {
    commandsByKind[command.kind]++;
  }
  const firstPass = commands.find((c) => c.testPassed === true);
  const order2 = (file: FileRead) => `${FILE_AREAS.indexOf(file.area)}:${file.path ?? ''}`;
  return {
    version: ACTIVITY_VERSION,
    turns,
    toolCalls,
    files: [...files.values()].sort((a, b) => order2(a).localeCompare(order2(b))),
    filesByArea,
    commands,
    commandsByKind,
    firstPassingTestTurn: firstPass?.turn ?? null,
    regeneration: { turns: regenerationTurns.size, tokens: regenerationTokens(regenerationTurns, turnTokens) },
    learning,
    documents,
  };
}

/**
 * Whether a call writes a source file of the workspace (SOURCE_FILE), outside
 * `node_modules`, `.git` and `.putnami`: an edit call that names one, or a
 * shell command that redirects its output to one or hands it to `tee`
 * (`shellWrites`). A file a command such as `putnami projects create` renders
 * from a template is the template's, not the agent's.
 */
function writesSource(
  call: Call,
  linked: string,
  workspace: string,
  locate: (path: string, cwd: string) => string,
): boolean {
  const kind = toolKind(call.name, call.input);
  if (call.result?.isError === true) {
    return false;
  }
  let paths: string[] = [];
  if (kind === 'edit') {
    const path = call.input['file_path'] ?? call.input['path'] ?? call.input['notebook_path'];
    paths = typeof path === 'string' ? [path] : [];
  } else if (kind === 'command') {
    paths = shellWrites(call.input['command'] as string, linked);
  }
  return paths.some((path) => {
    const absolute = locate(path, workspace);
    const rel = relative(workspace, absolute);
    return (
      rel !== '' &&
      !rel.startsWith('..') &&
      !isAbsolute(rel) &&
      !/(^|\/)(node_modules|\.git|\.putnami)\//.test(rel) &&
      SOURCE_FILE.test(rel)
    );
  });
}

/**
 * The files a shell command writes: the target of each output redirection
 * (`> a.ts`, `>> a.ts`, `>a.ts`, `>| a.ts`, `&> a.ts`, `&>a.ts`) and each
 * file `tee` names, following the command's `cd` steps from the workspace.
 * `/dev/` paths, file descriptors (`2>&1`) and globs are no files. Words are
 * split on blanks with their quotes dropped, so a quoted path with a blank in
 * it is cut at the blank, and a `>` inside a quoted argument, such as a
 * commit message, reads as a redirection.
 */
export function shellWrites(command: string, workspace: string): string[] {
  let cwd = workspace;
  const writes: string[] = [];
  const add = (word: string) => {
    if (word === '' || word.startsWith('/dev/') || word.startsWith('&') || /[*?[\]{}]/.test(word)) {
      return;
    }
    writes.push(word.startsWith('~') || word.startsWith('$') ? word : resolve(cwd, word));
  };
  // `>|` overrides noclobber: a redirection, not a pipe.
  for (const segment of withoutHeredocs(command)
    .replaceAll('>|', '>')
    .split(/&&|\|\||[;|\n]/)) {
    const words = segment
      .trim()
      .split(/\s+/)
      .map((raw) => raw.replaceAll(/["'()]/g, ''))
      .filter((word) => word !== '');
    const program = (words[0] ?? '').split('/').pop() ?? '';
    if (program === 'cd' && words[1]) {
      cwd = resolve(cwd, words[1]);
      continue;
    }
    for (let i = 0; i < words.length; i++) {
      const word = words[i] as string;
      const joined = /^(?:\d*|&)>>?(.+)$/.exec(word);
      if (/^(?:\d*|&)>>?$/.test(word)) {
        add(words[i + 1] ?? '');
        i++;
      } else if (joined && !joined[1]?.startsWith('&')) {
        add(joined[1] as string);
      }
    }
    if (program === 'tee') {
      for (const word of words.slice(1)) {
        if (!word.startsWith('-') && !/^\d*[<>&]/.test(word)) {
          add(word);
        }
      }
    }
  }
  return writes;
}

function regenerationTokens(turns: ReadonlySet<number>, turnTokens: ReadonlyMap<number, number>): number | null {
  let total = 0;
  for (const turn of turns) {
    const tokens = turnTokens.get(turn);
    if (tokens === undefined) {
      return null;
    }
    total += tokens;
  }
  return total;
}

const PRINTERS = new Set(['cat', 'head', 'tail', 'less', 'more', 'bat', 'nl', 'sed']);

/** A redirection operator standing alone: it takes the next word as its target. */
const LONE_REDIRECT = /^\d*(>>?|>\||&>>?|<<?<?-?|<>)$/;

/**
 * The command without the bodies of its here-documents: the lines after a
 * `<<DELIMITER` up to the line that holds the delimiter alone are text the
 * command feeds, not commands it runs.
 */
export function withoutHeredocs(command: string): string {
  const kept: string[] = [];
  let delimiter: string | undefined;
  for (const line of command.split('\n')) {
    if (delimiter !== undefined) {
      if (line.trim() === delimiter) {
        delimiter = undefined;
      }
      continue;
    }
    kept.push(line);
    const opened = /<<-?\s*(['"]?)([\w.-]+)\1/.exec(line);
    if (opened && !/<<</.test(line)) {
      delimiter = opened[2];
    }
  }
  return kept.join('\n');
}

/**
 * The files a shell command prints with `cat`, `head`, `tail`, `less`,
 * `more`, `bat`, `nl` or `sed -n`, as absolute paths, following the `cd`
 * steps before them from the workspace. Flags, a count after `head` or
 * `tail`'s `-n` or `-c`, the script of `sed`, redirections and their
 * targets, here-document bodies, `/dev/` paths and globs are no files.
 * Whatever reads its standard input, such as `| tail -25`, reads no file.
 */
export function shellReads(command: string, workspace: string): string[] {
  let cwd = workspace;
  const reads: string[] = [];
  for (const segment of withoutHeredocs(command).split(/&&|\|\||[;|\n]/)) {
    const words: string[] = [];
    let target = false;
    for (const raw of segment.trim().split(/\s+/)) {
      const word = raw.replaceAll(/["'()]/g, '');
      if (word === '' || target) {
        target = false;
        continue;
      }
      if (LONE_REDIRECT.test(word)) {
        target = true;
      } else if (!/^\d*[<>&]/.test(word)) {
        words.push(word);
      }
    }
    const program = (words[0] ?? '').split('/').pop() ?? '';
    if (program === 'cd' && words[1]) {
      cwd = resolve(cwd, words[1]);
      continue;
    }
    const quiet = (word: string) => /^-[a-zA-Z]*n[a-zA-Z]*$/.test(word);
    if (!PRINTERS.has(program) || (program === 'sed' && !words.some(quiet))) {
      continue;
    }
    const counts = program === 'head' || program === 'tail';
    let script = program === 'sed' && !words.includes('-e');
    let skipNext = false;
    for (const word of words.slice(1)) {
      if (skipNext) {
        skipNext = false;
        continue;
      }
      if ((counts && (word === '-n' || word === '-c')) || (program === 'sed' && word === '-e')) {
        skipNext = true;
        continue;
      }
      if (word.startsWith('-')) {
        continue;
      }
      if (script) {
        script = false;
        continue;
      }
      if (word.startsWith('/dev/') || /[*?[\]{}]/.test(word)) {
        continue;
      }
      reads.push(word.startsWith('~') || word.startsWith('$') ? word : resolve(cwd, word));
    }
  }
  return reads;
}

/** Splits a command into the pieces whose exit status the next one hides: by `;`, `|`, `||` and newline, not `&&`. */
function exitPieces(command: string): string[] {
  return withoutHeredocs(command)
    .replaceAll('&&', '\u0000')
    .split(/\|\||[;|\n]/)
    .map((piece) => piece.replaceAll('\u0000', '&&'))
    .filter((piece) => piece.trim() !== '');
}

/**
 * Whether a test command's exit code is its tests' own: every test it runs
 * lies in its last piece, where an `&&` chain exits 0 only when each step
 * did. `bun test | tail` and `bun test; echo done` exit with what follows.
 */
export function testStatusKnown(command: string): boolean {
  // A command sent to the background with a lone `&` returns before it ends.
  if (/(^|[^&>|])&(?![&>])/.test(withoutHeredocs(command).replaceAll(/\d*>&\d*/g, ''))) {
    return false;
  }
  const pieces = exitPieces(command);
  return pieces.slice(0, -1).every((piece) => classifyCommand(piece) !== 'test');
}

/**
 * The kind of a shell command: `test` when it runs tests, else `build` when
 * it builds or type-checks, else `install` when it installs or adds
 * dependencies, else `other`. A command that does several is counted by the
 * first of these it does.
 */
export function classifyCommand(command: string): CommandKind {
  const verbs = withoutHeredocs(command)
    .split(/&&|\|\||[;|\n]/)
    .flatMap((segment) => segmentVerbs(segment.trim().split(/\s+/)));
  if (verbs.some((verb) => verb === 'test')) {
    return 'test';
  }
  if (verbs.some((verb) => verb === 'build' || verb === 'tsc' || verb === 'typecheck')) {
    return 'build';
  }
  if (verbs.some((verb) => verb === 'install' || verb === 'add' || verb === 'i' || verb === 'ci')) {
    return 'install';
  }
  return 'other';
}

const TOOLS = new Set(['putnami', 'putnamiw', 'bun', 'bunx', 'npm', 'npx', 'pnpm', 'yarn']);
const PREFIXES = new Set(['time', 'exec', 'env', 'nice', 'command', 'nohup']);
const SHELLS = new Set(['sh', 'bash', 'zsh']);

/**
 * The verbs one shell segment runs: the words after a package tool or the
 * Putnami CLI (`bun test`, `npm run build`, `putnami lint,test`), or the
 * program itself for a direct `tsc`, `vitest` or `jest`. A word that only
 * names a path, such as `cat test/a.ts`, is no verb. Variable assignments,
 * wrappers such as `env`, `time` or `timeout 300`, a subshell's parenthesis
 * and quotes are skipped, and `sh -c` reads the words it runs.
 */
function segmentVerbs(raw: readonly string[]): string[] {
  const words = raw.map((word) => word.replaceAll(/["'()]/g, '')).filter((word) => word !== '');
  for (;;) {
    const first = words[0] ?? '';
    if (/^\w+=/.test(first) || PREFIXES.has(first)) {
      words.shift();
    } else if (first === 'timeout') {
      words.shift();
      while (words[0]?.startsWith('-')) {
        words.shift();
      }
      words.shift();
    } else {
      break;
    }
  }
  const program = (words[0] ?? '').split('/').pop() ?? '';
  if (words.some((word) => word === '--help' || word === '-h' || word === '--dry-run')) {
    // Prints what it would do: runs nothing.
    return [];
  }
  if (SHELLS.has(program) && words[1] === '-c') {
    return segmentVerbs(words.slice(2));
  }
  if (program === 'tsc') {
    return ['tsc'];
  }
  if (program === 'vitest' || program === 'jest') {
    return ['test'];
  }
  if (!TOOLS.has(program)) {
    return [];
  }
  const verbs: string[] = [];
  for (const word of words.slice(1)) {
    if (word.startsWith('-') || ((program === 'putnami' || program === 'putnamiw') && word === 'ci')) {
      continue;
    }
    if (word.includes('/') || word.includes('.')) {
      break;
    }
    verbs.push(
      ...word
        .split(',')
        .map((verb) => verb.split(':')[0] ?? verb)
        .map((verb) => (verb === 'tests' || verb === 'vitest' || verb === 'jest' ? 'test' : verb)),
    );
    if (verbs.length >= 3) {
      break;
    }
  }
  return verbs;
}

/**
 * The absolute, normalized path of a file a call names, relative paths
 * from `cwd` and `~` from the home directory, with symbolic links resolved
 * when it exists, or the link prefix of the workspace replaced by its real
 * path when it does not.
 */
function normalizePath(path: string, cwd: string, linked: string, real: string): string {
  let expanded = path === '~' || path.startsWith('~/') ? join(homedir(), path.slice(1)) : path;
  expanded = expanded.replace(/^\$(HOME\b|\{HOME\})/, homedir());
  if (expanded.startsWith('~') || expanded.startsWith('$')) {
    // Another user's home or a variable the benchmark cannot expand: somewhere outside, never the workspace.
    return join('/', UNRESOLVED, expanded);
  }
  const absolute = resolve(cwd, expanded);
  if (existsSync(absolute)) {
    return realPath(absolute);
  }
  const rel = relative(linked, absolute);
  return rel !== '' && !rel.startsWith('..') && !isAbsolute(rel) ? join(real, rel) : absolute;
}

/** The directory an unresolvable path is placed under: no file exists there, and it lies outside every workspace. */
const UNRESOLVED = '\u0000unresolved';

function realPath(path: string): string {
  try {
    return realpathSync(path);
  } catch {
    return path;
  }
}

/** Where a file lies: the workspace, a Putnami package's AI.md, another Putnami package file, or elsewhere. */
export function fileArea(absolute: string, workspace: string): FileArea {
  const normalized = absolute.replaceAll('\\', '/');
  const putnami = /(^|\/)node_modules\/@putnami\/[^/]+\/(.+)$/.exec(normalized);
  if (putnami) {
    return putnami[2] === 'AI.md' ? 'putnamiAiMd' : 'putnamiOther';
  }
  const rel = relative(workspace, absolute);
  if (rel !== '' && !rel.startsWith('..') && !isAbsolute(rel) && !/(^|\/)node_modules\//.test(rel)) {
    return 'workspace';
  }
  return 'other';
}

function displayPath(absolute: string, workspace: string, area: FileArea): string | undefined {
  if (area === 'workspace') {
    return relative(workspace, absolute);
  }
  if (area === 'putnamiAiMd' || area === 'putnamiOther') {
    const normalized = absolute.replaceAll('\\', '/');
    return normalized.slice(normalized.lastIndexOf('node_modules/@putnami/') + 'node_modules/'.length);
  }
  return undefined;
}

/** The file's size at the end of the run, what the tool returned when it is gone, or null for a directory. */
function fileBytes(absolute: string, call: Call | undefined): number | null {
  try {
    const stat = statSync(absolute);
    if (stat.isDirectory()) {
      return null;
    }
    if (stat.isFile()) {
      return stat.size;
    }
  } catch {
    // Gone by the end of the run: what the tool returned is all there is.
  }
  return call ? Buffer.byteLength(call.result?.text ?? '') : null;
}

/**
 * The exit code a tool result states: a numeric field on the block or the
 * line's result, or, for an error result, an "exit code N" line. A result
 * that is no error and states no field exited 0, whatever its output says.
 */
function statedExitCode(
  block: Record<string, unknown>,
  event: Record<string, unknown>,
  text: string,
  isError: boolean,
): number | null {
  const detail = object(event['tool_use_result']);
  for (const value of [block['exit_code'], block['exitCode'], detail?.['exit_code'], detail?.['exitCode']]) {
    if (typeof value === 'number' && Number.isInteger(value)) {
      return value;
    }
  }
  const stated = isError ? /exit(?:ed with)? code:? (\d+)/i.exec(text) : null;
  return stated ? Number(stated[1]) : null;
}

function contentText(content: unknown): string {
  if (typeof content === 'string') {
    return content;
  }
  if (Array.isArray(content)) {
    return content
      .map((part) => {
        const block = object(part);
        return typeof block?.['text'] === 'string' ? block['text'] : '';
      })
      .join('\n');
  }
  return '';
}

function parseLine(line: string): Record<string, unknown> | undefined {
  const trimmed = line.trim();
  if (!trimmed.startsWith('{')) {
    return undefined;
  }
  try {
    return object(JSON.parse(trimmed));
  } catch {
    return undefined;
  }
}

function object(value: unknown): Record<string, unknown> | undefined {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}

/**
 * A task's activity, run by run in run order, compare prints side by side.
 * A run without an activity of this version holds null in every list, so a
 * value's position is its run's.
 */
export interface ActivitySummary {
  version: number;
  /** The runs that recorded an activity of this version. */
  runs: number;
  turns: (number | null)[];
  toolCalls: (number | null)[];
  /** The bytes of distinct files read per run, by area. */
  bytes: Record<FileArea, (number | null)[]>;
  commands: Record<CommandKind, (number | null)[]>;
  /** The first passing test turn of each run, null for a run with none or without an activity. */
  firstPassingTestTurn: (number | null)[];
  /** The turns and the tokens each run spent on regenerating a generated client. */
  regenerationTurns: (number | null)[];
  regenerationTokens: (number | null)[];
  /** Each run's learning: the turn of its first source file, and the tool calls and output bytes before it. */
  firstSourceTurn: (number | null)[];
  callsBeforeSource: (number | null)[];
  outputBytesBeforeSource: (number | null)[];
  /** The documents each run read, files and fetches, and their bytes. */
  documents: (number | null)[];
  documentBytes: (number | null)[];
}

/** The activity of a task's runs, side by side, or null when no run recorded one. */
export function summarizeActivities(activities: readonly (Activity | undefined | null)[]): ActivitySummary | null {
  const current = activities.map((a) => (a?.version === ACTIVITY_VERSION ? a : null));
  const runs = current.filter((a) => a !== null).length;
  if (runs === 0) {
    return null;
  }
  const each = (value: (a: Activity) => number | null) => current.map((a) => (a === null ? null : value(a)));
  return {
    version: ACTIVITY_VERSION,
    runs,
    turns: each((a) => a.turns),
    toolCalls: each((a) => Object.values(a.toolCalls).reduce((sum, n) => sum + n, 0)),
    bytes: Object.fromEntries(FILE_AREAS.map((area) => [area, each((a) => a.filesByArea[area].bytes)])) as Record<
      FileArea,
      (number | null)[]
    >,
    commands: Object.fromEntries(COMMAND_KINDS.map((kind) => [kind, each((a) => a.commandsByKind[kind])])) as Record<
      CommandKind,
      (number | null)[]
    >,
    firstPassingTestTurn: each((a) => a.firstPassingTestTurn),
    regenerationTurns: each((a) => a.regeneration.turns),
    regenerationTokens: each((a) => a.regeneration.tokens),
    firstSourceTurn: each((a) => a.learning.firstSourceTurn),
    callsBeforeSource: each((a) => a.learning.toolCalls),
    outputBytesBeforeSource: each((a) => a.learning.outputBytes),
    documents: each((a) => a.documents.files + a.documents.fetches),
    documentBytes: each((a) => a.documents.bytes + a.documents.fetchBytes),
  };
}

/** The transcript file a harness may write, in the run's directory. */
export function transcriptFile(runDir: string): string {
  return join(runDir, 'transcript.jsonl');
}

const AREA_NAMES: Record<FileArea, string> = {
  workspace: 'bytes read in the workspace',
  putnamiAiMd: 'bytes read in Putnami AI.md files',
  putnamiOther: 'bytes read in other Putnami package files',
  other: 'bytes read elsewhere',
};

/**
 * The rows of an activity summary, each the values of its runs in run order:
 * what a result prints per task and compare prints side by side. A row's
 * value is `-` for a run without it, such as one with no passing test or
 * one that recorded no activity.
 */
export function activityRows(summary: ActivitySummary): [string, string][] {
  const list = (values: readonly (number | null)[]) => values.map((v) => (v === null ? '-' : String(v))).join(', ');
  return [
    ['turns', list(summary.turns)],
    ['tool calls', list(summary.toolCalls)],
    ...FILE_AREAS.map((area): [string, string] => [AREA_NAMES[area], list(summary.bytes[area])]),
    ...COMMAND_KINDS.map((kind): [string, string] => [`${kind} commands`, list(summary.commands[kind])]),
    ['first passing test turn', list(summary.firstPassingTestTurn)],
    ['client regeneration turns', list(summary.regenerationTurns)],
    ['client regeneration tokens', list(summary.regenerationTokens)],
    ['first source file turn', list(summary.firstSourceTurn)],
    ['tool calls before the first source file', list(summary.callsBeforeSource)],
    ['tool output bytes before the first source file', list(summary.outputBytesBeforeSource)],
    ['documents read', list(summary.documents)],
    ['document bytes read', list(summary.documentBytes)],
  ];
}

/** The lines a run prints for a task's activity: none without one. */
export function activityLines(summary: ActivitySummary | undefined): string[] {
  return summary ? activityRows(summary).map(([name, values]) => `${name}: ${values}`) : [];
}
