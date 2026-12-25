// putnami next migrate: moves route handlers and pages of a Next.js app into
// the Putnami project, one, those of a folder or those of a kind, or copies any other entry, copies the app modules they
// import that the project lacks, rewrites the imports the move breaks,
// relative and through the app's alias, runs the codemods on what it wrote,
// and lists what it changed and what is left by hand. Without apply it writes
// nothing and prints the diff.
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { builtinModules } from 'node:module';
import { dirname, join, posix } from 'node:path';
import { directives, exportsOf, imports, mocksModule, parse, ts, walk } from './core/ast';
import { Editor, unifiedDiff } from './core/edits';
import {
  aliasesOf,
  appDirOf,
  importCandidates,
  insideApp,
  isSource,
  NEXT_CONFIGS,
  readJSON,
  resolveImport,
  walkFiles,
} from './core/files';
import { mapAliases } from './aliases';
import { writtenByTemplate } from './template';
import { requireResponsePassthrough } from './core/framework';
import { classifyAppFile, HTTP_METHODS } from './core/routes';
import { CODEMODS } from './codemods';
import { CodemodContext } from './codemods/context';
import { carryLintConfig } from './lint-config';
import { carryModuleType, carryScripts, carryVersion } from './manifest';
import { augments, type Left, movedPaths, restOf } from './rest';
import { declaredPublic, holdsRoute, mountSteps } from './settled';
import { carryStrictness } from './strictness';
import { followSuite } from './suite';
import {
  analyze,
  conventionTarget,
  type Entry,
  GUIDED_IMPORTS,
  PORTED_FILE,
  moduleTarget,
  ROUTES_NOTE,
  namedPaths,
  select,
  unreachedTarget,
} from './plan';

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
  /** The files of the app --rest does not carry, each with why. */
  left: Left[];
  /** What the codemods did. */
  done: string[];
  /** The steps left by hand, each once: under the run that writes the file. */
  notes: string[];
};

export type MigrateOptions = {
  apply: boolean;
  codemods?: string[];
  /** Carry every file no entry reaches, in place of what a selector names. */
  rest?: boolean;
};

/** Packages whose import a guided step replaces, which migrate never adds. */
const NEVER_ADDED = new Set(['next', 'next-auth', 'server-only', ...Object.keys(GUIDED_IMPORTS).map(packageOf)]);

