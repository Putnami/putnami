import { afterEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { type Agent, runCorpus } from '../src/agent';
import { activitySideBySide } from '../src/compare';
import { CHECK_DIR, CHECK_HARNESS, type Task } from '../src/corpus';
import type { RunResult } from '../src/process';
import type { Runner, Workspace } from '../src/runner';
import {
  ACTIVITY_VERSION,
  type Activity,
  activityLines,
  classifyCommand,
  fileArea,
  readActivity,
  shellReads,
  shellWrites,
  testStatusKnown,
  summarizeActivities,
  summarizeTranscript,
} from '../src/transcript';
import { PROJECT } from '../src/workspace';

// These tests spawn a fake harness and git in scratch workspaces: give them
// room on a loaded CI host, where a gate runs many projects at once.
setDefaultTimeout(120_000);

const fixture = join(import.meta.dir, '..', 'fixtures', 'transcripts', 'run.jsonl');
const baseline = join(import.meta.dir, '..', 'baselines', 'main-agent.json');

const dirs: string[] = [];
function scratch(): string {
  const dir = mkdtempSync(join(tmpdir(), 'dx-bench-transcript-'));
  dirs.push(dir);
  return dir;
}
afterEach(() => {
  for (const dir of dirs.splice(0)) {
    rmSync(dir, { recursive: true, force: true });
  }
});

/** A workspace with the files the fixture reads, of known sizes, but not the Putnami type declarations. */
function fixtureWorkspace(): string {
  const dir = scratch();
  mkdirSync(join(dir, PROJECT, 'src'), { recursive: true });
  writeFileSync(join(dir, PROJECT, 'src', 'main.ts'), 'export { page };\n');
  mkdirSync(join(dir, 'node_modules', '@putnami', 'web'), { recursive: true });
  writeFileSync(join(dir, 'node_modules', '@putnami', 'web', 'AI.md'), 'x'.repeat(1000));
  return dir;
}

function fixtureText(workspace: string): string {
  return readFileSync(fixture, 'utf8').replaceAll('__WORKSPACE__', workspace);
}

describe('the fixture transcript', () => {
  it('names no model', () => {
    expect(readFileSync(fixture, 'utf8')).not.toMatch(/model/i);
  });
});

describe('the learning of a run', () => {
  const line = (value: unknown) => JSON.stringify(value);
  const call = (turn: number, id: string, name: string, input: Record<string, unknown>) =>
    line({ type: 'assistant', message: { id: `m${turn}`, content: [{ type: 'tool_use', id, name, input }] } });
  const result = (id: string, content: string, isError = false) =>
    line({
      type: 'user',
      message: { content: [{ type: 'tool_result', tool_use_id: id, content, is_error: isError }] },
    });

  it('counts the calls and the output before the first source file, and the documents read', () => {
    const dir = fixtureWorkspace();
    const transcript = [
      call(1, 'a', 'Read', { file_path: join(dir, 'node_modules', '@putnami', 'web', 'AI.md') }),
      result('a', 'y'.repeat(1000)),
      call(2, 'b', 'WebFetch', { url: 'https://example.invalid/docs.md' }),
      result('b', 'd'.repeat(500)),
      call(3, 'c', 'Bash', { command: 'putnami projects create app --template typescript-web' }),
      result('c', 'Created'),
      call(3, 'g', 'Bash', { command: 'curl -s https://example.invalid/llms.txt | head -50' }),
      result('g', 'l'.repeat(40)),
      call(4, 'd', 'Write', { file_path: join(dir, 'notes.md'), content: 'plan' }),
      result('d', 'ok'),
      call(5, 'e', 'Bash', { command: `cd ${PROJECT} && cat > src/books.ts <<'EOF'\nexport {};\nEOF` }),
      result('e', ''),
      call(6, 'f', 'Edit', { file_path: join(dir, PROJECT, 'src', 'main.ts') }),
      result('f', 'ok'),
    ].join('\n');
    const activity = summarizeTranscript(transcript, dir) as Activity;
    expect(activity.learning).toEqual({ firstSourceTurn: 5, toolCalls: 5, outputBytes: 1000 + 500 + 7 + 40 + 2 });
    expect(activity.documents).toEqual({ files: 1, bytes: 1000, fetches: 2, fetchBytes: 540 });
    const rows = Object.fromEntries(
      activityLines(summarizeActivities([activity]) ?? undefined).map((l) => l.split(': ')),
    );
    expect(rows['first source file turn']).toBe('5');
    expect(rows['tool calls before the first source file']).toBe('5');
    expect(rows['documents read']).toBe('3');
  });

  it('counts every call of a run that wrote no source file, and a failed write as none', () => {
    const dir = fixtureWorkspace();
    const transcript = [
      call(1, 'a', 'Write', { file_path: join(dir, PROJECT, 'src', 'a.ts') }),
      result('a', 'denied', true),
      call(2, 'b', 'Write', { file_path: join(dir, 'node_modules', 'x', 'b.ts') }),
      result('b', 'ok'),
    ].join('\n');
    expect((summarizeTranscript(transcript, dir) as Activity).learning).toEqual({
      firstSourceTurn: null,
      toolCalls: 2,
      outputBytes: 8,
    });
  });
});

describe('shellWrites', () => {
  it('names the targets of output redirections and of tee, following cd, and no descriptor or device', () => {
    expect(shellWrites("cd app && cat > src/a.ts <<'EOF'\nx > y.ts\nEOF", '/w')).toEqual(['/w/app/src/a.ts']);
    expect(shellWrites('echo x >>b.css 2>&1; echo y | tee -a c.sql d.ts > /dev/null', '/w')).toEqual([
      '/w/b.css',
      '/w/c.sql',
      '/w/d.ts',
    ]);
    expect(shellWrites('bun test 2> err.log', '/w')).toEqual(['/w/err.log']);
    expect(shellWrites('ls src/*.ts > list.txt', '/w')).toEqual(['/w/list.txt']);
    expect(shellWrites('echo x >| c.ts && echo y &>d.ts; echo z &> e.ts', '/w')).toEqual([
      '/w/c.ts',
      '/w/d.ts',
      '/w/e.ts',
    ]);
  });
});

describe('summarizeTranscript', () => {
  it('records tool calls, files read by area, commands with their exit status and the first passing test turn', () => {
    const workspace = fixtureWorkspace();
    const activity = summarizeTranscript(fixtureText(workspace), workspace) as Activity;
    expect(activity.version).toBe(ACTIVITY_VERSION);
    // Two lines of message m2 are one turn; stream events, system lines and unknown types are skipped.
    expect(activity.turns).toBe(9);
    expect(activity.toolCalls).toEqual({ read: 5, edit: 1, search: 1, command: 6, other: 0 });
    expect(activity.files).toEqual([
      { path: 'app/src/main.ts', area: 'workspace', bytes: 17, reads: 2 },
      { path: '@putnami/web/AI.md', area: 'putnamiAiMd', bytes: 1000, reads: 1 },
      // Absent at the end of the run: the bytes the tool returned.
      { path: '@putnami/web/dist/index.d.ts', area: 'putnamiOther', bytes: 36, reads: 1 },
      // Outside the workspace and the Putnami packages: no path, which could name the harness or the user.
      { area: 'other', bytes: 5, reads: 1 },
    ]);
    expect(activity.filesByArea).toEqual({
      workspace: { files: 1, bytes: 17 },
      putnamiAiMd: { files: 1, bytes: 1000 },
      putnamiOther: { files: 1, bytes: 36 },
      other: { files: 1, bytes: 5 },
    });
    // The results state no exit code: the error flag gives it.
    expect(activity.commands).toEqual([
      { turn: 3, kind: 'test', exitCode: 1, exitFrom: 'flag', testPassed: false },
      { turn: 6, kind: 'install', exitCode: 0, exitFrom: 'flag' },
      { turn: 6, kind: 'build', exitCode: 0, exitFrom: 'flag' },
      // Piped: the exit code is the last command's, so the test's own status is unknown.
      { turn: 7, kind: 'test', exitCode: 0, exitFrom: 'flag', testPassed: null },
      { turn: 8, kind: 'test', exitCode: 0, exitFrom: 'flag', testPassed: true },
      { turn: 9, kind: 'other', exitCode: 0, exitFrom: 'flag' },
    ]);
    expect(activity.commandsByKind).toEqual({ test: 3, build: 1, install: 1, other: 1 });
    expect(activity.firstPassingTestTurn).toBe(8);
  });

  it('records no activity for a transcript without an assistant turn', () => {
    expect(summarizeTranscript('not json\n{"type":"result","num_turns":1}\n', '/w')).toBeNull();
  });

  it('leaves the exit status of a command without a result unknown, and finds no passing test', () => {
    const line = {
      type: 'assistant',
      message: { content: [{ type: 'tool_use', id: 'a', name: 'Bash', input: { command: 'bun test' } }] },
    };
    const activity = summarizeTranscript(JSON.stringify(line), '/w') as Activity;
    expect(activity.commands).toEqual([{ turn: 1, kind: 'test', exitCode: null, testPassed: null }]);
    expect(activity.firstPassingTestTurn).toBeNull();
  });

  /** A one-turn transcript of one tool call and its result. */
  function oneCall(name: string, input: Record<string, unknown>, result: Record<string, unknown>): string {
    return [
      { type: 'assistant', message: { id: 'm', content: [{ type: 'tool_use', id: 'a', name, input }] } },
      { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: 'a', ...result }] } },
    ]
      .map((line) => JSON.stringify(line))
      .join('\n');
  }

  it('classifies the shell commands of a streamed run by what they run, at their turns, and counts the files they print', () => {
    const workspace = fixtureWorkspace();
    mkdirSync(join(workspace, '.agents'));
    writeFileSync(join(workspace, '.agents', 'constraints.md'), 'c'.repeat(10));
    mkdirSync(join(workspace, PROJECT, 'src', 'api'), { recursive: true });
    writeFileSync(join(workspace, PROJECT, 'src', 'api', 'get.ts'), 'g'.repeat(20));
    mkdirSync(join(workspace, PROJECT, 'test'));
    writeFileSync(join(workspace, PROJECT, 'test', 'api.test.ts'), 't'.repeat(30));
    const commands = [
      `cd ${workspace}; ls -a; cat .agents/constraints.md 2>/dev/null; git status; find app -type f -not -path '*/node_modules/*'`,
      `cd ${workspace}/app; cat src/api/get.ts test/api.test.ts`,
      `cd ${workspace}; putnami lint,test,build --impacted --enforce-coverage 2>&1 | tail -25; git status --short`,
    ];
    const lines = commands.flatMap((command, index) => {
      const id = `c${index}`;
      const use = { type: 'tool_use', id, name: 'Bash', input: { command } };
      return [
        // A streaming harness may print a message again as it grows: one turn, one call.
        { type: 'assistant', message: { id: `m${index}`, content: [{ type: 'text', text: 'Looking.' }] } },
        { type: 'assistant', message: { id: `m${index}`, content: [use] } },
        { type: 'assistant', message: { id: `m${index}`, content: [use] } },
        { type: 'stream_event', event: { type: 'content_block_delta' } },
        { type: 'user', message: { content: [{ type: 'tool_result', tool_use_id: id, content: 'out' }] } },
      ];
    });
    const activity = summarizeTranscript(lines.map((line) => JSON.stringify(line)).join('\n'), workspace) as Activity;
    expect(activity.turns).toBe(3);
    expect(activity.toolCalls.command).toBe(3);
    expect(activity.commands).toEqual([
      { turn: 1, kind: 'other', exitCode: 0, exitFrom: 'flag' },
      { turn: 2, kind: 'other', exitCode: 0, exitFrom: 'flag' },
      // Piped and listed: the exit code is not the tests' own.
      { turn: 3, kind: 'test', exitCode: 0, exitFrom: 'flag', testPassed: null },
    ]);
    expect(activity.files).toEqual([
      { path: '.agents/constraints.md', area: 'workspace', bytes: 10, reads: 1 },
      { path: 'app/src/api/get.ts', area: 'workspace', bytes: 20, reads: 1 },
      { path: 'app/test/api.test.ts', area: 'workspace', bytes: 30, reads: 1 },
    ]);
  });

  it('places a read in the workspace through its real path or the link it was made under', () => {
    const real = fixtureWorkspace();
    const linked = join(scratch(), 'link');
    symlinkSync(real, linked);
    for (const [workspace, named] of [
      [linked, realpathSync(real)],
      [real, linked],
    ] as const) {
      const activity = summarizeTranscript(
        oneCall('Read', { file_path: `${named}/app/src/main.ts` }, { content: 'x' }),
        workspace,
      );
      expect(activity?.files).toEqual([{ path: 'app/src/main.ts', area: 'workspace', bytes: 17, reads: 1 }]);
    }
  });

  it('records no file for a failed read, and keeps no path for a home or escaping path', () => {
    const workspace = fixtureWorkspace();
    const missing = oneCall('Read', { file_path: 'app/none.ts' }, { content: 'File does not exist.', is_error: true });
    expect(summarizeTranscript(missing, workspace)?.files).toEqual([]);
    const home = summarizeTranscript(
      oneCall('Read', { file_path: '~/.harness/settings.json' }, { content: '{}' }),
      workspace,
    );
    expect(home?.files).toEqual([{ area: 'other', bytes: 2, reads: 1 }]);
    const escaping = summarizeTranscript(
      oneCall('Read', { file_path: 'node_modules/@putnami/web/../../../../outside.txt' }, { content: 'abc' }),
      workspace,
    );
    expect(escaping?.files).toEqual([{ area: 'other', bytes: 3, reads: 1 }]);
  });

  it('counts one file however its path is spelled', () => {
    const workspace = fixtureWorkspace();
    const lines = ['app/src/main.ts', `${workspace}/app/./src/main.ts`, `${workspace}/app/src/../src/main.ts`].map(
      (file_path, index) =>
        JSON.stringify({
          type: 'assistant',
          message: {
            id: `m${index}`,
            content: [{ type: 'tool_use', id: `r${index}`, name: 'Read', input: { file_path } }],
          },
        }),
    );
    expect(summarizeTranscript(lines.join('\n'), workspace)?.files).toEqual([
      { path: 'app/src/main.ts', area: 'workspace', bytes: 17, reads: 3 },
    ]);
  });

  it('counts no file a shell command writes, redirects or feeds a here-document to', () => {
    const heredoc = ["cat > app/src/b.ts <<'EOF'", 'more text', 'bun test', 'EOF', 'cat app/c.ts'].join('\n');
    expect(shellReads(heredoc, '/w')).toEqual(['/w/app/c.ts']);
    expect(classifyCommand(heredoc)).toBe('other');
    expect(shellReads('cat <<EOF > app/b.ts\nhead x.ts\nEOF', '/w')).toEqual([]);
    expect(shellReads('cat a.ts > b.ts', '/w')).toEqual(['/w/a.ts']);
    expect(shellReads('cat a.ts >> b.ts', '/w')).toEqual(['/w/a.ts']);
    expect(shellReads('cat a.ts 2> err.log', '/w')).toEqual(['/w/a.ts']);
    expect(shellReads('cat a.ts &> out.log', '/w')).toEqual(['/w/a.ts']);
    expect(shellReads('cat < in.ts', '/w')).toEqual([]);
    expect(shellReads('cat <<< "text"', '/w')).toEqual([]);
  });

  it('finds the file of sed and bat whatever their flags', () => {
    expect(shellReads("sed -En '1,20p' a.ts", '/w')).toEqual(['/w/a.ts']);
    expect(shellReads("sed -n -e '1p' b.ts", '/w')).toEqual(['/w/b.ts']);
    expect(shellReads('bat -n c.ts', '/w')).toEqual(['/w/c.ts']);
    expect(shellReads('cat -n d.ts', '/w')).toEqual(['/w/d.ts']);
    expect(shellReads('head -n 5 e.ts', '/w')).toEqual(['/w/e.ts']);
  });

  it('keeps no path for a variable or another user home it cannot expand', () => {
    const workspace = fixtureWorkspace();
    for (const file_path of ['$TMPDIR/x.json', '~other/.config/x.json']) {
      const activity = summarizeTranscript(oneCall('Read', { file_path }, { content: 'abcd' }), workspace);
      expect(activity?.files).toEqual([{ area: 'other', bytes: 4, reads: 1 }]);
    }
  });

  it('never trusts a test sent to the background with a lone ampersand', () => {
    expect(testStatusKnown('bun test &')).toBe(false);
    expect(testStatusKnown('bun test & wait')).toBe(false);
    expect(testStatusKnown('cd app && bun test 2>&1')).toBe(true);
    expect(testStatusKnown('bun test &> out.log')).toBe(true);
  });

  it('trusts a test ended by a separator, and no test in the background, under a sub-agent or that runs nothing', () => {
    const passed = (input: Record<string, unknown>) =>
      summarizeTranscript(oneCall('Bash', input, { content: 'ok' }), '/w')?.firstPassingTestTurn ?? null;
    expect(passed({ command: 'bun test\n' })).toBe(1);
    expect(passed({ command: 'bun test;' })).toBe(1);
    expect(passed({ command: 'bun test', run_in_background: true })).toBeNull();
    expect(passed({ command: 'putnami test --dry-run' })).toBeNull();
    expect(passed({ command: 'bun test --help' })).toBeNull();
    const sub = oneCall('Bash', { command: 'bun test' }, { content: 'ok' })
      .split('\n')
      .map((line) => JSON.stringify({ ...JSON.parse(line), parent_tool_use_id: 'task-1' }))
      .join('\n');
    expect(summarizeTranscript(sub, '/w')).toBeNull();
  });

  it('finds the files a shell command prints, not its flags, counts, scripts, redirections or standard input', () => {
    expect(shellReads('cd app && head -n 20 src/a.ts | grep x', '/w')).toEqual(['/w/app/src/a.ts']);
    expect(shellReads("sed -n '1,40p' b.ts; tail -5 c.ts", '/w')).toEqual(['/w/b.ts', '/w/c.ts']);
    expect(shellReads('cat -n /abs/d.ts 2>/dev/null', '/w')).toEqual(['/abs/d.ts']);
    expect(shellReads("sed -i 's/a/b/' e.ts; cat src/*.ts; bun test | tail -25", '/w')).toEqual([]);
  });

  it('counts no passing test when a later command of a pipe or a list sets the exit code', () => {
    for (const command of ['bun test 2>&1 | tail -5', 'bun test; echo done', 'bun test || true']) {
      const activity = summarizeTranscript(oneCall('Bash', { command }, { content: '2 fail' }), '/w') as Activity;
      expect(activity.commands[0]?.testPassed).toBeNull();
      expect(activity.firstPassingTestTurn).toBeNull();
    }
    const chained = summarizeTranscript(oneCall('Bash', { command: 'cd app && bun test' }, { content: 'ok' }), '/w');
    expect(chained?.firstPassingTestTurn).toBe(1);
  });

  it('reads an exit code from the output of an error result only', () => {
    const passing = oneCall('Bash', { command: 'bun test' }, { content: 'it returns exit code 2' });
    expect(summarizeTranscript(passing, '/w')?.commands[0]).toMatchObject({ exitCode: 0, exitFrom: 'flag' });
    const failing = oneCall('Bash', { command: 'bun test' }, { content: 'Exit code 2', is_error: true });
    expect(summarizeTranscript(failing, '/w')?.commands[0]).toMatchObject({ exitCode: 2, exitFrom: 'stated' });
    const field = oneCall('Bash', { command: 'bun test' }, { content: 'ok', exit_code: 0 });
    expect(summarizeTranscript(field, '/w')?.commands[0]).toMatchObject({ exitCode: 0, exitFrom: 'stated' });
  });

  it('counts a view command as a read, a directory as no file, and a name that only holds cat as no read', () => {
    const workspace = fixtureWorkspace();
    const view = summarizeTranscript(oneCall('editor', { command: 'view', path: 'app/src/main.ts' }, {}), workspace);
    expect(view?.toolCalls.read).toBe(1);
    expect(view?.commands).toEqual([]);
    expect(view?.filesByArea.workspace).toEqual({ files: 1, bytes: 17 });
    const directory = summarizeTranscript(oneCall('Read', { file_path: 'app/src' }, {}), workspace);
    expect(directory?.files).toEqual([]);
    expect(summarizeTranscript(oneCall('Locate', { path: 'app' }, {}), workspace)?.toolCalls.read).toBe(0);
  });

  it('reads the transcript file a harness wrote, else its standard output, and nothing with the none reader', () => {
    const workspace = fixtureWorkspace();
    const file = join(scratch(), 'transcript.jsonl');
    expect(readActivity('jsonl', fixtureText(workspace), file, workspace)?.turns).toBe(9);
    writeFileSync(file, fixtureText(workspace).split('\n').slice(0, 6).join('\n'));
    expect(readActivity('jsonl', fixtureText(workspace), file, workspace)?.turns).toBe(1);
    expect(readActivity('none', fixtureText(workspace), file, workspace)).toBeNull();
  });
});

