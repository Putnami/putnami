// putnami next migrate: moves one route handler or page of a Next.js app into
// the Putnami project, or copies any other entry, copies the app modules they
// import that the project lacks, rewrites the imports the move breaks,
// relative and through the app's alias, runs the codemods on what it wrote,
// and lists what it changed and what is left by hand. Without apply it writes
// nothing and prints the diff.
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { builtinModules } from 'node:module';
import { dirname, join, posix } from 'node:path';
import { directives, imports, parse, ts } from './core/ast';
import { Editor, unifiedDiff } from './core/edits';
import {
  aliasesOf,
  appDirOf,
  importCandidates,
  insideApp,
  isSource,
  readJSON,
  resolveImport,
  walkFiles,
} from './core/files';
import { requireResponsePassthrough } from './core/framework';
import { classifyAppFile, HTTP_METHODS } from './core/routes';
import { CODEMODS } from './codemods';
import { CodemodContext } from './codemods/context';
import { analyze, conventionTarget, type Entry, GUIDED_IMPORTS, moduleTarget, select } from './plan';

export type Move = { from: string; to: string; copy: boolean };

/** A package the moved code imports, added to the project's package.json. */
export type Dependency = { name: string; version: string; dev: boolean };

export type MigrateResult = {
  /** The entries the selector named. */
  selected: string[];
  moves: Move[];
  dependencies: Dependency[];
  /** Each project file written, with its content before (null for a new
   * file) and after. */
  changes: { path: string; before: string | null; after: string }[];
  notes: string[];
};

export type MigrateOptions = { apply: boolean; codemods?: string[] };

/** Packages whose import a guided step replaces, which migrate never adds. */
const NEVER_ADDED = new Set(['next', 'next-auth', 'server-only', ...Object.keys(GUIDED_IMPORTS).map(packageOf)]);

/** Migrates the entries the selector names: a file of the app, workspace- or
 * app-relative, a directory of it, or the URL path of a page or route
 * handler. A route handler or a page moves, with the files beside it that no
 * file left in the app imports; any other entry is copied, since the routes
 * left on Next.js still use it. */
