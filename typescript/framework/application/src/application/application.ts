import {
  emitInfraRequirements,
  emitMigrationBundle,
  isMigrationContributor,
  MigrationRegistry,
  type MigrationSource,
} from '@putnami/migration';
import {
  applyLoggerSettings,
  type ContainerContext,
  type ContainerContextOptions,
  type ContainerDescription,
  getLoggerConfig,
  getRegisteredConfigDefinitions,
  installExceptionHandler,
  isConfigContributor,
  type Registration,
  readLocalLoggerSettings,
  registerContributedConfig,
  useLogger,
  watchLoggerSettings,
} from '@putnami/runtime';
import { robustRenameSync } from '@putnami/runtime/robustio';
import {
  compareReadyEndpoints,
  isValidReadyEndpoint,
  READY_LOG_KEY,
  type ReadyData,
  type ReadyEndpoint,
  readyMarker,
  readyEndpointUrl,
} from '@putnami/runtime/jobs';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { getProjectRoot } from '@putnami/utils';
import { markStartupFailureLogged } from './app-bootstrap';
import { assertGeneratedRoutes } from '../bundled/missing-routes';
import { runBundledStartGuard } from '../bundled/start-guard';
import { emitDesignGraph } from '../features/design-graph';
import { createCapabilitiesProducer, invalidateCapabilityManifest } from '../capabilities/capabilities.producer';
import { propagateBuilding, propagateBuildOptions, runGenerate, runPostGenerate } from './app-build';
import { buildAppContainerContext } from './app-container';
import { closeContainerContext, runShutdownHooks, stopPlugins } from './app-shutdown';
import { installSignalHandlers } from './app-signals';
import { attachLogSinkFromEnvironment, type LogSinkHold } from '../telemetry/telemetry.logs';
import { TelemetryCollector } from '../telemetry/telemetry.collector';
import { TELEMETRY_OPTION, TelemetryMiddleware } from '../telemetry/telemetry.middleware';
import { TelemetryPlugin, telemetryFromEnvironment } from '../telemetry/telemetry.plugin';
import { type ScheduledJob, type ScheduleOptions, Scheduler } from '../schedule/scheduler';
import { type BuildOptions, type GenerateResult, Module, type Plugin } from './module';

export {
  ComposedModule,
  composeModules,
  type ComposeModulesOptions,
  type BuildOptions,
  type GenerateResult,
  type HealthContribution,
  type HealthContributionKind,
  type InjectedHealthProbe,
  Module,
  module,
  type Plugin,
  type ResolvedTokenTuple,
} from './module';

/**
 * The readiness payload of the ready record: a workload claim, with the
 * endpoints every plugin bound in canonical order and listed once. An
 * application that bound none claims workload without an endpoint. Go twin:
 * `startedMarker` in go/framework/app.
 */
function startedMarker(plugins: Array<{ plugin: Plugin }>, durationMs: number): ReadyData {
  // An endpoint the runtime protocol rejects is dropped with a warning: kept,
  // it would void the whole ready record, and a consumer waiting for completed
  // startup would never learn it.
  const endpoints = plugins.flatMap(({ plugin }) =>
    (plugin.readyEndpoints?.() ?? []).filter((endpoint: ReadyEndpoint) => {
      if (isValidReadyEndpoint(endpoint)) return true;
      useLogger('putnami').warn('dropped an invalid ready endpoint', {
        plugin: plugin.constructor.name,
        endpoint: readyEndpointUrl(endpoint),
      });
      return false;
    }),
  );
  const marker = readyMarker({ target: 'workload', endpoints, durationMs });
  if (marker.endpoints) {
    const sorted = marker.endpoints;
    marker.endpoints = sorted.filter((endpoint, index) => {
      const previous = sorted[index - 1];
      return previous === undefined || compareReadyEndpoints(previous, endpoint) !== 0;
    });
  }
  return marker;
}

