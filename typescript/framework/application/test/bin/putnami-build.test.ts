/**
 * The putnami-build command: a project's production executable with Bun
 * alone. The fixture is a small server outside any workspace, whose
 * node_modules links this package and its runtime: the real generate hook
 * runs, the bundled serve entry is written, and the executable is compiled
 * and started.
 */
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { hostCompileTarget, targetSuffix } from '../../src/build/compile';

// The command runs the generate hook and a whole bun compile.
setDefaultTimeout(120_000);

const PACKAGE = resolve(import.meta.dir, '../..');
const COMMAND = join(PACKAGE, 'bin/putnami-build.ts');
const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'build-runner' } as const;

interface Run {
  exitCode: number;
  stdout: string;
  stderr: string;
}

function childEnv(env: Record<string, string | undefined> = {}): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_') && key !== 'NODE_ENV') out[key] = value;
  }
  for (const [key, value] of Object.entries(env)) if (value !== undefined) out[key] = value;
  return out;
}

function run(args: string[], cwd: string, env: Record<string, string | undefined> = {}): Run {
  const proc = Bun.spawnSync([process.execPath, COMMAND, ...args], { cwd, env: childEnv(env), timeout: 110_000 });
  return { exitCode: proc.exitCode ?? -1, stdout: proc.stdout.toString(), stderr: proc.stderr.toString() };
}

function makeServer(root: string): string {
  const project = join(root, 'app');
  mkdirSync(join(project, 'src', 'api'), { recursive: true });
  writeFileSync(
    join(project, 'package.json'),
    JSON.stringify({
      name: '@example/standalone',
      main: 'src/main.ts',
      exports: { './serve': './src/serve.ts' },
      dependencies: { '@putnami/application': '*', '@putnami/runtime': '*' },
    }),
  );
  writeFileSync(
    join(project, 'src', 'main.ts'),
    "import { application, api, http } from '@putnami/application';\nexport const app = () => application().use(http()).use(api());\n",
  );
  writeFileSync(
    join(project, 'src', 'serve.ts'),
    "import { bootstrapServe } from '@putnami/application';\nimport { app } from './main';\n\nawait bootstrapServe(app);\n",
  );
  writeFileSync(
    join(project, 'src', 'api', 'get.ts'),
    "import { endpoint } from '@putnami/application';\nexport const GET = endpoint().handle(() => ({ message: 'built without the CLI', env: process.env.NODE_ENV }));\n",
  );
  mkdirSync(join(project, 'node_modules', '@putnami'), { recursive: true });
  symlinkSync(PACKAGE, join(project, 'node_modules', '@putnami', 'application'));
  symlinkSync(
    join(PACKAGE, 'node_modules', '@putnami', 'runtime'),
    join(project, 'node_modules', '@putnami', 'runtime'),
  );
  return project;
}

function freePort(): Promise<number> {
  return new Promise((done, fail) => {
    const server = createServer();
    server.once('error', fail);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      server.close(() => done(typeof address === 'object' && address ? address.port : 0));
    });
  });
}

