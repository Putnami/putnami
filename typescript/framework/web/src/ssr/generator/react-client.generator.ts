import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import {
  fileExists,
  GeneratorHelper,
  getDirectoryName,
  getProjectRoot,
  joinPath,
  joinPosixPath,
  relativePath,
  toPosixPath,
} from '@putnami/utils';
import type { ClientRouteNode } from '../../shared/route.types';
import {
  generatePageId,
  insertPageNode,
  notFoundCatchAll,
  notFoundCatchAllRoute,
  RouteTreeHelper,
  withoutRouteGroups,
} from '../../shared/route-tree.utils';
import { applyRoutePrefix, asRoute, asTreeRoute, folderIndexRoute } from '../react-ssr.utils';
import { type BundleStyles, buildClientBundle, type ClientBundle } from './build';
import { canonicalPath, canonicalRelativePath } from './canonical-path';
import type { ReactVendor } from './client-build.worker';
import { PUBLIC_SETTINGS_MODULE, type PublicSettings, publicSettingsDefine } from './public-settings';

/** Where generation writes what `putnami-dev` serves the development client from, under `.gen`. */
export const DEV_CLIENT_DIR = 'putnami-dev';

/** Writes `content` unless the file holds it already: an unchanged file keeps the dev server's watchers quiet. */
function writeIfChanged(file: string, content: string) {
  if (existsSync(file) && readFileSync(file, 'utf8') === content) return;
  writeFileSync(file, content);
}

/**
 * Whether `react-refresh/runtime` resolves from the project, as Bun's dev
 * server resolves it: the development entry then registers route components
 * with the very runtime that dev server applies updates with.
 */
export function resolvesRefreshRuntime(projectRoot: string): boolean {
  try {
    Bun.resolveSync('react-refresh/runtime', projectRoot);
    return true;
  } catch {
    return false;
  }
}

interface ReactClientGeneratorFileOptions {
  routePrefix?: string;
  relativeGenDir?: string;
  scannedDir?: string;
  /** Register the page as its folder's index too: see optionalCatchAllIndexes. */
  folderIndex?: boolean;
}

type ExtendedClientRouteNode = ClientRouteNode & {
  _relativeGenDir?: string;
  /** The absolute path of the module the route loads lazily. */
  _modulePath?: string;
  _errorRelatifGenDir?: string;
  _notFoundRelatifGenDir?: string;
};

export class ReactClientGenerator {
  root: ClientRouteNode = { path: '/', id: 'root' };
  /** The URL prefixes a not-found catch-all answers. */
  private readonly catchAllRoutes = new Set<string>();
  private readonly routeHelper: RouteTreeHelper<ClientRouteNode>;
  /** Whether the project resolves `react-refresh`, the runtime Bun's dev server then registers components with. */
  readonly refreshRuntime: boolean;
  /** The module specifiers the development entry accepts hot updates of. */
  private readonly hotModules: string[] = [];
  /** How many route modules the entry names, for the name of each one's `fromModule`. */
  private routeModules = 0;
  /**
   * Whether each lazy route loads its stylesheets before it renders. Only an application whose
   * bundle has CSS turns it on, so one without ships the client JavaScript it shipped before.
   */
  routeStylesheets = false;
  /**
   * Whether the application serves locales. The build of an application without them drops
   * the locale code of `Link` and of hydration; left unknown, the build keeps it.
   */
  localized?: boolean;
  /** The React file the bundle imports React from; absent, the bundle holds React itself. */
  reactVendor?: ReactVendor;
  /** The application's public settings, which the bundle inlines (see `public-settings.ts`). */
  publicSettings: PublicSettings = {};

  /**
   * @param dev write the development entry `putnami-dev` serves: it registers
   *   each route module with React Fast Refresh and accepts its hot updates.
   *   The production entry is written without it, byte for byte.
   */
  constructor(
    private reactClientPath: string,
    private relativeGenDir = 'src/app',
    private scannedDir = 'src/app',
    private readonly dev = false,
  ) {
    this.refreshRuntime = dev && resolvesRefreshRuntime(getProjectRoot());
    this.routeHelper = new RouteTreeHelper<ClientRouteNode>(this.root, {
      isLayout: (node) => node.isLayout === true,
      createLayoutNode: (path, id) => ({ path, id, isLayout: true }),
    });
  }

  /**
   * Find or create a route node for layouts only.
   * Delegates to the shared RouteTreeHelper.
   */
  private ensureLayoutRoute(route: string): ClientRouteNode {
    return this.routeHelper.ensureLayoutRoute(route);
  }

