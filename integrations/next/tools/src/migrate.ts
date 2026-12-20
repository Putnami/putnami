// putnami next migrate: moves one route handler or page of a Next.js app into
// the Putnami project, or copies any other entry, copies the app modules they
// import that the project lacks, rewrites the imports the move breaks,
// relative and through the app's alias, runs the codemods on what it wrote,
// and lists what it changed and what is left by hand. Without apply it writes
// nothing and prints the diff.
import { existsSync, mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, posix } from 'node:path';
import { directives, imports, parse } from './core/ast';
import { Editor, unifiedDiff } from './core/edits';
import { aliasesOf, appDirOf, insideApp, isSource, resolveImport } from './core/files';
import { requireResponsePassthrough } from './core/framework';
import { classifyAppFile } from './core/routes';
import { CODEMODS } from './codemods';
import { CodemodContext } from './codemods/context';
import { appTarget, buildPlan, type Entry, moduleTarget } from './plan';

export type Move = { from: string; to: string; copy: boolean };

export type MigrateResult = {
  /** The entries the selector named. */
  selected: string[];
  moves: Move[];
  /** Each project file written, with its content before (null for a new
   * file) and after. */
  changes: { path: string; before: string | null; after: string }[];
  notes: string[];
};

export type MigrateOptions = { apply: boolean; codemods?: string[] };

/** Migrates the entries the selector names: a file of the app, workspace- or
 * app-relative, a directory of it, or the URL path of a page or route
 * handler. A route handler or a page moves; any other entry is copied, since
 * the routes left on Next.js still use it. */
