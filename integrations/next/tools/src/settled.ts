// What the Putnami project settles already, which the plan and migrate no
// longer list: the public values its configuration declares and the scan roots
// its main.ts serves.
import { existsSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { YAML } from 'bun';
import { walkFiles } from './core/files';

/** The names conf/.env.yaml of the project declares under
 * putnami.react.public. */
export function declaredPublic(root: string, project: string): Set<string> {
  let conf: unknown;
  try {
    conf = YAML.parse(readFileSync(join(root, project, 'conf/.env.yaml'), 'utf8'));
  } catch {
    // no file, or one the build reports
    return new Set();
  }
  for (const key of ['putnami', 'react', 'public'])
    conf = typeof conf === 'object' && conf !== null ? (conf as Record<string, unknown>)[key] : undefined;
  return new Set(typeof conf === 'object' && conf !== null ? Object.keys(conf) : []);
}

/** The steps that serve the endpoints of the project's scan roots, src/api and
 * src/routes, which its main.ts does not take yet. */
export function mountSteps(root: string, project: string): { api?: string; routes?: string } {
  const main = join(root, project, 'src/main.ts');
  // a comment serves nothing
  const text = existsSync(main) ? readFileSync(main, 'utf8').replace(/\/\*[\s\S]*?\*\/|(^|\s)\/\/[^\n]*/g, '') : '';
  const out: { api?: string; routes?: string } = {};
  if (!/\bapi\(\s*\{[^}]*\bprefix\s*:\s*(['"`])\/api\1/.test(text))
    out.api = `${project}/src/main.ts: mount src/api with api({ prefix: '/api' }): mapping.md#route-handlers`;
  if (!/\bapi\(\s*\{[^}]*\bscanPath\b[^}]*\broutes\b/.test(text))
    out.routes = `${project}/src/main.ts: serve src/routes with api({ scanPath }) without prefix: mapping.md#route-handlers`;
  return out;
}

/** Whether a scan root of the project holds a route already. */
export function holdsRoute(root: string, dir: string): boolean {
  return walkFiles(root, dir).some((f) => /^route\.(t|j)sx?$/.test(posix.basename(f)));
}