export function migrate(
  root: string,
  app: string,
  project: string,
  selector: string,
  options: MigrateOptions,
): MigrateResult {
  const { plan, graph, blocked } = analyze(root, app, project);
  const appDir = appDirOf(root, app);
  // a file no entry reaches, code, a test or a file of public/, is copied
  // when named
  const carriable = plan.unreached
    .filter((u) => u.kind === 'source' || u.kind === 'test' || u.kind === 'public')
    .map(
      (u): Entry => ({
        path: u.path,
        kind: 'shared',
        target: moduleTarget(project, app, appDir, u.path),
        row: 'services.md#files-no-route-reaches',
        ported: false,
        notes: [],
      }),
    );
  const selected = select(root, [...plan.entries, ...carriable], app, selector);
  if (selected.length === 0) {
    throw new Error(`${selector} names no route or file of ${app}: run putnami next plan to list them`);
  }
  const unknown = (options.codemods ?? []).filter((n) => !CODEMODS.some((c) => c.name === n));
  if (unknown.length)
    throw new Error(`unknown codemod(s) ${unknown.join(', ')}: ${CODEMODS.map((c) => c.name).join(', ')}`);
  const aliases = aliasesOf(root, app);
  const targets = new Map<string, string>([...plan.entries, ...carriable].map((e) => [e.path, e.target]));
  const convention = (path: string) =>
    appDir !== null && path.startsWith(`${appDir}/`) && classifyAppFile(appDir, path).convention !== 'other';
  const targetOf = (path: string) =>
    targets.get(path) ??
    (appDir && convention(path) ? conventionTarget(project, appDir, path) : moduleTarget(project, app, appDir, path));
  const inProject = (path: string) => path.startsWith(`${project}/`);
  // An import names the file it resolves to, or, when that file left the app
  // in an earlier move, the file whose counterpart is in the project.
  const resolve = (from: string, specifier: string): string | null =>
    resolveImport(root, app, aliases, from, specifier) ??
    importCandidates(app, aliases, from, specifier).find(
      (c) => insideApp(app, c) && !inProject(c) && existsSync(join(root, targetOf(c))),
    ) ??
    null;

  // The importers of each app file, from the import graph.
  const importers = new Map<string, Set<string>>();
  for (const [from, tos] of graph) for (const to of tos) importers.set(to, (importers.get(to) ?? new Set()).add(from));

  // The selected route handlers and pages move. The other files of their
  // folders move with them when no file left in the app imports them, and are
  // copied otherwise.
  const moving = new Set(selected.filter((e) => e.kind === 'route' || e.kind === 'page').map((e) => e.path));
  const siblings = new Set<string>();
  for (const path of moving)
    for (const name of readdirSync(join(root, posix.dirname(path)))) {
      const file = posix.join(posix.dirname(path), name);
      if (name.startsWith('.') || !statSync(join(root, file)).isFile() || convention(file) || moving.has(file))
        continue;
      siblings.add(file);
    }
  const carried = new Set(siblings);
  for (let changed = true; changed; ) {
    changed = false;
    for (const s of carried)
      if ([...(importers.get(s) ?? [])].some((i) => !moving.has(i) && !carried.has(i))) {
        carried.delete(s);
        changed = true;
      }
  }

  // The selected entries, the files carried with them, and the app modules
  // they import, transitively, are copied when the project lacks them, since
  // the routes left on Next.js may still import them. A module outside the
  // app stays where it is.
  const moves: Move[] = [];
  const notes: string[] = [];
  const queue = [...selected.map((e) => e.path), ...[...siblings].sort()];
  const seen = new Set<string>();
  while (queue.length) {
    const path = queue.shift() as string;
    if (seen.has(path)) continue;
    seen.add(path);
    const why = blocked.get(path);
    if (why) throw new Error(`refusing to carry ${path}: ${why}`);
    const entry = selected.find((e) => e.path === path);
    const copy = !(moving.has(path) || carried.has(path));
    const to = targetOf(path);
    if (existsSync(join(root, to))) {
      if (entry) notes.push(existsNote(root, appDir, path, to));
      continue;
    }
    moves.push({ from: path, to, copy });
    if (entry && copy)
      notes.push(`${path}: copied, since the routes left on Next.js use it; the Finish step deletes it from the app`);
    if (!isSource(path)) continue;
    const sf = parse(path, readFileSync(join(root, path), 'utf8'));
    if (directives(sf).includes('use server'))
      notes.push(`${to}: a "use server" module: port its functions as endpoints (mapping.md#server-actions)`);
    for (const imp of imports(sf)) {
      const resolved = resolve(path, imp.specifier);
      if (!resolved || seen.has(resolved)) continue;
      if (!insideApp(app, resolved) || inProject(resolved)) {
        notes.push(
          `${to}: imports ${imp.specifier}, outside the app, which stays where it is: the import names it from the project; depend on its package when it has one (tooling.md)`,
        );
        continue;
      }
      if (convention(resolved)) continue;
      queue.push(resolved);
    }
  }

  // An import names the new place of its target when the target moves in this
  // run or a copy of it is in the project already, else its old place.
  const moved = new Map(moves.map((m) => [m.from, m.to]));
  const placeOf = (path: string) => {
    const known = moved.get(path);
    if (known) return known;
    if (!insideApp(app, path) || inProject(path)) return path;
    const to = targetOf(path);
    return existsSync(join(root, to)) ? to : path;
  };
  const files = moves.map((m) => m.to);
  const ctx = new CodemodContext(root, project, files, new Set(plan.publicEnv));
  for (const m of moves) {
    const text = readFileSync(join(root, m.from), 'utf8');
    ctx.pending.set(
      m.to,
      isSource(m.from)
        ? rewriteImports(m.from, m.to, text, resolve, placeOf, aliasPlace(project, aliases), (n) => notes.push(n))
        : text,
    );
  }
  const selectedCodemods = options.codemods?.length
    ? CODEMODS.filter((c) => options.codemods?.includes(c.name))
    : CODEMODS;
  // A route handler becomes an endpoint that returns its Response: only an
  // @putnami/application that sends it as is runs that code.
  if (
    selectedCodemods.some((c) => c.name === 'route-handlers') &&
    selected.some((e) => e.kind === 'route' && moves.some((m) => m.from === e.path && !m.copy))
  )
    requireResponsePassthrough(root, project);
  for (const codemod of selectedCodemods) codemod.run(ctx);
  notes.push(...ctx.notes);
  for (const e of selected) {
    const written = ctx.pending.get(e.target);
    if (!written) continue;
    for (const n of e.notes) if (stillApplies(n, written)) notes.push(`${e.target}: ${n}`);
  }

  // The project's own files that import a moved module of the app, through
  // a relative path, name its new place.
  for (const path of walkFiles(root, project)) {
    if (!isSource(path) || ctx.pending.has(path)) continue;
    const text = readFileSync(join(root, path), 'utf8');
    const intoApp = (from: string, specifier: string) => {
      if (!specifier.startsWith('.')) return null;
      const found = resolve(from, specifier);
      return found && insideApp(app, found) && !inProject(found) ? found : null;
    };
    const after = rewriteImports(
      path,
      path,
      text,
      intoApp,
      placeOf,
      () => null,
      (n) => notes.push(n),
    );
    if (after !== text) ctx.pending.set(path, after);
  }

  // A file left in the app that imports a moved file breaks on Next.js.
  for (const m of moves)
    if (!m.copy)
      for (const i of [...(importers.get(m.from) ?? [])].sort())
        if (!moved.has(i) || moves.find((o) => o.from === i)?.copy)
          notes.push(`${i}: imports ${m.from}, which moved to ${m.to}: migrate it too, or import the moved file`);

  const dependencies = addDependencies(root, app, project, aliases, ctx, files, notes);

  const changes: MigrateResult['changes'] = [];
  for (const [path, after] of ctx.pending) {
    if (after === null) continue;
    changes.push({ path, before: existsSync(join(root, path)) ? readFileSync(join(root, path), 'utf8') : null, after });
  }
  changes.sort((a, b) => a.path.localeCompare(b.path));
  // migrate writes only into the project and deletes only the moved files of
  // the app
  const stray = changes.find((c) => !inProject(c.path));
  if (stray) throw new Error(`refusing to write ${stray.path}, outside the project ${project}`);
  const strayMove = moves.find((m) => !m.copy && (!insideApp(app, m.from) || inProject(m.from)));
  if (strayMove) throw new Error(`refusing to delete ${strayMove.from}, outside the app ${app}`);
  if (options.apply) {
    for (const c of changes) {
      mkdirSync(dirname(join(root, c.path)), { recursive: true });
      writeFileSync(join(root, c.path), c.after);
    }
    for (const m of moves) if (!m.copy) rmSync(join(root, m.from));
  }
  return { selected: selected.map((e) => e.path), moves, dependencies, changes, notes: [...new Set(notes)] };
}