/**
 * Unified Application class for services, workers, and jobs.
 * Extends Module with a startable lifecycle and DI container context.
 *
 * Hierarchy: Application > Module > Plugin
 *
 * The Application manages two concerns:
 * 1. **Plugin lifecycle**: generate → warmup → start → stop
 * 2. **DI container**: providers are mounted into a {@link ContainerContext}
 *    that is built lazily after warmup (or on first DI access).
 *
 * @example HTTP Service
 * ```typescript
 * const app = application()
 *   .use(http({ port: 3000 }))
 *   .use(staticFiles());
 *
 * await app.start();
 * ```
 *
 * @example With modules and DI
 * ```typescript
 * const authModule = module('auth')
 *   .require(Database)
 *   .provide(AuthService, { deps: [Database] })
 *   .use(oauth())
 *   .use(api({ prefix: '/auth' }));
 *
 * const app = application()
 *   .provide(Database)
 *   .use(http())
 *   .use(authModule)
 *   .use(platform());
 *
 * await app.start();
 * const db = app.context.get(Database);
 * ```
 *
 * @example Job (one-shot)
 * ```typescript
 * const job = application()
 *   .use(sql())
 *   .run(async () => {
 *     await runMigrations();
 *   });
 *
 * await job.start(); // Exits when done
 * ```
 *
 * @example Scheduled job
 * ```typescript
 * const app = application()
 *   .use(sql())
 *   .schedule('0 * * * *', async function purgeSessions() {
 *     await sessions.purgeExpired();
 *   });
 * ```
 */
export class Application extends Module {
  private runner?: () => Promise<void>;
  private running = false;
  private _context?: ContainerContext;
  private _contextOptions: ContainerContextOptions;
  private _removeExceptionHandler?: () => void;
  private _logSink?: LogSinkHold;
  private _removeSignalHandlers?: () => void;
  /** Stops the logger block watcher start() runs. */
  private _stopLevelWatch?: () => void;
  /**
   * Settles once the start() in progress runs the application or has undone a
   * failed startup: a stop() called meanwhile waits for it.
   */
  private _startup?: Promise<void>;
  /** The shutdown in progress: a stop() called meanwhile shares it. */
  private _stopping?: Promise<void>;
  /** Counts finished shutdowns: a run's runner that fails after it touches nothing. */
  private _stops = 0;
  private _migrationRegistry = new MigrationRegistry();
  private _scheduler?: Scheduler;
  /** Set once start() binds the scheduled jobs, until stop(): schedule() refuses a job then. */
  private _schedulingClosed = false;
  /** The plugins the build warmed up: the next {@link prepare} does not warm them up again. */
  private _warmedUpAtBuild = new Set<Plugin>();

  constructor(options: ContainerContextOptions = {}) {
    super('app');
    this._contextOptions = options;
    // Publish the per-app MigrationRegistry into DI so feature plugins
    // resolve the same instance the lifecycle drives.
    this.provide(MigrationRegistry, () => this._migrationRegistry);
  }

  /**
   * Returns the per-application MigrationRegistry. Plugins typically
   * resolve this from DI; the migrate CLI reads it directly after
   * `prepare()` to dispatch subcommands.
   */
  getMigrationRegistry(): MigrationRegistry {
    return this._migrationRegistry;
  }

  /**
   * The DI container context. Built lazily after warmup or on first access.
   *
   * Provides `get()`, `list()`, `has()`, `scope()`, and `refresh()` for
   * resolving dependencies across the entire application and its modules.
   *
   * @throws {Error} if accessed before the context has been built (before start)
   */
  get context(): ContainerContext {
    if (!this._context) {
      this._context = buildAppContainerContext(
        this._contextOptions,
        this.getRegistrations(),
        this.collectContainerModules(),
      );
    }
    return this._context;
  }

  /**
   * Registers a provider and invalidates the cached context.
   * Ensures that providers added after an early `context` access are included.
   */
  override provide(...args: unknown[]): this {
    this._context = undefined;
    // biome-ignore lint/suspicious/noExplicitAny: Forwarding overloaded arguments
    return super.provide(...(args as [any, any, any]));
  }

  /**
   * Registers a pre-built Registration and invalidates the cached context.
   *
   * Declared generic rather than through `Parameters<Module['register']>`: that
   * helper instantiates the base method's type parameter as `unknown`, which
   * would drop the provided type here and reject typed helpers such as
   * `provideRepository(UsersTable)`.
   */
  override register<T>(registration: Registration<T>): this {
    this._context = undefined;
    return super.register(registration);
  }

  /**
   * Adds a plugin or sub-module and invalidates the cached context.
   * Ensures that modules added after an early `context` access are mounted.
   */
  override use(child: Plugin | Module): this {
    this._context = undefined;
    return super.use(child);
  }

