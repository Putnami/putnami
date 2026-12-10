/**
 * Builds a page subject against this workspace's framework sources, the way
 * `test/ssr/sample-client-bundles.test.ts` builds the `03-web` sample.
 *
 * Run:  bun run bench/fixed-rate/subject.ts <project dir> [name]   (from typescript/framework/web)
 *
 * Copies the project's `src`, `conf`, `package.json`, `putnami.json` and `tsconfig.json`
 * under the ignored `node_modules/.putnami-test/<name>`, links `@putnami/web`,
 * `@putnami/application`, `@putnami/runtime` and their workspace dependencies
 * from the sources, and runs the web build hook on it. Prints the folder to
 * serve from, with `bun src/serve.ts` or the project's own entry.
 */

import { cpSync, existsSync, mkdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

const out = (line: string) => process.stdout.write(`${line}\n`);
const fail = (line: string) => process.stderr.write(`${line}\n`);

const packageRoot = join(import.meta.dir, '..', '..');
const workspaceRoot = join(packageRoot, '..', '..', '..');

const [source, name = 'fixed-rate-subject'] = process.argv.slice(2);
if (!source) {
  fail('usage: bun run bench/fixed-rate/subject.ts <project dir> [name]');
  process.exit(2);
}
const sourceRoot = resolve(source);
// Under the ignored node_modules: a folder beside the sources would join the package's source binding.
const projectRoot = join(packageRoot, 'node_modules', '.putnami-test', name);

rmSync(projectRoot, { recursive: true, force: true });
mkdirSync(projectRoot, { recursive: true });
for (const entry of ['src', 'conf', 'package.json', 'putnami.json', 'tsconfig.json']) {
  if (existsSync(join(sourceRoot, entry))) {
    cpSync(join(sourceRoot, entry), join(projectRoot, entry), { recursive: true });
  }
}
const modules = join(projectRoot, 'node_modules');
mkdirSync(join(modules, '@putnami'), { recursive: true });
symlinkSync(packageRoot, join(modules, '@putnami', 'web'), 'junction');
for (const framework of ['application', 'runtime', 'analytics', 'utils']) {
  symlinkSync(
    join(workspaceRoot, 'typescript', 'framework', framework),
    join(modules, '@putnami', framework),
    'junction',
  );
}
for (const dependency of ['react', 'react-dom']) {
  symlinkSync(join(packageRoot, 'node_modules', dependency), join(modules, dependency), 'junction');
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
    projectName: name,
    mode: 'build',
  })}\n`,
);
const run = Bun.spawnSync(
  [process.execPath, 'run', join(packageRoot, 'bin', 'generate.ts'), '--putnami-context', contextPath],
  { cwd: projectRoot, stdout: 'pipe', stderr: 'pipe' },
);
if (run.exitCode !== 0) {
  fail(`the web build hook failed:\n${run.stderr.toString()}${run.stdout.toString()}`);
  process.exit(1);
}
out(projectRoot);