/** The package an import specifier names, such as `@ai-sdk/react` for
 * `@ai-sdk/react/client`. */
export function packageOf(specifier: string): string {
  const parts = specifier.split('/');
  return specifier.startsWith('@') ? parts.slice(0, 2).join('/') : (parts[0] as string);
}

/** Adds to the project's package.json the packages the written files import
 * that the app declares and the project lacks, at the version installed for
 * the app, else the app's range, in the app's section; a package the project
 * has keeps its version. */
function addDependencies(
  root: string,
  app: string,
  project: string,
  aliases: Map<string, string>,
  ctx: CodemodContext,
  files: string[],
  notes: string[],
): Dependency[] {
  const appPkg = readJSON(join(root, app, 'package.json')) ?? {};
  const section = (pkg: Record<string, unknown>, name: string) =>
    ((pkg[name] as Record<string, string> | undefined) ?? {}) as Record<string, string>;
  const declared = (name: string): { range: string; dev: boolean } | null => {
    for (const s of ['dependencies', 'peerDependencies', 'optionalDependencies']) {
      const range = section(appPkg, s)[name];
      if (range) return { range, dev: false };
    }
    const range = section(appPkg, 'devDependencies')[name];
    return range ? { range, dev: true } : null;
  };
  const wanted = new Set<string>();
  for (const path of files) {
    const text = ctx.pending.get(path);
    if (!text || !isSource(path)) continue;
    for (const imp of imports(parse(path, text))) {
      const spec = imp.specifier;
      if (spec.startsWith('.') || spec.startsWith('/') || spec.startsWith('node:')) continue;
      if (spec === 'bun' || spec.startsWith('bun:') || [...aliases.keys()].some((a) => spec.startsWith(a))) continue;
      const name = packageOf(spec);
      if (builtinModules.includes(name) || NEVER_ADDED.has(name) || name.startsWith('@next/')) continue;
      if (spec.startsWith('#')) continue;
      wanted.add(name);
    }
  }
  if (wanted.size === 0) return [];
  const pkgPath = posix.join(project, 'package.json');
  if (!ctx.exists(pkgPath)) {
    notes.push(`${project} holds no package.json: add the packages the moved code imports (tooling.md)`);
    return [];
  }
  const pkg = JSON.parse(ctx.read(pkgPath)) as Record<string, unknown>;
  const has = (name: string) =>
    ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'].some(
      (s) => section(pkg, s)[name] !== undefined,
    );
  const added: Dependency[] = [];
  const undeclared: string[] = [];
  for (const name of [...wanted].sort()) {
    for (const candidate of [name, typesPackage(name)]) {
      if (has(candidate)) continue;
      const decl = declared(candidate);
      if (!decl) {
        if (candidate === name) undeclared.push(name);
        continue;
      }
      // a spec that names no registry version, such as workspace:*, catalog:
      // or an npm: alias, is kept as the app wrote it; a path is the app's own
      const local = /^(file:|link:|\.|\/)/.test(decl.range);
      if (local) {
        undeclared.push(`${candidate} (${decl.range}, a path from the app)`);
        continue;
      }
      const registry = /^[\d^~<>=*xX|\s.-]+$/.test(decl.range) || /^\d/.test(decl.range);
      added.push({
        name: candidate,
        version: registry ? (installedVersion(root, app, candidate) ?? decl.range) : decl.range,
        dev: decl.dev || candidate !== name,
      });
    }
  }
  if (undeclared.length)
    notes.push(
      `the moved code imports ${undeclared.join(', ')}, which ${app}/package.json does not declare as a version: add each to the project with putnami deps add (tooling.md)`,
    );
  if (added.length === 0) return [];
  for (const dev of [false, true]) {
    const name = dev ? 'devDependencies' : 'dependencies';
    const list = added.filter((d) => d.dev === dev);
    if (list.length === 0) continue;
    const merged: Record<string, string> = { ...section(pkg, name) };
    for (const d of list) merged[d.name] = d.version;
    pkg[name] = Object.fromEntries(Object.entries(merged).sort(([a], [b]) => a.localeCompare(b)));
  }
  ctx.pending.set(pkgPath, `${JSON.stringify(pkg, null, 2)}\n`);
  notes.push(`${pkgPath}: added ${added.map((d) => d.name).join(', ')}: run putnami install`);
  return added;
}