  /**
   * Define the main application runner.
   * This is the entry point for your application logic.
   *
   * - For jobs: Execute task and resolve (process exits)
   * - For custom logic that runs after all plugins start
   */
  run(runner: () => Promise<void>): this {
    this.runner = runner;
    return this;
  }

  /**
   * Run a job at each occurrence of a five-field cron expression, from the
   * moment start() completes until stop().
   *
   * By default (`replicas: 'once'`) each occurrence runs on the one replica
   * that obtains the job's lease from the application's `ScheduleLock`, which
   * `sql()` from `@putnami/database` provides; start() fails without one.
   * `replicas: 'each'` runs the job on every replica. Each run resolves
   * dependencies from a DI scope of its own, runs in a span named after the
   * job, and receives a signal that aborts when the application stops; stop()
   * waits for it.
   *
   * @param expression minute, hour, day of month, month and day of week, such
   *   as `'0 * * * *'`, or a macro such as `'@daily'`
   * @param job the job; its function name is its name unless `options.name` is set
   * @throws {CronExpressionError} when the expression, the time zone or the name
   *   cannot be scheduled, naming the job and the expression
   *
   * @example
   * ```typescript
   * application()
   *   .use(sql())
   *   .schedule('30 2 * * MON-FRI', sendDigest, { timeZone: 'Europe/Paris' });
   * ```
   */
  schedule(expression: string, job: ScheduledJob, options?: ScheduleOptions): this {
    this._scheduler ??= new Scheduler();
    this._scheduler.add(expression, job, options, this._schedulingClosed || this.running);
    return this;
  }

  /**
   * Check if the application is currently running.
   */
  isRunning(): boolean {
    return this.running;
  }

  /**
   * Mark the application as running without going through the full lifecycle.
   * Useful in tests that manually call warmup/start on individual plugins: it
   * stands for completed startup, so the plugins learn it as they would from
   * {@link start}, and a mounted platform plugin's /readyz can turn ready.
   */
  markAsRunning(): void {
    this.running = true;
    for (const { plugin } of this.collectPlugins()) {
      plugin.startupCompleted?.();
    }
  }

  /**
   * Build phase: run generate() on all plugins across the module tree, then
   * postGenerate() once every spec/loader is written. Collects assets and
   * exports from both passes, then emits the migration infra requirements and
   * bundle from contributed sources. Capability and optional feature-evidence
   * publication is the final build-only step; feature metadata is never read by
   * application composition, dependency injection, or the runtime lifecycle.
   */
  async build(options?: BuildOptions): Promise<GenerateResult> {
    this.buildOptions = options;
    propagateBuildOptions(this.getModules(), options);
    const plugins = this.collectPlugins();
    const publishCapabilityManifest = options?.publishCapabilityManifest !== false;
    const publishDesignGraph = options?.publishDesignGraph ?? publishCapabilityManifest;
    if (publishCapabilityManifest) {
      // Invalidate first and publish last: no failed/partial generate pass can
      // leave a stale capability manifest that appears to describe this build.
      invalidateCapabilityManifest();
    }
    const result = await runGenerate(plugins);

    // Second pass: derived codegen that reads artifacts emitted above. Runs
    // after the parallel generate() barrier so e.g. the client generator never
    // races the OpenAPI plugin writing its configured openapi.json output.
    const postResult = await runPostGenerate(plugins, result);

    // The generated routes module, once every module the warmup loads is written.
    if (options?.writeRoutes !== false) {
      postResult.exports = { ...postResult.exports, ...(await this.writeBuildRoutes()) };
    }

    await this.emitMigrationArtifacts(plugins);

    // Capability inventory consumes all concrete artifacts from both passes.
    // Only server loaders cross from postGenerate: generated client loaders are
    // outputs, not importable application modules.
    const capabilityInput: GenerateResult = {
      assets: { ...result.assets, ...postResult.assets },
      exports: { ...result.exports },
    };
    for (const [name, path] of Object.entries(postResult.exports ?? {})) {
      if (name.endsWith('-loader') && !name.endsWith('client-loader')) {
        capabilityInput.exports![name] = path;
      }
    }
    const capabilityResult = await createCapabilitiesProducer({ publishCapabilityManifest }).postGenerate?.(
      this,
      capabilityInput,
    );
    result.assets ??= {};
    result.exports ??= {};
    Object.assign(result.assets, postResult.assets);
    Object.assign(result.exports, postResult.exports);
    result.httpRoutes ??= [];
    result.httpRoutes.push(...(postResult.httpRoutes ?? []));
    if (postResult.mistakes) result.mistakes = [...(result.mistakes ?? []), ...postResult.mistakes];
    Object.assign(result.assets, capabilityResult?.assets);
    Object.assign(result.exports, capabilityResult?.exports);
    if (publishDesignGraph) await emitDesignGraph(this);
    return result;
  }