describe('classifyCommand', () => {
  it('classifies what a command runs, not the paths it names', () => {
    expect(classifyCommand('putnami lint,test,build --projects app')).toBe('test');
    expect(classifyCommand('CI=1 bun run test:unit')).toBe('test');
    expect(classifyCommand('npx vitest run')).toBe('test');
    expect(classifyCommand('vitest run')).toBe('test');
    expect(classifyCommand('bunx tsc --noEmit')).toBe('build');
    expect(classifyCommand('tsc -p .')).toBe('build');
    expect(classifyCommand('putnami deps add zod')).toBe('install');
    expect(classifyCommand('cat test/a.test.ts | head')).toBe('other');
    expect(classifyCommand('ls build')).toBe('other');
    expect(classifyCommand('timeout 300 bun test')).toBe('test');
    expect(classifyCommand('env CI=1 bun test')).toBe('test');
    expect(classifyCommand('(cd app && bun test)')).toBe('test');
    expect(classifyCommand('sh -c "bun test"')).toBe('test');
    expect(classifyCommand('putnami ci start')).toBe('other');
    expect(classifyCommand('npm ci')).toBe('install');
    expect(classifyCommand('bun install')).toBe('install');
  });
});

describe('fileArea', () => {
  it('splits workspace files, Putnami AI.md files, other Putnami package files and the rest', () => {
    expect(fileArea('/w/app/src/a.ts', '/w')).toBe('workspace');
    expect(fileArea('/w/node_modules/@putnami/web/AI.md', '/w')).toBe('putnamiAiMd');
    expect(fileArea('/w/node_modules/.bun/@putnami+web@1/node_modules/@putnami/web/AI.md', '/w')).toBe('putnamiAiMd');
    expect(fileArea('/w/node_modules/@putnami/web/doc/AI.md', '/w')).toBe('putnamiOther');
    expect(fileArea('/w/node_modules/zod/index.d.ts', '/w')).toBe('other');
    expect(fileArea('/elsewhere/a.ts', '/w')).toBe('other');
  });
});

