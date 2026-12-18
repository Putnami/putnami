import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { basename, dirname, join, resolve } from 'node:path';
import { normalizeProjectModule, pinFrameworkDependencies, type RenderVars, renderTemplate } from './render';
import { DEFAULT_TEMPLATE, findTemplate, STANDALONE_TSCONFIG, TEMPLATES, type TemplateSource } from './templates';

/** The package this module ships in. */
export const PACKAGE_NAME = '@putnami/create';

/** The .gitignore a create writes: a template ships no root dotfile. */
export const GITIGNORE = `node_modules
dist
.gen
.putnami
coverage
.env.local.yaml
.env.prod.yaml
.secrets.*.yaml
.DS_Store
`;

/** A create the command refuses before it writes a file. */
export class CreateError extends Error {
  constructor(
    message: string,
    readonly fix: string,
  ) {
    super(message);
    this.name = 'CreateError';
  }
}

/** What a create renders and where. */
export interface CreateOptions {
  /** The project directory, absolute or relative to `cwd`. It must not exist, or be empty. */
  directory: string;
  /** The short template name or the name its manifest declares; `web` when absent. */
  template?: string;
  /** The package name; the directory name when absent. */
  name?: string;
  /** The exact version of each framework package, by package name. */
  versions: Readonly<Record<string, string>>;
  /** The version of @putnami/create, offered to templates as `putnamiVersion`. */
  putnamiVersion: string;
  /** A registry the @putnami scope resolves from, written to bunfig.toml. */
  registry?: string;
  /** The directory a relative `directory` resolves from; the process directory when absent. */
  cwd?: string;
}

/** A created project. */
export interface CreateResult {
  /** The absolute project directory. */
  directory: string;
  /** The package name. */
  name: string;
  /** The template it was rendered from. */
  template: TemplateSource;
  /** Every file written, by slash-separated path from the project directory, sorted. */
  files: string[];
}

/** Orders strings by UTF-16 code unit, whatever the locale. */
function byCodeUnit(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

const NPM_NAME = /^(?:@[a-z0-9-~][a-z0-9-._~]*\/)?[a-z0-9-~][a-z0-9-._~]*$/;

/** Reports whether `name` is a valid npm package name. */
export function isValidPackageName(name: string): boolean {
  return name.length > 0 && name.length <= 214 && NPM_NAME.test(name);
}

/**
 * The bunfig.toml that resolves the @putnami scope from `registry`, an http or
 * https URL, written as its normalized href in an escaped TOML string. Throws
 * {@link CreateError} for anything else.
 */
export function scopedBunfig(registry: string): string {
  let url: URL;
  try {
    url = new URL(registry);
  } catch {
    throw new CreateError(
      `--registry ${registry} is not a URL`,
      'pass the registry URL, such as https://npm.putnami.dev',
    );
  }
  if (url.protocol !== 'https:' && url.protocol !== 'http:') {
    throw new CreateError(`--registry ${registry} is not an http or https URL`, 'pass an https registry URL');
  }
  if (url.username !== '' || url.password !== '') {
    throw new CreateError(
      '--registry holds a user or a password, which bunfig.toml would keep in the project',
      'pass the registry URL alone, and give its credential to Bun through the environment or ~/.bunfig.toml',
    );
  }
  // The JSON string of an href is a valid TOML basic string: an href holds no
  // control character, and JSON escapes its quotes and backslashes.
  return `[install.scopes]\n"@putnami" = ${JSON.stringify(url.href)}\n`;
}

/**
 * Renders a template into a new project directory. It refuses an unknown
 * template, an invalid package name, a directory that exists and is not empty,
 * and a template that names a framework package `versions` does not pin, all
 * before it writes a file.
 */
export function createProject(options: CreateOptions): CreateResult {
  const templateName = options.template ?? DEFAULT_TEMPLATE;
  const template = findTemplate(templateName);
  if (!template) {
    throw new CreateError(
      `there is no template ${templateName}`,
      `pass --template ${Object.keys(TEMPLATES).join(' or --template ')}`,
    );
  }
  const directory = resolve(options.cwd ?? process.cwd(), options.directory);
  const name = options.name ?? basename(directory);
  if (!isValidPackageName(name)) {
    throw new CreateError(
      `${name} is not a valid npm package name`,
      'name the directory in lowercase letters, digits, hyphens, dots or underscores',
    );
  }
  if (existsSync(directory)) {
    if (!statSync(directory).isDirectory()) {
      throw new CreateError(`${directory} exists and is not a directory`, 'choose another directory');
    }
    if (readdirSync(directory).length > 0) {
      throw new CreateError(`${directory} is not empty`, 'choose a new or empty directory');
    }
  }
  const bunfig = options.registry === undefined ? undefined : scopedBunfig(options.registry);

  const vars: RenderVars = {
    projectName: name,
    projectPath: '.',
    projectModule: normalizeProjectModule(name),
    putnamiVersion: options.putnamiVersion,
    workspaceRelativePath: '.',
  };
  const files = renderTemplate(template, vars);
  if (files['package.json'] !== undefined) {
    files['package.json'] = pinFrameworkDependencies(files['package.json'], options.versions);
  }
  if (files['tsconfig.json'] !== undefined) {
    files['tsconfig.json'] = STANDALONE_TSCONFIG;
  }
  files['.gitignore'] ??= GITIGNORE;
  if (bunfig !== undefined) {
    files['bunfig.toml'] = bunfig;
  }

  const paths = Object.keys(files).sort(byCodeUnit);
  for (const path of paths) {
    const target = join(directory, ...path.split('/'));
    mkdirSync(dirname(target), { recursive: true });
    writeFileSync(target, files[path] as string);
  }
  return { directory, name, template, files: paths };
}

/** The version of the installed @putnami/create and the framework versions it pins. */
export interface PinnedVersions {
  version: string;
  versions: Record<string, string>;
}

/**
 * Reads the pinned versions from the package.json of the @putnami/create that
 * holds `from`: the nearest one at or above it whose name is the package's.
 * A published package pins each framework package in its optional peer
 * dependencies, which the release set fills with exact versions.
 */
export function readPinnedVersions(from: string = import.meta.dir): PinnedVersions {
  let dir = resolve(from);
  for (;;) {
    const candidate = join(dir, 'package.json');
    if (existsSync(candidate)) {
      const manifest = JSON.parse(readFileSync(candidate, 'utf8')) as {
        name?: string;
        version?: string;
        peerDependencies?: Record<string, string>;
      };
      if (manifest.name === PACKAGE_NAME) {
        return { version: manifest.version ?? '', versions: { ...manifest.peerDependencies } };
      }
    }
    const parent = dirname(dir);
    if (parent === dir) {
      throw new Error(`no package.json of ${PACKAGE_NAME} holds ${from}`);
    }
    dir = parent;
  }
}