  /**
   * Register every `ConfigContributor` plugin's config definitions into the
   * global config registry. The config dual of the `MigrationContributor` walk:
   * walking the composed plugin tree lets a workload publish its dependencies'
   * config — and the secrets their sensitive fields declare — transitively, so
   * config extraction and infra-requirements pick them up without per-workload
   * restatement. Throws when a dependency claims a path the workload (or another
   * dependency) already defines.
   *
   * Call after the workload's own `configToken()` calls have run (i.e. after
   * `build()` and route-loader imports) so a genuine path collision is caught.
   */
  registerContributedConfigs(): void {
    for (const { plugin } of this.collectPlugins()) {
      if (isConfigContributor(plugin)) {
        for (const def of plugin.configDefinitions()) {
          registerContributedConfig(def);
        }
      }
    }
  }

  /**
   * Built-in migration emission, the TypeScript counterpart of Go's
   * `app.Describe` migration describers: after generate runs, walk the
   * MigrationContributor plugins and emit the per-project infra requirements
   * (`.gen/infra/migration.json`) and migration bundle (`.gen/migration-bundle/`)
   * straight from the contributed sources. Source-driven, so it needs no
   * per-workload wiring and does not depend on the runtime persistence backend.
   *
   * Runs only when sources are actually contributed, so apps without migrations
   * are unaffected, and only when the build carries a putnami project identity
   * (`BuildOptions.projectName`) with `publishMigrationArtifacts` not disabled.
   * The build-generate hook is the single writer of both artifacts: it is the
   * only caller that passes the identity. Project root resolution stays
   * non-fatal for a `build()` without one — a test composing the app's
   * migration sources, a script — the build completes, it just emits no
   * migration artifacts.
   */
  private async emitMigrationArtifacts(plugins: Array<{ plugin: Plugin; owner: Module }>): Promise<void> {
    const sources: MigrationSource[] = [];
    for (const { plugin } of plugins) {
      if (isMigrationContributor(plugin)) {
        sources.push(...plugin.migrationSources());
      }
    }
    if (sources.length === 0) return;
    if (this.buildOptions?.publishMigrationArtifacts === false) return;
    const appName = this.buildOptions?.projectName;
    if (!appName) {
      useLogger('putnami').debug(
        'migration artifacts not emitted: build() ran without a putnami project identity (BuildOptions.projectName); only the build-generate hook emits them',
      );
      return;
    }

    let projectRoot: string;
    try {
      projectRoot = getProjectRoot();
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      useLogger('putnami').warn(`migration artifacts not emitted: ${detail}`);
      return;
    }

    // The bundle first: a bundle the runner would refuse fails the build
    // before any infra fragment names its schemas.
    await emitMigrationBundle(sources, appName, projectRoot);
    emitInfraRequirements(sources, projectRoot);
  }

  /**
   * Add the telemetry the environment asks for (`OTEL_EXPORTER_OTLP_ENDPOINT`)
   * unless the composition already holds a telemetry plugin,
   * which then owns telemetry, so a request is counted once.
   */
  private useTelemetryFromEnvironment(): void {
    if (this.collectPlugins().some(({ plugin }) => plugin instanceof TelemetryPlugin)) return;
    const plugin = telemetryFromEnvironment();
    if (plugin) this.use(plugin);
  }