describe('activity summaries', () => {
  it('lists each run of a task, and prints rows a child can quote', () => {
    const workspace = fixtureWorkspace();
    const activity = summarizeTranscript(fixtureText(workspace), workspace);
    const summary = summarizeActivities([undefined, activity, activity]);
    expect(summary?.runs).toBe(2);
    // A value's position is its run's: the first run recorded none.
    expect(summary?.bytes.putnamiAiMd).toEqual([null, 1000, 1000]);
    expect(activityLines(summary ?? undefined)).toContain('first passing test turn: -, 8, 8');
    expect(summarizeActivities([undefined, null])).toBeNull();
  });

  it('prints the committed baseline beside a result with activities, and calls nothing real', () => {
    const base = JSON.parse(readFileSync(baseline, 'utf8'));
    // The side without activities: a result recorded before transcripts were read.
    for (const task of Object.values(base.tasks) as { summary: Record<string, unknown> }[]) {
      delete task.summary['activity'];
    }
    const workspace = fixtureWorkspace();
    const activity = summarizeActivities([summarizeTranscript(fixtureText(workspace), workspace)]);
    const head = structuredClone(base);
    for (const task of Object.values(head.tasks) as { summary: Record<string, unknown> }[]) {
      task.summary['activity'] = activity;
    }
    const rows = activitySideBySide(base, head);
    expect(rows).toContainEqual({ name: 'server-repair-test turns', base: 'none', head: '9' });
    expect(rows.every((row) => !('verdict' in row))).toBe(true);
    expect(activitySideBySide(base, base)).toEqual([]);
  });

  it('prints one row for activities of different versions', () => {
    const summary = (version: number) => ({ summary: { activity: { version } } });
    const result = (version: number) => ({ tasks: { t: summary(version) } }) as never;
    const older = ACTIVITY_VERSION - 1;
    const newer = ACTIVITY_VERSION + 1;
    expect(activitySideBySide(result(older), result(newer))).toEqual([
      { name: 't activity version', base: String(older), head: String(newer) },
    ]);
    const without = { tasks: { t: { summary: {} } } } as never;
    expect(activitySideBySide(without, result(newer))).toEqual([
      { name: 't activity version', base: 'none', head: String(newer) },
    ]);
  });
});

