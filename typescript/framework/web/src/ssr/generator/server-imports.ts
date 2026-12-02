/**
 * Why a client build reached server-only code, and how to fix it.
 *
 * Bun stops a browser build that imports a Node.js builtin, and names the module that
 * imports it: a file of a package, far from the page whose import started the chain. The
 * client build worker (`client-build.worker.ts`) calls this on a failed build only: it
 * analyses the same entry in a build for Bun, walks the metafile's import graph from each
 * route module (a page) to a module that imports the refused builtin, and answers each chain
 * with the fix.
 */
import { builtinModules } from 'node:module';
import { isAbsolute, relative, resolve, sep } from 'node:path';
import type { BunPlugin } from 'bun';
import { canonicalPath } from './canonical-path';

/** The message Bun prints when a browser build imports a builtin. */
const BUILTIN_MESSAGE = /Browser build cannot import Node\.js builtin: "([^"]+)"/;

/**
 * The message Bun prints when a module imports a name another module lacks. A page that reaches a
 * server module through a package's browser entry fails this way: the browser entry lacks a name
 * the server module exports, and no builtin is imported before the link step stops.
 */
const LINK_MESSAGE = /^No matching export in /;

/** A module that imports a Node.js builtin the browser cannot run. */
export interface ServerImport {
  /** The builtin as the module wrote it, such as `async_hooks`. */
  builtin: string;
  /** The absolute path of the module that imports it. */
  importer: string;
}

/** The part of a Bun metafile the analysis reads. */
export interface ImportGraph {
  inputs?: Record<
    string,
    { imports?: { path: string; kind: string; original?: string; external?: boolean; entryPoint?: string }[] }
  >;
}

/** The builtin imports a failed build's messages report, each with its importing module. */
export function serverImportsOf(logs: readonly unknown[]): ServerImport[] {
  const found: ServerImport[] = [];
  for (const log of logs) {
    const message = log as { message?: string; position?: { file?: string } | null };
    const builtin = BUILTIN_MESSAGE.exec(message.message ?? '')?.[1];
    const file = message.position?.file;
    if (builtin && file) found.push({ builtin, importer: canonicalPath(file) });
  }
  return found;
}

/** A module that imports a name another module lacks, as a failed build's messages report it. */
export interface MissingExport {
  /** The absolute path of the module that imports the absent name. */
  file: string;
  name: string;
  /** The module that lacks it, as Bun names it: a path from the working directory. */
  from?: string;
}

/** The missing-export messages of a failed build, with the module that imports the absent name. */
export function linkErrorsOf(logs: readonly unknown[]): MissingExport[] {
  const errors: MissingExport[] = [];
  for (const log of logs) {
    const message = log as { message?: string; position?: { file?: string } | null };
    const file = message.position?.file;
    const name = /for import "([^"]+)"/.exec(message.message ?? '')?.[1] ?? '?';
    const from = /^No matching export in "([^"]+)"/.exec(message.message ?? '')?.[1];
    if (LINK_MESSAGE.test(message.message ?? '') && file) errors.push({ file: canonicalPath(file), name, from });
  }
  return errors;
}

/**
 * A plugin that records the path of each module a build loads, and loads none itself. The browser
 * build records what it really takes, even when it fails.
 */
export function recordLoadedModules(into: Set<string>): BunPlugin {
  return {
    name: 'putnami-record-loaded-modules',
    setup(build) {
      build.onLoad({ filter: /\.[cm]?[jt]sx?$/ }, (args) => {
        into.add(canonicalPath(args.path));
        return undefined;
      });
    },
  };
}

/**
 * Whether the chains explain a failed build's message: a builtin imported by a module that a named
 * page reaches, or a missing export of a module on a chain. The message of a module off every chain
 * stays, such as a mistyped name, or a builtin of a page the chains leave out.
 */
export function explainedByChains(log: unknown, chains: readonly ServerImportChain[]): boolean {
  const message = log as { message?: string; position?: { file?: string } | null };
  const text = message.message ?? '';
  const file = message.position?.file;
  if (!file) return false;
  const path = canonicalPath(file);
  if (BUILTIN_MESSAGE.test(text)) return chains.some((chain) => chain.reach?.has(path));
  if (!LINK_MESSAGE.test(text)) return false;
  return chains.some((chain) => chain.modules.some((module) => module.path === path));
}

/** One route module's way to server-only code. */
export interface ServerImportChain {
  /** The modules from the route module (the page) to the importer of the builtin, absolute. */
  modules: { path: string; specifier?: string }[];
  /** The builtin the chain ends on; absent when it ends on the module that imports a missing export. */
  builtin?: string;
  /** The name that module imports and its browser build lacks. */
  missing?: string;
  /** The module that lacks it, as Bun names it. */
  missingFrom?: string;
  /** Every module the route reaches in the browser build, absolute. */
  reach?: ReadonlySet<string>;
}

/** A builtin as the graph names it: `node:fs` and `fs` are one. */
const builtinName = (specifier: string): string => specifier.replace(/^node:/, '');

