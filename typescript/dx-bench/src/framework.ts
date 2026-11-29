import { existsSync, mkdirSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

/** A framework package of this repository, as its package.json declares it. */
export interface FrameworkPackage {
  name: string;
  version: string;
  dir: string;
}

/** Lists the packages under `<root>/typescript/framework`, in name order. */
export function listFrameworkPackages(root: string): FrameworkPackage[] {
  const base = join(root, 'typescript', 'framework');
  const packages: FrameworkPackage[] = [];
  for (const entry of readdirSync(base, { withFileTypes: true })) {
    const manifest = join(base, entry.name, 'package.json');
    if (!entry.isDirectory() || !existsSync(manifest)) {
      continue;
    }
    const pkg = JSON.parse(readFileSync(manifest, 'utf8')) as { name?: string; version?: string; private?: boolean };
    if (pkg.name && !pkg.private) {
      packages.push({ name: pkg.name, version: pkg.version ?? '0.0.0', dir: join(base, entry.name) });
    }
  }
  return packages.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}

/** The file name `bun pm pack` gives a package's archive. */
export function archiveName(pkg: Pick<FrameworkPackage, 'name' | 'version'>): string {
  return `${pkg.name.replace(/^@/, '').replace('/', '-')}-${pkg.version}.tgz`;
}

/**
 * Packs each package into `dest` with `bun pm pack`, which replaces every
 * `workspace:` range with the version, as a release does, and returns the
 * archive of each package by name. A workspace names every archive, so a
 * framework package any project needs installs from the tree, never from a
 * registry.
 */
export function packFramework(packages: readonly FrameworkPackage[], dest: string): Map<string, string> {
  mkdirSync(dest, { recursive: true });
  const archives = new Map<string, string>();
  for (const pkg of packages) {
    const result = Bun.spawnSync([process.execPath, 'pm', 'pack', '--destination', dest, '--quiet'], {
      cwd: pkg.dir,
      stdout: 'pipe',
      stderr: 'pipe',
    });
    const archive = join(dest, archiveName(pkg));
    if (result.exitCode !== 0 || !existsSync(archive)) {
      throw new Error(`bun pm pack ${pkg.name} failed: ${result.stderr.toString()}${result.stdout.toString()}`);
    }
    archives.set(pkg.name, archive);
  }
  return archives;
}
