// The entry point of `putnami next plan` and `putnami next migrate`. It
// loads the TypeScript compiler of the Next.js app, which every TypeScript
// Next.js app depends on, so the extension ships none of its own, then runs
// the command.
import { createRequire } from 'node:module';
import { join } from 'node:path';
import { plugin } from 'bun';
import { jobContext, resolveApp } from './src/context';

const args = process.argv.slice(2);
const context = jobContext(args);
const root = context.workspaceRoot ?? process.cwd();
try {
  const app = resolveApp(root, context, args);
  const requireOfApp = createRequire(join(root, app, 'package.json'));
  let compiler: string;
  try {
    compiler = requireOfApp.resolve('typescript');
  } catch {
    throw new Error(
      `${app} does not resolve the typescript package: putnami next reads the app with the app's own TypeScript, so install the app's dependencies first`,
    );
  }
  plugin({
    name: 'next-app-typescript',
    setup(build) {
      build.module('typescript', () => ({ loader: 'object', exports: { default: requireOfApp(compiler) } }));
    },
  });
  const { run } = await import('./src/cli');
  process.exitCode = run(root, app, args, context);
} catch (error) {
  // biome-ignore lint/suspicious/noConsole: CLI error output
  console.error(`putnami next: ${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
}
