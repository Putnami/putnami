/**
 * Reads the committed TypeScript templates when @putnami/create is built.
 *
 * `templates.ts` imports this module with `{ type: 'macro' }`: Bun runs it
 * while it bundles the package and inlines the value it returns, so the
 * published JavaScript holds every template file and reads nothing from disk.
 * The templates under `typescript/templates/` stay the one source that
 * `putnami projects create` and `bun create @putnami` render.
 */
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative, sep } from 'node:path';

/** The template manifest a render skips: metadata, not project content. */
export const TEMPLATE_MANIFEST = 'putnami.template.json';

/**
 * The root entries a template archive leaves out and a render skips, besides
 * every name that starts with a dot: IsTemplateRootPackagingExclusion in
 * protocols/template/template.go, which a test compares with this copy.
 */
export const TEMPLATE_ROOT_EXCLUSIONS: readonly string[] = [
  'node_modules',
  'putnami.json',
  'putnami.features.json',
  'features',
  'specs',
  'specs.baseline.json',
  'putnami.verdict-policy.json',
];

/** A committed template, as the package holds it. */
export interface TemplateSource {
  /** The template name its manifest declares, such as `typescript-web`. */
  name: string;
  /** The description its manifest declares. */
  description: string;
  /** Every file a render reads, by slash-separated path from the template root. */
  files: Record<string, string>;
}

/** Reports whether a root entry of a template stays out of what it renders. */
export function isRootExclusion(name: string): boolean {
  return name.startsWith('.') || name === TEMPLATE_MANIFEST || TEMPLATE_ROOT_EXCLUSIONS.includes(name);
}

/**
 * Reads the template directory `dir`, relative to the directory that holds
 * this module, into a {@link TemplateSource}. A file that is not UTF-8 text
 * fails the read: the package holds templates as strings.
 */
export function readTemplateSource(dir: string): TemplateSource {
  const root = join(import.meta.dir, dir);
  const manifest = JSON.parse(readFileSync(join(root, TEMPLATE_MANIFEST), 'utf8')) as {
    name: string;
    description: string;
  };
  const files: Record<string, string> = {};
  const walk = (current: string): void => {
    for (const entry of readdirSync(current, { withFileTypes: true }).sort((a, b) => (a.name < b.name ? -1 : 1))) {
      const path = join(current, entry.name);
      const rel = relative(root, path).split(sep).join('/');
      if (current === root && isRootExclusion(entry.name)) {
        continue;
      }
      if (entry.isDirectory()) {
        walk(path);
      } else if (entry.isFile()) {
        const bytes = readFileSync(path);
        const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
        files[rel] = text;
      }
    }
  };
  walk(root);
  return { name: manifest.name, description: manifest.description, files };
}

/**
 * Reads the UTF-8 text file `path`, relative to the directory that holds this
 * module, when the package is built.
 */
export function readText(path: string): string {
  return readFileSync(join(import.meta.dir, path), 'utf8');
}
