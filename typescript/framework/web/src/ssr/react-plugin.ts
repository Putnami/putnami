import {
  HttpPlugin,
  loadRegisteredModule,
  holdsRouteFile,
  MissingGeneratedRoutesError,
  PAGE_ROUTE_FILES,
  type Module,
  type Plugin,
  PutnamiConfig,
  type SecurityHeadersOptions,
  applyPrefix,
} from '@putnami/application';
import { useConfig, type InferConfig, useLogger, useRawConfigSection } from '@putnami/runtime';
import { fileExists, getProjectRoot, isAbsolutePath, joinPath, scanRootGenDir } from '@putnami/utils';
import type { ReactApplication } from './react-application.js';
import {
  PAGES_FOLDER_KEYS,
  PutnamiReactConfig,
  type PutnamiReactConfigExtras,
  retiredOptionWarning,
} from './react-ssr.config';
import { resolvePagesFolder } from './scan-roots.utils';

/**
 * The security headers: `true` for the defaults on the pages, `false` for
 * none, or the options of `http({ securityHeaders })`, such as a strict
 * Content-Security-Policy, which the server applies to every response.
 */
export type ReactSecurityHeaders = boolean | SecurityHeadersOptions;

export type ReactPluginConfig = InferConfig<typeof PutnamiConfig> &
  Omit<InferConfig<typeof PutnamiReactConfig>, 'securityHeaders'> & { securityHeaders: ReactSecurityHeaders };

/**
 * Check if an object looks like a ReactApplication instance using duck typing.
 * This is necessary because instanceof checks fail across different package instances
 * (e.g., when the plugin runs from CLI bundle and user code imports from npm package).
 */
function isReactApplicationLike(obj: unknown): obj is ReactApplication {
  if (!obj || typeof obj !== 'object') return false;
  const app = obj as Record<string, unknown>;
  return (
    typeof app['getHttpPlugin'] === 'function' &&
    typeof app['reactLayout'] === 'function' &&
    typeof app['reactPage'] === 'function' &&
    typeof app['reactScript'] === 'function' &&
    typeof app['setBasename'] === 'function'
  );
}

/**
 * Logged when the route module holds an application already built and no
 * `createReactApplication`: such an application was built without the config
 * `react()` resolved, so none of its options (compression, csrf, ssrTimeout, …)
 * apply. It happens when a preloaded module names the generated default export
 * alone, as in `{ default: reactApplication }`.
 */
export const PREBUILT_APPLICATION_WARNING =
  'react(): the route module exports no createReactApplication, so the application it holds was built without ' +
  'the options react() received and the configuration it resolved (compression, csrf, ssrTimeout, …). Pass the ' +
  "generated module itself, such as preloadedModule: await import('./.gen/src/app/.react-application.gen'), or " +
  'at least its createReactApplication export.';

/**
 * React SSR plugin for Putnami Framework
 *
 * Generation is now handled by the command hook (bin/generate.ts).
 * This plugin handles runtime warmup to load generated routes.
 */
export class ReactPlugin implements Plugin {
  reactApplicationPath: string;
  /**
   * Pre-loaded module to use instead of dynamic import.
   * When provided, warmup() skips the `import()` call and uses this module directly.
   * This enables bundled builds where dynamic imports cannot be resolved.
   */
  private preloadedModule?: Record<string, unknown>;

  /** The page folders this plugin serves, absolute: the `scanRoots`, or the one pages folder. */
  private readonly pageFolders: readonly string[];

  /** Set by warmup() when the page folder has pages and no generated loader. */
  private missingLoader?: MissingGeneratedRoutesError;

  /** The config `react()` resolved, which the application serving the pages is built from. */
  private readonly applicationConfig: ReactPluginConfig & PutnamiReactConfigExtras;

