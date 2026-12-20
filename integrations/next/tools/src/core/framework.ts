// framework: the @putnami/application release a project installs, and
// whether it runs the code a codemod emits. A migrated route handler returns a
// Fetch Response from an endpoint, which a release before the one below
// serializes as JSON: every route would answer 200 {} and still build.
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';

/** The first @putnami/application build whose endpoint sends a returned Fetch
 * Response as is: the canary build of 2026-12-18 10:26:47 UTC, so 0.7.2 and
 * every later release. A pull request preview of 0.7.2 orders after it and
 * passes, whatever its base. */
export const RESPONSE_PASSTHROUGH = '0.7.2-20261218102647-0';

/** The version of @putnami/application installed for a project of the
 * workspace at root: the package.json of the nearest node_modules copy, from
 * the project up to the workspace root. Null when none is installed. */
export function installedApplication(root: string, project: string): string | null {
  let dir = join(root, project);
  for (;;) {
    const manifest = join(dir, 'node_modules', '@putnami', 'application', 'package.json');
    if (existsSync(manifest)) {
      const version = (JSON.parse(readFileSync(manifest, 'utf8')) as { version?: unknown }).version;
      return typeof version === 'string' ? version : null;
    }
    if (relative(root, dir) === '') return null;
    dir = dirname(dir);
  }
}

/** Throws, naming what to run, unless the project installs an
 * @putnami/application that sends a returned Response as is. */
export function requireResponsePassthrough(root: string, project: string): void {
  const version = installedApplication(root, project);
  if (version === null)
    throw new Error(
      `${project} has no @putnami/application installed, so migrate cannot tell whether its endpoints send a returned Response as is: run putnami install, then migrate again`,
    );
  if (compareVersions(version, RESPONSE_PASSTHROUGH) < 0)
    throw new Error(
      `${project} installs @putnami/application ${version}, whose endpoints answer a returned Response as JSON, so a migrated route handler would answer 200 {}: it needs ${RESPONSE_PASSTHROUGH} or later. Run putnami upgrade --deps, with --channel canary while no release carries it, then migrate again`,
    );
}

/** Orders two semantic versions by semver precedence: negative when a is
 * older. A pre-release is older than its release; its dot-separated
 * identifiers compare numerically when both are numbers, a number before a
 * name, and in ASCII order otherwise. */
export function compareVersions(a: string, b: string): number {
  const parse = (v: string) => {
    const [core = '', pre] = v.replace(/^v/, '').split('+')[0]?.split(/-(.*)/s) ?? [];
    return { core: core.split('.').map((n) => Number.parseInt(n, 10) || 0), pre: pre ? pre.split('.') : [] };
  };
  const x = parse(a);
  const y = parse(b);
  for (let i = 0; i < 3; i++) {
    const d = (x.core[i] ?? 0) - (y.core[i] ?? 0);
    if (d !== 0) return d;
  }
  if (!x.pre.length || !y.pre.length) return (x.pre.length ? -1 : 0) + (y.pre.length ? 1 : 0);
  for (let i = 0; i < Math.max(x.pre.length, y.pre.length); i++) {
    const p = x.pre[i];
    const q = y.pre[i];
    if (p === undefined) return -1;
    if (q === undefined) return 1;
    const pn = /^\d+$/.test(p);
    const qn = /^\d+$/.test(q);
    if (pn && qn) {
      const d = Number(p) - Number(q);
      if (d !== 0) return d;
    } else if (pn !== qn) {
      return pn ? -1 : 1;
    } else if (p !== q) {
      return p < q ? -1 : 1;
    }
  }
  return 0;
}
