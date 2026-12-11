import { afterEach, describe, expect } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import {
  Logger,
  resetConfigLoader,
  resetDefaultLogger,
  resetLoggerConfig,
  setLogLevel,
  setRootLogger,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemorySink } from '@putnami/runtime/testing';
import { registerBundledStartGuard } from '../../src/bundled/start-guard';
import { BUILD_ROUTES_MODULE, emitRoutes, ROUTES_LOADER_KEY } from '../../src/http/route-generation';
import { telemetry } from '../../src/telemetry/telemetry.plugin';
import { buildRoutes } from './generated-routes/build-routes';
import { referenceApp } from './generated-routes/reference-app';

const requirement = { feature: 'typescript/generated-routes', requirement: 'build-written-routes' } as const;

const NOT_SERVED = 'generated routes not served: the compiled routes answer';
const USER_ID = '3f1c2a4e-8b7d-4c1e-9a2b-5d6e7f8a9b0c';

const stops: (() => Promise<void>)[] = [];
const otelEndpoint = process.env['OTEL_EXPORTER_OTLP_ENDPOINT'];
const roots: string[] = [];
const projectRoot = process.env['PUTNAMI_PROJECT_ROOT'];

/** A project root of its own, where the build writes its routes module. */
function useProjectRoot(): string {
  const root = mkdtempSync(join(tmpdir(), 'build-routes-'));
  roots.push(root);
  process.env['PUTNAMI_PROJECT_ROOT'] = root;
  return root;
}

