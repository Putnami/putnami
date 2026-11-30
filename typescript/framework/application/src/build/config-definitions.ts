/**
 * The config definitions a build without the CLI asserts at start.
 *
 * `putnami build` reads them from the capability manifest, which the
 * capability producer publishes only from the CLI's build stamp. Without the
 * stamp, the producer writes their paths here instead, collected at the same
 * point and by the same walk as the manifest's, and `putnami-build` reads them
 * back, so both executables refuse to start on the same missing definition.
 */
import { randomBytes } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { robustRemoveSync, robustRenameSync } from '@putnami/runtime/robustio';

/** Where the producer writes the paths, relative to the project. */
export const CONFIG_DEFINITIONS_PATH = '.gen/config-definitions.json';

/** Write the config definition paths, sorted by UTF-8 bytes, one JSON array. */
export function writeConfigDefinitionPaths(projectRoot: string, paths: readonly string[]): string {
  const target = join(projectRoot, CONFIG_DEFINITIONS_PATH);
  mkdirSync(dirname(target), { recursive: true });
  const sorted = [...new Set(paths)].sort((a, b) => Buffer.compare(Buffer.from(a), Buffer.from(b)));
  const tmp = `${target}.${randomBytes(6).toString('hex')}.tmp`;
  try {
    writeFileSync(tmp, `${JSON.stringify(sorted, null, 2)}\n`);
    robustRenameSync(tmp, target);
  } catch (error) {
    rmSync(tmp, { force: true });
    throw error;
  }
  return target;
}

/** Remove the paths a previous run wrote. */
export function removeConfigDefinitionPaths(projectRoot: string): void {
  robustRemoveSync(join(projectRoot, CONFIG_DEFINITIONS_PATH));
}

/**
 * The config definition paths the generate step wrote, or none when it wrote
 * no file: a project with no Application declares none.
 */
export function readConfigDefinitionPaths(projectRoot: string): string[] {
  const path = join(projectRoot, CONFIG_DEFINITIONS_PATH);
  if (!existsSync(path)) return [];
  let parsed: unknown;
  try {
    parsed = JSON.parse(readFileSync(path, 'utf8'));
  } catch (error) {
    throw new Error(`invalid config definitions at ${path}: ${(error as Error).message}`);
  }
  if (!Array.isArray(parsed) || parsed.some((item) => typeof item !== 'string' || item === '')) {
    throw new Error(`invalid config definitions at ${path}: expected an array of config paths`);
  }
  return parsed as string[];
}
