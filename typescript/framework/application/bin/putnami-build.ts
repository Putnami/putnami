#!/usr/bin/env bun
/**
 * putnami-build: build a project's production executable with Bun alone.
 *
 * Runs the generate step (putnami-generate), type-checks the project as
 * `putnami build` does (a type error fails the build before it compiles),
 * writes the bundled serve entry `putnami build` writes, and compiles it into
 * one executable with NODE_ENV=production. With --image, it stages beside the
 * executable the Dockerfile of the distroless image `putnami package --docker`
 * builds. It starts the executable this machine runs once, as `putnami build
 * --compile` does. It needs neither the Putnami CLI nor a `putnami.workspace.json`.
 *
 * Usage:
 *   bun run putnami-build [--project <dir>] [--outdir <dir>] [--target <bun-target>]
 *                         [--image] [--platform <os/arch>] [--port <port>] [--clear] [--debug]
 */

import { existsSync, rmSync } from 'node:fs';
import { basename, join, relative, resolve } from 'node:path';
import {
  activationFromGenerate,
  BUNDLED_SERVE_ENTRY,
  START_CHECK_VARIABLE,
  writeBundledServe,
} from '../src/build/bundled-serve';
import { removeConfigDefinitionPaths } from '../src/build/config-definitions';
import {
  checkCompiledStart,
  compile,
  DEFAULT_IMAGE_PLATFORM,
  hostCompileTarget,
  imageCompileTarget,
} from '../src/build/compile';
import { assertImageOutdir, stagePublicFiles, writeImageContext } from '../src/build/image';
import { resolveCompileSplitting, resolveCompileStartCheck, resolveRuntime } from '../src/build/runtime';
import { typeCheck } from '../src/build/typecheck';
import { generate, type HookLogEvent, resolveProjectName, resolveWorkspaceRoot } from '../src/generate/runner';

const USAGE = `putnami-build - build a project's production executable with Bun alone

Usage:
  putnami-build [options]

Options:
  --project <dir>       Project directory (default: the working directory)
  --outdir <dir>        Where the executable goes (default: <project>/dist)
  --target <target>     Bun compile target (default: this machine's, e.g. bun-linux-x64)
  --image               Also stage the Dockerfile of the distroless image, and compile
                        for the image's platform
  --platform <os/arch>  Image platform (default: ${DEFAULT_IMAGE_PLATFORM})
  --splitting           Split the executable's code, as options["@putnami/typescript"]
                        .compileSplitting does: it starts where Bun's bundle evaluates
                        a package out of order, but is not byte-identical across compiles
                        when a module loaded through import() imports CSS
  --no-start-check      Do not start the executable once after it compiles, as
                        options["@putnami/typescript"].compileStartCheck false does
  --port <port>         Image port (default: putnami.port of conf/, else 3000)
  --clear               Remove .gen before generating
  --debug               Pass debug to every generate hook
  -h, --help            Show this help
`;

interface Flags {
  project: string;
  outdir?: string;
  target?: string;
  image: boolean;
  splitting: boolean;
  startCheck: boolean;
  platform?: string;
  port?: number;
  clear: boolean;
  debug: boolean;
}

class UsageError extends Error {}

function parseFlags(argv: readonly string[]): Flags | 'help' {
  const flags: Flags = { project: '.', image: false, splitting: false, startCheck: true, clear: false, debug: false };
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
      case '--outdir':
        flags.outdir = value();
        break;
      case '--target':
        flags.target = value();
        break;
      case '--image':
        flags.image = true;
        break;
      case '--splitting':
        flags.splitting = true;
        break;
      case '--no-start-check':
        flags.startCheck = false;
        break;
      case '--platform':
        flags.platform = value();
        break;
      case '--port': {
        const port = Number(value());
        if (!Number.isInteger(port) || port < 1 || port > 65_535) throw new UsageError('--port must be a port number');
        flags.port = port;
        break;
      }
      case '--clear':
        flags.clear = true;
        break;
      case '--debug':
        flags.debug = true;
        break;
      default:
        throw new UsageError(`unknown argument ${arg}`);
    }
  }
  if (flags.image && flags.target !== undefined) {
    throw new UsageError('--target and --image exclude each other: the image platform decides the target');
  }
  if (!flags.image && (flags.platform !== undefined || flags.port !== undefined)) {
    throw new UsageError('--platform and --port need --image');
  }
  return flags;
}