  constructor(config: ReactPluginConfig & PutnamiReactConfigExtras) {
    const projectRoot = getProjectRoot();
    // The generate step resolves the same folder from the same settings, and
    // writes the route module in the folder scanRootGenDir gives it under .gen/,
    // a pages folder outside the project included.
    const pagesFolder = resolvePagesFolder(projectRoot, config.scanPath);
    const genScanDir = scanRootGenDir(projectRoot, pagesFolder);
    this.pageFolders = config.scanRoots?.length
      ? config.scanRoots.map((root) => resolvePagesFolder(projectRoot, root.path))
      : [pagesFolder];
    this.reactApplicationPath = joinPath(genScanDir, '.react-application.gen.tsx');
    const { preloadedModule, ...applicationConfig } = config;
    this.preloadedModule = preloadedModule;
    // The generate step writes the client scripts and the prerendered pages
    // where the configuration files place them, never where react() would:
    // the application serves them from that same place.
    const built = useConfig(PutnamiConfig);
    this.applicationConfig = { ...applicationConfig, publicFolder: built.publicFolder, assetsDir: built.assetsDir };
  }

  /**
   * The generated route module this plugin imports at warmup, and the pages it
   * is generated from. `createTestApp` reads it to generate the pages in
   * process when they are missing or stale; a production start never calls it.
   */
  generatedOutputs(): { outputs: string[]; inputs: string[] } | undefined {
    // Without a page directory the generate step writes no route module.
    const inputs = this.pageFolders.filter((folder) => fileExists(folder));
    if (this.preloadedModule || inputs.length === 0) return undefined;
    return { outputs: [this.reactApplicationPath], inputs };
  }

  /**
   * Set by warmup() when the page folder holds pages and no loader serves
   * them; Application.start() fails on it.
   */
  get missingGeneratedRoutes(): MissingGeneratedRoutesError | undefined {
    return this.missingLoader;
  }

  async warmup(app: Module) {
    this.missingLoader = undefined;
    const logger = useLogger('@putnami/web');
    const debug = app.buildOptions?.debug;
    const log = debug ? (msg: string) => logger.debug(msg) : undefined;

    log?.(`ReactPlugin.warmup: reactApplicationPath=${this.reactApplicationPath}`);
    log?.(`ReactPlugin.warmup: file exists=${fileExists(this.reactApplicationPath)}`);

    // Resolve module: preloaded > registered loader > dynamic import
    let routeLoaders: Record<string, unknown> | undefined;
    if (this.preloadedModule) {
      log?.('ReactPlugin.warmup: using preloaded module');
      routeLoaders = this.preloadedModule;
    } else {
      routeLoaders = await loadRegisteredModule('react-loader');
      if (routeLoaders) {
        log?.('ReactPlugin.warmup: using registered module loader');
      } else if (this.reactApplicationPath && fileExists(this.reactApplicationPath)) {
        // Handle both absolute and relative paths
        const importPath = isAbsolutePath(this.reactApplicationPath)
          ? this.reactApplicationPath
          : joinPath(getProjectRoot(), this.reactApplicationPath);

        log?.(`ReactPlugin.warmup: importing from ${importPath}`);
        routeLoaders = await import(importPath);
      } else if (this.pageFolders.some((folder) => holdsRouteFile(folder, PAGE_ROUTE_FILES))) {
        // A page folder whose pages have no generated loader would start and
        // answer none of them: Application.start() fails and names the
        // command that writes the loader. warmup() only records it, since
        // prepare() alone (the migration CLI) serves no page.
        const folder = this.pageFolders.find((candidate) => holdsRouteFile(candidate, PAGE_ROUTE_FILES)) as string;
        this.missingLoader = new MissingGeneratedRoutesError('react', folder, this.reactApplicationPath);
      } else {
        log?.('ReactPlugin.warmup: No reactApplicationPath or file does not exist, skipping');
      }
    }

    if (routeLoaders) {
      const httpPlugin = await app.ensurePlugin(HttpPlugin);
      log?.(`ReactPlugin.warmup: module exports: ${Object.keys(routeLoaders).join(', ')}`);

      const prefix = app.getPath();
      // A module generated with a factory builds the application from the
      // config react() resolved; an older module only holds its default
      // export, built from the config files.
      const factory = routeLoaders['createReactApplication'];
      const applications =
        typeof factory === 'function'
          ? { createReactApplication: (factory as (config: unknown) => unknown)(this.applicationConfig) }
          : routeLoaders;
      if (typeof factory !== 'function' && Object.values(routeLoaders).some(isReactApplicationLike)) {
        logger.warn(PREBUILT_APPLICATION_WARNING);
      }
      for (const [key, reactApplication] of Object.entries(applications)) {
        // Use duck typing instead of instanceof to handle cross-package instances
        if (isReactApplicationLike(reactApplication)) {
          log?.(`ReactPlugin.warmup: Found ReactApplication-like export '${key}', merging routes`);
          if (prefix) {
            log?.(`ReactPlugin.warmup: Applying module path prefix '${prefix}'`);
            reactApplication.setBasename(prefix);
            httpPlugin.mergeWithPrefix(reactApplication.getHttpPlugin(), prefix, applyPrefix);
          } else {
            httpPlugin.merge(reactApplication.getHttpPlugin());
          }
        } else {
          log?.(`ReactPlugin.warmup: Export '${key}' is not ReactApplication-like`);
        }
      }
    }
  }
}