/** The DefinitelyTyped package of a package. */
function typesPackage(name: string): string {
  return `@types/${name.startsWith('@') ? name.slice(1).replace('/', '__') : name}`;
}

/** The version of a package installed for the app: the one its lockfile
 * resolved, read from the node_modules the app resolves it from. */
function installedVersion(root: string, app: string, name: string): string | null {
  for (let dir = app; ; dir = posix.dirname(dir)) {
    const version = readJSON(join(root, dir, 'node_modules', name, 'package.json'))?.['version'];
    if (typeof version === 'string') return version;
    if (dir === '.' || dir === '') return null;
  }
}

/** How the project imports a file of its own through the app's alias: the
 * project maps each alias on the same directory under its src/. */
function aliasPlace(
  project: string,
  aliases: Map<string, string>,
): (specifier: string, target: string) => string | null {
  return (specifier, target) => {
    const alias = [...aliases].find(([prefix]) => specifier.startsWith(prefix));
    if (!alias) return null;
    const [prefix, dir] = alias;
    const base = posix.join(project, 'src', dir.replace(/^src(\/|$)/, ''));
    return target.startsWith(`${base}/`) ? prefix + target.slice(base.length + 1) : null;
  };
}

/** Why a selected file was not written: its counterpart is in the project. */
function existsNote(root: string, appDir: string | null, path: string, to: string): string {
  if (appDir && path === `${appDir}/${posix.basename(path)}` && classifyAppFile(appDir, path).convention === 'layout')
    return `${path}: ${to} exists already, as the project template's root layout: merge the two by hand, or delete ${to} and run again`;
  const copied = isSource(path) && readFileSync(join(root, to), 'utf8') === readFileSync(join(root, path), 'utf8');
  return copied
    ? `${path}: ${to} exists already, copied by an earlier migrate: port it there; the Finish step deletes ${path}`
    : `${path}: ${to} exists already; nothing written`;
}

/** Whether a plan note on a selected file still holds on what migrate wrote:
 * an import a codemod removed, a fetch cache it rewrote, or a layout or
 * metadata export ported already, needs nothing. */