afterEach(async () => {
  while (stops.length > 0) await stops.pop()?.();
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
  if (projectRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
  else process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
  if (otelEndpoint === undefined) delete process.env['OTEL_EXPORTER_OTLP_ENDPOINT'];
  else process.env['OTEL_EXPORTER_OTLP_ENDPOINT'] = otelEndpoint;
  resetDefaultLogger();
  resetLoggerConfig();
});

/** A sink for the server's log, debug included. */
function logSink(): MemorySink {
  const sink = new MemorySink();
  setRootLogger(new Logger([sink]));
  setLogLevel('debug');
  return sink;
}

/** The routes the server logs it serves from the generated module, or `undefined` when it serves none. */
function servedOf(sink: MemorySink): string[] | undefined {
  const listed = sink.entries.find((entry) => entry.message === 'generated routes');
  return (listed?.data?.[0] as Record<string, unknown> | undefined)?.['served'] as string[] | undefined;
}

/** Why the server serves no generated route, as it logs it. */
function refusalOf(sink: MemorySink): string | undefined {
  const refused = sink.entries.find((entry) => entry.message === NOT_SERVED);
  return (refused?.data?.[0] as Record<string, unknown> | undefined)?.['reason'] as string | undefined;
}

/**
 * Stops `app` once the test ends, after a build alone: a build warms the
 * plugins up, and a warmup may set process-wide state that only a stop
 * releases, as after a start.
 */
function stopAfterBuild(app: { markAsRunning(): void; stop(): Promise<void> }): void {
  stops.push(() => {
    app.markAsRunning();
    return app.stop();
  });
}

/** Starts the reference application in `matched`, serving the routes the build wrote, and returns its base URL. */
async function startBuilt(routes: true | 'default' = true) {
  const reference = referenceApp('matched', routes);
  await reference.app.start();
  stops.push(() => reference.app.stop());
  return { ...reference, base: `http://localhost:${reference.server.getServer()?.port}` };
}

describe('routes written by the build', () => {
  specTest(
    'the build writes the routes module a built application serves',
    { ...requirement, check: 'the-build-writes-the-routes-module-a-built-application-serves' },
    async () => {
      const root = useProjectRoot();
      const { code, exports } = await buildRoutes('matched', { root });
      const path = join(root, BUILD_ROUTES_MODULE);
      // The module is written from the source, without serving: the same code a started server's shape emits.
      expect(exports[ROUTES_LOADER_KEY]).toBe(path);
      expect(readFileSync(path, 'utf8')).toBe(code);
      const sink = logSink();
      const started = await startBuilt();
      const shape = started.server.routeShape();
      if (shape === undefined) throw new Error('the server compiled no route shape');
      // The module's own routes are those of the started shape; it also carries the environment's telemetry shape.
      expect(code.startsWith(emitRoutes(shape).trimEnd())).toBe(true);
      expect(code).toContain('export const withEnvironmentTelemetry = {');
      expect(refusalOf(sink)).toBeUndefined();
      expect(servedOf(sink)).toContain('GET /users/:id');
      const answer = await fetch(`${started.base}/users/${USER_ID}`);
      expect(answer.status).toBe(404);
    },
  );

  specTest(
    'a missing module keeps the compiled routes and logs why',
    { ...requirement, check: 'a-missing-module-keeps-the-compiled-routes-and-logs-why' },
    async () => {
      const root = useProjectRoot();
      const sink = logSink();
      const started = await startBuilt();
      expect(refusalOf(sink)).toContain(join(root, BUILD_ROUTES_MODULE));
      expect(refusalOf(sink)).toContain('putnami build');
      expect(servedOf(sink)).toBeUndefined();
      expect((await fetch(`${started.base}/users`)).status).toBe(200);
    },
  );

  specTest(
    'a module written for another shape keeps the compiled routes and logs why',
    { ...requirement, check: 'a-module-written-for-another-shape-keeps-the-compiled-routes-and-logs-why' },
    async () => {
      const root = useProjectRoot();
      // The build wrote the routes of `bare`; the application now starts in `matched`.
      await buildRoutes('bare', { root });
      const sink = logSink();
      const started = await startBuilt();
      expect(refusalOf(sink)).toContain('the routes were generated for the server shape');
      expect(servedOf(sink)).toBeUndefined();
      expect((await fetch(`${started.base}/users`)).status).toBe(200);
    },
  );

  specTest(
    'a module that is not generated routes keeps the compiled routes and logs why',
    { ...requirement, check: 'a-module-that-is-not-generated-routes-keeps-the-compiled-routes-and-logs-why' },
    async () => {
      const root = useProjectRoot();
      mkdirSync(join(root, dirname(BUILD_ROUTES_MODULE)), { recursive: true });
      writeFileSync(join(root, BUILD_ROUTES_MODULE), 'export const other = 1;\n');
      const sink = logSink();
      const started = await startBuilt();
      expect(refusalOf(sink)).toContain('is not a generated routes module');
      expect((await fetch(`${started.base}/users`)).status).toBe(200);
    },
  );

  specTest(
    'an application started after its build warms up once and serves the routes the build wrote',
    { ...requirement, check: 'an-application-started-after-its-build-serves-the-routes-the-build-wrote' },
    async () => {
      const root = useProjectRoot();
      const reference = referenceApp('matched', true);
      await reference.app.build({
        publishCapabilityManifest: false,
        publishDesignGraph: false,
        publishMigrationArtifacts: false,
      });
      expect(existsSync(join(root, BUILD_ROUTES_MODULE))).toBe(true);
      const sink = logSink();
      await reference.app.start();
      stops.push(() => reference.app.stop());
      // A second warmup would put each middleware twice on the server, and its shape would differ.
      expect(refusalOf(sink)).toBeUndefined();
      expect(servedOf(sink)).toContain('GET /users/:id');
    },
  );

  specTest(
    'a server that does not serve the build routes writes none',
    { ...requirement, check: 'a-server-that-does-not-serve-the-build-routes-writes-none' },
    async () => {
      const root = useProjectRoot();
      const reference = referenceApp('matched');
      stopAfterBuild(reference.app);
      const result = await reference.app.build({
        publishCapabilityManifest: false,
        publishDesignGraph: false,
        publishMigrationArtifacts: false,
      });
      expect(result.exports?.[ROUTES_LOADER_KEY]).toBeUndefined();
      expect(existsSync(join(root, BUILD_ROUTES_MODULE))).toBe(false);
    },
  );

  specTest(
    'the code the build emits for the reference application is versioned as golden files',
    {
      feature: 'typescript/generated-routes',
      requirement: 'golden-routes',
      check: 'golden-files-hold-the-emitted-code',
    },
    async () => {
      for (const config of ['bare', 'matched'] as const) {
        const { code } = await buildRoutes(config);
        // A change to the emitted code changes these files, and shows in the pull request's diff.
        expect(code).toBe(readFileSync(join(import.meta.dir, 'generated-routes', `${config}.routes.gen.ts`), 'utf8'));
      }
    },
  );

  specTest(
    'a plugin that cannot warm up at build writes no module, and the build goes on',
    { ...requirement, check: 'a-plugin-that-cannot-warm-up-at-build-writes-no-module' },
    async () => {
      const root = useProjectRoot();
      for (const routes of [true, 'default'] as const) {
        // The module of an earlier build is removed: this build no longer vouches for its shape.
        await buildRoutes('matched', { root });
        const sink = logSink();
        const needsSecret = {
          warmup() {
            throw new Error('API_KEY is not set');
          },
        };
        const reference = referenceApp('matched', routes, undefined, [needsSecret]);
        stopAfterBuild(reference.app);
        const result = await reference.app.build({
          publishCapabilityManifest: false,
          publishDesignGraph: false,
          publishMigrationArtifacts: false,
        });
        expect(result.exports?.[ROUTES_LOADER_KEY]).toBeUndefined();
        expect(existsSync(join(root, BUILD_ROUTES_MODULE))).toBe(false);
        const refused = sink.entries.find(
          (entry) => entry.message === 'generated routes not written: a plugin cannot warm up at build',
        );
        expect((refused?.data?.[0] as Record<string, unknown> | undefined)?.['reason']).toBe('API_KEY is not set');
        // A warning for a server that asked for the build's routes, an information for one that serves them by default.
        expect({ routes, level: refused?.level }).toEqual({ routes, level: routes === true ? 'warn' : 'info' });
      }
    },
  );

  specTest(
    'a plugin the build warmed up is not warmed up again at start, and one whose warmup failed is',
    { ...requirement, check: 'an-application-started-after-its-build-serves-the-routes-the-build-wrote' },
    async () => {
      useProjectRoot();
      let counted = 0;
      let secretTries = 0;
      const counting = {
        warmup() {
          counted++;
        },
      };
      // Fails at build, as a warmup that needs a deploy-time value; the start has it.
      const needsSecret = {
        warmup() {
          secretTries++;
          if (secretTries === 1) throw new Error('API_KEY is not set');
        },
      };
      const reference = referenceApp('matched', true, undefined, [counting, needsSecret]);
      await reference.app.build({
        publishCapabilityManifest: false,
        publishDesignGraph: false,
        publishMigrationArtifacts: false,
      });
      expect({ counted, secretTries }).toEqual({ counted: 1, secretTries: 1 });
      await reference.app.start();
      stops.push(() => reference.app.stop());
      expect({ counted, secretTries }).toEqual({ counted: 1, secretTries: 2 });
    },
  );

  specTest(
    'a build that writes no routes leaves the project .gen alone',
    { ...requirement, check: 'a-server-that-does-not-serve-the-build-routes-writes-none' },
    async () => {
      const root = useProjectRoot();
      const reference = referenceApp('matched', true);
      stopAfterBuild(reference.app);
      const result = await reference.app.build({
        publishCapabilityManifest: false,
        publishDesignGraph: false,
        publishMigrationArtifacts: false,
        writeRoutes: false,
      });
      expect(result.exports?.[ROUTES_LOADER_KEY]).toBeUndefined();
      expect(existsSync(join(root, BUILD_ROUTES_MODULE))).toBe(false);
    },
  );
});

describe('routes written by the build, by default', () => {
  const byDefault = { feature: 'typescript/generated-routes-default', requirement: 'routes-by-default' } as const;

  specTest(
    'a built application serves the generated routes without opting in',
    { ...byDefault, check: 'a-built-application-serves-the-generated-routes-by-default' },
    async () => {
      const root = useProjectRoot();
      // Before its first build, the server serves its compiled routes, and says why without a warning.
      let sink = logSink();
      const unbuilt = await startBuilt('default');
      const refused = sink.entries.find((entry) => entry.message === NOT_SERVED);
      expect(refused?.level).toBe('info');
      expect(refusalOf(sink)).toContain(join(root, BUILD_ROUTES_MODULE));
      expect((await fetch(`${unbuilt.base}/users`)).status).toBe(200);

      const reference = referenceApp('matched', 'default');
      stopAfterBuild(reference.app);
      const result = await reference.app.build({
        publishCapabilityManifest: false,
        publishDesignGraph: false,
        publishMigrationArtifacts: false,
      });
      expect(result.exports?.[ROUTES_LOADER_KEY]).toBe(join(root, BUILD_ROUTES_MODULE));
      sink = logSink();
      const started = await startBuilt('default');
      expect(refusalOf(sink)).toBeUndefined();
      expect(servedOf(sink)).toContain('GET /users/:id');
      expect((await fetch(`${started.base}/users`)).status).toBe(200);
    },
  );

  specTest(
    'routes: false serves the compiled routes, and the build writes no module for it',
    { ...byDefault, check: 'routes-false-serves-the-compiled-routes-and-writes-no-module' },
    async () => {
      const root = useProjectRoot();
      // A module the build of another configuration wrote is there: routes: false does not read it.
      await buildRoutes('matched', { root });
      const reference = referenceApp('matched', false);
      stopAfterBuild(reference.app);
      const result = await reference.app.build({
        publishCapabilityManifest: false,
        publishDesignGraph: false,
        publishMigrationArtifacts: false,
      });
      expect(result.exports?.[ROUTES_LOADER_KEY]).toBeUndefined();
      expect(existsSync(join(root, BUILD_ROUTES_MODULE))).toBe(true);
      const sink = logSink();
      const started = referenceApp('matched', false);
      await started.app.start();
      stops.push(() => started.app.stop());
      expect(servedOf(sink)).toBeUndefined();
      expect(refusalOf(sink)).toBeUndefined();
      expect((await fetch(`http://localhost:${started.server.getServer()?.port}/users`)).status).toBe(200);
    },
  );

  specTest(
    'a packaged start that registers no routes module reads none from the project .gen',
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'packaged-routes',
      check: 'a-packaged-start-reads-no-routes-module-from-disk',
    },
    async () => {
      const root = useProjectRoot();
      // The module of this very shape is on disk, as a stale .gen in the executable's directory would be.
      await buildRoutes('matched', { root });
      expect(existsSync(join(root, BUILD_ROUTES_MODULE))).toBe(true);
      // A packaged build's entrypoint registers its start guard, and here no routes module.
      registerBundledStartGuard(() => undefined);
      const sink = logSink();
      const started = await startBuilt('default');
      expect(started.app.packaged).toBe(true);
      expect(servedOf(sink)).toBeUndefined();
      expect(refusalOf(sink)).toBe('this packaged build registers no routes module: its build wrote none');
      expect((await fetch(`${started.base}/users`)).status).toBe(200);

      // A restart of the same application, whose start guard ran already, stays packaged.
      await started.app.stop();
      const restarted = logSink();
      await started.app.start();
      expect(started.app.packaged).toBe(true);
      expect(servedOf(restarted)).toBeUndefined();
      expect(refusalOf(restarted)).toBe('this packaged build registers no routes module: its build wrote none');
    },
  );

  specTest(
    'the module serves the server whose telemetry the environment switches on',
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'environment-telemetry',
      check: 'the-module-serves-the-shape-the-environment-telemetry-gives',
    },
    async () => {
      const root = useProjectRoot();
      const { code } = await buildRoutes('matched', { root });
      // The environment's telemetry is not read at build: the module carries both shapes.
      const telemetryRoutes = code.slice(code.indexOf('export const withEnvironmentTelemetry'));
      expect(telemetryRoutes).toContain('// telemetry(): enter');
      expect(code.slice(0, code.indexOf('export const withEnvironmentTelemetry'))).not.toContain('// telemetry():');
      // A collector no request reaches: telemetry is on, whatever it pushes fails.
      process.env['OTEL_EXPORTER_OTLP_ENDPOINT'] = 'http://127.0.0.1:9';
      const sink = logSink();
      const started = await startBuilt();
      expect(refusalOf(sink)).toBeUndefined();
      expect(servedOf(sink)).toContain('GET /users/:id');
      expect(started.server.routeShape()?.routes[0]?.forms[0]?.option).toBe('telemetry()');
      expect((await fetch(`${started.base}/users`)).status).toBe(200);

      // An application whose source holds telemetry() carries no second shape: the environment adds none.
      const own = await buildRoutes('matched', {
        plugins: [telemetry({ enabled: true, endpoint: 'http://127.0.0.1:9' })],
      });
      expect(own.code).not.toContain('withEnvironmentTelemetry');

      // telemetry() in the source that only the deployed configuration switches on: off at build, so the
      // module carries the shape the environment gives too, and a start where it is on serves it.
      delete process.env['OTEL_EXPORTER_OTLP_ENDPOINT'];
      const deployed = await buildRoutes('matched', { root, plugins: [telemetry()] });
      expect(deployed.code).toContain('export const withEnvironmentTelemetry');
      process.env['CONFIG_DATA'] = 'telemetry:\n  enabled: true\n  endpoint: http://127.0.0.1:9\n';
      resetConfigLoader();
      try {
        const switched = logSink();
        const reference = referenceApp('matched', true, undefined, [telemetry()]);
        await reference.app.start();
        stops.push(() => reference.app.stop());
        expect(refusalOf(switched)).toBeUndefined();
        expect(servedOf(switched)).toContain('GET /users/:id');
        expect(reference.server.routeShape()?.routes[0]?.forms[0]?.option).toBe('telemetry()');
      } finally {
        delete process.env['CONFIG_DATA'];
        resetConfigLoader();
      }
    },
  );
});
