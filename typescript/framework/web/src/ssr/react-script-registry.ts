import { type HttpPlugin, type RouteOptions, warnMissingPublicFiles } from '@putnami/application';
import { fileExists, getProjectRoot, joinPath } from '@putnami/utils';
import type { ReactPluginConfig } from './react-plugin';
import type { PutnamiReactConfigExtras } from './react-ssr.config';
import { registerScriptEndpoint } from './route-endpoint.utils';
import { RouteScripts } from './route-scripts';
import { RouteStylesheets } from './route-stylesheets';

type ReactRuntimeConfig = ReactPluginConfig & PutnamiReactConfigExtras;

/**
 * Registers static script endpoints (hydration entry, islands entry) and tracks
 * the active hydration and islands script URLs consumed by the SSR renderers.
 */
export class ReactScriptRegistry {
  private _hydrateScript?: string;
  private _islandsScript?: string;
  private _reactVendorScript?: string;
  private _stylesheets?: () => RouteStylesheets | undefined;
  private _routeScripts?: () => RouteScripts | undefined;

  /** `locales` answers the application's configured locales, read at the first page render. */
  constructor(
    private readonly httpPlugin: HttpPlugin,
    private readonly config: ReactRuntimeConfig,
    private readonly locales: () => readonly string[] = () => [],
  ) {}

  /** URL of the hydration entry script, when one has been registered. */
  get hydrateScript(): string | undefined {
    return this._hydrateScript;
  }

  /** URL of the islands hydration entry, when one has been registered. */
  get islandsScript(): string | undefined {
    return this._islandsScript;
  }

  /** URL of the React file the client bundles import, when React is a file of its own. */
  get reactVendorScript(): string | undefined {
    return this._reactVendorScript;
  }

  /** The stylesheets of the application's routes, when its client bundle has any. */
  get stylesheets(): RouteStylesheets | undefined {
    return this._stylesheets?.();
  }

  /** The client modules a page preloads, when the client bundle registered them. */
  get routeScripts(): RouteScripts | undefined {
    return this._routeScripts?.();
  }

  /**
   * Record the client modules each route loads, by route id, and those of the entry, which every
   * page preloads. A route copied for a configured locale loads its source route's.
   */
  setRouteScripts(byRoute: Record<string, string[]>, entry: string[] = []): void {
    this._routeScripts = once(() => {
      const scripts = new RouteScripts(byRoute, entry, this.locales());
      return scripts.isEmpty ? undefined : scripts;
    });
  }

  /**
   * Record the stylesheets each route links, by route id, and the entry's stylesheets every
   * page links. An application whose bundle has no CSS records none. A route copied for a
   * configured locale links its source route's.
   */
  setStylesheets(byRoute: Record<string, string[]>, entry: string[] = []): void {
    this._stylesheets = once(() => {
      const stylesheets = new RouteStylesheets(byRoute, entry, this.locales());
      return stylesheets.isEmpty ? undefined : stylesheets;
    });
  }

  /**
   * Register the islands hydration entry. Static pages that contain island
   * markers load this script to hydrate their islands; pages without islands
   * stay zero-JavaScript.
   */
  registerIslands(route: string, path: string): void {
    this._islandsScript = route;
    this.serve(route, path);
  }

  /**
   * Register the React file the hydration and islands bundles import: a page
   * that loads either one preloads it.
   */
  registerReactVendor(route: string, path: string): void {
    this._reactVendorScript = route;
    this.serve(route, path);
  }

  /**
   * Register a static script file to be served (typically for hydration). The
   * first `.js` entry script becomes the page hydration script.
   */
  register(route: string, path: string, isEntry = true): void {
    if (route.endsWith('.js') && isEntry) {
      this._hydrateScript = route;
    }
    this.serve(route, path);
  }

  /**
   * Serve a built client file, and warn once, naming its folder, when the file is not on
   * disk: an executable started outside its project directory finds none of them.
   */
  private serve(route: string, path: string): void {
    const outdir = this.outputDir();
    registerScriptEndpoint(this.httpPlugin, route, path, outdir, this.routeOptions());
    const filePath = joinPath(outdir, path);
    if (!fileExists(filePath)) {
      warnMissingPublicFiles([filePath], outdir, this.config.assetsDir !== undefined);
    }
  }

  private outputDir(): string {
    return this.config.assetsDir ?? joinPath(getProjectRoot(), '.gen', this.config.publicFolder);
  }

  private routeOptions(): RouteOptions {
    return this.config.securityHeaders === false ? { securityHeaders: false } : {};
  }
}

/** `make`, run at its first call only: its answer serves every later call. */
function once<T>(make: () => T): () => T {
  let made: { value: T } | undefined;
  return () => {
    made ??= { value: make() };
    return made.value;
  };
}