/** Migrates the entries the selector names: a file of the app, workspace- or
 * app-relative, a directory of it, or the URL path of a page or route
 * handler, or `route` or `page` for every entry of that kind. An entry migrate
 * cannot carry stays, and is named, unless the selector names nothing else. A
 * route handler or a page moves, with the files beside it that no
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
        target: unreachedTarget(root, project, app, appDir, u),
        row: 'services.md#files-no-route-reaches',
        ported: false,
        notes: [],
      }),
    );
  const rest = options.rest ? restOf(root, plan, blocked) : null;
  const left: Left[] = rest?.left ?? [];
  const named = rest ? [] : namedPaths(root, app, selector).filter((p) => insideApp(app, p));
  // a file or a folder named as a kind is that file or folder
  const kind = !rest && named.length === 0 && (selector === 'route' || selector === 'page') ? selector : null;
  let selected = rest?.carry ?? (kind ? plan.entries : select(root, [...plan.entries, ...carriable], app, selector));
  if (kind) selected = selected.filter((e) => e.kind === kind);
  if (!rest) {
    // what plan --ported recorded is ported, unless the selector is that entry
    const again = (e: Entry) => e.byHand && !named.includes(e.path) && e.url !== (selector.replace(/\/+$/, '') || '/');
    for (const e of selected)
      if (again(e)) left.push({ path: e.path, why: `ported by hand, as ${PORTED_FILE} records: delete it when done` });
    selected = selected.filter((e) => !again(e));
  }
  if (selected.some((e) => !blocked.has(e.path))) {
    for (const e of selected) if (blocked.has(e.path)) left.push({ path: e.path, why: blocked.get(e.path) as string });
    selected = selected.filter((e) => !blocked.has(e.path));
    // what the folder holds that is no entry, such as template.tsx
    for (const gap of plan.noCounterpart)
      if (
        (kind === 'page' || named.some((p) => gap.path.startsWith(`${p}/`))) &&
        ![...plan.entries, ...left].some((e) => e.path === gap.path) &&
        appDir !== null &&
        classifyAppFile(appDir, gap.path).convention !== 'other'
      )
        left.push({ path: gap.path, why: `${gap.construct}, which has no counterpart: port it by hand: mapping.md` });
  }
  if (!rest && selected.length === 0) {
    throw new Error(`${selector} names no route or file of ${app}: run putnami next plan to list them`);
  }
  const unknown = (options.codemods ?? []).filter((n) => !CODEMODS.some((c) => c.name === n));
  if (unknown.length)
    throw new Error(`unknown codemod(s) ${unknown.join(', ')}: ${CODEMODS.map((c) => c.name).join(', ')}`);
  const aliases = aliasesOf(root, app);
  const targets = new Map<string, string>(
    [...plan.entries, ...carriable, ...(rest?.carry ?? [])].map((e) => [e.path, e.target]),
  );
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
  const done: string[] = [];
  // the modules a directory names whose counterpart holds other code: what a
  // codemod made of it, or a file of the project's own
  const differing: string[] = [];
  // a run over many entries goes on past a module it cannot carry
  const many = rest !== null || selected.length > 1;
  if (many)
    for (const s of siblings)
      if (blocked.has(s)) {
        siblings.delete(s);
        carried.delete(s);
        left.push({ path: s, why: blocked.get(s) as string });
      }
  const queue = [...selected.map((e) => e.path), ...[...siblings].sort()];
  // no import names the ambient declarations the app's code is typed with
  const ambient = plan.unreached.filter((u) => u.kind === 'source' && u.path.endsWith('.d.ts')).map((u) => u.path);
  queue.push(...ambient.filter((path) => !blocked.has(path) && !augments(root, path)));
  let held = 0;
  const staying = new Set(plan.entries.filter((e) => !e.ported && e.kind !== 'shared').map((e) => e.path));
  const manifest = app === '.' ? 'package.json' : `${app}/package.json`;
  let readsManifest = false;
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
    // the app's own file replaces one the project's template wrote
    if (existsSync(join(root, to)) && !writtenByTemplate(root, to)) {
      const same = entry && readFileSync(join(root, to)).equals(readFileSync(join(root, path)));
      if (rest && same) held++;
      else if (entry && (selected.length === 1 || !['shared', 'auth', 'action'].includes(entry.kind)))
        notes.push(existsNote(root, appDir, path, to));
      else if (entry && !same) differing.push(to);
      continue;
    }
    moves.push({ from: path, to, copy });
    if (entry && copy && !rest)
      done.push(`${path}: copied, since the routes left on Next.js use it; the Finish step deletes it from the app`);
    if (!isSource(path)) continue;
    // a module's tests go with it
    for (const test of testsOf(root, path)) if (!seen.has(test) && !blocked.has(test)) queue.push(test);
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
      // --rest leaves in the app an entry still to port, and a run over many
      // entries a module it cannot carry: porting it later points the import at its counterpart
      if ((rest && staying.has(resolved)) || (many && blocked.has(resolved))) {
        const refused = blocked.get(resolved);
        if (!existsSync(join(root, targetOf(resolved))))
          notes.push(
            refused
              ? `${to}: imports ${resolved}, which stays in the app: ${refused}`
              : `${to}: imports ${resolved}, which stays in the app: port it, and the import follows`,
          );
        continue;
      }
      // the project has a package.json of its own
      if (resolved === manifest) {
        readsManifest = true;
        continue;
      }
      // a test may import next.config, which the project has no use for
      if (convention(resolved) || NEXT_CONFIGS.includes(resolved.slice(app === '.' ? 0 : app.length + 1))) continue;
      queue.push(resolved);
    }
  }

  if (held) done.push(`${held} file(s) the project holds already, the same`);
  if (differing.length)
    notes.push(
      `${differing.length} module(s) of ${rest ? app : selector} not written, whose counterpart exists and differs, ported by an earlier migrate or written for the project: compare the second: ${differing.join(', ')}`,
    );

  // An import names the new place of its target when the target moves in this
  // run or a copy of it is in the project already, else its old place.
  const moved = new Map(moves.map((m) => [m.from, m.to]));
  const placeOf = (path: string) => {
    const known = moved.get(path);
    if (known) return known;
    if (path === manifest) return posix.join(project, 'package.json');
    if (!insideApp(app, path) || inProject(path)) return path;
    const to = targetOf(path);
    return existsSync(join(root, to)) ? to : path;
  };
  // The methods a route exports, read from the file that holds it: the app's
  // route, or its counterpart once it moved.
  // A method bound to its handler is one route-handlers made an endpoint: a
  // function, or a handle<METHOD> export once moved.
  const methodsOf = (path: string) => {
    const file = [path, placeOf(path)].find((p) => existsSync(join(root, p)));
    if (!file) return [];
    const exported = exportsOf(parse(file, readFileSync(join(root, file), 'utf8')));
    const names = new Set(exported.map((e) => e.name));
    return exported
      .filter(
        (e) =>
          (HTTP_METHODS as readonly string[]).includes(e.name) &&
          (names.has(`handle${e.name}`) ||
            e.kind === 'function' ||
            ts.isExportSpecifier(e.node) ||
            (ts.isVariableDeclaration(e.node) &&
              e.node.initializer !== undefined &&
              (ts.isArrowFunction(e.node.initializer) || ts.isFunctionExpression(e.node.initializer)))),
      )
      .map((e) => e.name);
  };
  const files = moves.map((m) => m.to);
  const ctx = new CodemodContext(
    root,
    project,
    files,
    new Set(plan.publicEnv),
    new Map(moves.map((m) => [m.to, m.from])),
    appDir,
    new Map([
      ['@/', posix.join(project, 'src')],
      ...[...aliases].map(([prefix, dir]): [string, string] => [
        prefix,
        posix.join(project, 'src', dir.replace(/^src(\/|$)/, '')),
      ]),
    ]),
    declaredPublic(root, project),
  );
  // a file that is no code, an image maybe, is copied as it is
  const ignore = app === '.' ? '.gitignore' : `${app}/.gitignore`;
  const isLintConfig = (m: Move) => rest !== null && /^biome\.jsonc?$/.test(posix.basename(m.from));
  const asIs = moves.filter(
    (m) => !isSource(m.from) && !m.from.endsWith('.d.ts') && m.from !== ignore && !isLintConfig(m),
  );
  for (const m of moves) {
    if (asIs.includes(m)) continue;
    const text = readFileSync(join(root, m.from), 'utf8');
    if (m.from === ignore) {
      // the project commits its configuration, which a pattern such as .env* names
      const hides = /^\/?(\*\*\/)?\.env\*?/m.test(text);
      ctx.pending.set(m.to, hides ? `${text.trimEnd()}\n!/conf/.env.yaml\n` : text);
      continue;
    }
    ctx.pending.set(
      m.to,
      isSource(m.from)
        ? rewriteImports(
            m.from,
            m.to,
            text,
            resolve,
            placeOf,
            aliasPlace(project, aliases),
            (n) => notes.push(n),
            methodsOf,
          )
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
  const guards = selectedCodemods.some((c) => c.name === 'client-env');
  notes.push(...ctx.notes);
  for (const e of selected) {
    const written = ctx.pending.get(e.target);
    if (!written) continue;
    for (const n of e.notes)
      if (n !== ROUTES_NOTE && stillApplies(n, written) && !restates(ctx.notes, e.target, n, guards))
        notes.push(`${e.target}: ${n}`);
  }
  // the first route of a scan root asks main.ts to serve it
  const steps = mountSteps(root, project);
  for (const [dir, step] of [
    [ctx.apiDir(), steps.api],
    [ctx.routesDir(), steps.routes],
  ] as const)
    if (step && files.some((f) => f.startsWith(`${dir}/`) && isRouteFile(f)) && !holdsRoute(root, dir))
      notes.push(step);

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
      methodsOf,
    );
    if (after !== text) ctx.pending.set(path, after);
  }

  // A file left in the app that imports a moved file breaks on Next.js.
  for (const m of moves)
    if (!m.copy)
      for (const i of [...(importers.get(m.from) ?? [])].sort())
        if (!moved.has(i) || moves.find((o) => o.from === i)?.copy)
          notes.push(`${i}: imports ${m.from}, which moved to ${m.to}: migrate it too, or import the moved file`);

  const aliasStep = mapAliases(ctx);
  if (aliasStep) notes.push(aliasStep);
  carryModuleType(root, app, ctx);
  carryStrictness(root, app, ctx);
  const scripts = rest ? carryScripts(root, app, ctx) : { packages: [], notes: [], carried: {} };
  notes.push(...scripts.notes);
  if (rest) {
    for (const m of moves) if (isLintConfig(m)) carryLintConfig(root, app, ctx, m.to);
    notes.push(...movedPaths(root, app, project, moves, scripts.carried));
  }
  const suite = rest ? followSuite(root, app, project, resolve, placeOf, methodsOf) : { files: new Map(), notes: [] };
  notes.push(...suite.notes);
  if (readsManifest) carryVersion(root, app, ctx);
  done.push(...ctx.done);
  const dependencies = addDependencies(root, app, project, aliases, ctx, files, scripts.packages, notes);

  const changes: MigrateResult['changes'] = [];
  for (const [path, after] of ctx.pending) {
    if (after === null) continue;
    changes.push({ path, before: existsSync(join(root, path)) ? readFileSync(join(root, path), 'utf8') : null, after });
  }
  for (const [path, after] of suite.files)
    changes.push({ path, before: readFileSync(join(root, path), 'utf8'), after });
  changes.sort((a, b) => a.path.localeCompare(b.path));
  // migrate writes only into the project, but for the imports of the root's
  // suite, and deletes only the moved files of the app
  const stray = changes.find((c) => !inProject(c.path) && !suite.files.has(c.path));
  if (stray) throw new Error(`refusing to write ${stray.path}, outside the project ${project}`);
  const strayMove = moves.find((m) => !m.copy && (!insideApp(app, m.from) || inProject(m.from)));
  if (strayMove) throw new Error(`refusing to delete ${strayMove.from}, outside the app ${app}`);
  if (options.apply) {
    for (const c of changes) {
      mkdirSync(dirname(join(root, c.path)), { recursive: true });
      writeFileSync(join(root, c.path), c.after);
    }
    for (const m of asIs) {
      mkdirSync(dirname(join(root, m.to)), { recursive: true });
      copyFileSync(join(root, m.from), join(root, m.to));
    }
    for (const m of moves) if (!m.copy) rmSync(join(root, m.from));
  }
  return {
    selected: selected.map((e) => e.path),
    moves,
    dependencies,
    changes,
    // a module ported by hand is copied when the moved code imports it
    left: left.filter((l) => !moved.has(l.path)),
    done: [...new Set(done)],
    notes: [...new Set(notes)],
  };
}

/** The tests of a module of the app: `<name>.test.<ext>` and
 * `<name>.spec.<ext>` beside it or in a `__tests__` folder beside it. */