describe('putnami-build', () => {
  let root: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-build-'));
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  specTest(
    'compiles an executable that serves the app, from a project without the CLI',
    { ...SPEC, check: 'a-project-without-the-cli-compiles-a-binary-that-serves' },
    async () => {
      const project = makeServer(root);
      // A development shell still builds for production.
      const result = run([], project, { NODE_ENV: 'development' });
      expect(result.stderr).toContain('1 module loader(s)');
      expect(result.exitCode).toBe(0);
      expect(readFileSync(join(project, '.gen/src/serve.bundled.loaders.ts'), 'utf8')).toContain('"api-loader"');

      const binary = join(project, 'dist', `serve.bundled${targetSuffix(hostCompileTarget())}`);
      expect(existsSync(binary)).toBe(true);
      const port = await freePort();
      const server = Bun.spawn([binary], {
        cwd: root,
        env: childEnv({ PORT: String(port), NODE_ENV: 'production' }),
        stdout: 'ignore',
        stderr: 'ignore',
      });
      try {
        let body: unknown;
        for (let attempt = 0; attempt < 100 && body === undefined; attempt++) {
          try {
            const response = await fetch(`http://127.0.0.1:${port}/`);
            body = await response.json();
          } catch {
            await Bun.sleep(100);
          }
        }
        expect(body).toEqual({ message: 'built without the CLI', env: 'production' });
      } finally {
        server.kill();
        await server.exited;
      }
    },
  );

  it('stages the image beside an executable compiled for the image platform', () => {
    const project = makeServer(root);
    const result = run(['--image', '--platform', 'linux/arm64', '--port', '8080', '--outdir', 'out'], project);
    expect(result.exitCode).toBe(0);
    expect(existsSync(join(project, 'out', 'serve.bundled-linux-arm64'))).toBe(true);
    const dockerfile = readFileSync(join(project, 'out', 'Dockerfile'), 'utf8');
    expect(dockerfile).toContain('FROM --platform=linux/arm64 ');
    expect(dockerfile).toContain('COPY --chmod=0755 serve.bundled-linux-arm64 /app/@example/standalone');
    expect(dockerfile).toContain('EXPOSE 8080/tcp');
    expect(existsSync(join(project, 'out', 'putnami-buildinfo.json'))).toBe(true);
  });

  it('removes the build stamp a previous putnami build left, and so publishes no capability manifest', () => {
    const project = makeServer(root);
    const first = run([], project);
    expect(first.exitCode).toBe(0);
    const fresh = readFileSync(join(project, '.gen/src/serve.bundled.loaders.ts'), 'utf8');
    expect(fresh).toContain('assertRegisteredConfigDefinitions([]);');
    expect(first.stderr).toContain('no capability manifest without the CLI');
    expect(first.stderr).not.toContain('removed .gen/version.json');

    // The stamp a CLI build writes: with it, the generate hook would publish a
    // manifest of that build's tree.
    writeFileSync(
      join(project, '.gen', 'version.json'),
      JSON.stringify({
        name: '@example/standalone',
        capabilityRoot: '.',
        capabilityPackages: [{ package: '@example/standalone', version: '0.0.0', evidencePath: 'putnami.json' }],
      }),
    );
    const second = run([], project);
    expect(second.exitCode).toBe(0);
    expect(second.stderr).toContain('removed .gen/version.json');
    expect(existsSync(join(project, '.gen', 'version.json'))).toBe(false);
    expect(existsSync(join(project, '.gen', 'schema', 'capabilities.json'))).toBe(false);
    expect(readFileSync(join(project, '.gen/src/serve.bundled.loaders.ts'), 'utf8')).toBe(fresh);
  });

  it('refuses a project that runs on Node, and an image output directory over the project .gen', () => {
    const project = makeServer(root);
    writeFileSync(
      join(project, 'putnami.json'),
      JSON.stringify({ options: { '@putnami/typescript': { runtime: 'node' } } }),
    );
    const node = run([], project);
    expect(node.exitCode).toBe(1);
    expect(node.stderr).toContain('the project runs on Node');

    writeFileSync(
      join(project, 'putnami.json'),
      JSON.stringify({ options: { '@putnami/typescript': { runtime: 'bun' } } }),
    );
    const over = run(['--image', '--outdir', '.'], project);
    expect(over.exitCode).toBe(1);
    expect(over.stderr).toContain("would stage over the project's .gen");
    expect(existsSync(join(project, '.gen'))).toBe(false);
  });

  it('fails a project that has no app entrypoint', () => {
    const project = join(root, 'library');
    mkdirSync(project);
    writeFileSync(join(project, 'package.json'), JSON.stringify({ name: 'library' }));
    const result = run([], project);
    expect(result.exitCode).toBe(1);
    expect(result.stderr).toContain('the project has no app entrypoint');
  });

  it('refuses a usage error', () => {
    const cases: [string[], string][] = [
      [['--bogus'], 'unknown argument --bogus'],
      [['--outdir'], '--outdir needs a value'],
      [['--port', '0', '--image'], '--port must be a port number'],
      [['--image', '--target', 'bun-linux-x64'], '--target and --image exclude each other'],
      [['--platform=linux/amd64'], '--platform and --port need --image'],
    ];
    for (const [args, message] of cases) {
      const result = run(args, root);
      expect(result.exitCode).toBe(2);
      expect(result.stderr).toContain(message);
    }
    const help = run(['--help'], root);
    expect(help.exitCode).toBe(0);
    expect(help.stderr).toContain('Usage:');
  });
});