describe('a run with a fake harness', () => {
  /** A runner whose steps do nothing: the run is decided by no real check, only its activity matters here. */
  function fakeRunner(): Runner {
    const ok = async (): Promise<RunResult> => ({
      exitCode: 0,
      stdout: '',
      stderr: '',
      output: '',
      ms: 0,
      timedOut: false,
    });
    return {
      name: 'fake',
      agentCli: '/bin/false',
      describe: () => ({ runner: 'fake' }),
      create: ({ dir }) => {
        mkdirSync(join(dir, PROJECT, 'src'), { recursive: true });
        writeFileSync(join(dir, PROJECT, 'src', 'main.ts'), 'export { page };\n');
        Bun.spawnSync(['git', 'init', '--quiet', dir]);
        return { dir, project: join(dir, PROJECT), env: { PATH: process.env['PATH'] ?? '' } } satisfies Workspace;
      },
      install: ok,
      serve: () => {
        throw new Error('not served');
      },
      build: async () => ({ result: await ok(), typecheckMs: 0 }),
      rebuild: ok,
      test: ok,
      settle: () => {},
      facts: () => ({}),
      integrity: () => 'same',
    };
  }

  function corpus(): { dir: string; task: Task } {
    const dir = scratch();
    mkdirSync(join(dir, CHECK_DIR));
    writeFileSync(join(dir, CHECK_DIR, CHECK_HARNESS), '');
    writeFileSync(join(dir, CHECK_DIR, 't.check.ts'), '');
    const task: Task = {
      id: 't',
      title: 'A task',
      template: 'typescript-server',
      dependencies: [],
      projects: [],
      extensions: [],
      protected: [],
      requires: [],
      timeoutMinutes: 1,
      dir: join(dir, 't'),
      prompt: 'Do it.',
      check: join(dir, CHECK_DIR, 't.check.ts'),
    };
    return { dir, task };
  }

  for (const [where, command] of [
    ['its transcript file', `sed "s#__WORKSPACE__#$PWD#g" '${fixture}' > "$DX_BENCH_TRANSCRIPT_FILE"`],
    ['its standard output', `sed "s#__WORKSPACE__#$PWD#g" '${fixture}'`],
  ] as const) {
    it(`records the activity a harness writes to ${where}, and keeps the transcript out of the result`, async () => {
      const { dir: corpusDir, task } = corpus();
      const workDir = scratch();
      const transcriptDir = join(scratch(), 'transcripts');
      const agent: Agent = {
        kind: 'harness',
        command,
        model: 'm',
        label: 'fake',
        usage: 'result-json',
        transcript: 'jsonl',
      };
      const result = await runCorpus({
        root: scratch(),
        runner: fakeRunner(),
        corpusDir,
        workDir,
        tasks: [task],
        runs: 1,
        mode: 'bun',
        agent,
        transcriptDir,
        keep: false,
        log: () => {},
      });
      const run = result.tasks['t']?.runs[0];
      expect(run?.error).toBeUndefined();
      // The usage reader reads the standard output only: a transcript written to the file leaves it empty.
      // The result line is not the stream's last line: the usage reader still finds it.
      expect(run?.iterations).toBe(where === 'its standard output' ? 9 : null);
      expect(run?.tokens?.total).toBe(where === 'its standard output' ? 1020 : undefined);
      expect(run?.activity?.turns).toBe(9);
      expect(run?.activity?.firstPassingTestTurn).toBe(8);
      expect(run?.activity?.filesByArea.workspace).toEqual({ files: 1, bytes: 17 });
      expect(result.options.transcript).toBe('jsonl');
      expect(result.tasks['t']?.summary.activity?.turns).toEqual([9]);
      // No text of the transcript enters the result: no command, no tool name, no path outside the workspace.
      const text = JSON.stringify(result);
      for (const verbatim of ['tool_use', 'putnami test --projects', 'Bash', '"Read"', '/opt/elsewhere']) {
        expect(text).not.toContain(verbatim);
      }
    });
  }

  it('records no activity without a transcript reader', async () => {
    const { dir: corpusDir, task } = corpus();
    const result = await runCorpus({
      root: scratch(),
      runner: fakeRunner(),
      corpusDir,
      workDir: scratch(),
      tasks: [task],
      runs: 1,
      mode: 'bun',
      agent: { kind: 'harness', command: `cat '${fixture}'`, model: 'm', label: 'fake', usage: 'result-json' },
      keep: false,
      log: () => {},
    });
    expect(result.tasks['t']?.runs[0]?.activity).toBeUndefined();
    expect(result.tasks['t']?.summary.activity).toBeUndefined();
    expect(result.options.transcript).toBeUndefined();
  });
});

