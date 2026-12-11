/**
 * The routes module the build writes for the reference application, as
 * `putnami build` and `putnami generate` write it: from the application's
 * source, through `Application.build()`, without serving a request.
 */

import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { Plugin } from '../../../src/application';
import { ROUTES_LOADER_KEY } from '../../../src/http/route-generation';
import { type ReferenceConfig, referenceApp } from './reference-app';

/**
 * Builds the reference application in `config`, serving the build's routes,
 * and returns the module the build wrote and the build's exports. The build
 * writes under `root`, the project root; without one, under a temporary
 * directory it removes once it read the module, never under the project root
 * the test process inherits.
 */
export async function buildRoutes(
  config: ReferenceConfig,
  options: { root?: string; plugins?: Plugin[] } = {},
): Promise<{ code: string; exports: Record<string, string> }> {
  const previous = process.env['PUTNAMI_PROJECT_ROOT'];
  const root = options.root ?? mkdtempSync(join(tmpdir(), 'build-routes-'));
  const temporary = options.root === undefined;
  process.env['PUTNAMI_PROJECT_ROOT'] = root;
  try {
    const { app } = referenceApp(config, true, undefined, options.plugins);
    try {
      const result = await app.build({
        publishCapabilityManifest: false,
        publishDesignGraph: false,
        publishMigrationArtifacts: false,
      });
      const exports = result.exports ?? {};
      const path = exports[ROUTES_LOADER_KEY];
      if (path === undefined) throw new Error(`the build of ${config} wrote no routes module`);
      return { code: readFileSync(path, 'utf8'), exports };
    } finally {
      // The build warmed the plugins up, and a warmup may set process-wide state (telemetry's
      // collector and trace sampler): a stop releases it, as after a start.
      app.markAsRunning();
      await app.stop();
    }
  } finally {
    if (previous === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
    else process.env['PUTNAMI_PROJECT_ROOT'] = previous;
    if (temporary) rmSync(root, { recursive: true, force: true });
  }
}
