// putnami next plan: reads a Next.js app and answers each route and file with
// its Putnami counterpart, the order to move them in, and what has no
// counterpart. The rows name the sections of the migrate-from-next skill's
// mapping.md reference.
import { existsSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import {
  directives,
  exportsOf,
  hasModifier,
  imports,
  isProcessEnv,
  literalValue,
  parse,
  processEnvReads,
  property,
  ts,
  walk,
} from './core/ast';
import {
  aliasesOf,
  appDirOf,
  insideApp,
  isSource,
  NEXT_CONFIGS,
  pagesDirOf,
  readJSON,
  resolveImport,
  walkFiles,
} from './core/files';
import { buildSteps } from './manifest';
import { declaredPublic, mountSteps } from './settled';
import { writtenByTemplate } from './template';
import { classifyAppFile, folderWithoutGroups, HTTP_METHODS } from './core/routes';

/** The kinds of a plan entry, in the order the skill moves them. */
export const KINDS = ['shared', 'auth', 'middleware', 'route', 'action', 'layout', 'page'] as const;
export type Kind = (typeof KINDS)[number];

export type Entry = {
  /** Workspace-relative path of the file in the Next.js app. */
  path: string;
  kind: Kind;
  /** The URL path a route, page or layout serves. */
  url?: string;
  /** The HTTP methods a route handler exports. */
  methods?: string[];
  /** Workspace-relative path of its counterpart in the Putnami project. */
  target: string;
  /** The mapping.md section of its rule. */
  row: string;
  /** Whether its counterpart exists in the project: a route handler or a page
   * left the app, any other entry was copied and stays until the Finish step. */
  ported: boolean;
  /** Whether plan --ported recorded it as ported by hand. */
  byHand?: boolean;
  /** What the file uses that needs a guided step. */
  notes: string[];
  /** The app modules it imports, transitively, which its migration copies. */
  modules?: number;
};

export type Gap = { path: string; construct: string };

/** A next.config key with a counterpart. */
export type ConfigKey = { path: string; key: string; rule: string };

/** A source a page policy must allow, the file that needs it and why. */
export type CspSource = { directive: string; source: string; path: string; why: string };

/** A file of the app that no entry reaches. */
export type Unreached = {
  path: string;
  kind: UnreachedKind;
  /** Whether an entry reaches another file of its root folder. */
  besideReached?: boolean;
};

export type Plan = {
  app: string;
  project: string;
  entries: Entry[];
  noCounterpart: Gap[];
  nextConfig: ConfigKey[];
  /** The names of the env block of next.config, which Next.js inlined in the
   * client bundle. */
  publicEnv: string[];
  unreached: Unreached[];
  /** The sources a page policy must allow for what the app loads. */
  csp: CspSource[];
  /** The runner of the app's tests, from its test script or its dependencies. */
  testRunner?: { name: string; script?: string };
  /** What the app's build script runs beside next build. */
  buildSteps: string[];
  /** No page, route handler, Pages Router source or generated metadata route
   * is left in the Next.js app. */
  done: boolean;
};

/** Packages whose import is a guided step, with the reference that ports it. */
export const GUIDED_IMPORTS: Record<string, string> = {
  'next-auth': 'auth.md',
  'next/headers': 'pages.md',
  'next/navigation': 'mapping.md#nextnavigation-nextlink-and-friends',
  'next/link': 'mapping.md#nextnavigation-nextlink-and-friends',
  'next/image': 'mapping.md#nextnavigation-nextlink-and-friends',
  'next/form': 'mapping.md#nextnavigation-nextlink-and-friends',
  'next/script': 'mapping.md#nextnavigation-nextlink-and-friends',
  'next/font/google': 'services.md',
  'next/font/local': 'services.md',
  'next/dynamic': 'services.md',
  'next/server': 'mapping.md#route-handlers',
  'server-only': 'services.md',
  'next-intl': 'mapping.md#next-intl',
  '@vercel/blob': 'services.md',
  '@vercel/functions': 'services.md',
  '@vercel/analytics': 'services.md',
  '@vercel/otel': 'services.md',
  botid: 'services.md',
};

/** The guided step of every layout. */
const LAYOUT_NOTE =
  'a layout: wrap its default export in layout().render() with <Outlet /> in place of children, its server reads in layout.loader.ts: pages.md#layouts';

/** The guided step of the middleware, and the reference of its next/server
 * import. */
const MIDDLEWARE_NOTE = 'a middleware: make it an http() middleware that main.ts registers: middleware.md';
const NEXT_SERVER_MIDDLEWARE = 'imports next/server: middleware.md';

/** Imports with no counterpart. */
const NO_COUNTERPART_IMPORTS: Record<string, string> = {
  'next/cache': 'next/cache (revalidatePath, revalidateTag, unstable_cache)',
  'next/og': 'next/og (ImageResponse)',
};

/** File conventions of the app directory the Putnami router does not read. */
const UNROUTED = new Set<string>(['template', 'default', 'global-error', 'forbidden', 'unauthorized']);

/** next.config keys with no counterpart. */
const NO_COUNTERPART_CONFIG = ['i18n', 'images', 'reactCompiler'];

/** next.config keys with a counterpart, and its rule. */
const CONFIG_RULES: Record<string, string> = {
  rewrites: 'a rewrite registered with http().rewrite() in main.ts: services.md#nextconfig-keys',
  redirects: 'a middleware that answers the redirect: services.md#nextconfig-keys',
  headers: "a middleware that sets the headers on next()'s answer: services.md#nextconfig-keys",
  basePath: 'dropped with the base path: services.md#nextconfig-keys',
  assetPrefix: 'dropped with the base path: services.md#nextconfig-keys',
};

/** The guided step of a route handler outside /api. */
export const ROUTES_NOTE =
  'a route handler outside /api: src/routes/ holds it, which main.ts serves with api({ scanPath }) without prefix: mapping.md#route-handlers';

/** Where plan --ported records the entries ported by hand, app-relative. */
export const PORTED_FILE = 'next-ported.json';

/** The kinds of the files no entry reaches, in the order the plan lists them,
 * with the rule of each. */
export const UNREACHED_KINDS = {
  public:
    'move the folder to the project and serve it with staticFiles(), never link it: services.md#files-no-route-reaches',
  metadata: 'a file of public/ and a <Meta> in the layout: pages.md#layouts',
  framework: 'a file Next.js runs itself, or a middleware a build copies in place: services.md#files-no-route-reaches',
  database: 'migrations and their config: services.md#build-time-database-migrations',
  test: 'a test: move it with what it tests, or with the oracle: oracle.md',
  config: 'a config or build file: port its setting or drop it: tooling.md',
  source: 'code no entry imports: port it with what uses it, or drop it: services.md#files-no-route-reaches',
  other: 'port it or drop it: services.md#files-no-route-reaches',
} as const;
export type UnreachedKind = keyof typeof UNREACHED_KINDS;

/** Files of an app the workspace or the Finish step handles, which the plan
 * never lists. */
export const HANDLED = new Set([
  'package.json',
  'tsconfig.json',
  'next-env.d.ts',
  'putnami.json',
  'pnpm-lock.yaml',
  'yarn.lock',
  'bun.lock',
  'bun.lockb',
  'package-lock.json',
  'npm-shrinkwrap.json',
  'pnpm-workspace.yaml',
  PORTED_FILE,
  ...NEXT_CONFIGS,
]);

export type Analysis = {
  plan: Plan;
  /** The app modules each source file of the app imports, statically or
   * dynamically. */
  graph: Map<string, Set<string>>;
  /** The app files migrate refuses to carry: a route or page under a hidden
   * directory, which the Putnami routers skip, and a module whose
   * counterpart another module shares, by the reason. */
  blocked: Map<string, string>;
};

/** Builds the plan of the app at the workspace-relative app directory, whose
 * counterparts go in the project at the workspace-relative project directory. */
export function buildPlan(root: string, app: string, project: string): Plan {
  return analyze(root, app, project).plan;
}

/** The plan and the import graph of the app. */
export function analyze(root: string, app: string, project: string): Analysis {
  const appDir = appDirOf(root, app);
  const aliases = aliasesOf(root, app);
  const entries: Entry[] = [];
  const noCounterpart: Gap[] = [];
  const outsideProject = (f: string) => !f.startsWith(`${project}/`) || project === app;
  const files = [...new Set([...walkFiles(root, app), ...(appDir ? walkFiles(root, appDir, true) : [])])]
    .filter(outsideProject)
    .sort();
  const pagesDir = pagesDirOf(root, app);
  if (pagesDir) noCounterpart.push({ path: pagesDir, construct: 'the Pages Router' });
  const ported = portedByHand(root, app);
  // what the project settles already is no step left
  const declared = declaredPublic(root, project);
  const servesRoutes = mountSteps(root, project).routes === undefined;

  // next.config: the keys with a counterpart, those without, and the env
  // values Next.js inlined in the client bundle
  const nextConfig: ConfigKey[] = [];
  const csp: CspSource[] = [];
  const publicEnv = new Set<string>();
  const configFiles: string[] = [];
  for (const config of NEXT_CONFIGS) {
    const file = app === '.' ? config : `${app}/${config}`;
    if (!existsSync(join(root, file))) continue;
    configFiles.push(file);
    const props = configProperties(parse(file, readFileSync(join(root, file), 'utf8')));
    csp.push(...imageHosts(file, props.get('images')));
    const env = props.get('env');
    if (env && ts.isPropertyAssignment(env) && ts.isObjectLiteralExpression(env.initializer))
      for (const p of env.initializer.properties)
        if (p.name && (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name))) publicEnv.add(p.name.text);
    for (const key of props.keys()) {
      if (NO_COUNTERPART_CONFIG.includes(key)) noCounterpart.push({ path: file, construct: `next.config ${key}` });
      else if (key === 'env') {
        const left = [...publicEnv].filter((n) => !declared.has(n));
        if (publicEnv.size && left.length === 0) continue;
        nextConfig.push({
          path: file,
          key,
          rule: `declare ${left.join(', ') || 'its values'} under putnami.react.public in conf/.env.yaml: mapping.md#client-processenv-and-base-path`,
        });
      } else if (CONFIG_RULES[key]) nextConfig.push({ path: file, key, rule: CONFIG_RULES[key] as string });
    }
  }

  // a generated sitemap, robots or manifest is a URL the app still serves
  let generatedLeft = false;
  // the files Next.js reaches by itself: each entry but the shared modules,
  // each file convention of the app directory, the Pages Router and the
  // config
  const roots = new Set<string>(configFiles);
  const blocked = new Map<string, string>();
  const graph = new Map<string, Set<string>>();
  for (const path of files) {
    if (!isSource(path)) continue;
    const inApp = appDir !== null && path.startsWith(`${appDir}/`);
    const text = readFileSync(join(root, path), 'utf8');
    const sf = parse(path, text);
    const notes = guidedNotes(sf, publicEnv, declared);
    csp.push(...cspSources(path, sf));
    // a module of the app its code imports, resolved through relative paths
    // and the tsconfig aliases, is a module to copy with what imports it; a
    // module outside the app stays where it is
    const imported = new Set<string>();
    for (const imp of imports(sf)) {
      const resolved = resolveImport(root, app, aliases, path, imp.specifier);
      if (resolved && insideApp(app, resolved) && outsideProject(resolved)) imported.add(resolved);
      const gap = NO_COUNTERPART_IMPORTS[imp.specifier];
      if (gap && !noCounterpart.some((g) => g.path === path && g.construct === gap))
        noCounterpart.push({ path, construct: gap });
    }
    graph.set(path, imported);
    if (pagesDir && path.startsWith(`${pagesDir}/`)) roots.add(path);
    const base = posix.basename(path).replace(/\.[^.]+$/, '');
    if (inApp && appDir) {
      const file = classifyAppFile(appDir, path);
      if (file.convention !== 'other') roots.add(path);
      if (file.convention !== 'other' && file.segments.some((s) => s.startsWith('.'))) {
        const why = 'a route under a hidden directory, which the Putnami routers skip: serve it from main.ts by hand';
        noCounterpart.push({ path, construct: why });
        blocked.set(path, why);
      }
      if (file.parallelSlots.length)
        noCounterpart.push({ path, construct: `the parallel route slot ${file.parallelSlots.join(', ')}` });
      if (file.intercepting) noCounterpart.push({ path, construct: 'an intercepting route' });
      // the router would serve such a folder at its literal name
      if (file.convention !== 'other' && !blocked.has(path) && (file.parallelSlots.length || file.intercepting))
        blocked.set(
          path,
          `${file.intercepting ? 'an intercepting route' : `a file of the parallel route slot ${file.parallelSlots.join(', ')}`}, which has no counterpart: render it by hand where the app needs it, then delete it`,
        );
      if (UNROUTED.has(file.convention)) noCounterpart.push({ path, construct: `${file.convention}.tsx` });
      if (file.convention === 'metadata' && ['sitemap', 'robots', 'manifest'].includes(file.metadataName ?? '')) {
        noCounterpart.push({ path, construct: `a generated ${file.metadataName}` });
        generatedLeft = true;
        continue;
      }
      if (file.convention === 'route') {
        // The API router has no catch-all segment: such a handler stays a
        // decision, though it is still listed to move.
        if (file.catchAll) noCounterpart.push({ path, construct: 'a catch-all route handler' });
        const outside = !underApi(file.url);
        if (outside && !servesRoutes) notes.unshift(ROUTES_NOTE);
        entries.push(
          entry(
            root,
            path,
            'route',
            conventionTarget(project, appDir, path),
            'mapping.md#route-handlers',
            notes,
            file.url,
            routeMethods(sf),
          ),
        );
        continue;
      }
      if (file.convention === 'layout') {
        notes.push(LAYOUT_NOTE, ...metadataNotes(sf));
        entries.push(
          entry(root, path, 'layout', appTarget(project, appDir, path, false), 'pages.md#layouts', notes, file.url),
        );
        continue;
      }
      if (
        file.convention === 'page' ||
        file.convention === 'error' ||
        file.convention === 'not-found' ||
        file.convention === 'loading'
      ) {
        notes.push(...metadataNotes(sf));
        if (file.catchAll)
          notes.push(
            "a catch-all segment: @putnami/web passes it as params['*'], one string, not an array: pages.md#pages",
          );
        entries.push(
          entry(root, path, 'page', appTarget(project, appDir, path, false), 'pages.md#pages', notes, file.url),
        );
        continue;
      }
    }
    if (directives(sf).includes('use server')) {
      roots.add(path);
      entries.push(
        entry(root, path, 'action', moduleTarget(project, app, appDir, path), 'mapping.md#server-actions', notes),
      );
      continue;
    }
    if (
      !inApp &&
      (base === 'middleware' || base === 'proxy') &&
      posix.dirname(path) === (appDir ? posix.dirname(appDir) : app)
    ) {
      roots.add(path);
      const middlewareNotes = notes.map((n) => (n.startsWith('imports next/server:') ? NEXT_SERVER_MIDDLEWARE : n));
      middlewareNotes.unshift(MIDDLEWARE_NOTE);
      entries.push(
        entry(
          root,
          path,
          'middleware',
          posix.join(project, 'src/lib', posix.basename(path)),
          'middleware.md',
          middlewareNotes,
        ),
      );
      continue;
    }
    if (
      /\bNextAuth\s*\(/.test(text) ||
      imports(sf).some((i) => i.specifier === 'next-auth' || i.specifier.startsWith('next-auth/'))
    ) {
      roots.add(path);
      entries.push(entry(root, path, 'auth', moduleTarget(project, app, appDir, path), 'auth.md', notes));
    }
  }
  // the modules the roots reach, transitively, are shared modules to copy
  const reached = new Set<string>();
  const queue = [...roots];
  while (queue.length) {
    const path = queue.pop() as string;
    if (reached.has(path)) continue;
    reached.add(path);
    for (const next of graph.get(path) ?? []) if (!reached.has(next)) queue.push(next);
  }
  for (const path of [...reached].sort()) {
    if (roots.has(path) || entries.some((e) => e.path === path) || !isSource(path)) continue;
    if (appDir && path.startsWith(`${appDir}/`) && classifyAppFile(appDir, path).convention !== 'other') continue;
    const sf = parse(path, readFileSync(join(root, path), 'utf8'));
    const notes = guidedNotes(sf, publicEnv, declared);
    if (directives(sf).includes('use client') && processEnvReads(sf).some((r) => r.name !== 'NODE_ENV')) {
      notes.push('reads process.env in client code: mapping.md#client-processenv-and-base-path');
    }
    entries.push(entry(root, path, 'shared', moduleTarget(project, app, appDir, path), 'mapping.md', notes));
  }
  for (const e of entries) {
    if (e.ported || !ported.has(e.path)) continue;
    e.ported = true;
    e.byHand = true;
  }
  // two modules whose counterpart is the same file, such as util.ts of two
  // route groups' api folders, or app/api/x/get.ts and lib/api/x/get.ts,
  // cannot both move
  {
    const byTarget = new Map<string, string[]>();
    for (const path of files)
      if (
        !ignored(app, path) &&
        (!appDir || !path.startsWith(`${appDir}/`) || classifyAppFile(appDir, path).convention === 'other')
      ) {
        const target = moduleTarget(project, app, appDir, path);
        byTarget.set(target, [...(byTarget.get(target) ?? []), path]);
      }
    for (const [target, paths] of byTarget)
      for (const path of paths.length > 1 ? paths : []) {
        const why = `its counterpart ${target} is that of ${paths.filter((p) => p !== path).join(', ')} too: rename one`;
        noCounterpart.push({ path, construct: why });
        blocked.set(path, why);
      }
  }
  // every other file of the app is left behind unless it is ported or dropped
  const unreached: Unreached[] = [];
  // the root folder of a file, null for a file at the root
  const rootFolder = (path: string) => {
    const inner = app === '.' ? path : path.slice(app.length + 1);
    return inner.includes('/') ? (inner.split('/')[0] as string) : null;
  };
  const reachedFolders = new Set([...reached].map(rootFolder).filter((f) => f !== null));
  for (const path of files) {
    if (reached.has(path) || (pagesDir && path.startsWith(`${pagesDir}/`))) continue;
    if (ignored(app, path)) continue;
    const file: Unreached = { path, kind: unreachedKind(app, appDir, path) };
    if (reachedFolders.has(rootFolder(path) ?? '')) file.besideReached = true;
    unreached.push(file);
  }
  const order = Object.keys(UNREACHED_KINDS);
  unreached.sort((a, b) => order.indexOf(a.kind) - order.indexOf(b.kind) || a.path.localeCompare(b.path));
  entries.sort((a, b) => KINDS.indexOf(a.kind) - KINDS.indexOf(b.kind) || a.path.localeCompare(b.path));
  for (const e of entries) e.modules = pulled(graph, e.path);
  const pagesLeft = pagesDir !== null && walkFiles(root, pagesDir).some(isSource);
  const done =
    !pagesLeft &&
    !generatedLeft &&
    !entries.some((e) => (e.kind === 'route' || e.kind === 'page') && existsSync(join(root, e.path)));
  return {
    plan: {
      app,
      project,
      entries,
      noCounterpart,
      nextConfig,
      publicEnv: [...publicEnv],
      unreached,
      csp: dedupe(csp),
      ...testRunnerOf(root, app),
      buildSteps: buildSteps(root, app),
      done,
    },
    graph,
    blocked,
  };
}

/** Whether the plan never lists a file of the app: a hidden file, a README,
 * a license or a changelog, and at its root a file the workspace or the
 * Finish step handles. */
function ignored(app: string, path: string): boolean {
  const name = posix.basename(path);
  if (name.startsWith('.') || /^(README|LICENSE|CHANGELOG)(\.|$)/i.test(name)) return true;
  return posix.dirname(path) === app && (HANDLED.has(name) || /^tsconfig\..*json$/.test(name));
}

/** Whether a URL path lies under /api. */
function underApi(url: string): boolean {
  return url === '/api' || url.startsWith('/api/');
}

/** The kind of a file of the app no entry reaches. */
export function unreachedKind(app: string, appDir: string | null, path: string): UnreachedKind {
  const rel = app === '.' ? path : path.slice(app.length + 1);
  const segments = rel.split('/');
  const name = segments.pop() as string;
  const base = name.replace(/\.[^.]+$/, '');
  if (segments[0] === 'public') return 'public';
  if (appDir && path.startsWith(`${appDir}/`) && classifyAppFile(appDir, path).convention === 'metadata')
    return 'metadata';
  if (/\.(test|spec)\.[^.]+$/.test(name) || segments.some((s) => TEST_FOLDERS.has(s))) return 'test';
  if (isSource(path) && ['instrumentation', 'instrumentation-client', 'middleware', 'proxy'].includes(base))
    return 'framework';
  if (
    segments.some((s) => s === 'migrations' || s === 'drizzle' || s === 'prisma') ||
    /\.(sql|prisma)$/.test(name) ||
    /^(drizzle|prisma)\.config\./.test(name)
  )
    return 'database';
  if (
    /\.config\.[^.]+$/.test(name) ||
    /^(Dockerfile|docker-compose|compose)/.test(name) ||
    (segments.length === 0 && !isSource(path))
  )
    return 'config';
  if (isSource(path) || /\.(d\.ts|css|scss|sass)$/.test(name)) return 'source';
  return 'other';
}

/** Folders that hold tests. */
const TEST_FOLDERS = new Set(['test', 'tests', '__tests__', 'e2e', 'cypress', 'playwright']);

/** The app-relative paths plan --ported recorded. */
export function portedByHand(root: string, app: string): Set<string> {
  const record = readJSON(join(root, app, PORTED_FILE));
  const list = Array.isArray(record?.['ported']) ? (record['ported'] as unknown[]) : [];
  return new Set(
    list.filter((p): p is string => typeof p === 'string').map((p) => (app === '.' ? p : posix.join(app, p))),
  );
}

/** Records the entries the selectors name as ported by hand, beside the app,
 * and answers their workspace-relative paths. */
export function recordPorted(root: string, app: string, project: string, selectors: string[]): string[] {
  const plan = buildPlan(root, app, project);
  const named: string[] = [];
  for (const selector of selectors) {
    const selected = select(root, plan.entries, app, selector);
    if (selected.length === 0)
      throw new Error(`${selector} names no entry of the plan of ${app}: run putnami next plan to list them`);
    named.push(...selected.map((e) => e.path));
  }
  const rel = (p: string) => (app === '.' ? p : p.slice(app.length + 1));
  const all = new Set([...[...portedByHand(root, app)].map(rel), ...named.map(rel)]);
  writeFileSync(join(root, app, PORTED_FILE), `${JSON.stringify({ ported: [...all].sort() }, null, 2)}\n`);
  return [...new Set(named)];
}

/** The entries a selector names. A selector that starts with / is the URL of
 * a page or route handler first, else a path; a path names the entries of the
 * file or directory it names, workspace- or app-relative. */
export function select(root: string, entries: Entry[], app: string, selector: string): Entry[] {
  if (selector.startsWith('/')) {
    const url = selector.length > 1 ? selector.replace(/\/+$/, '') : selector;
    const byUrl = entries.filter((e) => e.url === url && /^(page|route)\.[^.]+$/.test(posix.basename(e.path)));
    if (byUrl.length) return byUrl;
  }
  const asPath = namedPaths(root, app, selector);
  return entries.filter((e) => asPath.some((p) => e.path === p || e.path.startsWith(`${p}/`)));
}

/** The files and directories of the workspace a selector names, workspace- or
 * app-relative. */
export function namedPaths(root: string, app: string, selector: string): string[] {
  const clean = posix.normalize(selector.replace(/^\/+/, '').replace(/\/+$/, '') || '.');
  if (clean === '.' || clean.startsWith('../')) return [];
  return [...new Set([clean, app === '.' ? clean : posix.join(app, clean)])].filter((p) => {
    try {
      statSync(join(root, p));
      return true;
    } catch {
      return false;
    }
  });
}

function entry(
  root: string,
  path: string,
  kind: Kind,
  target: string,
  row: string,
  notes: string[],
  url?: string,
  methods?: string[],
): Entry {
  const ported = existsSync(join(root, target)) && !writtenByTemplate(root, target);
  const e: Entry = { path, kind, target, row, ported, notes };
  if (url !== undefined) e.url = url;
  if (methods) e.methods = methods;
  return e;
}

/** The counterpart of a file of the app directory: a route handler goes under
 * src/api/ without its route groups and its leading api segment, which the
 * project mounts with api({ prefix: '/api' }); any other file keeps its path
 * under src/app/. */
export function appTarget(project: string, appDir: string, path: string, route: boolean): string {
  const inner = path.slice(appDir.length + 1);
  if (!route) return posix.join(project, 'src/app', inner);
  const folder = folderWithoutGroups(inner).replace(/^api(\/|$)/, '');
  return posix.join(project, 'src/api', folder, posix.basename(path));
}

/** The counterpart of a file convention of the app directory, from its path
 * alone: a route handler under /api goes under src/api/, one outside it under
 * src/routes/, any other file under src/app/. */
export function conventionTarget(project: string, appDir: string, path: string): string {
  const file = classifyAppFile(appDir, path);
  if (file.convention !== 'route') return appTarget(project, appDir, path, false);
  return underApi(file.url) ? appTarget(project, appDir, path, true) : routesTarget(project, appDir, path);
}

/** The counterpart of a route handler outside /api: the same folder under
 * src/routes/, without its route groups, which main.ts serves with a second
 * api({ scanPath }) without prefix. */
export function routesTarget(project: string, appDir: string, path: string): string {
  const folder = folderWithoutGroups(path.slice(appDir.length + 1));
  return posix.join(project, 'src/routes', folder, posix.basename(path));
}

/** The counterpart of a module that is not a route, page or layout, from its
 * path alone, so that every move that copies it lands on the same file.
 * Inside the app directory it stays beside the routes of its folder: under
 * src/api/ for the api folder, as its route handlers, else under src/app/
 * with its path, as its pages. Outside, it keeps its place under src/, and a
 * file of public/ goes to the project's public/. */
export function moduleTarget(project: string, app: string, appDir: string | null, path: string): string {
  if (!appDir || !path.startsWith(`${appDir}/`)) return srcTarget(project, app, path, usesSrc(app, appDir));
  // the test of a route handler goes beside its counterpart
  const tested = /^(route)\.(test|spec)(\.[^.]+)$/.exec(posix.basename(path));
  if (tested) {
    const route = conventionTarget(project, appDir, posix.join(posix.dirname(path), `${tested[1]}${tested[3]}`));
    return posix.join(posix.dirname(route), posix.basename(path));
  }
  const inner = path.slice(appDir.length + 1);
  const folder = folderWithoutGroups(inner);
  const base = posix.basename(path).replace(/\.[^.]+$/, '');
  const api = folder === 'api' || folder.startsWith('api/');
  // a name the Putnami router reads as a route file of its folder goes
  // under src/lib/, where no router looks, a route group becoming a folder
  if (!(api ? API_ROUTE_NAMES : PAGE_ROUTE_NAMES).has(base)) return appTarget(project, appDir, path, api);
  const plain = inner
    .split('/')
    .map((s) => s.replace(/^\((.+)\)$/, '$1'))
    .join('/');
  return posix.join(project, 'src/lib', plain);
}

/** The file names the API router serves as routes. */
const API_ROUTE_NAMES = new Set(['get', 'post', 'put', 'patch', 'delete', 'ws', 'route', 'routes']);

/** The file names the page router reads in a folder of src/app/. */
const PAGE_ROUTE_NAMES = new Set(['page', 'layout', 'not-found', 'error', 'loader', 'action', 'layout.loader']);

/** The counterpart of a file no entry reaches: that of any module, but in an
 * app that keeps its code at its root, a file at the root, and a folder that
 * holds none of the code the project has under src/, such as a test setup a
 * config names, keep their path. */
export function unreachedTarget(root: string, project: string, app: string, appDir: string | null, file: Unreached) {
  const target = moduleTarget(project, app, appDir, file.path);
  const rel = app === '.' ? file.path : file.path.slice(app.length + 1);
  const first = rel.split('/')[0] as string;
  if (usesSrc(app, appDir) || first === 'src' || (appDir && file.path.startsWith(`${appDir}/`))) return target;
  if (file.kind === 'framework' || file.besideReached || existsSync(join(root, project, 'src', first))) return target;
  return posix.join(project, rel);
}

/** Whether the app keeps its code under src/. */
function usesSrc(app: string, appDir: string | null): boolean {
  return appDir === (app === '.' ? 'src/app' : `${app}/src/app`);
}

/** The root folders of an app that hold no code its routes import by their
 * place: they keep it in the project. */
const PLACED = new Set(['public', 'scripts', 'bin', 'tools', 'prisma', 'docker', 'podman']);

/** The counterpart of a file of the app outside its app directory. In an app
 * that keeps its code under src/, every file keeps its path. In one that
 * keeps it at its root, the code goes under the project's src/, and a folder
 * of PLACED and a file at the root that is a tool's config or no code keep
 * their path. A file outside the app has none: it stays where it is. */
export function srcTarget(project: string, app: string, path: string, src = false): string {
  if (!insideApp(app, path)) throw new Error(`${path} lies outside the app ${app}`);
  const rel = app === '.' ? path : path.slice(app.length + 1);
  const [first = '', ...rest] = rel.split('/');
  const placed = rest.length
    ? PLACED.has(first) || first.startsWith('.')
    : !isSource(rel) || /\.config\.[^.]+$/.test(rel);
  if (src || (placed && first !== 'src')) return posix.join(project, rel);
  return posix.join(project, 'src', rel.replace(/^src\//, ''));
}

function routeMethods(sf: ts.SourceFile): string[] {
  return exportsOf(sf)
    .map((e) => e.name)
    .filter((n) => (HTTP_METHODS as readonly string[]).includes(n));
}

function guidedNotes(sf: ts.SourceFile, publicEnv: Set<string>, declared: Set<string>): string[] {
  const out: string[] = [...loadNotes(sf)];
  const inlined = [
    ...new Set(
      processEnvReads(sf)
        .map((r) => r.name)
        .filter((n) => (n.startsWith('NEXT_PUBLIC_') || publicEnv.has(n)) && !declared.has(n)),
    ),
  ];
  if (inlined.length)
    out.push(
      `reads process.env.${inlined.join(', process.env.')}, which Next.js inlined: declare it under putnami.react.public: mapping.md#client-processenv-and-base-path`,
    );
  for (const imp of imports(sf)) {
    const ref =
      GUIDED_IMPORTS[imp.specifier] ??
      (imp.specifier.startsWith('next-auth/')
        ? 'auth.md'
        : imp.specifier.startsWith('next-intl/')
          ? 'mapping.md#next-intl'
          : undefined);
    if (ref) out.push(`imports ${imp.specifier}: ${ref}`);
  }
  let fetchCache = false;
  walk(sf, (node) => {
    if (
      fetchCache ||
      !ts.isCallExpression(node) ||
      !ts.isIdentifier(node.expression) ||
      node.expression.text !== 'fetch'
    )
      return;
    const init = node.arguments[1];
    if (init && ts.isObjectLiteralExpression(init) && property(init, 'next')) fetchCache = true;
  });
  if (fetchCache) out.push('fetch with next options: mapping.md#fetch-cache');
  return [...new Set(out)];
}

/** Packages whose client reads the environment when it is made, such as
 * DATABASE_URL for a Prisma client. */
const RUNTIME_CLIENTS = new Set([
  '@prisma/client',
  'pg',
  'postgres',
  'mysql2',
  'mysql2/promise',
  '@neondatabase/serverless',
  '@libsql/client',
  '@vercel/postgres',
  'ioredis',
  'redis',
  '@upstash/redis',
]);

/** The rule of a runtime read a module makes when it loads. */
const LOAD_RULE =
  'the build loads the route modules, so read it on first use, behind a function or a getter: services.md#runtime-reads-at-load';

/** The guided steps of the runtime reads a module makes when it loads: a
 * process.env read, and a database or cache client made, which reads its own
 * variables, outside any function or in a function of the module called
 * there. */
function loadNotes(sf: ts.SourceFile): string[] {
  const clients = new Map<string, string>();
  for (const imp of imports(sf))
    if (RUNTIME_CLIENTS.has(imp.specifier) && ts.isImportDeclaration(imp.node)) {
      for (const n of imp.named) clients.set(n.alias, imp.specifier);
      if (imp.defaultName) clients.set(imp.defaultName, imp.specifier);
    }
  const env = new Set<string>();
  const made = new Set<string>();
  // the functions of the module, which a call outside any function runs
  const functions = new Map<string, ts.FunctionLikeDeclaration>();
  for (const stmt of sf.statements) {
    if (ts.isFunctionDeclaration(stmt) && stmt.name) functions.set(stmt.name.text, stmt);
    if (ts.isVariableStatement(stmt))
      for (const d of stmt.declarationList.declarations)
        if (ts.isIdentifier(d.name) && d.initializer && isFunctionExpression(d.initializer))
          functions.set(d.name.text, d.initializer);
  }
  const ran = new Set<ts.Node>();
  const run = (fn: ts.FunctionLikeDeclaration) => {
    if (ran.has(fn) || !fn.body) return;
    ran.add(fn);
    ts.forEachChild(fn, visit);
  };
  const visit = (node: ts.Node): void => {
    if (ts.isFunctionLike(node) || ts.isClassLike(node)) return;
    if (ts.isCallExpression(node)) {
      let callee: ts.Expression = node.expression;
      while (ts.isParenthesizedExpression(callee)) callee = callee.expression;
      const called = ts.isIdentifier(callee) ? functions.get(callee.text) : undefined;
      if (called) run(called);
      else if (isFunctionExpression(callee)) run(callee);
    }
    if ((ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) && isProcessEnv(node.expression)) {
      const name = ts.isPropertyAccessExpression(node)
        ? node.name.text
        : ts.isStringLiteral(node.argumentExpression)
          ? node.argumentExpression.text
          : '*';
      if (name !== 'NODE_ENV' && !name.startsWith('NEXT_PUBLIC_')) env.add(name);
    }
    if ((ts.isNewExpression(node) || ts.isCallExpression(node)) && ts.isIdentifier(node.expression)) {
      const from = clients.get(node.expression.text);
      if (from) made.add(`${node.expression.text} of ${from}`);
    }
    ts.forEachChild(node, visit);
  };
  for (const stmt of sf.statements) if (!ts.isImportDeclaration(stmt)) visit(stmt);
  const out: string[] = [];
  if (env.size) out.push(`reads process.env.${[...env].join(', process.env.')} when it loads: ${LOAD_RULE}`);
  for (const m of made) out.push(`makes a ${m} when it loads, which reads its variables: ${LOAD_RULE}`);
  return out;
}

function isFunctionExpression(node: ts.Node): node is ts.ArrowFunction | ts.FunctionExpression {
  return ts.isArrowFunction(node) || ts.isFunctionExpression(node);
}

/** The fetch directive of each element whose src the page loads. */
const ELEMENT_DIRECTIVES: Record<string, string> = {
  img: 'img-src',
  Image: 'img-src',
  script: 'script-src',
  Script: 'script-src',
  iframe: 'frame-src',
  video: 'media-src',
  audio: 'media-src',
  source: 'media-src',
};

/** Packages that inject what the default page policy refuses. */
const PACKAGE_SOURCES: Record<string, { directive: string; source: string; why: string }> = {
  'next-themes': {
    directive: 'script-src',
    source: "'sha256-<hash of its inline script>'",
    why: 'next-themes injects an inline script: allow it by the hash the refusal prints',
  },
  katex: { directive: 'font-src', source: 'data:', why: 'KaTeX loads its fonts as data: URLs' },
  'react-katex': { directive: 'font-src', source: 'data:', why: 'KaTeX loads its fonts as data: URLs' },
  'rehype-katex': { directive: 'font-src', source: 'data:', why: 'KaTeX loads its fonts as data: URLs' },
};

/** The sources a module needs the page policy to allow: the external hosts
 * of the elements it renders with a literal src, and what the packages it
 * imports inject. */
function cspSources(path: string, sf: ts.SourceFile): CspSource[] {
  if (/\.(test|spec)\.[^.]+$/.test(path)) return [];
  const out: CspSource[] = [];
  for (const imp of imports(sf)) {
    const known = PACKAGE_SOURCES[imp.specifier] ?? PACKAGE_SOURCES[imp.specifier.split('/')[0] as string];
    if (known) out.push({ ...known, path });
  }
  walk(sf, (node) => {
    if (!(ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node))) return;
    const directive = ELEMENT_DIRECTIVES[node.tagName.getText(sf)];
    if (!directive) return;
    for (const attr of node.attributes.properties) {
      if (!ts.isJsxAttribute(attr) || attr.name.getText(sf) !== 'src' || !attr.initializer) continue;
      let value: ts.Node = attr.initializer;
      if (ts.isJsxExpression(value) && value.expression) value = value.expression;
      // a template's head names its host only up to the path that follows it
      const origin =
        ts.isStringLiteral(value) || ts.isNoSubstitutionTemplateLiteral(value)
          ? originOf(value.text, true)
          : ts.isTemplateExpression(value)
            ? originOf(value.head.text, false)
            : null;
      if (origin) out.push({ directive, source: origin, path, why: `a <${node.tagName.getText(sf)}> loads from it` });
    }
  });
  return out;
}

/** The origin of an absolute http(s) URL, or null; a URL that is not
 * `complete` names its origin only when a path, query or fragment follows. */
function originOf(url: string, complete: boolean): string | null {
  const m = (complete ? /^(https?):\/\/([^/?#\s]+)(?:[/?#]|$)/ : /^(https?):\/\/([^/?#\s]+)[/?#]/).exec(url);
  return m ? `${m[1]}://${m[2]}` : null;
}

/** The image hosts of next.config's images: remotePatterns and domains. */
function imageHosts(file: string, images: ts.ObjectLiteralElementLike | undefined): CspSource[] {
  if (!images || !ts.isPropertyAssignment(images) || !ts.isObjectLiteralExpression(images.initializer)) return [];
  const out: CspSource[] = [];
  const why = 'next.config images allowed it';
  const value = literalValue(images.initializer) as { remotePatterns?: unknown; domains?: unknown };
  for (const p of Array.isArray(value.remotePatterns) ? value.remotePatterns : []) {
    const pattern = p as { protocol?: unknown; hostname?: unknown; port?: unknown };
    if (typeof pattern?.hostname !== 'string') continue;
    // a policy matches subdomains with one leading `*.`, where Next.js reads `**.`
    const host = pattern.hostname.replace(/^\*\*?\./, '*.');
    if (host.includes('*', host.startsWith('*.') ? 1 : 0)) continue;
    const protocol = typeof pattern.protocol === 'string' && pattern.protocol ? pattern.protocol : 'https';
    const port = typeof pattern.port === 'string' && pattern.port ? `:${pattern.port}` : '';
    out.push({ directive: 'img-src', source: `${protocol}://${host}${port}`, path: file, why });
  }
  for (const d of Array.isArray(value.domains) ? value.domains : [])
    if (typeof d === 'string') out.push({ directive: 'img-src', source: `https://${d}`, path: file, why });
  return out;
}

function dedupe(sources: CspSource[]): CspSource[] {
  const seen = new Set<string>();
  return sources.filter((s) => {
    const key = `${s.directive} ${s.source}`;
    if (seen.has(key)) return false;
    seen.add(key);
    return true;
  });
}

/** The default page policy of @putnami/web, which the framework gives a
 * nonce in script-src. */
const DEFAULT_POLICY: [string, string[]][] = [
  ['default-src', ["'self'"]],
  ['script-src', ["'self'"]],
  ['style-src', ["'self'", "'unsafe-inline'"]],
  ['img-src', ["'self'", 'data:']],
  ['font-src', ["'self'"]],
  ['connect-src', ["'self'"]],
  ['frame-ancestors', ["'none'"]],
  ['base-uri', ["'self'"]],
  ['form-action', ["'self'"]],
];

/** The headers the HTTP server sends by default, which Next.js did not. */
export const DEFAULT_HEADERS = [
  "`Content-Security-Policy` with `frame-ancestors 'none'`",
  '`X-Frame-Options: DENY`',
  '`Permissions-Policy`',
  '`Strict-Transport-Security`',
  '`Referrer-Policy`',
  '`X-Content-Type-Options: nosniff`',
  '`X-XSS-Protection: 0`',
];

/** The default page policy with the sources the app loads. */
export function suggestedPolicy(sources: CspSource[]): string {
  const policy = new Map(DEFAULT_POLICY.map(([d, s]) => [d, [...s]]));
  for (const s of sources) {
    const list = policy.get(s.directive) ?? ["'self'"];
    if (!list.includes(s.source)) list.push(s.source);
    policy.set(s.directive, list);
  }
  return [...policy].map(([d, s]) => `${d} ${s.join(' ')}`).join('; ');
}

/** The number of app modules a file imports, transitively. */
function pulled(graph: Map<string, Set<string>>, path: string): number {
  const seen = new Set<string>();
  const queue = [...(graph.get(path) ?? [])];
  while (queue.length) {
    const next = queue.pop() as string;
    if (next === path || seen.has(next)) continue;
    seen.add(next);
    queue.push(...(graph.get(next) ?? []));
  }
  return seen.size;
}

/** The runners the plan names, by the package that provides each. */
const TEST_RUNNERS: [string, string][] = [
  ['vitest', 'Vitest'],
  ['jest', 'Jest'],
];

/** The runner of the app's tests: the one its test script names, else the
 * one it depends on. */
function testRunnerOf(root: string, app: string): { testRunner?: { name: string; script?: string } } {
  const pkg = readJSON(join(root, app, 'package.json')) ?? {};
  const scripts = (pkg['scripts'] as Record<string, unknown> | undefined) ?? {};
  const script = typeof scripts['test'] === 'string' ? (scripts['test'] as string) : undefined;
  const deps = {
    ...((pkg['dependencies'] as Record<string, unknown> | undefined) ?? {}),
    ...((pkg['devDependencies'] as Record<string, unknown> | undefined) ?? {}),
  };
  for (const [bin, name] of TEST_RUNNERS)
    if (script && new RegExp(`\\b${bin}\\b`).test(script)) return { testRunner: { name, script } };
  for (const [bin, name] of TEST_RUNNERS) if (bin in deps) return { testRunner: { name } };
  return {};
}

/** The `metadata` and `generateMetadata` exports of a page or layout. */
function metadataNotes(sf: ts.SourceFile): string[] {
  return exportsOf(sf)
    .filter((e) => e.name === 'metadata' || e.name === 'generateMetadata')
    .map((e) => `exports ${e.name}: render <Title> and <Meta> of @putnami/web: pages.md#layouts`);
}

/** The top-level keys of the object a Next.js config exports, through
 * `export default` or `module.exports`: the variable it names, the first
 * argument of a plugin call that wraps it, the object a config function
 * returns, and an object spread into it, such as a key set only under a
 * condition. */
export function configKeys(sf: ts.SourceFile): string[] {
  return [...configProperties(sf).keys()];
}

/** The top-level properties of the config a Next.js config exports, by key,
 * found as configKeys finds them. */
export function configProperties(sf: ts.SourceFile): Map<string, ts.ObjectLiteralElementLike> {
  const keys = new Map<string, ts.ObjectLiteralElementLike>();
  const variables = new Map<string, ts.Expression>();
  for (const stmt of sf.statements) {
    if (!ts.isVariableStatement(stmt)) continue;
    for (const d of stmt.declarationList.declarations)
      if (ts.isIdentifier(d.name) && d.initializer) variables.set(d.name.text, d.initializer);
  }
  const seen = new Set<ts.Node>();
  const returned = (body: ts.Node) => {
    for (const stmt of ts.isBlock(body) ? body.statements : [])
      if (ts.isVariableStatement(stmt))
        for (const d of stmt.declarationList.declarations)
          if (ts.isIdentifier(d.name) && d.initializer && !variables.has(d.name.text))
            variables.set(d.name.text, d.initializer);
    const visit = (node: ts.Node) => {
      if (ts.isReturnStatement(node)) collect(node.expression);
      else if (!ts.isFunctionLike(node)) ts.forEachChild(node, visit);
    };
    ts.forEachChild(body, visit);
  };
  const collect = (node: ts.Expression | undefined): void => {
    if (!node || seen.has(node)) return;
    seen.add(node);
    if (ts.isParenthesizedExpression(node) || ts.isAsExpression(node) || ts.isSatisfiesExpression(node))
      collect(node.expression);
    else if (ts.isAwaitExpression(node)) collect(node.expression);
    else if (ts.isIdentifier(node)) collect(variables.get(node.text));
    else if (ts.isCallExpression(node)) collect(node.arguments[0]);
    else if (ts.isConditionalExpression(node)) {
      collect(node.whenTrue);
      collect(node.whenFalse);
    } else if (ts.isArrowFunction(node) || ts.isFunctionExpression(node)) {
      if (ts.isBlock(node.body)) returned(node.body);
      else collect(node.body);
    } else if (ts.isObjectLiteralExpression(node)) {
      for (const p of node.properties) {
        if (ts.isSpreadAssignment(p)) collect(p.expression);
        else if (p.name && (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name)) && !keys.has(p.name.text))
          keys.set(p.name.text, p);
      }
    }
  };
  for (const stmt of sf.statements) {
    if (ts.isExportAssignment(stmt)) collect(stmt.expression);
    else if (
      ts.isFunctionDeclaration(stmt) &&
      stmt.body &&
      hasModifier(stmt, ts.SyntaxKind.ExportKeyword) &&
      hasModifier(stmt, ts.SyntaxKind.DefaultKeyword)
    )
      returned(stmt.body);
    else if (
      ts.isExpressionStatement(stmt) &&
      ts.isBinaryExpression(stmt.expression) &&
      stmt.expression.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      stmt.expression.left.getText(sf) === 'module.exports'
    )
      collect(stmt.expression.right);
  }
  return keys;
}

/** The app directory, app-relative, while a route or a page is left in it. */
function appFolder(plan: Plan): string | null {
  const left = plan.entries.find((e) => (e.kind === 'route' || e.kind === 'page') && !e.ported);
  return left
    ? (/^(src\/)?app(?=\/)/.exec(plan.app === '.' ? left.path : left.path.slice(plan.app.length + 1))?.[0] ?? null)
    : null;
}

/** The plan as Markdown: the entries in order, then what has no counterpart. */
export function renderPlan(plan: Plan): string {
  const lines = [`# Migration plan of ${plan.app}`, '', `Counterparts in ${plan.project}.`, ''];
  if (plan.done)
    lines.push(
      'No page, route handler or Pages Router source is left on Next.js: delete the Next.js files and remove @putnami/next.',
      '',
    );
  lines.push('## No counterpart', '');
  if (plan.noCounterpart.length === 0) lines.push('Nothing.');
  for (const g of plan.noCounterpart) lines.push(`- ${g.construct}: \`${g.path}\``);
  if (plan.nextConfig.length) {
    lines.push('', '## next.config', '');
    for (const c of plan.nextConfig) lines.push(`- \`${c.key}\` of \`${c.path}\`: ${c.rule}`);
  }
  lines.push(
    '',
    '## Entries, in the order to port them',
    '',
    'A route handler or a page moves: it leaves the Next.js app, with the files beside it that nothing left in the app imports. Every other entry is copied, since the routes left on Next.js still use it, and its Next.js copy is deleted in the Finish step. Ported: its counterpart exists, or `putnami next plan --ported` recorded it as ported by hand.',
    '',
    '| Kind | File | URL | Putnami | Rule | Modules | Ported |',
    '|---|---|---|---|---|---|---|',
  );
  for (const e of plan.entries) {
    const url = e.url ? `${e.url}${e.methods?.length ? ` (${e.methods.join(', ')})` : ''}` : '';
    const ported = e.byHand ? 'by hand' : e.ported ? 'yes' : 'no';
    lines.push(`| ${e.kind} | \`${e.path}\` | ${url} | \`${e.target}\` | ${e.row} | ${e.modules ?? 0} | ${ported} |`);
  }
  const heaviest = plan.entries
    .filter((e) => e.kind !== 'shared' && !e.ported)
    .reduce<Entry | undefined>((a, e) => ((e.modules ?? 0) > (a?.modules ?? 0) ? e : a), undefined);
  if (heaviest?.modules)
    lines.push(
      '',
      `Modules: the app modules an entry imports, transitively, which its migration copies. \`${heaviest.path}\` pulls the most, ${heaviest.modules}: migrated first, it copies most of the app at once.`,
    );
  const inner = appFolder(plan);
  if (inner)
    lines.push(
      '',
      `One command moves them all: \`putnami next migrate ${inner} --to ${plan.project}\`, or \`route\` or \`page\` in place of the folder for the entries of that kind.`,
    );
  if (plan.csp.length) {
    lines.push(
      '',
      '## Content security policy',
      '',
      'The default page policy refuses what the app loads from these sources: services.md#content-security-policy',
      '',
    );
    for (const c of plan.csp) lines.push(`- \`${c.directive} ${c.source}\`: ${c.why}, in \`${c.path}\``);
    lines.push(
      '',
      'A suggested policy, for `react({ securityHeaders: { contentSecurityPolicy } })` in `main.ts`:',
      '',
      '```',
      suggestedPolicy(plan.csp),
      '```',
    );
  }
  lines.push(
    '',
    '## Security headers',
    '',
    `Putnami sends headers on every answer that Next.js did not: ${DEFAULT_HEADERS.join(', ')}. For an app others frame, or that had headers of its own, set them with \`http().useSecurityHeaders({ … })\` in \`main.ts\`: services.md#security-headers`,
    '',
    '## Requests Putnami refuses',
    '',
    'The HTTP server applies two defaults Next.js did not have, set in `main.ts`: services.md#requests-putnami-refuses',
    '',
    '- The origin guard refuses a `POST`, `PUT`, `PATCH` or `DELETE` a browser sends from another origin, such as that of a tracker or a widget on other sites: `http({ originGuard: { trustedOrigins: [ … ] } })`, or `false` for an API that reads no cookie.',
    '- A request body over 1 MiB answers 413: `http({ maxBodySizeBytes })`, or `endpoint().maxBodySize(bytes)` on the one that takes uploads.',
  );
  if (plan.buildSteps.length)
    lines.push(
      '',
      '## Before the build',
      '',
      `The app's \`build\` script runs ${plan.buildSteps.map((s) => `\`${s}\``).join(', ')} beside \`next build\`: run each before \`putnami build\`: services.md#steps-before-the-build`,
    );
  if (plan.testRunner)
    lines.push(
      '',
      '## Tests',
      '',
      `The app's tests run with ${plan.testRunner.name}${plan.testRunner.script ? ` (\`${plan.testRunner.script}\`)` : ''}. \`putnami test\` runs the runner the project's \`test\` script names: give \`${plan.project}/package.json\` the same script and move its config. A module's tests move with it: tooling.md#the-projects-own-tests`,
    );
  const noted = plan.entries.filter((e) => e.notes.length);
  if (noted.length) {
    lines.push('', '## Guided steps', '');
    for (const e of noted) lines.push(`- \`${e.path}\`: ${e.notes.join('; ')}`);
  }
  if (plan.unreached.length) {
    lines.push(
      '',
      '## Files no entry reaches',
      '',
      'No route, page or entry imports them. Once the routes and pages have moved, `putnami next migrate --rest` carries them, and names each file it leaves.',
    );
    for (const kind of Object.keys(UNREACHED_KINDS) as UnreachedKind[]) {
      const paths = plan.unreached.filter((u) => u.kind === kind).map((u) => u.path);
      if (paths.length === 0) continue;
      lines.push('', `### ${kind}: ${UNREACHED_KINDS[kind]}`, '');
      if (kind === 'public') {
        const folder = plan.app === '.' ? 'public' : `${plan.app}/public`;
        lines.push(`- \`${folder}/\`: ${paths.length} file(s)`);
      } else for (const p of paths) lines.push(`- \`${p}\``);
    }
  }
  return `${lines.join('\n')}\n`;
}