/** What Bun lists among Node's builtins that a project may install from npm or that is no builtin of Node's. */
const NOT_SERVER_ONLY = new Set(['bun', 'ws', 'undici']);

/** Whether a specifier in the graph names a Node.js builtin. */
const isBuiltin = (specifier: string): boolean => {
  const name = builtinName(specifier);
  return (
    !NOT_SERVER_ONLY.has(name) &&
    !specifier.startsWith('bun:') &&
    (specifier.startsWith('node:') || builtinModules.includes(name))
  );
};

const isRelative = (specifier: string | undefined): boolean =>
  specifier !== undefined && (specifier.startsWith('.') || specifier.startsWith('/'));

/**
 * The shortest chain from each route module (an import of the entry by a relative path: a page, a
 * layout) to a module that imports a builtin. The entry itself is no part of a chain. The graph is
 * the one of a build for Bun, whose version of a package may differ from the browser's: the walk
 * takes only modules the browser build loaded too (`loaded`), so a chain is one the browser takes.
 * The importers are the modules of that graph that import the builtins the browser build
 * refused, and the files it named when the graph holds them. A browser build that stopped at a
 * missing export names no builtin: the importers are then the modules that import any builtin, and
 * a chain counts only when it runs through a module of `through` (the files that import the absent
 * name), so a missing name in a page's own code leaves no chain, and it ends on the last of them.
 *
 * @param base What the metafile's relative paths are relative to: the working directory of the build.
 */
export function serverImportChains(
  graph: ImportGraph,
  entry: string,
  found: readonly ServerImport[],
  base: string,
  through: readonly MissingExport[] = [],
  loaded?: ReadonlySet<string>,
): ServerImportChain[] {
  // A build that recorded nothing says nothing of the browser's way.
  if (loaded && loaded.size === 0) return [];
  const inputs = graph.inputs ?? {};
  const keyOf = new Map<string, string>();
  for (const key of Object.keys(inputs)) keyOf.set(canonicalPath(resolve(base, key)), key);
  const start = keyOf.get(canonicalPath(entry));
  if (!start) return [];

  // The modules that import a refused builtin, with the builtin as written.
  const refused = new Set(found.map(({ builtin }) => builtinName(builtin)));
  const importers = new Map<string, string>();
  for (const [key, input] of Object.entries(inputs)) {
    const imported = (input.imports ?? []).find(
      ({ path, external }) => external && (found.length > 0 ? refused.has(builtinName(path)) : isBuiltin(path)),
    );
    if (imported) importers.set(key, imported.path);
  }
  for (const { importer, builtin } of found) {
    const key = keyOf.get(importer);
    if (key && !importers.has(key)) importers.set(key, builtin);
  }

  /** The modules a module imports: a dynamic import of a route is an external chunk named by its entry point. */
  const importsOf = (key: string) =>
    (inputs[key]?.imports ?? []).flatMap((imported) => {
      const target =
        imported.kind === 'dynamic-import' && imported.entryPoint
          ? imported.entryPoint
          : imported.external
            ? undefined
            : imported.path;
      return target && target in inputs ? [{ target, specifier: imported.original }] : [];
    });
  const entryImports = importsOf(start);
  const routes = entryImports.some(({ specifier }) => isRelative(specifier))
    ? entryImports.filter(({ specifier }) => isRelative(specifier))
    : entryImports;

  // A chain through a missing-export module must run through one of them.
  const waypoints = new Set(found.length > 0 ? [] : through.flatMap(({ file }) => keyOf.get(file) ?? []));
  if (found.length === 0 && waypoints.size === 0) return [];
  // Past a waypoint, the module lacks a name in the browser: what follows is its server build.
  const taken = (key: string, passed: boolean) =>
    !loaded || (passed && waypoints.size > 0) || loaded.has(canonicalPath(resolve(base, key)));

  const chains: ServerImportChain[] = [];
  const reported = new Set<string>();
  for (const route of routes) {
    if (reported.has(route.target)) continue;
    reported.add(route.target);
    // A breadth-first walk from the route module: the first way to a state is the shortest. A state
    // is a module and whether the walk has passed a waypoint.
    const stateOf = (key: string, passed: boolean) => `${passed ? 1 : 0}|${key}`;
    const startPassed = waypoints.size === 0 || waypoints.has(route.target);
    if (!taken(route.target, startPassed)) continue;
    const parent = new Map<string, { from: string; specifier?: string }>();
    const seen = new Set([stateOf(route.target, startPassed), stateOf(start, true)]);
    const queue = [{ key: route.target, passed: startPassed }];
    let hit: string | undefined;
    for (let i = 0; i < queue.length; i++) {
      const { key, passed } = queue[i] as { key: string; passed: boolean };
      if (passed && importers.has(key)) {
        hit = stateOf(key, passed);
        break;
      }
      for (const next of importsOf(key)) {
        const nextPassed = passed || waypoints.has(next.target);
        if (!taken(next.target, nextPassed)) continue;
        const state = stateOf(next.target, nextPassed);
        if (seen.has(state)) continue;
        seen.add(state);
        parent.set(state, { from: stateOf(key, passed), specifier: next.specifier });
        queue.push({ key: next.target, passed: nextPassed });
      }
    }
    if (!hit) continue;
    const modules: ServerImportChain['modules'] = [];
    for (let at: string | undefined = hit; at; at = parent.get(at)?.from) {
      const key = at.slice(at.indexOf('|') + 1);
      const specifier = key === route.target && !parent.has(at) ? route.specifier : parent.get(at)?.specifier;
      modules.unshift({ path: canonicalPath(resolve(base, key)), specifier });
    }
    if (found.length > 0) {
      // Every module the browser build takes from this route: the messages it explains.
      const reach = new Set<string>();
      const stack = [route.target];
      while (stack.length > 0) {
        const key = stack.pop() as string;
        const path = canonicalPath(resolve(base, key));
        if (reach.has(path)) continue;
        reach.add(path);
        for (const next of importsOf(key)) if (taken(next.target, false)) stack.push(next.target);
      }
      chains.push({ modules, builtin: importers.get(hit.slice(hit.indexOf('|') + 1)) as string, reach });
      continue;
    }
    // The browser build stopped at a missing export, not at a builtin: the chain ends on the module
    // that imports the absent name, which the server build of its package provides.
    let at = modules.length - 1;
    while (at > 0 && !through.some(({ file }) => file === modules[at]?.path)) at--;
    const lacking = through.find(({ file }) => file === modules[at]?.path);
    chains.push({ modules: modules.slice(0, at + 1), missing: lacking?.name, missingFrom: lacking?.from });
  }
  return chains;
}

