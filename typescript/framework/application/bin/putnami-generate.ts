#!/usr/bin/env bun
/**
 * putnami-generate: run a project's generate step with Bun alone.
 *
 * Runs every preBuild hook the project's dependencies declare (API loaders,
 * OpenAPI, React routes and bundles, the analytics tracker) and writes the
 * route inventory, in `.gen` and committed, as `putnami build` does. It needs
 * neither the Putnami CLI nor a `putnami.workspace.json`.
 *
 * Usage:
 *   bun run putnami-generate [--project <dir>] [--mode build|test|serve] [--clear] [--debug] [--jsonl] [--hooks-only]
 */

import { resolve } from 'node:path';
import {
  type GenerateMode,
  type GenerateResult,
  generate,
  type HookLogEvent,
  type RunHooksResult,
  resolveProjectName,
  resolveWorkspaceRoot,
  RUNNER_PROTOCOL,
  runHooks,
} from '../src/generate/runner';

const USAGE = `putnami-generate - run a project's generate step with Bun alone

Usage:
  putnami-generate [options]

Options:
  --project <dir>   Project directory (default: the working directory)
  --mode <mode>     build, test or serve (default: build); with --hooks-only,
                    any mode, handed to each hook as given
  --clear           Remove .gen before generating
  --debug           Pass debug to every hook
  --jsonl           Write hook protocol events to stdout instead of text to stderr
  --hooks-only      Run the hooks and report what they produced; prepare no .gen and
                    write no route inventory (the Putnami CLI does both itself)
  -h, --help        Show this help
`;

const MODES: readonly GenerateMode[] = ['build', 'test', 'serve'];

interface Flags {
  project: string;
  mode: string;
  clear: boolean;
  debug: boolean;
  jsonl: boolean;
  hooksOnly: boolean;
}

class UsageError extends Error {}

function parseFlags(argv: readonly string[]): Flags | 'help' {
  const flags: Flags = {
    project: '.',
    mode: 'build',
    clear: false,
    debug: false,
    jsonl: false,
    hooksOnly: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    const eq = arg.indexOf('=');
    const name = arg.startsWith('--') && eq !== -1 ? arg.slice(0, eq) : arg;
    const inline = arg.startsWith('--') && eq !== -1 ? arg.slice(eq + 1) : undefined;
    const value = (): string => {
      const next = inline ?? argv[++i];
      if (next === undefined || next === '') throw new UsageError(`${name} needs a value`);
      return next;
    };
    switch (name) {
      case '-h':
      case '--help':
        return 'help';
      case '--project':
        flags.project = value();
        break;
      case '--mode':
        flags.mode = value();
        break;
      case '--clear':
        flags.clear = true;
        break;
      case '--debug':
        flags.debug = true;
        break;
      case '--jsonl':
        flags.jsonl = true;
        break;
      case '--hooks-only':
        flags.hooksOnly = true;
        break;
      default:
        throw new UsageError(`unknown argument ${arg}`);
    }
  }
  // With --hooks-only the CLI hands its own task's mode through, as it hands
  // it to each hook; standalone, only the modes the hooks know are accepted.
  if (!flags.hooksOnly && !MODES.includes(flags.mode as GenerateMode)) {
    throw new UsageError(`--mode must be one of ${MODES.join(', ')}`);
  }
  return flags;
}

function event(type: string, level: string, message: string, data?: Record<string, unknown>): string {
  return JSON.stringify({ v: 1, type, level, message, time: new Date().toISOString(), ...(data ? { data } : {}) });
}

/** Write to stdout and resolve once the bytes are handed to the pipe, so exit loses none. */
function writeStdout(text: string): Promise<void> {
  return new Promise((done) => {
    if (process.stdout.write(text)) done();
    else process.stdout.once('drain', done);
  });
}

async function main(): Promise<number> {
  let flags: Flags | 'help';
  try {
    flags = parseFlags(process.argv.slice(2));
  } catch (error) {
    process.stderr.write(`putnami-generate: ${(error as Error).message}\n\n${USAGE}`);
    return 2;
  }
  if (flags === 'help') {
    process.stderr.write(USAGE);
    return 0;
  }

  const started = Date.now();
  const { jsonl } = flags;
  const projectRoot = resolve(flags.project);
  const onLog = (log: HookLogEvent): void => {
    if (jsonl) process.stdout.write(`${log.line}\n`);
    else if (log.level !== 'trace' && (log.level !== 'debug' || flags.debug)) {
      process.stderr.write(`${log.extension}: ${log.message}\n`);
    }
  };
  const options = {
    workspaceRoot: resolveWorkspaceRoot(projectRoot),
    projectRoot,
    projectName: resolveProjectName(projectRoot),
    mode: flags.mode,
    debug: flags.debug,
    clear: flags.clear,
    onLog,
  };

  let result: RunHooksResult;
  try {
    result = flags.hooksOnly ? await runHooks(options) : await generate(options);
  } catch (error) {
    const message = (error as Error).message;
    if (jsonl) await writeStdout(`${event('error', 'error', message)}\n`);
    else process.stderr.write(`putnami-generate: ${message}\n`);
    return 1;
  }

  // The infra merge reports what it skipped, as the CLI's generate step does.
  for (const warning of (result as GenerateResult).infraWarnings ?? []) {
    if (jsonl) await writeStdout(`${event('log', 'warn', `infra requirements: ${warning}`)}\n`);
    else process.stderr.write(`putnami-generate: infra requirements: ${warning}\n`);
  }

  const durationMs = Date.now() - started;
  const outputs = Object.keys(result.exports).length + Object.keys(result.assets).length;
  if (jsonl) {
    await writeStdout(
      `${event('summary', 'info', 'generate completed', {
        protocol: RUNNER_PROTOCOL,
        durationMs,
        outputs,
        exports: result.exports,
        assets: result.assets,
        hookCount: result.hookCount,
        statuses: result.statuses,
        unavailable: result.unavailable,
      })}\n`,
    );
  } else {
    process.stderr.write(`putnami-generate: ${result.hookCount} hook(s), ${outputs} output(s) in ${durationMs}ms\n`);
  }
  return 0;
}

process.exit(await main());