function stillApplies(note: string, written: string): boolean {
  const imported = /^imports (\S+):/.exec(note);
  if (imported) return written.includes(`'${imported[1]}'`) || written.includes(`"${imported[1]}"`);
  if (note.startsWith('fetch with next options')) return /\bnext\s*:/.test(written);
  if (note.startsWith('a layout:')) return !written.includes('layout().render(');
  const exported = /^exports (\w+):/.exec(note);
  if (exported)
    return new RegExp(`export\\s+(const|let|var|async\\s+function|function)\\s+${exported[1]}\\b`).test(written);
  return true;
}

/** Rewrites the imports of a file that moves from `from` to `to`, static and
 * dynamic, so that each names the place `placeOf` gives the file `resolve`
 * finds for it. An import through an alias stays one when `alias` names the
 * new place through it, else it becomes relative. The methods an import names
 * of a route handler that moved become its handlers, `handlePOST as POST`,
 * since the method exports are endpoints there. */
export function rewriteImports(
  from: string,
  to: string,
  text: string,
  resolve: (from: string, specifier: string) => string | null,
  placeOf: (path: string) => string,
  alias: (specifier: string, target: string) => string | null,
  note: (message: string) => void = () => {},
): string {
  const sf = parse(from, text);
  const editor = new Editor(text);
  for (const imp of imports(sf)) {
    const resolved = resolve(from, imp.specifier);
    if (!resolved) continue;
    const newTarget = placeOf(resolved);
    if (
      isRouteFile(resolved) &&
      isRouteFile(newTarget) &&
      newTarget !== resolved &&
      !renameMethods(sf, editor, imp.node)
    )
      note(
        `${to}: imports the moved route ${newTarget} as a module, at line ${imp.line}: call its handle<METHOD> exports, since <METHOD> is an endpoint there`,
      );
    let spec = alias(imp.specifier, newTarget);
    if (spec === null) {
      spec = posix.relative(posix.dirname(to), newTarget);
      if (!spec.startsWith('.')) spec = `./${spec}`;
    }
    // the specifier names the file with its extension, or without it, such
    // as `./auth.config` for auth.config.ts, or its directory for an index
    if (posix.basename(resolved) !== posix.basename(imp.specifier))
      spec = spec
        .slice(0, spec.length - posix.extname(spec).length)
        .replace(/\/index$/, imp.specifier.endsWith('/index') ? '/index' : '');
    if (spec === imp.specifier) continue;
    const quote = imp.literal.getText(sf)[0];
    editor.replaceNode(sf, imp.literal, `${quote}${spec}${quote}`);
  }
  return editor.changed ? editor.apply() : text;
}

function isRouteFile(path: string): boolean {
  return /^route\.(t|j)sx?$/.test(posix.basename(path));
}

/** Renames the HTTP methods a static import names to the handlers of the
 * route, keeping the local names; false for an import that binds the module,
 * a namespace or a dynamic import, which keeps calling the endpoints. */
function renameMethods(sf: ts.SourceFile, editor: Editor, node: ts.Node): boolean {
  if (!ts.isImportDeclaration(node)) return ts.isExportDeclaration(node);
  const clause = node.importClause;
  if (!clause) return true;
  const bindings = clause.namedBindings;
  if (bindings && !ts.isNamedImports(bindings)) return false;
  for (const el of bindings?.elements ?? []) {
    const name = (el.propertyName ?? el.name).text;
    if (!(HTTP_METHODS as readonly string[]).includes(name)) continue;
    editor.replaceNode(sf, el, `${el.isTypeOnly ? 'type ' : ''}handle${name} as ${el.name.text}`);
  }
  return true;
}

/** The result as the lines the command prints. */
export function renderResult(result: MigrateResult, applied: boolean): string {
  const lines: string[] = [];
  for (const m of result.moves) lines.push(`${m.copy ? 'copy' : 'move'} ${m.from} → ${m.to}`);
  for (const d of result.dependencies) lines.push(`add ${d.name}@${d.version}${d.dev ? ' (dev)' : ''}`);
  if (!applied) for (const c of result.changes) lines.push(unifiedDiff(c.path, c.before ?? '', c.after).trimEnd());
  if (result.notes.length) {
    lines.push('', 'Left by hand:');
    for (const n of result.notes) lines.push(`- ${n}`);
  }
  lines.push(
    '',
    applied ? `${result.changes.length} file(s) written.` : 'Nothing was written: run again with --apply to write it.',
  );
  return `${lines.join('\n')}\n`;
}
