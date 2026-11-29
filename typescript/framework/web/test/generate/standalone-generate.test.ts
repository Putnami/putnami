/**
 * putnami-generate, the generate runner @putnami/application ships, run with
 * Bun alone on a copy of the 03-web sample that holds only its package.json
 * and src/, outside any workspace. The real hooks run: @putnami/web and
 * @putnami/analytics bundle the client, @putnami/application loads the app.
 * The route inventory it commits must be the one `putnami build` committed
 * for the sample.
 *
 * It lives here rather than in @putnami/application because it runs this
 * package's hook: this project's cache key covers the web and analytics
 * sources and the sample files it reads.
 */
import { cpSync, existsSync, mkdtempSync, readFileSync, rmSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';

const SAMPLE = resolve(import.meta.dir, '../../../../samples/03-web');
const COMMAND = resolve(import.meta.dir, '../../../application/bin/putnami-generate.ts');

describe('putnami-generate on a sample without a workspace', () => {
  let project: string;

  beforeEach(() => {
    project = mkdtempSync(join(tmpdir(), 'putnami-standalone-web-'));
    cpSync(join(SAMPLE, 'package.json'), join(project, 'package.json'));
    cpSync(join(SAMPLE, 'src'), join(project, 'src'), { recursive: true });
    symlinkSync(join(SAMPLE, 'node_modules'), join(project, 'node_modules'));
  });

  afterEach(() => {
    rmSync(project, { recursive: true, force: true });
  });

  it('commits the route inventory putnami build commits, and the client bundles', () => {
    const env: Record<string, string> = {};
    for (const [key, value] of Object.entries(process.env)) {
      if (value !== undefined && !key.startsWith('PUTNAMI_')) env[key] = value;
    }
    const proc = Bun.spawnSync([process.execPath, COMMAND], { cwd: project, env });
    const stderr = proc.stderr.toString();
    expect(stderr).toContain('putnami-generate: 3 hook(s)');
    expect(proc.exitCode).toBe(0);

    expect(readFileSync(join(project, 'schema', 'http-routes.json'), 'utf8')).toBe(
      readFileSync(join(SAMPLE, 'schema', 'http-routes.json'), 'utf8'),
    );
    expect(existsSync(join(project, '.gen', 'putnami-web-manifest.json'))).toBe(true);
    expect(existsSync(join(project, '.gen', 'src', 'app', '.react-application.gen.tsx'))).toBe(true);
  }, 120_000);
});
