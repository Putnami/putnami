import { relative } from 'node:path';
import { CreateError, createProject, readPinnedVersions } from './create';
import { UnpinnedFrameworkPackageError } from './render';
import { DEFAULT_TEMPLATE, TEMPLATES } from './templates';

/** What the command prints and where. */
export interface CliIO {
  out: (line: string) => void;
  err: (line: string) => void;
  cwd: string;
}

/** The usage text of the command. */
export function usage(): string {
  const names = Object.entries(TEMPLATES)
    .map(([short, template]) => `    ${short.padEnd(8)}${template.description}`)
    .join('\n');
  return `Usage: bun create @putnami <directory> [--template <name>] [--registry <url>]

Creates a Putnami TypeScript application in <directory>, a new or empty directory.

Options:
  --template <name>  the template to render, ${DEFAULT_TEMPLATE} by default:
${names}
  --registry <url>   resolve the @putnami packages from this registry, written to bunfig.toml
  --help             print this help
`;
}

interface ParsedArgs {
  directory?: string;
  template?: string;
  registry?: string;
  help: boolean;
}

function parseArgs(args: readonly string[]): ParsedArgs {
  const parsed: ParsedArgs = { help: false };
  for (let i = 0; i < args.length; i++) {
    const arg = args[i] as string;
    const [flag, inline] = arg.startsWith('--') && arg.includes('=') ? arg.split(/=(.*)/s, 2) : [arg, undefined];
    const value = (): string => {
      if (inline !== undefined) {
        return inline;
      }
      const next = args[++i];
      if (next === undefined) {
        throw new CreateError(`${flag} needs a value`, `pass ${flag} <value>`);
      }
      return next;
    };
    switch (flag) {
      case '--help':
      case '-h':
        parsed.help = true;
        break;
      case '--template':
      case '-t':
        parsed.template = value();
        break;
      case '--registry':
        parsed.registry = value();
        break;
      default:
        if (arg.startsWith('-')) {
          throw new CreateError(`unknown option ${arg}`, 'run with --help to list the options');
        }
        if (parsed.directory !== undefined) {
          throw new CreateError(`unexpected argument ${arg}`, 'pass one directory');
        }
        parsed.directory = arg;
    }
  }
  return parsed;
}

/**
 * Runs the command with `args`, the arguments after the program name, and
 * returns its exit code: 0 on success, 2 on a usage error, 1 when the create
 * is refused.
 */
export function run(args: readonly string[], io: CliIO, pinned = readPinnedVersions): number {
  let parsed: ParsedArgs;
  try {
    parsed = parseArgs(args);
  } catch (err) {
    if (err instanceof CreateError) {
      io.err(`error: ${err.message}\n  fix: ${err.fix}`);
      return 2;
    }
    throw err;
  }
  if (parsed.help) {
    io.out(usage());
    return 0;
  }
  if (parsed.directory === undefined) {
    io.err(`error: name the directory to create\n\n${usage()}`);
    return 2;
  }
  try {
    const { version, versions } = pinned();
    const result = createProject({
      directory: parsed.directory,
      template: parsed.template,
      registry: parsed.registry,
      versions,
      putnamiVersion: version,
      cwd: io.cwd,
    });
    const shown = relative(io.cwd, result.directory) || '.';
    io.out(`Created ${result.name} from ${result.template.name} in ${shown}

Next:
  cd ${shown}
  bun install
  bun dev
`);
    return 0;
  } catch (err) {
    if (err instanceof CreateError) {
      io.err(`error: ${err.message}\n  fix: ${err.fix}`);
      return 1;
    }
    if (err instanceof UnpinnedFrameworkPackageError) {
      io.err(`error: ${err.message}`);
      return 1;
    }
    throw err;
  }
}
