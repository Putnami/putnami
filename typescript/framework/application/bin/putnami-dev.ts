#!/usr/bin/env bun
/**
 * putnami-dev: serve a project in development with Bun alone.
 *
 * Runs the generate runner, serves the project's serve entry, and on each
 * change under src/ generates again and restarts the server. It needs neither
 * the Putnami CLI nor a `putnami.workspace.json`.
 *
 * Usage:
 *   bun run putnami-dev [--project <dir>] [--port <n>] [--entry <file>] [--debug]
 */

import { resolve } from 'node:path';
import { DevServer } from '../src/dev/dev-server';

const USAGE = `putnami-dev - serve a project in development with Bun alone

Usage:
  putnami-dev [options]

Options:
  --project <dir>   Project directory (default: the working directory)
  --port <n>        Port to serve on, 0 for one the system picks, named once
                    bound (default: PORT, else 3000)
  --entry <file>    Serve entry (default: the "./serve" export of package.json);
                    it must start a Putnami application, which announces that
                    it serves with a putnami.ready record
  --debug           Pass debug to every hook and print its debug logs
  -h, --help        Show this help
`;

interface Flags {
  project: string;
  port: number;
  entry?: string;
  debug: boolean;
}

class UsageError extends Error {}

function parsePort(value: string): number {
  const port = Number(value);
  if (!Number.isInteger(port) || port < 0 || port > 65_535)
    throw new UsageError(`--port must be a port number, or 0, not ${value}`);
  return port;
}

function parseFlags(argv: readonly string[]): Flags | 'help' {
  const envPort = process.env['PORT'];
  const flags: Flags = { project: '.', port: envPort ? parsePort(envPort) : 3000, debug: false };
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
      case '--port':
        flags.port = parsePort(value());
        break;
      case '--entry':
        flags.entry = value();
        break;
      case '--debug':
        flags.debug = true;
        break;
      default:
        throw new UsageError(`unknown argument ${arg}`);
    }
  }
  return flags;
}

async function main(): Promise<number | undefined> {
  let flags: Flags | 'help';
  try {
    flags = parseFlags(process.argv.slice(2));
  } catch (error) {
    if (!(error instanceof UsageError)) throw error;
    process.stderr.write(`putnami-dev: ${error.message}\n\n${USAGE}`);
    return 2;
  }
  if (flags === 'help') {
    process.stderr.write(USAGE);
    return 0;
  }

  let server: DevServer;
  try {
    server = new DevServer({
      projectRoot: resolve(flags.project),
      port: flags.port,
      entry: flags.entry,
      debug: flags.debug,
    });
  } catch (error) {
    process.stderr.write(`putnami-dev: ${(error as Error).message}\n`);
    return 1;
  }
  const shutdown = (): void => {
    void server.stop().then(() => process.exit(0));
  };
  process.once('SIGINT', shutdown);
  process.once('SIGTERM', shutdown);
  await server.start();
  // Serve until a signal stops the server.
  return undefined;
}

const code = await main();
if (code !== undefined) process.exit(code);
