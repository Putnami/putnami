import { readFileSync } from 'node:fs';
import { join } from 'node:path';

/** The package.json of @putnami/create, as committed. */
export interface CreateManifest {
  peerDependencies: Record<string, string>;
  peerDependenciesMeta: Record<string, { optional?: boolean }>;
}

export function createManifest(): CreateManifest {
  return JSON.parse(readFileSync(join(import.meta.dir, '..', 'package.json'), 'utf8')) as CreateManifest;
}

/**
 * The framework versions a release set would write: each package this one
 * pins, at a version of its own, so a test that mixes two packages up fails.
 */
export function pinnedFixture(): Record<string, string> {
  const names = Object.keys(createManifest().peerDependencies).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  return Object.fromEntries(names.map((name, index) => [name, `0.6.0-pin.${index}`]));
}
