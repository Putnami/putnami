// putnami next plan: reads a Next.js app and answers each route and file with
// its Putnami counterpart, the order to move them in, and what has no
// counterpart. The rows name the sections of the migrate-from-next skill's
// mapping.md reference.
import { existsSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { directives, exportsOf, hasModifier, imports, parse, processEnvReads, property, ts, walk } from './core/ast';
import {
  aliasesOf,
  appDirOf,
  insideApp,
  isSource,
  NEXT_CONFIGS,
  pagesDirOf,
  resolveImport,
  walkFiles,
} from './core/files';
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
  /** What the file uses that needs a guided step. */
  notes: string[];
};

export type Gap = { path: string; construct: string };

export type Plan = {
  app: string;
  project: string;
  entries: Entry[];
  noCounterpart: Gap[];
  /** No page, route handler, Pages Router source or generated metadata route
   * is left in the Next.js app. */
  done: boolean;
};

/** Packages whose import is a guided step, with the reference that ports it. */
const GUIDED_IMPORTS: Record<string, string> = {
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

/** next.config keys with no counterpart. */
const NO_COUNTERPART_CONFIG = ['rewrites', 'redirects', 'headers', 'i18n', 'images', 'reactCompiler'];

/** Builds the plan of the app at the workspace-relative app directory, whose
 * counterparts go in the project at the workspace-relative project directory. */
export function buildPlan(root: string, app: string, project: string): Plan {
  const appDir = appDirOf(root, app);
  const aliases = aliasesOf(root, app);
  const entries: Entry[] = [];
  const noCounterpart: Gap[] = [];
  const files = walkFiles(root, app).filter((f) => !f.startsWith(`${project}/`) || project === app);
  const pagesDir = pagesDirOf(root, app);
  if (pagesDir) noCounterpart.push({ path: pagesDir, construct: 'the Pages Router' });
  // a generated sitemap, robots or manifest is a URL the app still serves
  let generatedLeft = false;
  const shared = new Set<string>();
  for (const path of files) {
    if (!isSource(path)) continue;
    const inApp = appDir !== null && path.startsWith(`${appDir}/`);
    const text = readFileSync(join(root, path), 'utf8');
    const sf = parse(path, text);
    const notes = guidedNotes(sf);
    // a module of the app its code imports, resolved through relative paths
    // and the tsconfig aliases, is a shared module to copy with what imports
    // it; a module outside the app stays where it is
    for (const imp of imports(sf)) {
      const resolved = resolveImport(root, app, aliases, path, imp.specifier);
      if (resolved && insideApp(app, resolved) && !resolved.startsWith(`${project}/`)) shared.add(resolved);
      const gap = NO_COUNTERPART_IMPORTS[imp.specifier];
      if (gap && !noCounterpart.some((g) => g.path === path && g.construct === gap))
        noCounterpart.push({ path, construct: gap });
    }
    const base = posix.basename(path).replace(/\.[^.]+$/, '');
    if (inApp && appDir) {
      const file = classifyAppFile(appDir, path);
      if (file.parallelSlots.length)
        noCounterpart.push({ path, construct: `the parallel route slot ${file.parallelSlots.join(', ')}` });
      if (file.intercepting) noCounterpart.push({ path, construct: 'an intercepting route' });
      if (file.convention === 'template' || file.convention === 'default')
        noCounterpart.push({ path, construct: `${file.convention}.tsx` });
      if (file.convention === 'metadata' && ['sitemap', 'robots', 'manifest'].includes(file.metadataName ?? '')) {
        noCounterpart.push({ path, construct: `a generated ${file.metadataName}` });
        generatedLeft = true;
        continue;
      }
      if (file.convention === 'route') {
        // The API router has no catch-all segment: such a handler stays a
        // decision, though it is still listed to move.
        if (file.catchAll) noCounterpart.push({ path, construct: 'a catch-all route handler' });
        entries.push(
          entry(
            root,
            path,
            'route',
            appTarget(project, appDir, path, true),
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
      entries.push(entry(root, path, 'auth', moduleTarget(project, app, appDir, path), 'auth.md', notes));
    }
  }
  for (const path of [...shared].sort()) {
    if (entries.some((e) => e.path === path) || !isSource(path)) continue;
    if (appDir && path.startsWith(`${appDir}/`) && classifyAppFile(appDir, path).convention !== 'other') continue;
    const sf = parse(path, readFileSync(join(root, path), 'utf8'));
    const notes = guidedNotes(sf);
    if (directives(sf).includes('use client') && processEnvReads(sf).some((r) => r.name !== 'NODE_ENV')) {
      notes.push('reads process.env in client code: mapping.md#client-processenv-and-base-path');
    }
    entries.push(entry(root, path, 'shared', moduleTarget(project, app, appDir, path), 'mapping.md', notes));
  }
  for (const config of NEXT_CONFIGS) {
    const file = app === '.' ? config : `${app}/${config}`;
    if (!existsSync(join(root, file))) continue;
    for (const key of configKeys(parse(file, readFileSync(join(root, file), 'utf8')))) {
      if (NO_COUNTERPART_CONFIG.includes(key)) noCounterpart.push({ path: file, construct: `next.config ${key}` });
    }
  }
  noCounterpart.push(...routesOutsideApi(entries));
  entries.sort((a, b) => KINDS.indexOf(a.kind) - KINDS.indexOf(b.kind) || a.path.localeCompare(b.path));
  const pagesLeft = pagesDir !== null && walkFiles(root, pagesDir).some(isSource);
  const done =
    !pagesLeft &&
    !generatedLeft &&
    !entries.some((e) => (e.kind === 'route' || e.kind === 'page') && existsSync(join(root, e.path)));
  return { app, project, entries, noCounterpart, done };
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
  const e: Entry = { path, kind, target, row, ported: existsSync(join(root, target)), notes };
  if (url !== undefined) e.url = url;
  if (methods) e.methods = methods;
  return e;
}

/** The route handlers outside /api of an app that has route handlers under
 * /api too: the project mounts src/api with api({ prefix: '/api' }), which
 * would serve them under /api, and one may map to the counterpart of another. */
function routesOutsideApi(entries: Entry[]): Gap[] {
  const routes = entries.filter((e) => e.kind === 'route');
  const underApi = (e: Entry) => e.url === '/api' || (e.url ?? '').startsWith('/api/');
  if (!routes.some(underApi)) return [];
  return routes
    .filter((e) => !underApi(e))
    .map((e) => {
      const twin = routes.find((o) => o !== e && o.target === e.target);
      return {
        path: e.path,
        construct: twin
          ? `a route handler outside /api whose counterpart ${e.target} is that of ${twin.path} too`
          : `a route handler outside /api, beside route handlers under it: api({ prefix: '/api' }) would serve its counterpart ${e.target} under /api`,
      };
    });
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

/** The counterpart of a module that is not a route, page or layout. Inside the
 * app directory it goes under src/lib/, where the router does not see it, a
 * route group becoming a plain folder; outside, it keeps its place under src/. */
export function moduleTarget(project: string, app: string, appDir: string | null, path: string): string {
  if (!appDir || !path.startsWith(`${appDir}/`)) return srcTarget(project, app, path);
  const inner = path
    .slice(appDir.length + 1)
    .split('/')
    .map((s) => s.replace(/^\((.+)\)$/, '$1'))
    .join('/');
  return posix.join(project, 'src/lib', inner);
}

/** The counterpart of a file of the app outside its app directory: the same
 * path under the project's src/, without the app's own src/ segment. A file
 * outside the app has none: it stays where it is. */
export function srcTarget(project: string, app: string, path: string): string {
  if (!insideApp(app, path)) throw new Error(`${path} lies outside the app ${app}`);
  const rel = app === '.' ? path : path.slice(app.length + 1);
  return posix.join(project, 'src', rel.replace(/^src\//, ''));
}

function routeMethods(sf: ts.SourceFile): string[] {
  return exportsOf(sf)
    .map((e) => e.name)
    .filter((n) => (HTTP_METHODS as readonly string[]).includes(n));
}

function guidedNotes(sf: ts.SourceFile): string[] {
  const out: string[] = [];
  for (const imp of imports(sf)) {
    const ref = GUIDED_IMPORTS[imp.specifier] ?? (imp.specifier.startsWith('next-auth/') ? 'auth.md' : undefined);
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
  const keys = new Set<string>();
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
        else if (p.name && (ts.isIdentifier(p.name) || ts.isStringLiteral(p.name))) keys.add(p.name.text);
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
  return [...keys];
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
  lines.push(
    '',
    '## Entries, in the order to port them',
    '',
    'A route handler or a page moves: it leaves the Next.js app. Every other entry is copied, since the routes left on Next.js still use it, and its Next.js copy is deleted in the Finish step. Ported: its counterpart exists.',
    '',
    '| Kind | File | URL | Putnami | Rule | Ported |',
    '|---|---|---|---|---|---|',
  );
  for (const e of plan.entries) {
    const url = e.url ? `${e.url}${e.methods?.length ? ` (${e.methods.join(', ')})` : ''}` : '';
    lines.push(`| ${e.kind} | \`${e.path}\` | ${url} | \`${e.target}\` | ${e.row} | ${e.ported ? 'yes' : 'no'} |`);
  }
  const noted = plan.entries.filter((e) => e.notes.length);
  if (noted.length) {
    lines.push('', '## Guided steps', '');
    for (const e of noted) lines.push(`- \`${e.path}\`: ${e.notes.join('; ')}`);
  }
  return `${lines.join('\n')}\n`;
}