  /**
   * Find the nearest parent layout for a given route.
   * Delegates to the shared RouteTreeHelper.
   */
  private findNearestLayout(route: string): { layout: ClientRouteNode; remainingPath: string } {
    return this.routeHelper.findNearestLayout(route);
  }

  addLayout(layoutFile: string, options?: ReactClientGeneratorFileOptions) {
    // The route keeps its route groups: a group's layout nests in the route tree.
    const route = applyRoutePrefix(asTreeRoute(layoutFile), options?.routePrefix);
    const scannedDir = options?.scannedDir ?? this.scannedDir;
    const relativeGenDir = options?.relativeGenDir ?? this.relativeGenDir;
    const node = this.ensureLayoutRoute(route) as ExtendedClientRouteNode;
    const id = node.id || 'root';
    node.id = `${id}-layout`;
    node.isLayout = true;
    node._relativeGenDir = relativeGenDir;

    node.element = layoutFile;
    node._modulePath = joinPath(scannedDir, layoutFile);
    if (fileExists(joinPath(scannedDir, getDirectoryName(layoutFile), 'layout.loader.ts'))) {
      // The router loads the route by its id through the route data endpoint
      // (see client/form/loader.handler.ts); the id is read when the route is written.
      node.loader = 'routeLoaderHandler';
    }
  }

  addPage(pageFile: string, options?: ReactClientGeneratorFileOptions) {
    const asIndex = options?.folderIndex ? folderIndexRoute : (route: string) => route;
    const route = asIndex(applyRoutePrefix(asRoute(pageFile), options?.routePrefix));
    // The page nests under the layout of its route group, as on the server.
    const treeRoute = asIndex(applyRoutePrefix(asTreeRoute(pageFile), options?.routePrefix));
    const scannedDir = options?.scannedDir ?? this.scannedDir;
    const relativeGenDir = options?.relativeGenDir ?? this.relativeGenDir;
    const { layout, remainingPath } = this.findNearestLayout(treeRoute);

    layout.children ||= [];

    // Build the page ID - strip '-layout' suffix to match SSR route IDs
    const pageId = generatePageId(layout.id || 'root', remainingPath);

    // Check if this is an index page (no remaining path)
    const isIndex = remainingPath === '';

    // Find or create the page route. A not-found catch-all at the same path stays a node of its
    // own, as on the server (see ensurePageNode): its id is not the one its position derives.
    let pageRoute = layout.children.find(
      (c: ClientRouteNode) => c.path === remainingPath && !c.isLayout && (c.id === undefined || c.id === pageId),
    ) as ExtendedClientRouteNode | undefined;

    if (!pageRoute) {
      pageRoute = {
        path: remainingPath,
        id: pageId,
        index: isIndex,
      };
      insertPageNode(layout.children, pageRoute);
    } else {
      pageRoute.id = pageId;
      if (isIndex) {
        pageRoute.index = true;
      }
    }

    this.routeHelper.recordPage(pageRoute, treeRoute);
    pageRoute.element = pageFile;
    pageRoute._modulePath = joinPath(scannedDir, pageFile);
    pageRoute.isPage = true;
    pageRoute._relativeGenDir = relativeGenDir;
    if (fileExists(joinPath(scannedDir, getDirectoryName(pageFile), 'loader.ts'))) {
      pageRoute.loader = 'routeLoaderHandler';
    }
    if (fileExists(joinPath(scannedDir, getDirectoryName(pageFile), 'action.ts'))) {
      pageRoute.action = joinPath(route, 'action.ts');
      // The router submits to an index child only when the URL carries an
      // empty `index` query parameter; otherwise it picks the parent, which
      // answers 405 without an action. A layout declares no action of its own,
      // so a post to its address has one target: its index page's action.
      if (isIndex) {
        layout.action = pageRoute.action;
      }
    }
  }

  addError(errorFile: string, options?: ReactClientGeneratorFileOptions) {
    // The route keeps its route groups: the page belongs to its folder's layout.
    const route = applyRoutePrefix(asTreeRoute(errorFile), options?.routePrefix);
    const relativeGenDir = options?.relativeGenDir ?? this.relativeGenDir;
    const { layout } = this.findNearestLayout(route) as { layout: ExtendedClientRouteNode; remainingPath: string };
    layout.error = errorFile;
    layout._errorRelatifGenDir = relativeGenDir;
  }