  /**
   * Prepare the application without starting it: run warmup on every
   * plugin, then collect MigrationContributor sources into the per-app
   * MigrationRegistry. After `prepare()` returns, the DI context is
   * built and the registry has every contributed Source registered —
   * the migrate CLI uses this state to dispatch subcommands directly
   * against the registry without running `start()`.
   *
   * `prepare()` and `start()` are mutually exclusive on the same
   * Application; `start()` invokes `prepare()` internally.
   */
  async prepare(): Promise<void> {
    this.useTelemetryFromEnvironment();
    // A build that wrote the generated routes warmed its plugins up already.
    await this.warmupPlugins();
    this._warmedUpAtBuild.clear();

    // A server another plugin created in its own warmup exists only now:
    // instrument it, whatever the composition order.
    for (const { plugin, owner } of this.collectPlugins()) {
      if (plugin instanceof TelemetryPlugin) plugin.instrument(owner);
    }

    // After warmup: collect contributions and finalize the DI context.
    const allPlugins = this.collectPlugins();
    for (const { plugin } of allPlugins) {
      if (!isMigrationContributor(plugin)) continue;
      for (const source of plugin.migrationSources()) {
        this._migrationRegistry.addSource(source);
      }
    }

    // Invalidate cached context so it reflects providers/modules
    // registered before or during warmup, then bring it up.
    this._context = undefined;
    if (this.hasRegistrations()) {
      await this.context.start();
    }
  }

  /** Warms up every plugin the build has not warmed up, sequentially in tree order. */
  private async warmupPlugins(): Promise<void> {
    // Sequential, so runners can register themselves into the
    // MigrationRegistry before sources are collected.
    for (const { plugin, owner } of this.collectPlugins()) {
      if (this._warmedUpAtBuild.has(plugin)) continue;
      // biome-ignore lint/performance/noAwaitInLoops: warmup ordering matters
      await plugin.warmup?.(owner);
    }
  }

  /**
   * Writes the generated routes module of the server that serves the build's
   * routes (by default, or `http({ routes: true })`), from the shape it
   * compiles once the plugins warmed up, without serving;
   * returns its loader export, or nothing when no server serves the build's
   * routes. Of several servers, the one that sets `routes: true` serves it;
   * with none, none does, and the log says why. The plugins warm up with
   * {@link Module.building} set, so none reaches an external system. A warmup
   * that cannot run at build (it needs a deploy-time value) writes no module:
   * the build goes on, and the started server serves its compiled routes and
   * logs why. A warmup reads configuration and the environment, so the shape
   * is the one this build's environment gives; the module also carries the
   * routes of the shape a start gives when the environment switches
   * telemetry on and the shape has no telemetry yet. The module is rewritten
   * only when its bytes change, and removed when the build writes none, so
   * Bun's watch reloads a served application only for a new module. The
   * warmup holds for the next {@link prepare}, so a start after the build
   * does not warm up twice.
   */
  private async writeBuildRoutes(): Promise<Record<string, string>> {
    // Loaded here: the HTTP plugin imports this module.
    const { HttpPlugin } = await import('../http/http.plugin');
    const { BUILD_ROUTES_MODULE, emitRoutes, ROUTES_LOADER_KEY } = await import('../http/route-generation');
    type Server = { plugin: InstanceType<typeof HttpPlugin>; owner: Module };
    const servers = (): Server[] =>
      this.collectPlugins().filter(
        (entry): entry is Server => entry.plugin instanceof HttpPlugin && entry.plugin.servesBuildRoutes(),
      );
    // Every server opts out with routes: false, or none is composed: the build reads and writes nothing.
    if (servers().length === 0) return {};
    const path = join(getProjectRoot(), BUILD_ROUTES_MODULE);
    // A module of an earlier build would serve a shape this build no longer vouches for.
    const writeNone = (): Record<string, string> => {
      rmSync(path, { force: true });
      return {};
    };
    const optedIn = servers().filter((entry) => !entry.plugin.servesBuildRoutesByDefault());
    if (optedIn.length > 1) {
      throw new Error(
        'the build writes one generated routes module: only one http({ routes: true }) server may serve it',
      );
    }
    const logger = useLogger('putnami');
    propagateBuilding([this], true);
    try {
      for (const entry of this.collectPlugins()) {
        if (this._warmedUpAtBuild.has(entry.plugin)) continue;
        // biome-ignore lint/performance/noAwaitInLoops: warmup ordering matters
        await entry.plugin.warmup?.(entry.owner);
        this._warmedUpAtBuild.add(entry.plugin);
      }
    } catch (error) {
      const reason = error instanceof Error ? error.message : String(error);
      const message = 'generated routes not written: a plugin cannot warm up at build';
      // A server that serves the build's routes by default did not ask for them.
      if (optedIn.length === 0) logger.info(message, { reason });
      else logger.warn(message, { reason });
      return writeNone();
    } finally {
      propagateBuilding([this], false);
    }
    // Chosen once the plugins warmed up: a plugin may create the server in its own warmup.
    const serving = servers();
    if (optedIn.length === 0 && serving.length > 1) {
      logger.info('generated routes not written: the compiled routes answer', {
        reason: `${serving.length} servers may serve the build's routes: set http({ routes: true }) on the one that serves them`,
      });
      return writeNone();
    }
    const [{ plugin, owner }] = (optedIn.length === 1 ? optedIn : serving) as [Server];
    const shape = await plugin.compileRouteShape(owner);
    if (shape === undefined) return writeNone();
    // The shape a start gives when the environment switches telemetry on: its middleware goes outermost.
    const hasTelemetry = shape.routes.some((route) => route.forms.some((form) => form.option === TELEMETRY_OPTION));
    const environmentTelemetry = hasTelemetry
      ? undefined
      : await plugin.compileRouteShape(owner, [TelemetryMiddleware(new TelemetryCollector())]);
    const code = emitRoutes(shape, environmentTelemetry);
    if (!existsSync(path) || readFileSync(path, 'utf8') !== code) {
      mkdirSync(dirname(path), { recursive: true });
      // Written whole, then moved in place: a reload never reads a partial module.
      const written = `${path}.${process.pid}.tmp`;
      writeFileSync(written, code);
      robustRenameSync(written, path);
    }
    return { [ROUTES_LOADER_KEY]: path };
  }

