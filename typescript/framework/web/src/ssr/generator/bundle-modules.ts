/**
 * The modules a client bundle includes, and the development-only ones among them.
 *
 * A production client build folds `process.env.NODE_ENV` to `'production'`,
 * so a development aid behind that guard drops out of the bundle, and so does
 * a module only such an aid imports. The build records what each bundle
 * includes, from Bun's metafile, so a test can prove that no development-only
 * module reached it: an aid read through a guard the bundler cannot fold, or
 * imported unguarded, shows up here.
 */

/** The record the client build writes per bundle, under `.gen/putnami-web-bundles/`. */
export interface BundleModules {
  version: 1;
  /** The bundle's directory under the public folder (`react`, `react-islands`). */
  bundle: string;
  /** Every module with bytes in one of the bundle's files, sorted, relative to the workspace root. */
  modules: string[];
  /** The development-only modules among {@link modules}; a production bundle has none. */
  developmentOnly: string[];
}

/** The part of a Bun metafile the record reads. */
export interface BunMetafile {
  outputs?: Record<string, { inputs?: Record<string, { bytesInOutput?: number }> }>;
}

/**
 * Modules that belong to development only: a framework or application module
 * named `*.dev.*`, as its source (`.ts`, `.tsx`) or once published (`.js`,
 * `.jsx`, `.mjs`, `.cjs`); a package's development build, as a file
 * (`*.development.js`, as React ships one beside each production build) or as
 * a folder (`development/*.js`, as React Router ships one beside
 * `production/`); and React's development JSX runtime in any of its builds,
 * whose production build exports no `jsxDEV`.
 */
const DEVELOPMENT_ONLY = [
  /\.dev\.(tsx?|jsx?|mjs|cjs)$/,
  /\.development\.[cm]?js$/,
  /(^|\/)development\/[^/]+\.[cm]?js$/,
  /(^|\/)(react-)?jsx-dev-runtime[^/]*$/,
];

export function isDevelopmentOnlyModule(path: string): boolean {
  return DEVELOPMENT_ONLY.some((pattern) => pattern.test(path));
}

/** The modules with bytes in any output of a metafile, sorted and without duplicates. */
export function includedModules(metafile: BunMetafile): string[] {
  const modules = new Set<string>();
  for (const output of Object.values(metafile.outputs ?? {})) {
    for (const [path, input] of Object.entries(output.inputs ?? {})) {
      if ((input.bytesInOutput ?? 0) > 0) modules.add(path);
    }
  }
  return [...modules].sort();
}

export function bundleModules(bundle: string, metafile: BunMetafile): BundleModules {
  const modules = includedModules(metafile);
  return { version: 1, bundle, modules, developmentOnly: modules.filter(isDevelopmentOnlyModule) };
}