  addNotFound(notFoundFile: string, options?: ReactClientGeneratorFileOptions) {
    // The route keeps its route groups: the page belongs to its folder's layout.
    const route = applyRoutePrefix(asTreeRoute(notFoundFile), options?.routePrefix);
    const relativeGenDir = options?.relativeGenDir ?? this.relativeGenDir;
    const { layout } = this.findNearestLayout(route) as { layout: ExtendedClientRouteNode; remainingPath: string };
    const scannedDir = options?.scannedDir ?? this.scannedDir;
    // The server registers this not-found page at `${catchAllRoute}*`, unless another
    // not-found page's catch-all answers its URLs: its catch-all sits where the server's
    // route tree places it, with its id (see ReactErrorRegistry, notFoundCatchAll and
    // ensureNotFoundNode).
    const catchAllRoute = notFoundCatchAllRoute(route);
    const url = withoutRouteGroups(catchAllRoute);
    if (!this.catchAllRoutes.has(url)) {
      this.catchAllRoutes.add(url);
      const { parent, path, id } = this.catchAll(catchAllRoute);
      parent.children ||= [];
      const node = {
        path,
        id,
        element: notFoundFile,
        _relativeGenDir: relativeGenDir,
        _modulePath: joinPath(scannedDir, notFoundFile),
      } as ExtendedClientRouteNode;
      parent.children.push(node);
    }
    // Store on layout so writeRouteObject can generate a NotFoundErrorBoundary
    layout.notFound = notFoundFile;
    layout._notFoundRelatifGenDir = relativeGenDir;
  }

  /** Where the catch-all page the server registers at `${route}*` sits, as ensureNotFoundNode places it. */
  private catchAll(route: string): { parent: ClientRouteNode; path: string; id: string } {
    const catchAll = notFoundCatchAll(`${route}*`);
    const { layout, remainingPath } = this.findNearestLayout(catchAll.treeRoute);
    return { parent: layout, path: remainingPath, id: catchAll.id };
  }

  write() {
    this.routeModules = 0;
    const generator = new GeneratorHelper(this.reactClientPath);
    generator.appendHead(
      `// generated by the ApiPlugin exploring '${toPosixPath(relativePath(getProjectRoot(), this.relativeGenDir))}'`,
    );
    // First, before any module the client loads: the development client sets the public settings
    // a module reads at its top. A production build inlines them instead.
    if (this.dev && Object.keys(this.publicSettings).length > 0) {
      generator.appendHead(`import './${PUBLIC_SETTINGS_MODULE.replace(/\.ts$/, '')}';`);
    }
    generator.appendHead(
      `import { createPageElement, ErrorBoundary, NotFoundErrorBoundary, routeLoaderHandler, actionHandler, hydratePage, type RouteObject } from '@putnami/web';`,
    );
    if (this.dev) {
      generator
        .appendHead(`import { createHotRuntime } from '@putnami/web/dev';`)
        .appendHead(
          this.refreshRuntime
            ? `import * as __putnamiRefresh from 'react-refresh/runtime';\nconst __putnamiHot = createHotRuntime(__putnamiRefresh);`
            : `const __putnamiHot = createHotRuntime(undefined);`,
        );
    }
    if (this.routeStylesheets) {
      generator.appendHead(`import { loadRouteStylesheets } from '@putnami/web';`);
    }

    generator.append('const routes: RouteObject[] = [');

    if (this.root) {
      this.writeRouteObject(generator, this.root, '', '', 'ErrorBoundary');
    }

    generator.append('  ];');

    if (this.dev) {
      // An update of the entry itself (a new route) reloads the page: the
      // live root is never hydrated a second time.
      generator.append(
        `if (import.meta.hot.data.hydrated) location.reload(); else { import.meta.hot.data.hydrated = true; hydratePage('root', __putnamiHot.routes(routes)); }`,
      );
      // Bun's dev server reads each accepted specifier from the call itself.
      for (const specifier of this.hotModules) {
        const literal = JSON.stringify(specifier);
        generator.append(`import.meta.hot.accept(${literal}, (m) => __putnamiHot.update(${literal}, m));`);
      }
    } else {
      generator.append(`hydratePage('root', routes);`);
    }

    generator.write();
    this.writeDevClient();
  }

