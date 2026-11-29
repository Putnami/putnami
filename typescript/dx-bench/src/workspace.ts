/**
 * The throwaway workspace a measurement runs in.
 *
 * A developer creates a project from a template, then runs `putnami install`,
 * `putnami serve`, `putnami build` and `putnami test` on it. The benchmark
 * does the same against the tree it measures, not a release:
 *
 * - the CLI is the one `./putnamiw` builds from this repository;
 * - the workspace loads the TypeScript extension and the extension it
 *   requires from their source, through links at the paths this repository
 *   gives them, so the CLI prepares their runtime from that source;
 * - the framework packages come from archives `bun pm pack` made of the tree,
 *   which the root package.json names in its catalog and its overrides, so
 *   `bun install` installs them as it would install a release.
 *
 * Nothing it writes lives outside the workspace directory, except the caches
 * the CLI and Bun keep in the user's home.
 */
import { existsSync, mkdirSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs';
import { homedir } from 'node:os';
import { dirname, join } from 'node:path';

/** The extensions a TypeScript template project needs: the TypeScript extension and the one it requires. */
export const SOURCE_EXTENSIONS: readonly string[] = ['/typescript/extension', '/tooling/dev'];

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
  const version = lockedGoVersion(root);
  const home = process.env['PUTNAMI_HOME'] ?? join(homedir(), '.putnami');
  const goBin = version ? join(home, 'toolchains', 'go', `go-${version}`, 'go', 'bin') : undefined;
  return { path: engine, goBin: goBin && existsSync(goBin) ? goBin : undefined };
}

/** Reads the engine path `./putnamiw --print-engine` prints as JSON. */
export function parseEngine(line: string): string | undefined {
  try {
    const value = JSON.parse(line) as { path?: unknown };
    return typeof value.path === 'string' ? value.path : undefined;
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
  /** The template directory to render the project from. */
  template: string;
  /** The archive of each framework package, by name. */
  archives: ReadonlyMap<string, string>;
}

/** Writes a workspace with one project rendered from the template, ready for `putnami install`. */
export function createWorkspace(options: WorkspaceOptions): string {
  const { root, dir, template, archives } = options;
  mkdirSync(dir, { recursive: true });
  for (const extension of SOURCE_EXTENSIONS) {
    const link = join(dir, extension);
    mkdirSync(dirname(link), { recursive: true });
    symlinkSync(join(root, extension), link, 'junction');
  }
  writeFileSync(join(dir, '.gitignore'), GITIGNORE);
  writeJson(join(dir, 'putnami.workspace.json'), {
    name: 'dx-bench',
    includes: [PROJECT],
    extensions: SOURCE_EXTENSIONS,
  });
  writeJson(join(dir, 'putnami.lock.json'), { version: 5, extensions: {}, templates: {}, toolchains: {} });
  pinGoToolchain(root, dir);
  const files = Object.fromEntries([...archives].map(([name, archive]) => [name, `file:${archive}`]));
  writeJson(join(dir, 'package.json'), {
    name: 'dx-bench',
    private: true,
    workspaces: [PROJECT],
    catalog: files,
    overrides: files,
  });
  renderTemplate(template, join(dir, PROJECT), {
    projectName: PROJECT,
    projectPath: PROJECT,
    projectModule: PROJECT,
    putnamiVersion: 'latest',
    workspaceRelativePath: '..',
  });
  const git = Bun.spawnSync(['git', 'init', '--quiet', dir]);
  if (git.exitCode !== 0) {
    throw new Error(`git init ${dir} failed: ${git.stderr.toString()}`);
  }
  return join(dir, PROJECT);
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

export function writeJson(path: string, value: unknown): void {
  writeFileSync(path, `${JSON.stringify(value, null, 2)}\n`);
}
