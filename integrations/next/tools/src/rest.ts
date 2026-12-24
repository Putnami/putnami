// The files of the app no entry reaches, which migrate --rest carries: each
// with its counterpart, or, for one it does not carry, why.
import { spawnSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { imports, parse } from './core/ast';
import { appDirOf, isSource, NEXT_CONFIGS, walkFiles } from './core/files';
import { folderWithoutGroups } from './core/routes';
import { type Entry, GUIDED_IMPORTS, HANDLED, type Kind, type Plan, UNREACHED_KINDS, unreachedTarget } from './plan';

/** A file of the app migrate does not carry, and why. */
export type Left = { path: string; why: string };

/** How the output names an entry still on Next.js. */
const KIND_NAMES: Record<Kind, string> = {
  shared: 'module',
  auth: 'module of the authentication',
  middleware: 'middleware',
  route: 'route handler',
  action: 'module of server actions',
  layout: 'layout',
  page: 'page',
};

/** Files the project has no use for, by name or by folder, and why. */
const HOST_FILES: [RegExp, string][] = [
  [/^postcss\.config\./, 'the client build runs Tailwind itself and no other PostCSS plugin: tooling.md#styling'],
  [/^(vercel\.json|\.vercelignore|netlify\.toml)$/, 'a setting of the host that ran Next.js: drop it with the host'],
  [/^(README|LICENSE|CHANGELOG)(\.|$)/i, 'a document: keep what still holds of it'],
  [
    /^\.env(\.|rc$|$)/,
    'values of an environment, a secret maybe: give them to the project by hand: conf/.env.yaml holds what is no secret',
  ],
  [/^\.(npmrc|yarnrc(\.yml)?|netrc)$/, 'a setting of the package manager, a token maybe: the workspace root holds it'],
];

/** Folders that work from the root of the repository alone. */
const ROOT_FOLDERS = new Set(['.github', '.gitlab', '.circleci', '.husky', '.changeset', '.vscode', '.idea']);

/** The files left in the app once its routes and pages are ported, but those
 * git ignores: what migrate --rest carries, and what it leaves. */
export function restOf(
  root: string,
  plan: Plan,
  blocked: ReadonlyMap<string, string>,
): { carry: Entry[]; left: Left[] } {
  const { app, project } = plan;
  const appDir = appDirOf(root, app);
  const rel = (path: string) => (app === '.' ? path : path.slice(app.length + 1));
  const known = new Set(plan.entries.map((e) => e.path));
  const unreached = new Map(plan.unreached.map((u) => [u.path, u]));
  // the plan leaves out hidden files, documents and the variants of tsconfig
  const others = walkFiles(root, app, true).filter((path) => {
    const inner = rel(path);
    const name = posix.basename(path);
    const hidden = inner.split('/').some((s) => s.startsWith('.'));
    const root_ = !inner.includes('/');
    if (root_ && (HANDLED.has(name) || NEXT_CONFIGS.includes(name))) return false;
    return (
      !known.has(path) &&
      (hidden || /^(README|LICENSE|CHANGELOG)(\.|$)/i.test(name) || (root_ && /^tsconfig\..*json$/.test(name)))
    );
  });
  const tracked = notIgnored(root, app);
  const carry: Entry[] = [];
  const left: Left[] = [];
  // what is still on Next.js: a module goes with the rest, a route, a page or
  // another entry is ported by its own command
  for (const e of plan.entries) {
    if (e.ported) continue;
    if (e.kind === 'shared' && !blocked.has(e.path)) carry.push(e);
    else
      left.push({
        path: e.path,
        why:
          blocked.get(e.path) ??
          `a ${KIND_NAMES[e.kind]} still on Next.js: port it with putnami next migrate ${quoted(rel(e.path))}`,
      });
  }
  for (const gap of plan.noCounterpart)
    if (
      !known.has(gap.path) &&
      !unreached.has(gap.path) &&
      !left.some((l) => l.path === gap.path) &&
      !gap.construct.startsWith('next.config ')
    )
      left.push({ path: gap.path, why: `${gap.construct}, which has no counterpart: port it by hand: mapping.md` });
  const targets = new Map(carry.map((e) => [e.target, e.path]));
  // a file of public/ keeps its URL before a metadata file of the app takes it
  const order = (path: string) => (unreached.get(path)?.kind === 'metadata' ? 1 : 0);
  for (const path of [...new Set([...unreached.keys(), ...others])].sort(
    (a, b) => order(a) - order(b) || (a < b ? -1 : 1),
  )) {
    if (path.startsWith(`${project}/`) || (tracked && !tracked.has(path))) continue;
    const name = posix.basename(path);
    const kind = unreached.get(path)?.kind;
    const why =
      blocked.get(path) ??
      (ROOT_FOLDERS.has(rel(path).split('/')[0] as string)
        ? 'it works from the root of the repository alone: move there what the project needs'
        : undefined) ??
      augments(root, path) ??
      HOST_FILES.find(([pattern]) => pattern.test(name))?.[1] ??
      (isSource(path) && readsForNextIntl(root, path)
        ? 'the plugin of next-intl read it: give its locale and its messages to <IntlProvider>: mapping.md#next-intl'
        : undefined);
    if (why) {
      left.push({ path, why });
      continue;
    }
    const metadata = kind === 'metadata' && appDir !== null && !isSource(path);
    const target = metadata
      ? posix.join(project, 'public', folderWithoutGroups(path.slice((appDir as string).length + 1)), name)
      : unreachedTarget(root, project, app, appDir, unreached.get(path) ?? { path, kind: 'other' });
    const taken = targets.get(target);
    if (taken) {
      left.push({ path, why: `its counterpart ${target} is that of ${taken} too: choose one` });
      continue;
    }
    targets.set(target, path);
    carry.push({
      path,
      kind: 'shared',
      target,
      row: 'services.md#files-no-route-reaches',
      ported: false,
      notes: metadata || kind === 'framework' ? [UNREACHED_KINDS[kind as 'metadata' | 'framework']] : [],
    });
  }
  left.sort((a, b) => (a.path < b.path ? -1 : 1));
  return { carry, left };
}

/** A path as a shell reads it whole. */
function quoted(path: string): string {
  return /^[\w./-]+$/.test(path) ? path : `'${path}'`;
}

/** The files of the app git tracks or would track, or null outside a
 * repository. */
function notIgnored(root: string, app: string): Set<string> | null {
  const git = spawnSync('git', ['ls-files', '-z', '--cached', '--others', '--exclude-standard', '--', app], {
    cwd: root,
    encoding: 'utf8',
    maxBuffer: 1 << 28,
  });
  return git.status === 0 ? new Set(git.stdout.split('\0').filter(Boolean)) : null;
}

/** Why a declaration file is not copied: it adds to the types of a package a
 * guided step replaces, which the project does not install. */
export function augments(root: string, path: string): string | undefined {
  if (!path.endsWith('.d.ts')) return undefined;
  const text = readFileSync(join(root, path), 'utf8');
  for (const [, name = ''] of text.matchAll(/(?:from|import|module)\s*\(?\s*['"]([^'"]+)['"]/g)) {
    const guide =
      name === 'next' || name.startsWith('next/')
        ? 'mapping.md'
        : GUIDED_IMPORTS[name.startsWith('next-auth/') ? 'next-auth' : name];
    if (guide && name !== 'next-intl')
      return `it declares types over ${name}, which the project does not install: ${guide}`;
  }
  return undefined;
}

/** The steps left in what --rest copied: a path written from the root of the
 * app, in a config, a script or a command, to a file that lies under the
 * project's src/. */
export function movedPaths(
  root: string,
  app: string,
  project: string,
  moves: readonly { from: string; to: string }[],
  scripts: Readonly<Record<string, string>>,
): string[] {
  const moved = new Set(moves.map((m) => m.to));
  const inProject = (path: string) =>
    existsSync(join(root, project, path)) || [...moved].some((to) => `${to}/`.startsWith(`${project}/${path}/`));
  const named = (words: Iterable<string>) => {
    const out = new Set<string>();
    for (const word of words) {
      const path = posix.normalize(word).replace(/\/(\*.*)?$/, '');
      if (!/^\w/.test(path) || !existsSync(join(root, app, path)) || inProject(path)) continue;
      if (inProject(`src/${path}`)) out.add(path);
    }
    return [...out];
  };
  const step = (where: string, paths: string[]) =>
    `${where}: names ${paths.join(', ')}, under src/ in the project: edit the path${paths.length > 1 ? 's' : ''}`;
  const out: string[] = [];
  for (const { from, to } of moves) {
    // carryLintConfig rewrites the paths of this one
    if (/^biome\.jsonc?$/.test(posix.basename(from))) continue;
    if (!isSource(from) && !/\.(json|ya?ml|toml)$/.test(from)) continue;
    const text = readFileSync(join(root, from), 'utf8');
    if (text.length > 1 << 18) continue;
    // an import is rewritten with the move
    const specifiers = isSource(from) ? new Set(imports(parse(from, text)).map((i) => i.specifier)) : new Set<string>();
    const words = [...text.matchAll(/(["'`])([\w.@[\]()/*-]+\/[\w.@[\]()/*-]+)\1/g)].map((m) => m[2] as string);
    const paths = named(words.filter((w) => !specifiers.has(w)));
    if (paths.length) out.push(step(to, paths));
  }
  for (const [name, command] of Object.entries(scripts)) {
    const paths = named(command.split(/[\s"'=]+/).filter((w) => w.includes('/')));
    if (paths.length) out.push(step(`${project}/package.json: the ${name} script`, paths));
  }
  return out;
}

/** Whether a module holds the request configuration of next-intl. */
function readsForNextIntl(root: string, path: string): boolean {
  const text = readFileSync(join(root, path), 'utf8');
  return (
    text.includes('getRequestConfig') && imports(parse(path, text)).some((i) => i.specifier === 'next-intl/server')
  );
}
