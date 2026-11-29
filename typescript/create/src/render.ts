/**
 * The render rules of the CLI (tooling/cli/internal/template/render.go),
 * applied to a template the package holds as strings.
 */
import type { TemplateSource } from './templates.macro';

/** The variables a template may name as `<%= name %>`. */
export interface RenderVars {
  projectName: string;
  projectPath: string;
  projectModule: string;
  putnamiVersion: string;
  workspaceRelativePath: string;
}

/** The suffix of a file whose placeholders a render substitutes. */
export const TEMPLATE_SUFFIX = '.template';

/** The directory name a render replaces with the project module. */
export const MODULE_SEGMENT = '__module__';

/** The scope of the framework packages a create pins. */
export const FRAMEWORK_SCOPE = '@putnami/';

/**
 * Replaces each `<%= name %>` placeholder with its variable, as EvalTemplate
 * does: a variable with an empty value leaves its placeholder in place.
 */
export function evalTemplate(content: string, vars: RenderVars): string {
  let out = content;
  for (const [key, value] of Object.entries(vars)) {
    if (value !== '') {
      out = out.split(`<%= ${key} %>`).join(value);
    }
  }
  return out;
}

/** Converts a project name to a module name, as NormalizeProjectModule does. */
export function normalizeProjectModule(name: string): string {
  let normalized = '';
  for (const char of name.replaceAll('@', '').toLowerCase()) {
    normalized += /[a-z0-9_]/.test(char) ? char : '_';
  }
  normalized = normalized.replaceAll('__', '_').replace(/^_+|_+$/g, '');
  if (normalized === '') {
    return 'pkg';
  }
  return /^[0-9]/.test(normalized) ? `pkg_${normalized}` : normalized;
}

/**
 * Renders a template into project files, by slash-separated path: a `.template`
 * file has its placeholders substituted and its suffix stripped, a
 * `__module__` segment takes the project module, and every other file is
 * copied unchanged.
 */
export function renderTemplate(template: TemplateSource, vars: RenderVars): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [path, content] of Object.entries(template.files)) {
    const target = path.replaceAll(MODULE_SEGMENT, vars.projectModule);
    if (target.endsWith(TEMPLATE_SUFFIX)) {
      out[target.slice(0, -TEMPLATE_SUFFIX.length)] = evalTemplate(content, vars);
    } else {
      out[target] = content;
    }
  }
  return out;
}

/** A framework package a template names and the create package does not pin. */
export class UnpinnedFrameworkPackageError extends Error {
  constructor(readonly packages: readonly string[]) {
    super(
      `@putnami/create pins no version of ${packages.join(', ')}, which the template names; ` +
        'install a @putnami/create published by the release that ships them',
    );
    this.name = 'UnpinnedFrameworkPackageError';
  }
}

const DEPENDENCY_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'] as const;

/**
 * Pins every `@putnami/*` dependency of a rendered package.json to the version
 * `versions` names, whatever its specifier (a template names the framework
 * through `catalog:` so a workspace keeps its catalog as the version policy).
 * Throws {@link UnpinnedFrameworkPackageError} when a framework package has no
 * version, or a version that is still a workspace or catalog selector.
 */
export function pinFrameworkDependencies(packageJson: string, versions: Readonly<Record<string, string>>): string {
  const manifest = JSON.parse(packageJson) as Record<string, unknown>;
  const unpinned: string[] = [];
  for (const field of DEPENDENCY_FIELDS) {
    const deps = manifest[field];
    if (!deps || typeof deps !== 'object') {
      continue;
    }
    for (const name of Object.keys(deps)) {
      if (!name.startsWith(FRAMEWORK_SCOPE)) {
        continue;
      }
      const version = versions[name];
      if (!version || version.startsWith('workspace:') || version.startsWith('catalog:')) {
        unpinned.push(name);
        continue;
      }
      (deps as Record<string, string>)[name] = version;
    }
  }
  if (unpinned.length > 0) {
    throw new UnpinnedFrameworkPackageError([...new Set(unpinned)].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)));
  }
  return `${JSON.stringify(manifest, null, 2)}\n`;
}
