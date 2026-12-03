/**
 * The throwaway workspace a measurement runs in.
 *
 * A developer creates a project from a template, then runs `putnami install`,
 * `putnami serve`, `putnami build` and `putnami test` on it. The benchmark
 * does the same against the tree it measures, not a release:
 *
 * - the CLI is the one `./putnamiw` builds from this repository;
 * - the workspace loads the TypeScript extension and the extension it
 *   requires from their source: links, at the paths this repository gives
 *   them, to the run's private copy of the files Git tracks in them and in
 *   the local Go modules they replace (copySources), so the CLI prepares
 *   their runtime from that source, and nothing a run does reaches the
 *   repository;
 * - the framework packages come from archives `bun pm pack` made of the tree,
 *   which the root package.json names in its catalog and its overrides, so
 *   `bun install` installs them as it would install a release.
 *
 * Nothing it writes lives outside the workspace directory, except the caches
 * the CLI and Bun keep in the user's home.
 */
import { createHash } from 'node:crypto';
import {
  copyFileSync,
  existsSync,
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  readlinkSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { dirname, join, posix } from 'node:path';

/** The extensions a TypeScript template project needs: the TypeScript extension and the one it requires. */
export const SOURCE_EXTENSIONS: readonly string[] = ['/typescript/extension', '/tooling/dev'];

/**
 * The extensions a task's workspace may also load (Task.extensions in
 * src/corpus.ts). The workspace links their source like the source
 * extensions', but loads them only when the task asks: the client generator,
 * which generates a client project from its provider's contract.
 */
export const PROJECT_EXTENSIONS: readonly string[] = ['/tooling/clientgen-extension'];

/**
 * The templates of the tree, which a workspace that starts with no project
 * links where the CLI discovers a workspace's own templates
 * (`<domain>/templates/*`), so `putnami projects create` renders the tree's
 * templates, not a release's.
 */
export const TEMPLATE_TREE = 'typescript/templates';

/** The project a workspace holds, at this path and with this name. */
export const PROJECT = 'app';

/**
 * The root entries a template render skips: its manifest, every dotfile and
 * the template project's own declarations (TEMPLATE_ROOT_EXCLUSIONS in
 * typescript/templates/proof/test/harness.ts, which replays the CLI's render).
 */
const ROOT_EXCLUSIONS: readonly string[] = [
  'putnami.template.json',
  'node_modules',
  'putnami.json',
  'putnami.features.json',
  'features',
  'specs',
  'specs.baseline.json',
  'putnami.verdict-policy.json',
];

/** The .gitignore `putnami init` writes, which the Biome configuration reads. */
const GITIGNORE =
  'node_modules\ndist\n.putnami\ncoverage\n.gen\n.generated\n.DS_Store\n.env.local.yaml\n.env.prod.yaml\n';

/** The CLI of the tree, and the Go toolchain its source extensions compile with. */
export interface Cli {
  path: string;
  /** The content key `./putnamiw` built the CLI under: two runs with one key ran one CLI. */
  key: string;
  /** The Go toolchain the repository's lock pins, which the source extensions compile with. */
  goVersion?: string;
  /** The directory of the managed Go toolchain to put first on PATH, when the CLI has installed one. */
  goBin?: string;
}

/** Builds or reuses the CLI of `root` with `./putnamiw --print-engine`. */
export function resolveCli(root: string): Cli {
  const result = Bun.spawnSync([join(root, 'putnamiw'), '--print-engine'], {
    cwd: root,
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const lines = result.stdout.toString().trim().split('\n');
  const engine = parseEngine(lines[lines.length - 1] ?? '');
  if (result.exitCode !== 0 || engine === undefined) {
    throw new Error(`./putnamiw --print-engine failed: ${result.stderr.toString()}`);
  }
  const goVersion = lockedGoVersion(root);
  const home = process.env['PUTNAMI_HOME'] ?? join(homedir(), '.putnami');
  const goBin = goVersion ? join(home, 'toolchains', 'go', `go-${goVersion}`, 'go', 'bin') : undefined;
  return {
    ...engine,
    ...(goVersion ? { goVersion } : {}),
    ...(goBin && existsSync(goBin) ? { goBin } : {}),
  };
}

/** Reads the engine path and key `./putnamiw --print-engine` prints as JSON. */
export function parseEngine(line: string): { path: string; key: string } | undefined {
  try {
    const value = JSON.parse(line) as { path?: unknown; key?: unknown };
    return typeof value.path === 'string'
      ? { path: value.path, key: typeof value.key === 'string' ? value.key : '' }
      : undefined;
  } catch {
    return undefined;
  }
}

function readLock(root: string): { toolchains?: Record<string, { version?: string }> } {
  return JSON.parse(readFileSync(join(root, 'putnami.lock.json'), 'utf8'));
}

function lockedGoVersion(root: string): string | undefined {
  return readLock(root).toolchains?.['go']?.version;
}

/** The render variables of the CLI (tooling/cli/internal/template/render.go). */
export interface RenderVars {
  projectName: string;
  projectPath: string;
  projectModule: string;
  putnamiVersion: string;
  workspaceRelativePath: string;
}

/**
 * Renders a template as the CLI does: a depth-first walk that skips the root
 * exclusions, turns `__module__` in a path into `projectModule`, and
 * substitutes `<%= name %>` in a `.template` file, which loses its suffix.
 */
export function renderTemplate(src: string, dst: string, vars: RenderVars): void {
  const walk = (rel: string) => {
    for (const entry of readdirSync(join(src, rel), { withFileTypes: true })) {
      if (rel === '' && (entry.name.startsWith('.') || ROOT_EXCLUSIONS.includes(entry.name))) {
        continue;
      }
      const childRel = rel === '' ? entry.name : `${rel}/${entry.name}`;
      const target = join(dst, childRel.replaceAll('__module__', vars.projectModule));
      if (entry.isDirectory()) {
        mkdirSync(target, { recursive: true });
        walk(childRel);
        continue;
      }
      mkdirSync(dirname(target), { recursive: true });
      const data = readFileSync(join(src, childRel));
      if (target.endsWith('.template')) {
        writeFileSync(target.slice(0, -'.template'.length), substitute(data.toString('utf8'), vars));
      } else {
        writeFileSync(target, data);
      }
    }
  };
  mkdirSync(dst, { recursive: true });
  walk('');
}

/** Replaces each `<%= name %>` placeholder; one left over is an error, since it would reach the project as text. */
export function substitute(content: string, vars: RenderVars): string {
  let out = content;
  for (const [key, value] of Object.entries(vars)) {
    out = out.replaceAll(`<%= ${key} %>`, value);
  }
  const left = out.match(/<%=[^%]*%>/);
  if (left) {
    throw new Error(`placeholder ${left[0]} has no value`);
  }
  return out;
}

export interface WorkspaceOptions {
  /** The repository the benchmark measures. */
  root: string;
  /** The new, empty directory of the workspace. */
  dir: string;
  /**
   * The template directory to render the project from. Without one the
   * workspace holds no project yet, declares the project's path, and links
   * the tree's templates (TEMPLATE_TREE).
   */
  template?: string;
  /** The archive of each framework package, by name. */
  archives: ReadonlyMap<string, string>;
  /** The run's private copy of the source trees (copySources), which the workspace links to. */
  sources: string;
  /** More projects of the workspace, by their path in the project, such as a generated client nested in it. */
  projects?: readonly string[];
  /** More extensions the workspace loads, each one of PROJECT_EXTENSIONS. */
  extensions?: readonly string[];
}

/** Writes a workspace with one project rendered from the template, ready for `putnami install`. */
export function createWorkspace(options: WorkspaceOptions): string {
  const { root, dir, template, archives, sources } = options;
  const unknown = (options.extensions ?? []).filter((extension) => !PROJECT_EXTENSIONS.includes(extension));
  if (unknown.length > 0) {
    throw new Error(`a workspace loads no ${unknown.join(', ')}: the benchmark links ${PROJECT_EXTENSIONS.join(', ')}`);
  }
  const projects = [PROJECT, ...(options.projects ?? []).map((path) => posix.join(PROJECT, path))];
  mkdirSync(dir, { recursive: true });
  // The workspace links only the trees of the extensions it loads: a task that loads no more sees what it saw before.
  const trees = sourceTrees(sources, [...SOURCE_EXTENSIONS, ...(options.extensions ?? [])]);
  for (const tree of template === undefined ? [...trees, TEMPLATE_TREE] : trees) {
    const link = join(dir, tree);
    mkdirSync(dirname(link), { recursive: true });
    symlinkSync(join(sources, tree), link, 'junction');
  }
  writeFileSync(join(dir, '.gitignore'), GITIGNORE);
  writeJson(join(dir, 'putnami.workspace.json'), {
    name: 'dx-bench',
    includes: projects,
    extensions: [...SOURCE_EXTENSIONS, ...(options.extensions ?? [])],
  });
  writeJson(join(dir, 'putnami.lock.json'), { version: 5, extensions: {}, templates: {}, toolchains: {} });
  pinGoToolchain(root, dir);
  const files = Object.fromEntries([...archives].map(([name, archive]) => [name, `file:${archive}`]));
  writeJson(join(dir, 'package.json'), {
    name: 'dx-bench',
    private: true,
    workspaces: projects,
    catalog: files,
    overrides: files,
  });
  if (template !== undefined) {
    renderTemplate(template, join(dir, PROJECT), {
      projectName: PROJECT,
      projectPath: PROJECT,
      projectModule: PROJECT,
      putnamiVersion: 'latest',
      workspaceRelativePath: '..',
    });
  }
  const git = Bun.spawnSync(['git', 'init', '--quiet', dir]);
  if (git.exitCode !== 0) {
    throw new Error(`git init ${dir} failed: ${git.stderr.toString()}`);
  }
  return join(dir, PROJECT);
}

/**
 * Writes the run's private copy of the source trees of `root` into `dest`,
 * replacing whatever is there, and returns its digest. Every workspace of the
 * run links to this one copy: the links keep one path from round to round, so
 * the CLI prepares the extensions' runtime once, as it does for a workspace
 * that keeps its extensions, and nothing a run does through them reaches the
 * repository. A run that changes the copy fails its integrity check, and the
 * copy is written again before the next run.
 */
export function copySources(root: string, dest: string): string {
  rmSync(dest, { recursive: true, force: true });
  for (const tree of copiedTrees(root)) {
    copyTracked(root, tree, join(dest, tree));
  }
  return extensionDigest(dest);
}

/** The trees the run's copy holds: the source trees and the templates of the tree. */
export function copiedTrees(base: string): string[] {
  return [...sourceTrees(base), TEMPLATE_TREE];
}

/** Copies the files Git tracks under `path` of `root` to `dest`. */
export function copyTracked(root: string, path: string, dest: string): void {
  const prefix = path.replace(/^\//, '');
  const listing = Bun.spawnSync(['git', 'ls-files', '-z', '--', prefix], { cwd: root });
  const files = listing.stdout
    .toString()
    .split('\0')
    .filter((file) => file !== '');
  if (listing.exitCode !== 0 || files.length === 0) {
    throw new Error(`git ls-files ${path} in ${root} listed nothing: ${listing.stderr.toString()}`);
  }
  for (const file of files) {
    const target = join(dest, file.slice(prefix.length));
    mkdirSync(dirname(target), { recursive: true });
    copyFileSync(join(root, file), target);
  }
}

/**
 * The source trees a workspace copies: the source extensions and every local
 * Go module their go.mod files replace a dependency with, transitively, as
 * workspace-relative paths in name order. `base` is the repository, or a
 * workspace that holds the copies. `extensions` are the extensions whose
 * trees to list: by default every one the benchmark copies, the source
 * extensions and PROJECT_EXTENSIONS; a workspace links only those it loads.
 */
export function sourceTrees(
  base: string,
  extensions: readonly string[] = [...SOURCE_EXTENSIONS, ...PROJECT_EXTENSIONS],
): string[] {
  const seen = new Set<string>();
  const visit = (tree: string) => {
    if (seen.has(tree)) {
      return;
    }
    seen.add(tree);
    const goMod = join(base, tree, 'go.mod');
    if (!existsSync(goMod)) {
      return;
    }
    for (const target of localReplacements(readFileSync(goMod, 'utf8'))) {
      visit(posix.normalize(posix.join(tree, target)));
    }
  };
  for (const extension of extensions) {
    visit(extension.replace(/^\//, ''));
  }
  return [...seen].sort();
}

/** The relative paths the `replace` directives of a go.mod point at. */
export function localReplacements(goMod: string): string[] {
  const targets: string[] = [];
  for (const match of goMod.matchAll(/=>\s*(\.\.?\/[^\s]+)/g)) {
    targets.push(match[1] as string);
  }
  return targets;
}

/**
 * The SHA-256 of the source trees under `dir`, the run's copy: every file
 * under them, its path and its content, so a file an agent adds, changes or
 * removes there changes the digest.
 */
export function extensionDigest(dir: string): string {
  const hash = createHash('sha256');
  const walk = (rel: string) => {
    const entries = readdirSync(join(dir, rel), { withFileTypes: true }).sort((a, b) =>
      a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
    );
    for (const entry of entries) {
      const child = `${rel}/${entry.name}`;
      if (entry.isDirectory()) {
        walk(child);
      } else {
        hash.update(`${child}\0`);
        hash.update(readFileSync(join(dir, child)));
        hash.update('\0');
      }
    }
  };
  for (const tree of copiedTrees(dir)) {
    if (existsSync(join(dir, tree))) {
      walk(tree);
    }
  }
  return hash.digest('hex');
}

/**
 * The SHA-256 of what a workspace loads its extensions and its framework
 * from, which no step of a run may change: the run's copy of the source
 * trees, where each of the workspace's links points, the workspace manifest,
 * the `@putnami/*` entries of the root package.json's catalog and overrides,
 * and the content of every `@putnami/*` package installed for the project.
 * The lock is left out: `putnami install`, which an agent may run, rewrites
 * it, and the runner settles it before the checks. The project's own files
 * are not in it either.
 *
 * A workspace that starts with no project (`archived` given) has no package
 * installed yet, and `putnami projects create` lists the project its agent
 * makes: its integrity leaves out the projects the manifest lists, adds where
 * the templates link points, and holds, instead of the installed packages'
 * content, the name of each installed `@putnami/*` package whose content is
 * not the one its archive of the tree holds (`archived`, from
 * `packageDigest`), so a package the agent changed fails it.
 */
export function workspaceIntegrity(
  dir: string,
  sources: string,
  project = join(dir, PROJECT),
  archived?: ReadonlyMap<string, string>,
): string {
  const hash = createHash('sha256');
  hash.update(extensionDigest(sources));
  // The trees the workspace links: those of the extensions its manifest loads, as createWorkspace links them.
  const manifest = readManifestExtensions(dir);
  for (const tree of sourceTrees(sources, manifest)) {
    const path = join(dir, tree);
    const target = isLink(path) ? readlinkSync(path) : existsSync(path) ? 'not a link' : 'missing';
    hash.update(`\0${tree}\0${target}`);
  }
  if (archived) {
    const templates = join(dir, TEMPLATE_TREE);
    const target = isLink(templates) ? readlinkSync(templates) : existsSync(templates) ? 'not a link' : 'missing';
    hash.update(`\0${TEMPLATE_TREE}\0${target}`);
  }
  const read = (file: string) => {
    try {
      return JSON.parse(readFileSync(join(dir, file), 'utf8')) as Record<string, unknown>;
    } catch {
      return { unreadable: file };
    }
  };
  const pkg = read('package.json');
  const workspace = read('putnami.workspace.json');
  if (archived) {
    delete workspace['includes'];
    delete workspace['projects'];
  }
  hash.update(JSON.stringify([workspace, framework(pkg['catalog']), framework(pkg['overrides'])]));
  const installed = join(project, 'node_modules', '@putnami');
  if (existsSync(installed)) {
    for (const name of readdirSync(installed).sort()) {
      const real = realpathSync(join(installed, name));
      if (!archived) {
        hash.update(`\0@putnami/${name}\0`);
        digestTree(hash, real, '');
      } else if (archived.get(`@putnami/${name}`) !== packageDigest(real)) {
        hash.update(`\0changed @putnami/${name}`);
      }
    }
  }
  return hash.digest('hex');
}

/**
 * The SHA-256 of a package's files, but its nested node_modules and the
 * `.bun-tag` Bun writes at the root of a package it installs, so an installed
 * package and its unpacked archive digest alike.
 */
export function packageDigest(dir: string): string {
  const hash = createHash('sha256');
  digestTree(hash, dir, '', '/.bun-tag');
  return hash.digest('hex');
}

/** The source extensions a workspace's manifest loads, or the default source extensions when it names none it may. */
function readManifestExtensions(dir: string): string[] {
  try {
    const manifest = JSON.parse(readFileSync(join(dir, 'putnami.workspace.json'), 'utf8')) as { extensions?: unknown };
    const known = [...SOURCE_EXTENSIONS, ...PROJECT_EXTENSIONS];
    const listed = Array.isArray(manifest.extensions) ? manifest.extensions.filter((e) => known.includes(e)) : [];
    return [...new Set([...SOURCE_EXTENSIONS, ...listed])];
  } catch {
    return [...SOURCE_EXTENSIONS];
  }
}

/** The `@putnami/*` entries of a package.json map, in name order. */
function framework(value: unknown): [string, unknown][] {
  if (typeof value !== 'object' || value === null) {
    return [];
  }
  return Object.entries(value as Record<string, unknown>)
    .filter(([name]) => name.startsWith('@putnami/'))
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
}

/** Adds every file under `base/rel` but nested node_modules to `hash`, path and content, in name order. */
function digestTree(hash: ReturnType<typeof createHash>, base: string, rel: string, skip?: string): void {
  const entries = readdirSync(join(base, rel), { withFileTypes: true }).sort((a, b) =>
    a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
  );
  for (const entry of entries) {
    const child = `${rel}/${entry.name}`;
    if (entry.isDirectory()) {
      if (entry.name !== 'node_modules') {
        digestTree(hash, base, child, skip);
      }
    } else if (entry.isFile() && child !== skip) {
      hash.update(`${child}\0`);
      hash.update(readFileSync(join(base, child)));
      hash.update('\0');
    }
  }
}

function isLink(path: string): boolean {
  try {
    return lstatSync(path).isSymbolicLink();
  } catch {
    return false;
  }
}

/**
 * Pins in the workspace lock the Go toolchain this repository's lock pins. A
 * source extension compiles its runtime with the Go toolchain the lock pins,
 * and `putnami install` records only the toolchains of the projects, so a
 * step after an install pins it again.
 */
export function pinGoToolchain(root: string, dir: string): void {
  const path = join(dir, 'putnami.lock.json');
  const lock = JSON.parse(readFileSync(path, 'utf8')) as { toolchains?: Record<string, unknown> };
  lock.toolchains = { ...lock.toolchains, go: readLock(root).toolchains?.['go'] };
  writeJson(path, lock);
}

/** The Bun version a workspace's lock pins, which the CLI runs its TypeScript tasks with. */
export function lockedBunVersion(dir: string): string | undefined {
  const lock = JSON.parse(readFileSync(join(dir, 'putnami.lock.json'), 'utf8')) as {
    toolchains?: Record<string, { version?: string }>;
  };
  return lock.toolchains?.['bun']?.version;
}

/** Adds each framework package to the project's dependencies, resolved from the workspace catalog. */
export function addDependencies(project: string, dependencies: readonly string[]): void {
  if (dependencies.length === 0) {
    return;
  }
  const path = join(project, 'package.json');
  const pkg = JSON.parse(readFileSync(path, 'utf8')) as { dependencies?: Record<string, string> };
  const merged: Record<string, string> = { ...pkg.dependencies };
  for (const name of dependencies) {
    merged[name] = 'catalog:';
  }
  pkg.dependencies = Object.fromEntries(Object.entries(merged).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
  writeJson(path, pkg);
}

export function writeJson(path: string, value: unknown): void {
  writeFileSync(path, `${JSON.stringify(value, null, 2)}\n`);
}