  /**
   * Under `putnami-dev`, the page `putnami-dev` serves the development entry
   * from (`.gen/putnami-dev/client.html`) and what it replaces in each page
   * (`client.json`); otherwise, removes them.
   */
  private writeDevClient() {
    const dir = joinPath(getProjectRoot(), '.gen', DEV_CLIENT_DIR);
    if (!this.dev) {
      rmSync(dir, { recursive: true, force: true });
      return;
    }
    mkdirSync(dir, { recursive: true });
    const entry = toPosixPath(relativePath(dir, this.reactClientPath));
    const html = `<!doctype html>\n<html><head></head><body><script type="module" src="${entry.startsWith('.') ? entry : `./${entry}`}"></script></body></html>\n`;
    // The production entry's URL when no client build registered one: the script the dev client replaces.
    const manifest = `${JSON.stringify({ html: 'client.html', replaces: '/hydrate.main.js' }, null, 2)}\n`;
    writeIfChanged(joinPath(dir, 'client.html'), html);
    writeIfChanged(joinPath(dir, 'client.json'), manifest);
  }

  /**
   * Under `putnami-dev`, the stylesheets of the bundle by a key that outlives
   * their hashed names (`.gen/putnami-dev/stylesheets.json`): the module that
   * loads each one, or the entry, and its rank. The dev server compares two
   * generations and tells the open pages which stylesheet replaced which.
   */
  writeDevStylesheets(styles: BundleStyles) {
    if (!this.dev) return;
    const root = getProjectRoot();
    const sheets: Record<string, string> = {};
    for (const [modulePath, hrefs] of Object.entries(styles.byModule)) {
      const key = toPosixPath(canonicalRelativePath(root, modulePath));
      hrefs.forEach((href, rank) => {
        sheets[`${key}#${rank}`] = href;
      });
    }
    styles.entry.forEach((href, rank) => {
      sheets[`entry#${rank}`] = href;
    });
    const dir = joinPath(root, '.gen', DEV_CLIENT_DIR);
    mkdirSync(dir, { recursive: true });
    writeIfChanged(joinPath(dir, 'stylesheets.json'), `${JSON.stringify(sheets, Object.keys(sheets).sort(), 2)}\n`);
  }

  build(): Promise<ClientBundle> {
    return buildClientBundle(
      this.reactClientPath,
      'hydrate.main.js',
      'react',
      this.localized,
      this.reactVendor,
      publicSettingsDefine(this.publicSettings),
    );
  }

  /**
   * The stylesheet routes of each route, by route id, from the bundle's stylesheets of the
   * module each route loads. A route whose module imports no CSS has no entry.
   */
  routeStylesheetMap(byModule: Record<string, string[]>): Record<string, string[]> {
    return this.routeMap(byModule);
  }

  /**
   * The client modules of each route, by route id, from the bundle's scripts of the module each
   * route loads: what a page that matches the route preloads.
   */
  routeScriptMap(byModule: Record<string, string[]>): Record<string, string[]> {
    return this.routeMap(byModule);
  }

  /** A route's values, by route id, from the values of the module the route loads. */
  private routeMap(byModule: Record<string, string[]>): Record<string, string[]> {
    // The bundle names each module by its resolved path, and a route by the path under the
    // project root: both meet in their canonical form.
    const byCanonicalModule = new Map(Object.entries(byModule).map(([path, hrefs]) => [canonicalPath(path), hrefs]));
    const map: Record<string, string[]> = {};
    const visit = (node: ClientRouteNode) => {
      const modulePath = (node as ExtendedClientRouteNode)._modulePath;
      const hrefs = modulePath ? byCanonicalModule.get(canonicalPath(modulePath)) : undefined;
      if (node.id && hrefs && hrefs.length > 0) map[node.id] = hrefs;
      for (const child of node.children ?? []) visit(child);
    };
    visit(this.root);
    return map;
  }

  /** In the development entry, registers a module the entry imports eagerly and accepts its updates. */
  private registerHot(generator: GeneratorHelper, file: string, relativeGenDir: string, moduleName: string) {
    if (!this.dev) return;
    const specifier = joinPosixPath(relativeGenDir, generator.normalizeImport(file));
    if (this.hotModules.includes(specifier)) return;
    this.hotModules.push(specifier);
    generator.appendHead(`__putnamiHot.register('${specifier}', ${moduleName});`);
  }

