import {
  HttpPlugin,
  loadRegisteredModule,
  holdsRouteFile,
  MissingGeneratedRoutesError,
  PAGE_ROUTE_FILES,
  type Module,
  type Plugin,
  PutnamiConfig,
  applyPrefix,
} from '@putnami/application';
import { useConfig, type InferConfig, useLogger, useRawConfigSection } from '@putnami/runtime';
import { fileExists, getProjectRoot, isAbsolutePath, joinPath, relativePath } from '@putnami/utils';
import type { ReactApplication } from './react-application.js';
import {
  configurationFileWarning,
  PAGES_FOLDER_KEYS,
  pagesFolderWarning,
  PutnamiReactConfig,
  type PutnamiReactConfigExtras,
  RETIRED_REACT_OPTIONS,
  retiredOptionWarning,
} from './react-ssr.config';
import { resolvePagesFolder } from './scan-roots.utils';

export type ReactPluginConfig = InferConfig<typeof PutnamiConfig> & InferConfig<typeof PutnamiReactConfig>;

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
    // writes the route module under .gen/ at its path.
    const pagesFolder = resolvePagesFolder(projectRoot, config.scanPath);
    const genScanDir = joinPath(projectRoot, '.gen', relativePath(projectRoot, pagesFolder));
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
 * Options `react()` accepts and does not apply. The docs used to show them,
 * so a call that passes them still compiles, and `react()` logs a warning
 * that says where the setting lives, if anywhere.
 */
export interface ReactIgnoredOptions {
  /** @deprecated No effect: the production client build is always minified. */
  minify?: boolean;
  /** @deprecated No effect: the production client build writes no source maps. */
  sourcemap?: string;
  /** @deprecated No effect: the production client build always splits its chunks. */
  splitting?: boolean;
  /** @deprecated No effect: the generate step always builds the client. */
  buildEnable?: boolean;
  /** @deprecated No effect: the client scripts are written under `react/` in `.gen/<publicFolder>/`. */
  scriptsFolder?: string;
  /**
   * @deprecated No effect: the pages are served from the folder the build
   * wrote. Set `publicFolder` under `putnami:` in a configuration file, which
   * the generate step, the client build and the server all read.
   */
  publicFolder?: string;
  /**
   * @deprecated No effect: the pages are served from the folder the build
   * wrote. Set `assetsDir` under `putnami:` in a configuration file, or
   * `PUTNAMI_ASSETS_DIR`, which the server reads.
   */
  assetsDir?: string;
  /** @deprecated No effect: set `port` under `putnami:` in a configuration file, which the server reads. */
  port?: number;
  /** @deprecated No effect: set `skipLoading` under `putnami:` in a configuration file, which the server reads. */
  skipLoading?: boolean;
  /**
   * @deprecated No effect: set `scanPath` under `putnami.react:` in a
   * configuration file, which the generate step and the server read.
   */
  scanPath?: string;
  /**
   * @deprecated No effect: set `scanRoots` under `putnami.react:` in a
   * configuration file, which the generate step and the server read.
   */
  scanRoots?: { path: string; routePrefix?: string }[];
  /** @deprecated No effect: the pages folder is `scanPath` under `putnami.react:` in a configuration file. */
  scanFolder?: string;
  /** @deprecated No effect: the pages folder is `scanPath` under `putnami.react:` in a configuration file. */
  autoScan?: boolean;
  /**
   * @deprecated No effect: the client build reads `vendorChunk` from
   * `options["@putnami/web:generate"].react` in `putnami.json`, or under
   * `putnami.react:` in a configuration file.
   */
  vendorChunk?: boolean;
}

/** The `react()` options that only the configuration files set, whatever their value. */
const CONFIGURATION_FILE_OPTIONS = ['port', 'skipLoading'] as const;

/** The options `react()` takes. */
export type ReactOptions = Partial<Omit<ReactPluginConfig, keyof ReactIgnoredOptions>> &
  PutnamiReactConfigExtras &
  ReactIgnoredOptions;

/**
 * Warn about each option given to `react()` that does not take effect, so an
 * application that followed an older doc learns it instead of believing it.
 * A warning, not an error: such an application starts and serves as before.
 */
function warnIgnoredOptions(
  options: ReactOptions,
  served: { publicFolder: string; assetsDir?: string | undefined },
): void {
  const logger = useLogger('@putnami/web');
  for (const key of Object.keys(RETIRED_REACT_OPTIONS) as (keyof typeof RETIRED_REACT_OPTIONS)[]) {
    if (options[key] !== undefined) logger.warn(retiredOptionWarning(`react({ ${key} })`, key));
  }
  for (const key of CONFIGURATION_FILE_OPTIONS) {
    if (options[key] !== undefined) logger.warn(configurationFileWarning(`react({ ${key} })`, key));
  }
  for (const key of PAGES_FOLDER_KEYS) {
    if (options[key] !== undefined) logger.warn(pagesFolderWarning(`react({ ${key} })`, key));
  }
  if (options.vendorChunk !== undefined) {
    logger.warn(
      `react({ vendorChunk: ${JSON.stringify(options.vendorChunk)} }) has no effect: the client build reads it from ` +
        'options["@putnami/web:generate"].react.vendorChunk in putnami.json, or under putnami.react: in a ' +
        'configuration file (conf/.env.yaml).',
    );
  }
  if (options.publicFolder !== undefined && options.publicFolder !== served.publicFolder) {
    logger.warn(
      `react({ publicFolder: ${JSON.stringify(options.publicFolder)} }) has no effect: the pages are served from ` +
        `${JSON.stringify(served.publicFolder)}. Set publicFolder under putnami: in a configuration file ` +
        '(conf/.env.yaml), which the generate step, the client build and the server all read.',
    );
  }
  if (options.assetsDir !== undefined && options.assetsDir !== served.assetsDir) {
    logger.warn(
      `react({ assetsDir: ${JSON.stringify(options.assetsDir)} }) has no effect: the server reads assetsDir ` +
        'under putnami: in a configuration file, or PUTNAMI_ASSETS_DIR.',
    );
  }
}

/** The settings that name the pages folder, which react() leaves to the configuration files. */
const PAGES_FOLDER_OPTIONS: readonly string[] = [...PAGES_FOLDER_KEYS, 'scanFolder', 'autoScan'];

/** The options without the ones that name the pages folder. */
function withoutPagesFolder(options: ReactOptions | undefined): ReactOptions | undefined {
  if (!options) return undefined;
  return Object.fromEntries(
    Object.entries(options).filter(([key]) => !PAGES_FOLDER_OPTIONS.includes(key)),
  ) as ReactOptions;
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
  const reactConf = useConfig(PutnamiReactConfig, { confInit: withoutPagesFolder(pConfig) });
  if (pConfig) warnIgnoredOptions(pConfig, putnami);
  warnRetiredPagesFolderSettings();
  const config = { ...putnami, ...reactConf, page: pConfig?.page, notFound: pConfig?.notFound };
  return new ReactPlugin(config);
};