  /**
   * Start the application lifecycle:
   * 0. Hold the OTLP log sink the environment routes the root logger to;
   *    stop() and a failed start release it, a failed start
   *    before it logs its error
   * 1. Prepare (warmup + collect migration sources + build DI context)
   * 2. Migrate phase: invoke plugin.migrate hooks, then registry.applyAll
   *    (source-only metadata is tolerated; runners no-op unless their
   *    AutoApply is set or Force is passed)
   * 3. Start all plugins (in parallel), then call every plugin's
   *    `startupCompleted()` and log the ready record with its workload
   *    readiness marker
   * 4. Execute the runner (if defined), then flush the environment's log sink
   *
   * A stop() called before step 4 waits for steps 0 to 3 to settle, then
   * stops what they started; the runner does not run.
   */
  async start(): Promise<void> {
    this._logSink ??= attachLogSinkFromEnvironment();
    const logger = useLogger('putnami');
    const startedAt = Date.now();
    let contextStarted = false;
    let startedPlugins: Array<{ plugin: Plugin; owner: Module }> = [];
    let reachedRunning = false;
    let stopsWhenRunning = 0;

    // Settled on every way out of the try below: a stop() waits for it.
    let settle = (): void => {};
    const startup = new Promise<void>((resolve) => {
      settle = resolve;
    });
    const settleStartup = (): void => {
      settle();
      if (this._startup === startup) this._startup = undefined;
    };
    this._startup = startup;

    try {
      // The guard runs on the first start only: a restart of the same application stays packaged.
      this.packaged = (await runBundledStartGuard(this)) || this.packaged;
      await this.prepare();
      contextStarted = true;
      // A scanned route folder with no generated loader fails here, before
      // migrations run or any plugin starts.
      assertGeneratedRoutes(this);
      // A job that cannot run fails here too, before migrations run.
      this._schedulingClosed = true;
      this._scheduler?.bind(this._context);

      logger.debug(`🔥 warmed up`, { durationMs: Date.now() - startedAt });

      const allPlugins = this.collectPlugins();

      // Migrate phase: optional per-plugin hook, then aggregated apply.
      for (const { plugin, owner } of allPlugins) {
        // biome-ignore lint/performance/noAwaitInLoops: migrate ordering matters
        await plugin.migrate?.(owner);
      }
      await this._migrationRegistry.applyAll({ allowSourceOnly: true });

      // Start all plugins in parallel (post-prepare snapshot)
      const startEntries = allPlugins
        .filter(({ plugin }) => typeof plugin.start === 'function')
        .map(({ plugin, owner }) => ({ plugin, owner }));
      const startedPluginSet = new Set<Plugin>();
      const startResults = await Promise.allSettled(
        startEntries.map(async (entry) => {
          await entry.plugin.start?.(entry.owner);
          startedPluginSet.add(entry.plugin);
        }),
      );
      // Only stop plugins that actually finished starting — calling stop() on a
      // plugin whose start() rejected (closing a connection never opened) raises
      // a secondary error that masks the real startup failure.
      startedPlugins = startEntries.filter(({ plugin }) => startedPluginSet.has(plugin));
      const [firstFailure, ...extraFailures] = startResults.filter((result) => result.status === 'rejected');
      if (firstFailure) {
        // Starters run concurrently, so several can reject in one pass. The
        // first is thrown because callers already catch a single error and it is
        // normally the cause; the rest would otherwise be discarded by
        // Promise.allSettled, so log them — a sibling failure nobody reported is
        // the one that gets diagnosed twice.
        for (const extra of extraFailures) {
          const detail = extra.reason instanceof Error ? extra.reason.message : String(extra.reason);
          logger.error(`‼️ additional plugin start failure: ${detail}`, extra.reason);
        }
        throw firstFailure.reason;
      }
      // Every plugin start() has resolved, so the whole application finished
      // startup: the plugins learn it, then the ready record carries it as a
      // workload readiness claim. A listening HTTP server announces only itself
      // (a server claim), so a consumer that needs the application started
      // waits for this one.
      for (const { plugin } of allPlugins) {
        plugin.startupCompleted?.();
      }
      const durationMs = Date.now() - startedAt;
      logger.info(`🤖 ready`, { durationMs, [READY_LOG_KEY]: startedMarker(allPlugins, durationMs) });

      // Install global exception handlers so uncaught errors include context
      this._removeExceptionHandler = installExceptionHandler(logger);

      // Install signal handlers for graceful shutdown
      this._removeSignalHandlers = installSignalHandlers(() => this.stop(), logger);

      this.running = true;
      reachedRunning = true;
      stopsWhenRunning = this._stops;
      // The application runs: a stop() that waited for the startup resumes once
      // this synchronous run up to the runner's first await yields.
      settleStartup();

      // Apply the logger block's hot settings, then re-read the block from the
      // local config sources every logger.refreshSeconds and apply a change
      // without a restart.
      try {
        applyLoggerSettings(readLocalLoggerSettings());
      } catch (error) {
        logger.warn('the logger config block is unreadable: its settings stay', error);
      }
      this._stopLevelWatch?.();
      this._stopLevelWatch = watchLoggerSettings(getLoggerConfig().refreshSeconds);

      this._scheduler?.start();

      // Execute the runner if defined, unless a stop() is already waiting.
      if (this.runner && !this._stopping) {
        await this.runner();
        await this._logSink?.flush();
      }
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      if (reachedRunning && this._stops !== stopsWhenRunning) {
        // This run was stopped already: its runner's failure leaves alone a
        // later run, its watcher and its log sink.
        logger.error(`‼️ runner failed after its application stopped: ${detail}`, error);
        markStartupFailureLogged(error);
        throw error;
      }
      this.stopWatchingLogLevel();
      // Give the log sink up first: the root logger gets its stdout sinks back,
      // so the error below reaches stdout, the one record a failed workload
      // must leave there.
      await this.releaseLogSink();
      logger.error(`‼️ startup failed: ${detail}`, error);
      // Tag the error so a downstream bootstrap guard (bootstrapServe) does not
      // log this same failure a second time when it catches the re-throw.
      markStartupFailureLogged(error);
      await this.cleanupAfterFailedStart(logger, { contextStarted, startedPlugins, reachedRunning, stopsWhenRunning });
      // Re-throw so embedders, tests, and the serve entrypoint can handle the
      // failure. A library must not terminate its host process.
      throw error;
    } finally {
      // A failed startup is undone by now: a stop() that waited for it has
      // nothing left to stop.
      settleStartup();
    }
  }