export function migrate(
  root: string,
  app: string,
  project: string,
  selector: string,
  options: MigrateOptions,
): MigrateResult {
  const plan = buildPlan(root, app, project);
  const selected = select(root, plan.entries, app, selector);
  if (selected.length === 0) {
    throw new Error(`${selector} names no route or file of ${app}: run putnami next plan to list them`);
  }
  const unknown = (options.codemods ?? []).filter((n) => !CODEMODS.some((c) => c.name === n));
  if (unknown.length)
    throw new Error(`unknown codemod(s) ${unknown.join(', ')}: ${CODEMODS.map((c) => c.name).join(', ')}`);
  const aliases = aliasesOf(root, app);
  const appDir = appDirOf(root, app);
  const targets = new Map<string, string>(plan.entries.map((e) => [e.path, e.target]));
  const targetOf = (path: string) =>
    targets.get(path) ??
    (appDir && path.startsWith(`${appDir}/`) && classifyAppFile(appDir, path).convention !== 'other'
      ? appTarget(project, appDir, path, false)
      : moduleTarget(project, app, appDir, path));

  // The selected route handlers and pages move; the other selected entries,
  // and the app modules they import, transitively, are copied when the
  // project lacks them, since the routes left on Next.js may still import
  // them. A module outside the app stays where it is.
  const moves: Move[] = [];
  const notes: string[] = [];
  const queue = selected.map((e) => e.path);
  const seen = new Set<string>();
  while (queue.length) {
    const path = queue.shift() as string;
    if (seen.has(path)) continue;
    seen.add(path);
    const entry = selected.find((e) => e.path === path);
    const copy = !(entry && (entry.kind === 'route' || entry.kind === 'page'));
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
      const resolved = resolveImport(root, app, aliases, path, imp.specifier);
      if (!resolved || seen.has(resolved)) continue;
      if (!insideApp(app, resolved) || resolved.startsWith(`${project}/`)) {
        notes.push(
          `${to}: imports ${imp.specifier}, outside the app, which stays where it is: the import names it from the project; depend on its package when it has one (tooling.md)`,
        );
        continue;
      }
      if (appDir && resolved.startsWith(`${appDir}/`) && classifyAppFile(appDir, resolved).convention !== 'other')
        continue;
      queue.push(resolved);
    }
  }

  // An import names the new place of its target when the target moves in this
  // run or a copy of it is in the project already, else its old place.
  const moved = new Map(moves.map((m) => [m.from, m.to]));
  const placeOf = (path: string) => {
    const known = moved.get(path);
    if (known) return known;
    if (!insideApp(app, path) || path.startsWith(`${project}/`)) return path;
    const to = targetOf(path);
    return existsSync(join(root, to)) ? to : path;
  };
  const files = moves.map((m) => m.to);
  const ctx = new CodemodContext(root, project, files);
  for (const m of moves) {
    const text = readFileSync(join(root, m.from), 'utf8');
    ctx.pending.set(
      m.to,
      isSource(m.from) ? rewriteImports(root, app, project, aliases, m.from, m.to, text, placeOf) : text,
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

  const changes: MigrateResult['changes'] = [];
  for (const [path, after] of ctx.pending) {
    if (after === null) continue;
    changes.push({ path, before: existsSync(join(root, path)) ? readFileSync(join(root, path), 'utf8') : null, after });
  }
  changes.sort((a, b) => a.path.localeCompare(b.path));
  // migrate writes only into the project and deletes only the moved files of
  // the app
  const stray = changes.find((c) => !c.path.startsWith(`${project}/`));
  if (stray) throw new Error(`refusing to write ${stray.path}, outside the project ${project}`);
  const strayMove = moves.find((m) => !m.copy && (!insideApp(app, m.from) || m.from.startsWith(`${project}/`)));
  if (strayMove) throw new Error(`refusing to delete ${strayMove.from}, outside the app ${app}`);
  if (options.apply) {
    for (const c of changes) {
      mkdirSync(dirname(join(root, c.path)), { recursive: true });
      writeFileSync(join(root, c.path), c.after);
    }
    for (const m of moves) if (!m.copy) rmSync(join(root, m.from));
  }
  return { selected: selected.map((e) => e.path), moves, changes, notes: [...new Set(notes)] };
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

/** The entries a selector names. A selector that starts with / is the URL of
 * a page or route handler first, else a path; a path names the entries of the
 * file or directory it names, workspace- or app-relative. */
function select(root: string, entries: Entry[], app: string, selector: string): Entry[] {
  if (selector.startsWith('/')) {
    const url = selector.length > 1 ? selector.replace(/\/+$/, '') : selector;
    const byUrl = entries.filter((e) => e.url === url && /^(page|route)\.[^.]+$/.test(posix.basename(e.path)));
    if (byUrl.length) return byUrl;
  }
  const clean = posix.normalize(selector.replace(/^\/+/, '').replace(/\/+$/, '') || '.');
  if (clean === '.' || clean.startsWith('../')) return [];
  const asPath = [...new Set([clean, app === '.' ? clean : posix.join(app, clean)])].filter((p) => {
    try {
      statSync(join(root, p));
      return true;
    } catch {
      return false;
    }
  });
  return entries.filter((e) => asPath.includes(e.path) || asPath.some((p) => e.path.startsWith(`${p}/`)));
}

/** Rewrites the imports of a file that moves from `from` to `to`, relative
 * ones and those through an alias of the app, so that each names the place
 * `placeOf` gives its target. The project maps each alias of the app on the
 * same directory under its src/, such as `@/*` on `./src/*`: an alias import
 * stays an alias import when its target lands under that directory, else it
 * becomes relative. */
export function rewriteImports(
  root: string,
  app: string,
  project: string,
  aliases: Map<string, string>,
  from: string,
  to: string,
  text: string,
  placeOf: (path: string) => string,
): string {
  const sf = parse(from, text);
  const editor = new Editor(text);
  for (const imp of imports(sf)) {
    const relative = imp.specifier.startsWith('./') || imp.specifier.startsWith('../');
    const alias = relative ? undefined : [...aliases].find(([prefix]) => imp.specifier.startsWith(prefix));
    if (!relative && !alias) continue;
    const resolved = resolveImport(root, app, aliases, from, imp.specifier);
    if (!resolved) continue;
    const newTarget = placeOf(resolved);
    let spec: string | null = null;
    if (alias) {
      const [prefix, dir] = alias;
      const base = posix.join(project, 'src', dir.replace(/^src(\/|$)/, ''));
      if (newTarget.startsWith(`${base}/`)) spec = prefix + newTarget.slice(base.length + 1);
    }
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

/** The result as the lines the command prints. */
export function renderResult(result: MigrateResult, applied: boolean): string {
  const lines: string[] = [];
  for (const m of result.moves) lines.push(`${m.copy ? 'copy' : 'move'} ${m.from} → ${m.to}`);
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
