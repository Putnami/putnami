/**
 * The putnami-build command: a project's production executable with Bun
 * alone. The fixture is a small server outside any workspace, whose
 * node_modules links this package and its runtime: the real generate hook
 * runs, the bundled serve entry is written, and the executable is compiled
 * and started.
 */
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  renameSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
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

/** The TypeScript extension's tsconfig, which `bun create @putnami` writes into a project of its own. */
const STANDALONE_TSCONFIG = join(PACKAGE, '../../extension/config/tsconfig.json');

/**
 * Makes the server a project that type-checks as `bun create @putnami` makes
 * one: the standalone tsconfig, and typescript and @types/bun installed
 * (linked here from this workspace, unless withTypeScript is false).
 */
function makeTypedServer(root: string, withTypeScript = true): string {
  const project = makeServer(root);
  writeFileSync(join(project, 'tsconfig.json'), readFileSync(STANDALONE_TSCONFIG));
  if (withTypeScript) {
    const require = createRequire(import.meta.url);
    symlinkSync(dirname(require.resolve('typescript/package.json')), join(project, 'node_modules', 'typescript'));
    mkdirSync(join(project, 'node_modules', '@types'), { recursive: true });
    symlinkSync(dirname(require.resolve('@types/bun/package.json')), join(project, 'node_modules', '@types', 'bun'));
  }
  return project;
}

/** An executable that serves, and the port it bound. */
interface Serving {
  port: number;
  /** Stops the executable and answers everything it printed. */
  stop: () => Promise<string>;
}

/**
 * Starts `binary` on a port it binds itself (PORT=0) and answers the port its
 * listening line announces. A port reserved here, released, then handed to the
 * executable races every other process on the machine: one that binds it in
 * between answers this test's requests.
 */