describe('client regeneration', () => {
  const line = (value: unknown) => JSON.stringify(value);
  const assistant = (id: string, tool: string, command: string, tokens?: number) =>
    line({
      type: 'assistant',
      message: {
        id,
        content: [{ type: 'tool_use', id: `call-${id}`, name: 'Bash', input: { command } }],
        ...(tokens === undefined ? {} : { usage: { input_tokens: tokens, output_tokens: 1 } }),
      },
    });
  const result = (id: string, content: string, isError = false) =>
    line({
      type: 'user',
      message: { content: [{ type: 'tool_result', tool_use_id: `call-${id}`, content, is_error: isError }] },
    });

  it('counts the turns that regenerate a client or stop on a drifted contract, with their tokens', () => {
    const workspace = scratch();
    const text = [
      assistant('m1', 'Bash', 'putnami build app', 100),
      result(
        'm1',
        'error: generated output "openapi" at app/schema/openapi.json differs from the bytes present before the task ran',
        true,
      ),
      assistant('m2', 'Bash', 'putnami client-generate --projects @dx-bench/items-client', 50),
      result('m2', 'ok'),
      assistant('m3', 'Bash', 'putnami test app', 1000),
      result('m3', 'ok'),
    ].join('\n');
    const activity = summarizeTranscript(text, workspace);
    expect(activity?.regeneration).toEqual({ turns: 2, tokens: 152 });
    const lines = activityLines(summarizeActivities([activity]) ?? undefined);
    expect(lines).toContain('client regeneration turns: 2');
    expect(lines).toContain('client regeneration tokens: 152');
  });

  it('leaves the tokens unknown when a regeneration turn reports no usage', () => {
    const workspace = scratch();
    const text = [assistant('m1', 'Bash', 'putnami client-generate'), result('m1', 'ok')].join('\n');
    expect(summarizeTranscript(text, workspace)?.regeneration).toEqual({ turns: 1, tokens: null });
  });
});
