/**
 * The production-executable line of the typescript-web AGENTS.md leads to a
 * production executable that starts: the executable compiled for this machine
 * lands at the path the guidance names, and started from the project's
 * directory, as the guidance says, it answers GET / with its home page and
 * serves the client files that page loads.
 *
 * In a workspace the guidance names `putnami build --projects <p> --types
 * --compile`, whose compile step writes the host's executable to
 * `.putnami/out/<path>/~build/compile/`. The proof has no Putnami CLI, so it
 * compiles with `putnami-build` of @putnami/application into that directory:
 * the two write the same bundled serve entry and compile it with the same
 * arguments (the application's doc/build.md, "The same build as putnami
 * build"), and the extension's own tests pin the host target and the file name.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout } from 'bun:test';
import { existsSync, readFileSync } from 'node:fs';
import { arch, platform } from 'node:os';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  discoverTemplates,
  disposeProject,
  findWorkspaceRoot,
  prepareProject,
  type RenderedProject,
  TYPESCRIPT_EXTENSION,
} from './harness';

// The run generates, type-checks and compiles the app from the framework sources on a loaded host.
setDefaultTimeout(300_000);

const proofDir = dirname(import.meta.dir);
const root = findWorkspaceRoot(proofDir);
const template = discoverTemplates(dirname(proofDir), TYPESCRIPT_EXTENSION).find(
  (candidate) => candidate.name === 'typescript-web',
);

/** The build command and the paths the guidance names, with its placeholders. */
const WORKSPACE_COMMAND = 'putnami build --projects <p> --types --compile';
const WORKSPACE_PATH = '.putnami/out/<path>/~build/compile/serve.bundled-<os>-<arch>';
const BARE_PATH = 'dist/serve.bundled-<os>-<arch>';

/** The `<os>-<arch>` of this machine, as a bun compile target spells it: linux-x64, darwin-arm64. */
function hostSuffix(): string {
  return `${platform()}-${arch()}`;
}

/** The environment of a shell outside the CLI: no PUTNAMI_* variable. */
function bareEnv(cwd: string, extra: Record<string, string> = {}): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) env[key] = value;
  }
  env['PWD'] = cwd;
  return { ...env, ...extra };
}

async function freePort(): Promise<number> {
  const server = Bun.serve({ port: 0, fetch: () => new Response() });
  const port = server.port as number;
  await server.stop(true);
  return port;
}

/** Polls GET / until it answers or the deadline passes, and returns the last answer. */
async function homePage(
  port: number,
  exited: () => boolean,
  deadlineMs: number,
): Promise<{ status?: number; body: string }> {
  const deadline = Date.now() + deadlineMs;
  let last: { status?: number; body: string } = { body: '' };
  while (Date.now() < deadline && !exited()) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}/`);
      last = { status: response.status, body: await response.text() };
      if (last.status === 200) return last;
    } catch {
      // Not listening yet.
    }
    await Bun.sleep(200);
  }
  return last;
}

/** The same-origin scripts and stylesheets a page loads. */
function clientFiles(html: string): string[] {
  const files = new Set<string>();
  for (const match of html.matchAll(/<(?:script|link)\b[^>]*\b(?:src|href)="(\/[^"/][^"]*)"/g)) {
    const path = match[1] as string;
    if (/\.(?:js|css)(?:\?|$)/.test(path)) files.add(path);
  }
  return [...files];
}

describe('the production executable of the typescript-web template', () => {
  let rendered: RenderedProject | undefined;

  beforeAll(() => {
    if (!template) throw new Error('the typescript-web template is not beside the proof');
    rendered = prepareProject(root, proofDir, template);
  });

  afterAll(() => {
    disposeProject(rendered);
  });

  specTest(
    'starts from the path its AGENTS.md names and serves its home page',
    {
      feature: 'typescript/web-template',
      requirement: 'its-production-executable-starts-where-its-agent-guidance-says',
      check: 'the-documented-executable-serves-its-home-page',
    },
    async () => {
      const { project, workspace, vars } = rendered as RenderedProject;
      const guidance = readFileSync(join(project, 'AGENTS.md'), 'utf8');
      const buildLine = guidance.split('\n').find((line) => line.startsWith('The production executable')) ?? '';
      const commands = guidance.split('\n').find((line) => line.startsWith('| Production executable')) ?? '';
      expect(commands).toContain(`\`${WORKSPACE_COMMAND}\``);
      expect(commands).toContain('`bun run build`');
      expect(buildLine).toContain(WORKSPACE_PATH);
      expect(buildLine).toContain(BARE_PATH);

      // The command output directory of the project's build, at its path from the root.
      const outdir = join(workspace, '.putnami', 'out', vars.projectPath, '~build', 'compile');
      const build = Bun.spawn([process.execPath, 'run', 'build', '--', '--outdir', outdir], {
        cwd: project,
        env: bareEnv(project),
        stdin: 'ignore',
        stdout: 'pipe',
        stderr: 'pipe',
      });
      const [stdout, stderr, buildExit] = await Promise.all([
        new Response(build.stdout).text(),
        new Response(build.stderr).text(),
        build.exited,
      ]);
      if (buildExit !== 0) {
        throw new Error(`bun run build exited ${buildExit}:\n${`${stdout}${stderr}`.slice(-8000)}`);
      }
      const executable = join(
        workspace,
        WORKSPACE_PATH.replace('<path>', vars.projectPath).replace('<os>-<arch>', hostSuffix()),
      );
      expect(existsSync(executable)).toBe(true);

      // Started from the project's directory, which holds the client files it serves.
      const port = await freePort();
      const server = Bun.spawn([executable], {
        cwd: project,
        env: bareEnv(project, { PORT: String(port), NODE_ENV: 'production' }),
        stdin: 'ignore',
        stdout: 'pipe',
        stderr: 'pipe',
      });
      let exited = false;
      void server.exited.then(() => {
        exited = true;
      });
      try {
        const home = await homePage(port, () => exited, 60_000);
        if (home.status !== 200) {
          server.kill();
          const output = `${await new Response(server.stdout).text()}${await new Response(server.stderr).text()}`;
          throw new Error(`GET / answered ${home.status ?? 'nothing'}:\n${output.slice(-8000)}`);
        }
        const files = clientFiles(home.body);
        expect(files.length).toBeGreaterThan(0);
        for (const file of files) {
          const status = (await fetch(`http://127.0.0.1:${port}${file}`)).status;
          expect({ file, status }).toEqual({ file, status: 200 });
        }
      } finally {
        server.kill();
        await server.exited;
      }
    },
  );
});