async function serve(binary: string, cwd: string, env: Record<string, string>): Promise<Serving> {
  const server = Bun.spawn([binary], {
    cwd,
    env: childEnv({ ...env, PORT: '0' }),
    stdout: 'pipe',
    stderr: 'pipe',
  });
  let text = '';
  const collect = async (stream: ReadableStream<Uint8Array>) => {
    const decoder = new TextDecoder();
    for await (const chunk of stream) text += decoder.decode(chunk, { stream: true });
  };
  const drained = Promise.all([
    collect(server.stdout as ReadableStream<Uint8Array>),
    collect(server.stderr as ReadableStream<Uint8Array>),
  ]);
  const stop = async () => {
    server.kill();
    await server.exited;
    await drained;
    return text;
  };
  const deadline = Date.now() + 30_000;
  for (;;) {
    const announced = /listening http:\/\/localhost:(\d+)/.exec(text);
    if (announced) return { port: Number(announced[1]), stop };
    if (server.exitCode !== null || Date.now() > deadline) {
      throw new Error(`the executable announced no listening port:\n${await stop()}`);
    }
    await Bun.sleep(20);
  }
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
      expect(result.stderr).toContain('2 module loader(s)');
      expect(result.exitCode).toBe(0);
      expect(readFileSync(join(project, '.gen/src/serve.bundled.loaders.ts'), 'utf8')).toContain('"api-loader"');

      const binary = join(project, 'dist', `serve.bundled${targetSuffix(hostCompileTarget())}`);
      expect(existsSync(binary)).toBe(true);
      const { port, stop } = await serve(binary, root, { NODE_ENV: 'production' });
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
        await stop();
      }
    },
  );

  specTest(
    'the executable serves the generated routes its build registered, without the project .gen',
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'packaged-routes',
      check: 'a-compiled-executable-serves-the-generated-routes-it-registered',
    },
    async () => {
      const project = makeServer(root);
      const result = run([], project);
      expect(result.exitCode).toBe(0);
      // The build wrote the routes module and the entry registers it, beside the API loader.
      expect(readFileSync(join(project, '.gen/src/serve.bundled.loaders.ts'), 'utf8')).toContain('"routes-loader"');
      const binary = join(project, 'dist', `serve.bundled${targetSuffix(hostCompileTarget())}`);
      // The executable reads no module from disk: the one it embeds serves.
      rmSync(join(project, '.gen'), { recursive: true, force: true });
      const { port, stop } = await serve(binary, root, { NODE_ENV: 'production', LOG_LEVEL: 'debug' });
      let body: unknown;
      let log = '';
      try {
        for (let attempt = 0; attempt < 100 && body === undefined; attempt++) {
          try {
            body = await (await fetch(`http://127.0.0.1:${port}/`)).json();
          } catch {
            await Bun.sleep(100);
          }
        }
      } finally {
        log = await stop();
      }
      expect(body).toEqual({ message: 'built without the CLI', env: 'production' });
      expect(log).not.toContain('generated routes not served');
      const served = log.split('\n').find((text) => text.includes('"generated routes"'));
      expect(served).toContain('GET /');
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
    expect(first.stderr).toContain('0 config definition(s) asserted at start');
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

  specTest(
    'asserts at start the config definitions the generate step registered, as the CLI build does',
    {
      feature: 'typescript/application-lifecycle',
      requirement: 'build-config-guard',
      check: 'a-project-without-the-cli-asserts-its-config-definitions-at-start',
    },
    async () => {
      const project = makeServer(root);
      // A definition registered only while the generate step runs: the
      // executable does not register it, so its start guard must refuse it.
      writeFileSync(
        join(project, 'src', 'main.ts'),
        "import { application, api, http } from '@putnami/application';\n" +
          "import { Config, configToken, Optional } from '@putnami/runtime';\n" +
          "if (process.env.REGISTER_GREETING === '1') configToken(Config('greeting', { text: Optional(String) }));\n" +
          'export const app = () => application().use(http()).use(api());\n',
      );
      const result = run([], project, { REGISTER_GREETING: '1' });
      expect(result.exitCode).toBe(0);
      expect(result.stderr).toContain('1 config definition(s) asserted at start');
      expect(readFileSync(join(project, '.gen/src/serve.bundled.loaders.ts'), 'utf8')).toContain(
        'assertRegisteredConfigDefinitions(["greeting"]);',
      );

      const binary = join(project, 'dist', `serve.bundled${targetSuffix(hostCompileTarget())}`);
      const server = Bun.spawn([binary], {
        cwd: root,
        // It fails before it listens: no port to pick.
        env: childEnv({ PORT: '0', NODE_ENV: 'production' }),
        stdout: 'pipe',
        stderr: 'pipe',
      });
      const timer = setTimeout(() => server.kill(), 30_000);
      const exitCode = await server.exited;
      clearTimeout(timer);
      const output = `${await new Response(server.stdout).text()}${await new Response(server.stderr).text()}`;
      expect(exitCode).not.toBe(0);
      expect(output).toContain('capability manifest config definitions were not activated');
      expect(output).toContain('greeting');
    },
  );

  specTest(
    'fails a type error with the compiler diagnostic before it compiles, and builds once it is fixed',
    { ...SPEC, check: 'a-type-error-fails-the-build-before-it-compiles' },
    () => {
      const project = makeTypedServer(root);
      // What a Bun-only agent writes: Bun runs it, the project's tsconfig refuses it.
      const source = join(project, 'src', 'tokens.ts');
      writeFileSync(source, "export const tokens = process.env.API_TOKENS ?? '';\n");
      const failed = run([], project);
      expect(failed.exitCode).toBe(1);
      expect(failed.stderr).toContain('src/tokens.ts');
      expect(failed.stderr).toContain('TS4111');
      expect(failed.stderr).toContain('the project does not type-check');
      expect(existsSync(join(project, 'dist'))).toBe(false);

      writeFileSync(source, "export const tokens = process.env['API_TOKENS'] ?? '';\n");
      const fixed = run([], project);
      expect(fixed.stderr).toContain('type-checked in ');
      expect(fixed.exitCode).toBe(0);
      expect(existsSync(join(project, 'dist', `serve.bundled${targetSuffix(hostCompileTarget())}`))).toBe(true);
    },
  );

  it('leaves the tests and a project without a tsconfig out of the type check', () => {
    const project = makeTypedServer(root);
    mkdirSync(join(project, 'test'));
    writeFileSync(join(project, 'test', 'tokens.test.ts'), 'export const token: string = process.env.X;\n');
    const result = run([], project);
    expect(result.stderr).toContain('type-checked in ');
    expect(result.exitCode).toBe(0);

    const bare = makeServer(join(root, 'bare'));
    const skipped = run([], bare);
    expect(skipped.stderr).toContain('type check skipped: no tsconfig.json');
    expect(skipped.exitCode).toBe(0);
  });

  it('checks the bundled entry this build writes, not the one an earlier build left', () => {
    const project = makeTypedServer(root);
    const first = run([], project);
    expect(first.exitCode).toBe(0);
    expect(readFileSync(join(project, '.gen/src/serve.bundled.ts'), 'utf8')).toContain('/src/main');

    // The app entry moves: the earlier bundled entry still imports src/main.
    renameSync(join(project, 'src', 'main.ts'), join(project, 'src', 'app.ts'));
    const manifest = JSON.parse(readFileSync(join(project, 'package.json'), 'utf8'));
    writeFileSync(join(project, 'package.json'), JSON.stringify({ ...manifest, main: 'src/app.ts' }));
    const serve = join(project, 'src', 'serve.ts');
    writeFileSync(serve, readFileSync(serve, 'utf8').replace("'./main'", "'./app'"));
    const second = run([], project);
    expect(second.stderr).toContain('type-checked in ');
    expect(second.exitCode).toBe(0);
    expect(readFileSync(join(project, '.gen/src/serve.bundled.ts'), 'utf8')).toContain('/src/app');
  });

  it('names the fix when typescript does not resolve from a project that has a tsconfig', () => {
    const project = makeTypedServer(root, false);
    const result = run([], project);
    expect(result.exitCode).toBe(1);
    expect(result.stderr).toContain('add it to the devDependencies (bun add --dev typescript)');

    expect(existsSync(join(project, 'dist'))).toBe(false);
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
