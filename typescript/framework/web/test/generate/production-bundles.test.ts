/**
 * A production build is built for production whatever the shell exports. On a
 * copy of the 03-web sample outside any workspace, a shell that exports
 * NODE_ENV=development builds the client bundles a neutral shell builds, on
 * both paths: putnami-build, the Bun-only build, and putnami-generate
 * --hooks-only, the command `putnami build` runs the hooks through. (The
 * compile of both paths sets NODE_ENV=production itself: the extension's
 * compile_jsx_unix_test.go and @putnami/application's compile test.)
 *
 * It lives here rather than in @putnami/application because it runs this
 * package's hook: this project's cache key covers the web sources and the
 * sample files it reads.
 */
import { cpSync, mkdtempSync, readdirSync, readFileSync, rmSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, relative, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';

// Each run bundles the client, and putnami-build compiles an executable.
setDefaultTimeout(240_000);

const SAMPLE = resolve(import.meta.dir, '../../../../samples/03-web');
const APPLICATION = resolve(import.meta.dir, '../../../application');
const BUILD = join(APPLICATION, 'bin/putnami-build.ts');
const GENERATE = join(APPLICATION, 'bin/putnami-generate.ts');
const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'build-runner' } as const;

/** Every file under dir, by relative path, with its bytes. */
function snapshot(dir: string): Record<string, string> {
  const files: Record<string, string> = {};
  const walk = (path: string): void => {
    for (const entry of readdirSync(path, { withFileTypes: true })) {
      const child = join(path, entry.name);
      if (entry.isDirectory()) walk(child);
      else files[relative(dir, child)] = readFileSync(child).toString('base64');
    }
  };
  walk(dir);
  return files;
}

describe('production bundles from a development shell', () => {
  let project: string;

  beforeEach(() => {
    project = mkdtempSync(join(tmpdir(), 'putnami-production-bundles-'));
    cpSync(join(SAMPLE, 'package.json'), join(project, 'package.json'));
    cpSync(join(SAMPLE, 'src'), join(project, 'src'), { recursive: true });
    cpSync(join(SAMPLE, 'conf'), join(project, 'conf'), { recursive: true });
    symlinkSync(join(SAMPLE, 'node_modules'), join(project, 'node_modules'));
  });

  afterEach(() => {
    rmSync(project, { recursive: true, force: true });
  });

  function run(command: string[], nodeEnv: string | undefined): void {
    const env: Record<string, string> = {};
    for (const [key, value] of Object.entries(process.env)) {
      if (value !== undefined && !key.startsWith('PUTNAMI_') && key !== 'NODE_ENV') env[key] = value;
    }
    if (nodeEnv !== undefined) env['NODE_ENV'] = nodeEnv;
    const proc = Bun.spawnSync([process.execPath, ...command], { cwd: project, env, timeout: 110_000 });
    if (proc.exitCode !== 0) throw new Error(`${command.join(' ')} failed:\n${proc.stderr.toString()}`);
  }

  specTest(
    'builds the bundles a neutral shell builds, through putnami-build and through the CLI hook runner',
    { ...SPEC, check: 'a-development-shell-builds-production-bundles' },
    () => {
      run([BUILD, '--outdir', 'dist'], undefined);
      const neutral = snapshot(join(project, '.gen', 'public'));
      expect(Object.keys(neutral).some((file) => file.startsWith('react/'))).toBe(true);

      run([BUILD, '--clear', '--outdir', 'dist'], 'development');
      expect(snapshot(join(project, '.gen', 'public'))).toEqual(neutral);

      rmSync(join(project, '.gen'), { recursive: true, force: true });
      run([GENERATE, '--hooks-only', '--jsonl', '--mode', 'build'], 'development');
      expect(snapshot(join(project, '.gen', 'public'))).toEqual(neutral);
    },
  );
});
