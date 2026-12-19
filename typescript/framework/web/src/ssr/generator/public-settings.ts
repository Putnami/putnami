import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { joinPath } from '@putnami/utils';

/**
 * The public settings of an application, `putnami.react.public` of its
 * configuration: values that client code reads as `process.env.<name>`, at
 * module scope too.
 *
 * - The production client build inlines each one where the code reads it
 *   (Bun's `define`): the bundle holds the value, never a `process` read. The
 *   configuration file that sets it is an input of the build, so a new value
 *   builds again.
 * - Under the development server, the client entry imports the public
 *   settings module before any other module: it sets `process.env` in the
 *   browser, with `process.browser` true, as the browser builds of Node
 *   modules expect.
 * - On the server, the generated application imports that module first too:
 *   the render reads the value the client reads.
 *
 * No other variable reaches a bundle: a name the block does not list stays a
 * `process.env` read, which the build warns of (`web.client-env-read`).
 *
 * The block is read from `conf/.env.yaml` alone, as written: that file is an
 * input of the build, so its key holds every value the bundle inlines. A
 * machine's local or secret configuration, an environment interpolation or
 * another configuration source would put a value in the bundle that the key
 * does not hold, so the block anywhere else fails the build.
 */
export type PublicSettings = Readonly<Record<string, string>>;

/** The module, beside the generated application, that sets the public settings in `process.env`. */
export const PUBLIC_SETTINGS_MODULE = '.react-public.gen.ts';

/** A name `process.env.<name>` can read, which the build inlines. */
const PUBLIC_NAME = /^[A-Za-z_$][\w$]*$/;

/**
 * The public settings a configuration gives, checked: each name reads as
 * `process.env.<name>`, and each value is a string. `NODE_ENV` is the build's.
 */
export function publicSettingsOf(value: unknown): PublicSettings {
  if (value === undefined || value === null) return {};
  if (typeof value !== 'object' || Array.isArray(value)) {
    throw new Error('putnami.react.public must map each public name to a string value');
  }
  const settings: Record<string, string> = {};
  for (const [name, setting] of Object.entries(value)) {
    if (!PUBLIC_NAME.test(name)) {
      throw new Error(
        `putnami.react.public.${name}: a public name reads as process.env.<name>, so it is an identifier such as basePath`,
      );
    }
    if (name === 'NODE_ENV') {
      throw new Error('putnami.react.public.NODE_ENV: the client build sets NODE_ENV itself');
    }
    if (typeof setting !== 'string') {
      throw new Error(`putnami.react.public.${name}: a public value is a string, as an environment variable is`);
    }
    settings[name] = setting;
  }
  return settings;
}

/** The configuration file the public settings are read from, relative to the project root. */
export const PUBLIC_SETTINGS_FILE = 'conf/.env.yaml';

/** `putnami.react.public` of a parsed configuration document, or `undefined`. */
function publicBlockOf(document: unknown): unknown {
  const putnami = (document as { putnami?: { react?: { public?: unknown } } } | null | undefined)?.putnami;
  return putnami?.react?.public;
}

/**
 * The parsed YAML document at `path`, `undefined` when there is no such file.
 * A file that does not parse is `undefined` when `lenient`, as the
 * configuration loader ignores it; otherwise it fails, naming the file.
 */
function readYaml(path: string, lenient = false): unknown {
  if (!existsSync(path)) return undefined;
  try {
    return Bun.YAML.parse(readFileSync(path, 'utf8'));
  } catch (error) {
    if (lenient) return undefined;
    throw new Error(`${path} does not parse as YAML: ${error instanceof Error ? error.message : String(error)}`);
  }
}

/**
 * The public settings of the project at `projectRoot`: `putnami.react.public`
 * of `conf/.env.yaml`, as written. Throws, naming the place, when another
 * configuration file or `putnami.json` sets the block, when a value holds an
 * interpolation, or when the configuration the generate step resolved, in
 * `resolved`, gives the block other values.
 *
 * @param generationBlock - The block `putnami.json` or `package.json#putnami` gives the generate step.
 */
export function readPublicSettings(projectRoot: string, resolved: unknown, generationBlock: unknown): PublicSettings {
  const elsewhere = `putnami.react.public is read from ${PUBLIC_SETTINGS_FILE} alone, which the build's cache key holds`;
  const confDir = joinPath(projectRoot, 'conf');
  if (existsSync(confDir)) {
    for (const name of readdirSync(confDir).sort()) {
      if (name === '.env.yaml' || !/\.ya?ml$/.test(name)) continue;
      if (publicBlockOf(readYaml(joinPath(confDir, name), true)) !== undefined) {
        throw new Error(`conf/${name} sets putnami.react.public: ${elsewhere}; move it there`);
      }
    }
  }
  if (generationBlock !== undefined) {
    throw new Error(`putnami.json or package.json#putnami sets react.public: ${elsewhere}; move it there`);
  }
  const settings = publicSettingsOf(publicBlockOf(readYaml(joinPath(projectRoot, PUBLIC_SETTINGS_FILE))));
  for (const [name, value] of Object.entries(settings)) {
    if (value.includes('${')) {
      throw new Error(
        `${PUBLIC_SETTINGS_FILE}: putnami.react.public.${name} reads a variable: a public value is written as it is, since the build's cache key holds the file, not the variable`,
      );
    }
  }
  if (JSON.stringify(publicSettingsOf(resolved)) !== JSON.stringify(settings)) {
    throw new Error(
      `another configuration source, such as CONFIG_DATA, gives putnami.react.public other values: ${elsewhere}`,
    );
  }
  return settings;
}

/** The `define` entries a production client build inlines the public settings with. */
export function publicSettingsDefine(settings: PublicSettings): Record<string, string> {
  return Object.fromEntries(
    Object.entries(settings).map(([name, value]) => [`process.env.${name}`, JSON.stringify(value)]),
  );
}

/** The source of the public settings module: it sets each value in `process.env`, a browser's included. */
export function publicSettingsModuleSource(settings: PublicSettings): string {
  return [
    '// generated by the ReactPlugin: the public settings of putnami.react.public, as process.env values',
    'const scope = globalThis as { process?: { env: Record<string, string | undefined>; browser?: boolean } };',
    'scope.process ??= { env: {}, browser: true };',
    `Object.assign(scope.process.env, ${JSON.stringify(settings)});`,
    'export {};',
    '',
  ].join('\n');
}

/** Writes the public settings module into `dir`, the folder of the generated application. */
export function writePublicSettingsModule(dir: string, settings: PublicSettings): string {
  const path = joinPath(dir, PUBLIC_SETTINGS_MODULE);
  const source = publicSettingsModuleSource(settings);
  // Written only when it changes: a watcher of the generated folder sees no edit.
  if (existsSync(path) && readFileSync(path, 'utf8') === source) return path;
  mkdirSync(dir, { recursive: true });
  writeFileSync(path, source);
  return path;
}