/**
 * The settings `react()` does not take: the pages folder, the client
 * build's `vendorChunk` and the public settings come from the configuration
 * files alone, which the generate step reads too.
 */
const CONFIGURATION_FILE_ONLY_KEYS = [...PAGES_FOLDER_KEYS, 'vendorChunk', 'public'] as const;

/**
 * The options `react()` takes: the runtime settings of `putnami.react:` and
 * the page shells. The `putnami:` settings (`port`, `publicFolder`,
 * `assetsDir`, `skipLoading`), the pages folder (`scanPath`, `scanRoots`),
 * `vendorChunk` and `public` live in the configuration files.
 */
export type ReactOptions = Partial<
  Omit<InferConfig<typeof PutnamiReactConfig>, (typeof CONFIGURATION_FILE_ONLY_KEYS)[number] | 'securityHeaders'>
> &
  PutnamiReactConfigExtras & {
    /**
     * The security headers. `true` (the default) sends the defaults on the
     * pages, `false` none. An object holds the options of
     * `http({ securityHeaders })`, such as `contentSecurityPolicy`, and the
     * server applies them to every response, those of `http()` winning
     * header by header. A page rendered per request adds its nonce to the
     * policy's `script-src`, a prerendered page the hashes of its inline
     * scripts. A configuration file sets only `true` or `false`, as
     * `putnami.react.securityHeaders`, and `false` there wins.
     */
    securityHeaders?: ReactSecurityHeaders;
  };

/** The runtime settings of the options, without a setting only the configuration files hold. */
function runtimeSettings(options: ReactOptions | undefined): Partial<InferConfig<typeof PutnamiReactConfig>> {
  if (!options) return {};
  const configurationFileOnly: readonly string[] = CONFIGURATION_FILE_ONLY_KEYS;
  return Object.fromEntries(
    Object.entries(options)
      .filter(([key]) => Object.hasOwn(PutnamiReactConfig.schema, key) && !configurationFileOnly.includes(key))
      // The configuration holds whether the headers are on; react() keeps the header options.
      .map(([key, value]) => [
        key,
        key === 'securityHeaders' && typeof value === 'object' && value !== null ? true : value,
      ]),
  );
}

/**
 * Warn about scanFolder or autoScan under putnami.react: in a configuration
 * file: the server used to apply them alone, and nothing reads them now.
 */
function warnRetiredPagesFolderSettings(): void {
  const section = useRawConfigSection('putnami.react');
  if (!section) return;
  const logger = useLogger('@putnami/web');
  for (const key of ['scanFolder', 'autoScan'] as const) {
    if (Object.hasOwn(section, key)) {
      logger.warn(retiredOptionWarning(`putnami.react.${key} in a configuration file`, key));
    }
  }
}

export const react = (pConfig?: ReactOptions) => {
  // The putnami: settings and the pages folder come from the configuration
  // files alone, as the generate step and the client build read them.
  const putnami = useConfig(PutnamiConfig);
  const reactConf = useConfig(PutnamiReactConfig, { confInit: runtimeSettings(pConfig) });
  warnRetiredPagesFolderSettings();
  const config = {
    ...putnami,
    ...reactConf,
    // A configuration file that turns the headers off still wins over the options.
    securityHeaders:
      typeof pConfig?.securityHeaders === 'object' &&
      pConfig.securityHeaders !== null &&
      reactConf.securityHeaders !== false
        ? pConfig.securityHeaders
        : reactConf.securityHeaders,
    page: pConfig?.page,
    notFound: pConfig?.notFound,
    preloadedModule: pConfig?.preloadedModule,
  };
  return new ReactPlugin(config);
};