  private stopWatchingLogLevel(): void {
    this._stopLevelWatch?.();
    this._stopLevelWatch = undefined;
  }

  /**
   * Graceful shutdown:
   * 1. Fire no further scheduled occurrence and wait for the running jobs
   * 2. Run shutdown hooks in reverse order (from all modules)
   * 3. Stop plugins in reverse tree order
   * 4. Close the DI container context
   *
   * Called while start() starts the application, it waits for the startup to
   * settle, however long that takes, then stops what started; it never waits
   * for the runner. Calls made while a shutdown runs share it, so a plugin, a
   * start hook or a shutdown hook must not await stop(). On a stopped
   * application it does nothing.
   */
  stop(): Promise<void> {
    if (!this._stopping) {
      this._stopping = this.shutdown().finally(() => {
        this._stopping = undefined;
      });
    }
    return this._stopping;
  }

  private async shutdown(): Promise<void> {
    if (!this.running && this._startup) {
      // Without this wait, start() would go on after this stop() returned and
      // leave the application running: its logger.level watcher, its signal
      // handlers and its scheduler with it.
      await this._startup;
    }
    if (!this.running) {
      return;
    }

    const logger = useLogger('putnami');
    logger.debug('🛑 Shutting down...');

    this.stopWatchingLogLevel();

    // Remove signal and exception handlers
    this._removeSignalHandlers?.();
    this._removeSignalHandlers = undefined;
    this._removeExceptionHandler?.();
    this._removeExceptionHandler = undefined;

    // Drain the scheduled jobs while their dependencies still run, then run
    // shutdown hooks (reverse) and stop plugins (reverse tree order).
    await this._scheduler?.stop();
    this._schedulingClosed = false;
    await runShutdownHooks(this.collectShutdownHooks(), logger);
    await stopPlugins(this.collectPlugins(), logger);

    // Close the DI container context
    if (this._context) {
      await closeContainerContext(this._context, logger);
      this._context = undefined;
    }

    this.running = false;
    this._stops += 1;
    logger.info('👋 Application stopped');
    await this.releaseLogSink();
  }