function testsOf(root: string, path: string): string[] {
  const name = posix.basename(path).replace(/\.[^.]+$/, '');
  if (/\.(test|spec)$/.test(name)) return [];
  const dir = posix.dirname(path);
  const out: string[] = [];
  for (const folder of [dir, posix.join(dir, '__tests__')])
    for (const kind of ['test', 'spec'])
      for (const ext of ['.ts', '.tsx', '.js', '.jsx']) {
        const file = posix.join(folder, `${name}.${kind}${ext}`);
        if (existsSync(join(root, file))) out.push(file);
      }
  return out;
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
  run: string[],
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
  const wanted = new Set<string>(run);
  for (const path of files) {
    const text = ctx.pending.get(path);
    if (!text || !isSource(path)) continue;
    for (const imp of imports(parse(path, text))) {
      const spec = imp.specifier;
      if (spec.startsWith('.') || spec.startsWith('/') || spec.startsWith('node:')) continue;
      if (spec === 'bun' || spec.startsWith('bun:') || [...aliases.keys()].some((a) => spec.startsWith(a))) continue;
      const name = packageOf(spec);
      if (imp.mock) continue;
      // a package the app installs under the name of a builtin, such as
      // punycode, is the one its client code imports
      if ((builtinModules.includes(name) && !declared(name)) || NEVER_ADDED.has(name) || name.startsWith('@next/'))
        continue;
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
      // use-intl is released with next-intl, at its version
      const source = candidate === 'use-intl' && !declared(candidate) ? 'next-intl' : candidate;
      const decl = declared(source);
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
        version: registry ? (installedVersion(root, app, source) ?? decl.range) : decl.range,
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

/** Whether a codemod's note on a file says what a plan note says, with what
 * the codemod found: why a metadata export stays, the names it could not port
 * of an import, or the public values the file reads. */
function restates(notes: string[], target: string, note: string, guards: boolean): boolean {
  const said = (start: string, holds: string) =>
    notes.some((n) => n.startsWith(`${target}: ${start}`) && n.includes(holds));
  if (note.startsWith('exports metadata:')) return said('exports metadata,', '');
  const imported = /^imports (\S+):/.exec(note);
  if (imported) return said('imports ', ` of ${imported[1]}:`);
  // client-env, when it runs, guards or lists each of these reads
  if (note.startsWith('reads process.env in client code')) return guards;
  return note.includes('which Next.js inlined') && said('reads ', 'which Next.js inlined');
}

/** Rewrites the imports of a file that moves from `from` to `to`, static and
 * dynamic, so that each names the place `placeOf` gives the file `resolve`
 * finds for it. An import through an alias stays one when `alias` names the
 * new place through it, else it becomes relative. The methods an import reads
 * of a route handler that moved become its handlers, since the method exports
 * are endpoints there: `handlePOST as POST` in a named import, `send.handlePOST`
 * through a namespace, and a dynamic import resolves to the module with each
 * method `methodsOf` names bound to its handler. */
export function rewriteImports(
  from: string,
  to: string,
  text: string,
  resolve: (from: string, specifier: string) => string | null,
  placeOf: (path: string) => string,
  alias: (specifier: string, target: string) => string | null,
  note: (message: string) => void = () => {},
  methodsOf: (path: string) => string[] = () => [...HTTP_METHODS],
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
      !renameMethods(sf, editor, imp.node, methodsOf(resolved))
    )
      note(
        `${to}: imports the moved route ${newTarget} as a module, at line ${imp.line}: call its handle<METHOD> exports, since <METHOD> is an endpoint there`,
      );
    if (TEST_FILE.test(from) && imp.defaultName && RENDERED_FILE.test(resolved) && newTarget !== resolved)
      note(
        `${to}: renders the default export of ${newTarget}, a builder of @putnami/web now, at line ${imp.line}: export its component by name for the test: tooling.md#the-projects-own-tests`,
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

/** A test, by its name. */
const TEST_FILE = /\.(test|spec)\.[^./]+$/;

/** A file of the app directory whose default export becomes a builder. */
const RENDERED_FILE = /\/(page|layout|error|not-found)\.(t|j)sx?$/;

function isRouteFile(path: string): boolean {
  return /^route\.(t|j)sx?$/.test(posix.basename(path));
}

/** Renames the HTTP methods an import reads of a moved route to its
 * handlers: the names of a static import, keeping the local names; the
 * members of a namespace import; and, for a dynamic import, the module it
 * resolves to, which binds each method of `methods` to its handler. False for
 * what keeps calling the endpoints: a default import, a namespace used as a
 * whole, or require(). */
function renameMethods(sf: ts.SourceFile, editor: Editor, node: ts.Node, methods: string[]): boolean {
  if (ts.isCallExpression(node)) {
    if (mocksModule(node.expression)) return renameMocked(sf, editor, node, methods);
    if (node.expression.kind !== ts.SyntaxKind.ImportKeyword) return false;
    const parent = node.parent;
    if (
      parent &&
      ts.isPropertyAccessExpression(parent) &&
      parent.name.text === 'then' &&
      /\bhandle[A-Z]+\b/.test(parent.parent.getText(sf))
    )
      return true;
    if (methods.length === 0) return true;
    const bound = methods.map((m) => `${m}: m.handle${m}`).join(', ');
    editor.insert(node.getEnd(), `.then((m) => ({ ...m, ${bound} }))`);
    return true;
  }
  if (!ts.isImportDeclaration(node)) return ts.isExportDeclaration(node) || ts.isImportTypeNode(node);
  const clause = node.importClause;
  if (!clause) return true;
  if (clause.name) return false;
  const bindings = clause.namedBindings;
  if (bindings && ts.isNamespaceImport(bindings)) {
    const ns = bindings.name.text;
    if (renameMembers(sf, editor, ns)) return true;
    if (!TEST_FILE.test(sf.fileName) || methods.length === 0) return false;
    // a test that passes the module on gets it with its methods bound
    editor.replaceNode(sf, bindings.name, `${ns}Route`);
    const last = sf.statements.filter((s) => ts.isImportDeclaration(s)).pop() as ts.Statement;
    const bound = methods.map((m) => `${m}: ${ns}Route.handle${m}`).join(', ');
    editor.insert(last.getEnd(), `\nconst ${ns} = { ...${ns}Route, ${bound} };`);
    return true;
  }
  for (const el of bindings?.elements ?? []) {
    const name = (el.propertyName ?? el.name).text;
    if (!(HTTP_METHODS as readonly string[]).includes(name)) continue;
    // a method route-handlers left as it is has no handler
    if (!methods.includes(name)) return false;
    editor.replaceNode(sf, el, `${el.isTypeOnly ? 'type ' : ''}handle${name} as ${el.name.text}`);
  }
  return true;
}

/** Renames the methods a test's mock of a moved route gives to its handlers,
 * in the object its factory returns; a call that asks for the module itself
 * gives a promise of it, each method bound. False for a factory of another
 * form that names a method. */
function renameMocked(sf: ts.SourceFile, editor: Editor, node: ts.CallExpression, methods: string[]): boolean {
  const name = (node.expression as ts.PropertyAccessExpression).name.text;
  if (name === 'importActual' || name === 'importMock') {
    if (methods.length)
      editor.insert(node.getEnd(), `.then((m) => ({ ...m, ${methods.map((m) => `${m}: m.handle${m}`).join(', ')} }))`);
    return true;
  }
  const factory = node.arguments[1];
  if (!factory) return true;
  let body: ts.Node | undefined =
    ts.isArrowFunction(factory) || ts.isFunctionExpression(factory) ? factory.body : undefined;
  if (body && ts.isBlock(body)) body = body.statements.find((s) => ts.isReturnStatement(s))?.expression;
  while (body && ts.isParenthesizedExpression(body)) body = body.expression;
  if (!body || !ts.isObjectLiteralExpression(body)) return !methods.some((m) => factory.getText(sf).includes(m));
  for (const p of body.properties)
    if (p.name && ts.isIdentifier(p.name) && methods.includes(p.name.text))
      editor.replaceNode(
        sf,
        p.name,
        ts.isShorthandPropertyAssignment(p) ? `handle${p.name.text}: ${p.name.text}` : `handle${p.name.text}`,
      );
  return true;
}

/** Renames `ns.POST` and `ns["POST"]` of a namespace import to the handlers;
 * false when the namespace is also used as a whole, which keeps the
 * endpoints. */
function renameMembers(sf: ts.SourceFile, editor: Editor, ns: string): boolean {
  let whole = false;
  const renames: [ts.Node, string][] = [];
  walk(sf, (node) => {
    if (!ts.isIdentifier(node) || node.text !== ns) return;
    const parent = node.parent;
    if (ts.isNamespaceImport(parent)) return;
    if (ts.isPropertyAccessExpression(parent) && parent.expression === node) {
      if ((HTTP_METHODS as readonly string[]).includes(parent.name.text))
        renames.push([parent.name, `handle${parent.name.text}`]);
      return;
    }
    if (ts.isElementAccessExpression(parent) && parent.expression === node) {
      const arg = parent.argumentExpression;
      if (ts.isStringLiteral(arg) && (HTTP_METHODS as readonly string[]).includes(arg.text)) {
        renames.push([arg, `${arg.getText(sf)[0]}handle${arg.text}${arg.getText(sf)[0]}`]);
        return;
      }
    }
    if (ts.isPropertyAccessExpression(parent) && parent.name === node) return;
    if (ts.isQualifiedName(parent)) return;
    whole = true;
  });
  if (whole) return false;
  for (const [node, text] of renames) editor.replaceNode(sf, node, text);
  return true;
}

/** The result as the lines the command prints. */
export function renderResult(result: MigrateResult, applied: boolean): string {
  const lines: string[] = [];
  for (const m of result.moves) lines.push(`${m.copy ? 'copy' : 'move'} ${m.from} → ${m.to}`);
  for (const d of result.dependencies) lines.push(`add ${d.name}@${d.version}${d.dev ? ' (dev)' : ''}`);
  if (!applied) for (const c of result.changes) lines.push(unifiedDiff(c.path, c.before ?? '', c.after).trimEnd());
  if (result.left.length) {
    lines.push('', 'Not carried:');
    for (const l of result.left) lines.push(`- ${l.path}: ${l.why}`);
  }
  if (result.done.length) {
    lines.push('', 'Done:');
    for (const d of result.done) lines.push(`- ${d}`);
  }
  if (result.notes.length) {
    lines.push('', 'Left by hand:');
    for (const n of result.notes) lines.push(`- ${n}`);
  }
  lines.push(
    '',
    applied
      ? `${new Set([...result.changes.map((c) => c.path), ...result.moves.map((m) => m.to)]).size} file(s) written.`
      : 'Nothing was written: run again with --apply to write it.',
  );
  return `${lines.join('\n')}\n`;
}