/** The package a specifier names: `@scope/name` or `name`, without a subpath. */
function packageOf(specifier: string | undefined): string | undefined {
  if (!specifier || isRelative(specifier)) return undefined;
  const parts = specifier.split('/');
  return specifier.startsWith('@') ? parts.slice(0, 2).join('/') : parts[0];
}

/**
 * The names of a chain's hops: a module of the project by its path under the project root, the
 * modules of one package collapsed to the package's name.
 */
function hopNames(chain: ServerImportChain, projectRoot: string): { name: string; project: boolean }[] {
  const root = canonicalPath(projectRoot);
  const hops: { name: string; project: boolean }[] = [];
  let label: string | undefined;
  for (const { path, specifier } of chain.modules) {
    // A module of the project, not of a package installed under it.
    const under = relative(root, path);
    const inProject = !under.startsWith('..') && !isAbsolute(under) && !under.split(sep).includes('node_modules');
    const packageName = inProject ? undefined : (packageOf(specifier) ?? label);
    if (packageName) {
      label = packageName;
      if (hops[hops.length - 1]?.name !== packageName) hops.push({ name: packageName, project: false });
      continue;
    }
    label = undefined;
    const name = inProject ? under : relative(process.cwd(), path);
    hops.push({ name: name.split('\\').join('/'), project: inProject });
  }
  return hops;
}

/** The module a message names as lacking an export: its package when installed, else its path. */
function lackingModule(from: string | undefined): string {
  if (!from) return 'a module';
  const parts = from.split(/[\\/]/);
  const at = parts.lastIndexOf('node_modules');
  if (at < 0) return from;
  const name = parts[at + 1]?.startsWith('@') ? parts.slice(at + 1, at + 3).join('/') : parts[at + 1];
  return name ?? from;
}

/** The message of a client build that reaches server-only code, naming each page and its chain. */
export function formatServerImportError(chains: readonly ServerImportChain[], projectRoot: string): string {
  const lines: string[] = [
    'The client build failed: a page imports server-only code, which cannot run in the browser.',
    '',
  ];
  const culprits = new Set<string>();
  for (const chain of chains) {
    const hops = hopNames(chain, projectRoot);
    const page = hops[0]?.name ?? '(the client entry)';
    lines.push(
      chain.builtin
        ? `  ${page} reaches the Node.js builtin "${chain.builtin}":`
        : `  ${page} reaches server-only code:`,
    );
    lines.push(...hops.map((hop, i) => `    ${i === 0 ? '  ' : '-> '}${hop.name}`));
    lines.push(
      chain.builtin
        ? `    -> ${chain.builtin} (Node.js builtin)`
        : `       (imports "${chain.missing ?? '?'}", which ${lackingModule(chain.missingFrom)} lacks in its browser build)`,
      '',
    );
    // The last module of the project on the chain is the one that reaches the server code.
    const culprit = hops.filter((hop) => hop.project).pop();
    if (culprit && culprit.name !== page) culprits.add(culprit.name);
  }
  const shared = [...culprits].map((name) => `"${name}"`).join(', ');
  lines.push(
    "Besides the framework's client API, a page imports types and pure helpers only; its data reaches it through its loader.",
    `Use \`import type\` for types, and move the pure helpers a page imports${shared ? ` from ${shared}` : ''} ` +
      'to a module that imports no server code (for example src/lib/), leaving the server module to the loader.',
  );
  return lines.join('\n');
}