  /** Give up this application's hold on the log sink the environment attached. */
  private async releaseLogSink(): Promise<void> {
    const hold = this._logSink;
    this._logSink = undefined;
    await hold?.release();
  }

  /**
   * Returns the active DI container context, or undefined if not built/started.
   * Unlike the `context` getter, this does NOT lazily build a new context.
   *
   * @internal Used by framework plugins (HTTP, events) that need DI scope access.
   */
  getActiveContext(): ContainerContext | undefined {
    return this._context;
  }

  /**
   * Returns a debug-friendly description of the DI container tree.
   * Useful for diagnosing dependency injection issues.
   */
  describeContainer(): ContainerDescription | undefined {
    return this._context?.describe();
  }

  private async cleanupAfterFailedStart(
    logger: ReturnType<typeof useLogger>,
    {
      contextStarted,
      startedPlugins,
      reachedRunning,
      stopsWhenRunning,
    }: {
      contextStarted: boolean;
      startedPlugins: Array<{ plugin: Plugin; owner: Module }>;
      reachedRunning: boolean;
      stopsWhenRunning: number;
    },
  ): Promise<void> {
    // Once the application ran, stop() alone undoes it: a runner that fails
    // during a shutdown shares that shutdown, and a shutdown that finished
    // while the log sink closed leaves nothing to undo, nor a later run to stop.
    if (reachedRunning) {
      if (this._stops === stopsWhenRunning) await this.stop();
      return;
    }

    this._schedulingClosed = false;
    await this._scheduler?.stop();

    this._removeSignalHandlers?.();
    this._removeSignalHandlers = undefined;
    this._removeExceptionHandler?.();
    this._removeExceptionHandler = undefined;

    if (startedPlugins.length > 0) {
      await runShutdownHooks(this.collectShutdownHooks(), logger);
      await stopPlugins(startedPlugins, logger);
    }

    if (contextStarted && this._context) {
      await closeContainerContext(this._context, logger);
      this._context = undefined;
    }
    await this.releaseLogSink();
  }

  /**
   * Checks if this application or any of its modules have DI registrations.
   */
  private hasRegistrations(): boolean {
    if (this.getRegistrations().length > 0) return true;
    if (getRegisteredConfigDefinitions().length > 0) return true;
    const modules = this.collectContainerModules();
    // A module that only requires still starts the context, which checks it.
    return modules.some((mod) => mod.getRegistrations().length > 0 || mod.getRequirements().length > 0);
  }
}

/**
 * Creates a new Application.
 *
 * Factory function for fluent composition, consistent with `module()`.
 *
 * @returns A new Application instance
 *
 * @example
 * ```typescript
 * export const app = () =>
 *   application()
 *     .use(http({ port: 3000 }))
 *     .use(api())
 *     .use(staticFiles());
 * ```
 */
export function application(options?: ContainerContextOptions): Application {
  return new Application(options);
}