  private writeRouteObject(
    generator: GeneratorHelper,
    route: ClientRouteNode,
    _path: string,
    indent: string,
    _errorElement: string,
    _notFoundComp?: string,
  ) {
    let path = _path;
    let errorElement = _errorElement;
    let notFoundComp = _notFoundComp;
    generator.append(`${indent}{`);
    const subIndent = `${indent}  `;
    const rPath = route.path ?? '';
    let elemName = `${path}_${rPath === '/' ? '' : rPath}`;
    elemName = elemName.replace(/-|\[|\]/g, (match) => (match === '-' ? '_' : ''));
    path = rPath.startsWith('[') ? `:${rPath.slice(1, -1)}` : rPath;

    // A route group's node has no path: it matches no URL of its own.
    if (route.path !== undefined) {
      generator.append(`${subIndent}path: '${path}',`);
    }
    if (route.id) {
      generator.append(`${subIndent}id: '${route.id}',`);
    }
    if (route.index === true) {
      generator.append(`${subIndent}index: true,`);
    }
    if (typeof route.element === 'string') {
      const extRoute = route as ExtendedClientRouteNode;
      const moduleSource = generator.normalizeImport(route.element);
      const importBase = extRoute._relativeGenDir ?? this.relativeGenDir;
      // A native Windows separator in the specifier is an escape sequence.
      const importPath = joinPosixPath(importBase, moduleSource);
      // A page route builds the element the server renders: createPageElement.
      const rendered = route.isPage ? 'element: createPageElement(d?.component ?? d)' : 'Component: d?.component ?? d';
      // With stylesheets, a route renders once its module and its stylesheets have loaded.
      const load =
        this.routeStylesheets && route.id
          ? `Promise.all([import('${importPath}'), loadRouteStylesheets('${route.id}')]).then(([m]) => m)`
          : `import('${importPath}')`;
      const hot = this.dev ? `__putnamiHot.register('${importPath}', m); ` : '';
      if (this.dev && !this.hotModules.includes(importPath)) this.hotModules.push(importPath);
      // The fields of the route from its module: what `lazy` loads, and what hydration reads from
      // the module the page imported before the entry ran (see `RouteScripts.moduleScript`).
      const fromModule = `__routeModule${this.routeModules++}`;
      generator.appendHead(
        `const ${fromModule} = (m: { default?: any }) => { ${hot}const d = m.default; return { ${rendered}, ...(d?.security ? { handle: { security: d.security } } : {}) }; };`,
      );
      generator.append(`${subIndent}fromModule: ${fromModule},`);
      generator.append(`${subIndent}lazy: () => ${load}.then(${fromModule}),`);
    }
    if (typeof route.action === 'string') {
      generator.append(`${subIndent}action: actionHandler,`);
    }
    if (typeof route.loader === 'string') {
      // A page moved under a layout added after it changes its id: the final one names it.
      generator.append(`${subIndent}loader: ${route.loader}(${JSON.stringify(route.id)}),`);
    }
    if (typeof route.error === 'string') {
      const extRoute = route as ExtendedClientRouteNode;
      const errorRelatifGenDir = extRoute._errorRelatifGenDir ?? extRoute._relativeGenDir ?? this.relativeGenDir;
      const errorModName = generator.addImportModule(route.error, errorRelatifGenDir);
      this.registerHot(generator, route.error, errorRelatifGenDir, errorModName);
      const errorCompName = `${errorModName}_Comp`;
      generator.appendHead(
        // Generated client-side JS: error modules may export { component } or a default component directly
        `const ${errorCompName} = (${errorModName}.default as { component?: unknown })?.component ?? ${errorModName}.default;`,
      );
      errorElement = errorCompName;
    }
    if (typeof route.notFound === 'string') {
      const extRoute = route as ExtendedClientRouteNode;
      const notFoundRelatifGenDir = extRoute._notFoundRelatifGenDir ?? extRoute._relativeGenDir ?? this.relativeGenDir;
      const notFoundModName = generator.addImportModule(route.notFound, notFoundRelatifGenDir);
      this.registerHot(generator, route.notFound, notFoundRelatifGenDir, notFoundModName);
      const notFoundCompName = `${notFoundModName}_Comp`;
      generator.appendHead(
        // Generated client-side JS: not-found modules may export { component } or a default component directly
        `const ${notFoundCompName} = (${notFoundModName}.default as { component?: unknown })?.component ?? ${notFoundModName}.default;`,
      );
      notFoundComp = notFoundCompName;
    }
    if (notFoundComp) {
      generator.append(
        `${subIndent}errorElement: <NotFoundErrorBoundary notFoundElement={<${notFoundComp} />} fallbackErrorElement={<${errorElement} />} />,`,
      );
    } else {
      generator.append(`${subIndent}errorElement: <${errorElement} />,`);
    }

    if (route.children) {
      generator.append(`${subIndent}children: [`);
      for (const child of Object.values(route.children)) {
        this.writeRouteObject(generator, child, elemName, `${subIndent}  `, errorElement, notFoundComp);
      }
      generator.append(`${subIndent}],`);
    }
    generator.append(`${indent}},`);
  }
}
