/**
 * The stylesheet fixture app (`test/fixtures/stylesheet-app`), copied into a
 * consumer project, generated as `putnami build` does, and served in a child
 * process: a global stylesheet in the root layout, a CSS Module in the home
 * page, a stylesheet of its own in `/about`, and `/plain` with none.
 */
import { cpSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

export const packageRoot = join(import.meta.dir, '..', '..');
export const workspaceRoot = join(packageRoot, '..', '..', '..');
const fixtureRoot = join(packageRoot, 'test', 'fixtures', 'stylesheet-app');

/**
 * Copy the fixture into `projectRoot` and run the web build hook on it. `links` names packages to
 * link into its `node_modules`, by name, to their directories, as a workspace links its packages.
 */
export function generateStylesheetApp(
  projectRoot: string,
  files: Record<string, string> = {},
  remove: string[] = [],
  links: Record<string, string> = {},
): void {
  rmSync(projectRoot, { recursive: true, force: true });
  mkdirSync(projectRoot, { recursive: true });
  cpSync(fixtureRoot, projectRoot, { recursive: true });
  // The project's own files: the fixture holds only its sources, which this package type-checks.
  writeFileSync(join(projectRoot, 'putnami.json'), '{"name":"@example/stylesheet-app"}\n');
  writeFileSync(
    join(projectRoot, 'package.json'),
    '{"name":"@example/stylesheet-app","version":"0.0.0","private":true,"main":"src/main.ts"}\n',
  );
  writeFileSync(
    join(projectRoot, 'tsconfig.json'),
    '{"compilerOptions":{"jsx":"react-jsx","module":"esnext","target":"esnext","moduleResolution":"bundler"}}\n',
  );
  for (const path of remove) rmSync(join(projectRoot, path), { force: true });
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(join(projectRoot, path, '..'), { recursive: true });
    writeFileSync(join(projectRoot, path), content);
  }
  const modules = join(projectRoot, 'node_modules');
  mkdirSync(join(modules, '@putnami'), { recursive: true });
  symlinkSync(packageRoot, join(modules, '@putnami', 'web'), 'junction');
  for (const name of ['application', 'runtime', 'utils']) {
    symlinkSync(join(workspaceRoot, 'typescript', 'framework', name), join(modules, '@putnami', name), 'junction');
  }
  for (const name of ['react', 'react-dom']) {
    symlinkSync(join(packageRoot, 'node_modules', name), join(modules, name), 'junction');
  }
  for (const [name, target] of Object.entries(links)) {
    mkdirSync(join(modules, name, '..'), { recursive: true });
    symlinkSync(target, join(modules, name), 'junction');
  }
  const contextPath = join(projectRoot, 'context.json');
  writeFileSync(
    contextPath,
    `${JSON.stringify({
      workspaceRoot,
      projectRoot,
      extensionRoot: packageRoot,
      outputRoot: join(projectRoot, '.gen'),
      cacheRoot: join(projectRoot, '.cache'),
      debug: false,
      hook: 'preBuild',
      extension: '@putnami/web',
      projectName: '@example/stylesheet-app',
      mode: 'build',
    })}\n`,
  );
  const run = Bun.spawnSync(
    [process.execPath, 'run', join(packageRoot, 'bin', 'generate.ts'), '--putnami-context', contextPath],
    { cwd: projectRoot, stdout: 'pipe', stderr: 'pipe', timeout: 120_000 },
  );
  if (run.exitCode !== 0) {
    throw new Error(
      `the web build hook failed on the stylesheet app:\n${run.stderr.toString()}${run.stdout.toString()}`,
    );
  }
}

export function readGenerated(projectRoot: string, path: string): string {
  return readFileSync(join(projectRoot, '.gen', path), 'utf8');
}

export interface ServedStylesheetApp {
  origin: string;
  stop(): Promise<void>;
}

const SERVE_SCRIPT = `
import { HttpPlugin } from '@putnami/application';
process.env['PORT'] = '0';
const { app } = await import('./src/main');
const instance = app();
await instance.build({ publishCapabilityManifest: false, publishMigrationArtifacts: false });
await instance.start();
console.log('PORT=' + instance.getPlugin(HttpPlugin).getServer()?.port);
`;

/** Serve the generated app from its project in a child process, on a free port. */
export async function serveStylesheetApp(projectRoot: string): Promise<ServedStylesheetApp> {
  writeFileSync(join(projectRoot, 'serve-test.ts'), SERVE_SCRIPT);
  const proc = Bun.spawn([process.execPath, 'run', 'serve-test.ts'], {
    cwd: projectRoot,
    stdout: 'pipe',
    stderr: 'pipe',
    env: { ...process.env, NODE_ENV: 'production', PWD: projectRoot, PUTNAMI_PROJECT_ROOT: projectRoot },
  });
  const reader = proc.stdout.getReader();
  const decoder = new TextDecoder();
  let out = '';
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    const { done, value } = await reader.read();
    if (done) break;
    out += decoder.decode(value);
    const port = out.match(/PORT=(\d+)/)?.[1];
    if (port) {
      reader.releaseLock();
      return {
        origin: `http://127.0.0.1:${port}`,
        stop: async () => {
          proc.kill();
          await proc.exited;
        },
      };
    }
  }
  proc.kill();
  throw new Error(`the stylesheet app did not start:\n${out}\n${await new Response(proc.stderr).text()}`);
}