async function main(): Promise<number> {
  let flags: Flags | 'help';
  try {
    flags = parseFlags(process.argv.slice(2));
  } catch (error) {
    process.stderr.write(`putnami-build: ${(error as Error).message}\n\n${USAGE}`);
    return 2;
  }
  if (flags === 'help') {
    process.stderr.write(USAGE);
    return 0;
  }

  const started = Date.now();
  const projectRoot = resolve(flags.project);
  const projectName = resolveProjectName(projectRoot);
  const workspaceRoot = resolveWorkspaceRoot(projectRoot);
  const outdir = resolve(projectRoot, flags.outdir ?? 'dist');
  const log = (text: string): void => {
    process.stderr.write(`putnami-build: ${text}\n`);
  };
  try {
    if (resolveRuntime(workspaceRoot, projectRoot) === 'node') {
      throw new Error(
        'the project runs on Node (options["@putnami/typescript"].runtime "node"): putnami-build builds a Bun executable and its image only; putnami build and putnami package build a Node workload',
      );
    }
    const platform = flags.platform ?? DEFAULT_IMAGE_PLATFORM;
    const target = flags.image ? imageCompileTarget(platform) : (flags.target ?? hostCompileTarget());
    if (flags.image) assertImageOutdir(projectRoot, outdir);
    // The build stamp is the CLI's. A stamp a previous `putnami build` left
    // would make the generate hooks publish a capability manifest that
    // describes that build's tree, so this build removes it and publishes none.
    const stamp = join(projectRoot, '.gen', 'version.json');
    if (existsSync(stamp)) {
      rmSync(stamp, { force: true });
      log('removed .gen/version.json, the build stamp of a previous putnami build');
    }
    // The config definitions are the ones this generate step writes, never a
    // previous run's: a project whose Application is gone declares none.
    removeConfigDefinitionPaths(projectRoot);
    // The generate hooks see the shell's environment, as under `putnami
    // build`; each production bundle and the compile set NODE_ENV themselves.
    const generated = await generate({
      workspaceRoot,
      projectRoot,
      projectName,
      mode: 'build',
      debug: flags.debug,
      clear: flags.clear,
      onLog: (event: HookLogEvent) => {
        if (event.level !== 'trace' && (event.level !== 'debug' || flags.debug)) {
          process.stderr.write(`${event.extension}: ${event.message}\n`);
        }
      },
    });
    const activation = activationFromGenerate(projectRoot, generated.exports);
    if (writeBundledServe(projectRoot, activation) === undefined) {
      throw new Error('the project has no app entrypoint: package.json main, else src/main.ts');
    }
    log(`generated (${generated.hookCount} hook(s)), ${activation.loaders.length} module loader(s)`);
    log(`${activation.configPaths.length} config definition(s) asserted at start`);
    // After the generate step and the bundled entry, so the check reads the
    // .gen sources this build wrote, never those of an earlier build; before
    // the compile, so a type error leaves no executable.
    const checkStarted = Date.now();
    const checked = typeCheck(projectRoot, workspaceRoot);
    if (checked.kind === 'skipped') {
      log(`type check skipped: ${checked.reason}`);
    } else if (checked.kind === 'failed') {
      process.stderr.write(`${checked.diagnostics}\n`);
      throw new Error(
        `the project does not type-check (${relative(process.cwd(), checked.tsconfig) || checked.tsconfig}): fix the errors above, nothing was compiled`,
      );
    } else {
      log(`type-checked in ${Date.now() - checkStarted}ms`);
    }
    const binary = await compile({
      projectRoot,
      entrypoint: BUNDLED_SERVE_ENTRY,
      outdir,
      target,
      splitting: flags.splitting || resolveCompileSplitting(workspaceRoot, projectRoot),
    });
    log(`compiled ${relative(process.cwd(), binary) || binary} [${target}]`);
    // The executable this machine runs starts once: a crash while its modules evaluate fails the build.
    if (target === hostCompileTarget() && flags.startCheck && resolveCompileStartCheck(workspaceRoot, projectRoot)) {
      const warning = await checkCompiledStart(binary, START_CHECK_VARIABLE);
      log(warning ?? 'started the executable once');
    }
    if (!flags.image) {
      stagePublicFiles(projectRoot, outdir);
    } else {
      // The image names its executable after the project; a project with no name takes its directory's.
      const imageName = projectName ?? basename(projectRoot);
      const dockerfile = writeImageContext({
        projectRoot,
        binary,
        outdir,
        projectName: imageName,
        platform,
        port: flags.port,
      });
      log(
        `staged ${relative(process.cwd(), dockerfile) || dockerfile}: docker build ${relative(process.cwd(), outdir) || '.'}`,
      );
    }
  } catch (error) {
    log((error as Error).message);
    return 1;
  }
  log(`done in ${Date.now() - started}ms`);
  return 0;
}

process.exit(await main());
