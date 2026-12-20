import { mkdirSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { delimiter as pathDelimiter, relative as relativePath, resolve as resolvePath } from 'node:path';
import { PutnamiConfig } from '@putnami/application';
import { useConfig } from '@putnami/runtime';
import { getProjectRoot, getWorkspaceRoot, joinPath } from '@putnami/utils';
import { type BunMetafile, bundleModules, includedModules } from './bundle-modules';
import { type ClientEnvRead, clientEnvReads } from './client-env-reads';
import { canonicalPath } from './canonical-path';
import type {
  ClientBuildReport,
  ClientBuildRequest,
  ReactVendor,
  ReactVendorReport,
  ReactVendorRequest,
} from './client-build.worker';
import { findWebPackage } from './web-package';

export type CompilationResult = {
  route: string;
  path: string;
  isEntry: boolean;
};

/**
 * The stylesheets a client bundle wrote, and what the server needs to link them.
 */
export interface BundleStyles {
  /** The stylesheets of each lazily loaded module, by its absolute path: the routes a route links. */
  byModule: Record<string, string[]>;
  /**
   * The stylesheets of the CSS the entry imports itself (an error or a not-found page, which the
   * entry imports eagerly): every page links them.
   */
  entry: string[];
  /** The class names of each CSS Module of the bundle, by its absolute path. */
  cssModules: Record<string, Record<string, string>>;
}

/**
 * The client modules of a bundle a page preloads: the chunk each lazily loaded module starts,
 * with the chunks it imports statically, and the entry with the chunks it imports statically.
 */
export interface BundleScripts {
  /** The module URLs of each lazily loaded module, by its absolute path, its own chunk first. */
  byModule: Record<string, string[]>;
  /** The entry's URL and those of the chunks it imports statically: every page preloads them. */
  entry: string[];
}

export interface ClientBundle {
  scripts: CompilationResult[];
  /** The modules a page preloads, by the module that loads them. */
  modules: BundleScripts;
  /** The stylesheets and the files they reference (fonts, images), served beside the scripts. */
  assets: CompilationResult[];
  styles: BundleStyles;
  /** The `process.env` reads the bundle keeps, which throw in the browser, by file relative to the project root. */
  envReads: ClientEnvRead[];
}

/** The scripts of a client bundle; its stylesheets are left unserved. */
export const buildEntrypoint = async (
  entrypoint: string,
  targetFile = 'hydrate.main.js',
  subdir = 'react',
  localized?: boolean,
  reactVendor?: ReactVendor,
  publicDefine?: Record<string, string>,
): Promise<CompilationResult[]> =>
  (await buildClientBundle(entrypoint, targetFile, subdir, localized, reactVendor, publicDefine)).scripts;

/** The folder of the React file under the public folder, and the start of its URL. */
export const REACT_VENDOR_DIR = 'react-vendor';

/** The React file the client bundles import, and its script to serve. */
export interface ReactVendorBuild {
  vendor: ReactVendor;
  script: CompilationResult;
}

/**
 * Build the React file the client bundles import (see `runReactVendorBuild`): gzipped, under
 * `react-vendor/` in the public folder, with the record of the modules it includes.
 */
export const buildReactVendor = async (): Promise<ReactVendorBuild> => {
  const conf = useConfig(PutnamiConfig);
  const projectRoot = getProjectRoot();
  const outdir = joinPath(projectRoot, '.gen', conf.publicFolder, REACT_VENDOR_DIR);
  rmSync(outdir, { recursive: true, force: true });
  mkdirSync(outdir, { recursive: true });
  const modulesDir = joinPath(projectRoot, '.gen', 'putnami-web-bundles');
  mkdirSync(modulesDir, { recursive: true });
  const reportPath = joinPath(modulesDir, `${REACT_VENDOR_DIR}.report.json`);
  rmSync(reportPath, { force: true });
  const request: ReactVendorRequest = { kind: 'react-vendor', outdir, entryDir: modulesDir, reportPath };
  const { report } = await runClientWorker<ReactVendorReport>(
    request,
    joinPath(modulesDir, `${REACT_VENDOR_DIR}.request.json`),
    'The React file build',
  );
  await Bun.write(
    joinPath(modulesDir, `${REACT_VENDOR_DIR}.json`),
    `${JSON.stringify(bundleModules(REACT_VENDOR_DIR, report.metafile as BunMetafile), null, 2)}\n`,
  );
  const filePath = joinPath(outdir, report.fileName);
  await Bun.write(`${filePath}.gz`, Bun.gzipSync(await Bun.file(filePath).arrayBuffer()));
  rmSync(filePath);
  const route = `/${REACT_VENDOR_DIR}/${report.fileName}`;
  return {
    vendor: { url: route, exports: report.exports },
    script: { route, path: `${REACT_VENDOR_DIR}/${report.fileName}.gz`, isEntry: false },
  };
};

/**
 * Build a client bundle: its scripts, gzipped; its stylesheets, gzipped; the files they
 * reference; and the facts that link each route's stylesheets.
 *
 * @param localized - Whether the application serves locales: a bundle without them drops the
 *   locale code (see `localized-build.ts`). Absent, the bundle keeps it.
 */
export const buildClientBundle = async (
  entrypoint: string,
  targetFile = 'hydrate.main.js',
  subdir = 'react',
  localized?: boolean,
  reactVendor?: ReactVendor,
  publicDefine?: Record<string, string>,
): Promise<ClientBundle> => {
  const conf = useConfig(PutnamiConfig);
  const outdir = joinPath(getProjectRoot(), '.gen', conf.publicFolder, subdir);

  rmSync(outdir, { recursive: true, force: true });
  mkdirSync(outdir, { recursive: true });

  // The record of what the bundle includes sits outside the public folder: it is never served.
  const modulesDir = joinPath(getProjectRoot(), '.gen', 'putnami-web-bundles');
  mkdirSync(modulesDir, { recursive: true });

  const entryNaming = targetFile.endsWith('.js')
    ? `${targetFile.slice(0, -3)}.[hash].[ext]`
    : `${targetFile}.[hash].[ext]`;
  const reportPath = joinPath(modulesDir, `${subdir}.report.json`);
  rmSync(reportPath, { force: true });
  const projectRoot = getProjectRoot();
  const request: ClientBuildRequest = {
    entrypoint,
    outdir,
    entryNaming,
    reportPath,
    projectRoot,
    localized,
    reactVendor,
    publicDefine,
  };
  const { report, workspaceRoot } = await runClientWorker<ClientBuildReport>(
    request,
    joinPath(modulesDir, `${subdir}.request.json`),
    'React build',
  );
  const metafile = report.metafile as BunMetafile & StyleMetafile;
  await Bun.write(
    joinPath(modulesDir, `${subdir}.json`),
    `${JSON.stringify(bundleModules(subdir, metafile), null, 2)}\n`,
  );

  const targetBase = targetFile.replace(/\.js$/, '');
  const styles = bundleStyles(metafile, workspaceRoot, subdir, targetBase, report);
  const modules = bundleScripts(metafile, workspaceRoot, subdir, targetBase);
  // A stylesheet no page links stays out of the public folder: Bun's entry stylesheet, which holds
  // every CSS of the bundle, and the stylesheet of a chunk whose module's CSS the eager ones hold.
  const linked = new Set([...Object.values(styles.byModule).flat(), ...styles.entry]);
  for (const fileName of readdirSync(outdir)) {
    if (fileName.endsWith('.css') && !linked.has(`/${subdir}/${fileName}`)) rmSync(joinPath(outdir, fileName));
  }
  const scripts: CompilationResult[] = [];
  const assets: CompilationResult[] = [];
  const code: string[] = [];
  for (const fileName of readdirSync(outdir).sort()) {
    const filePath = joinPath(outdir, fileName);
    if (fileName.endsWith('.js')) code.push(await Bun.file(filePath).text());
    if (fileName.endsWith('.js') || fileName.endsWith('.css')) {
      const gzFileName = `${fileName}.gz`;
      await Bun.write(joinPath(outdir, gzFileName), Bun.gzipSync(await Bun.file(filePath).arrayBuffer()));
      rmSync(filePath);
      const result = {
        route: `/${subdir}/${fileName}`,
        path: `${subdir}/${gzFileName}`,
        isEntry: fileName.startsWith(`${targetBase}.`),
      };
      if (fileName.endsWith('.js')) scripts.push(result);
      else assets.push({ ...result, isEntry: false });
    } else {
      assets.push({ route: `/${subdir}/${fileName}`, path: `${subdir}/${fileName}`, isEntry: false });
    }
  }

  const envReads = clientEnvReads(includedModules(metafile), code, (module) => {
    try {
      return readFileSync(resolvePath(workspaceRoot, module), 'utf8');
    } catch {
      return undefined;
    }
  });

  const fromProject = (read: ClientEnvRead) => ({
    ...read,
    file: relativePath(projectRoot, resolvePath(workspaceRoot, read.file)),
  });

  return { scripts, assets, styles, modules, envReads: envReads.map(fromProject) };
};

/** The part of a Bun metafile that says which stylesheet each module's chunk has, and what it imports. */
interface StyleMetafile {
  outputs?: Record<
    string,
    {
      inputs?: Record<string, unknown>;
      entryPoint?: string;
      cssBundle?: string;
      imports?: { path: string; kind: string; external?: boolean }[];
    }
  >;
}

/**
 * Which scripts each lazily loaded module needs, from the metafile: the chunk its dynamic import
 * starts, then every chunk that chunk imports statically, in import order, each once. The entry
 * gets the same closure. A dynamic import is left out, as is an import outside the bundle, such as
 * the React file, which the page preloads on its own.
 */
export function bundleScripts(
  metafile: StyleMetafile,
  workspaceRoot: string,
  subdir: string,
  targetBase: string,
): BundleScripts {
  const outputs = metafile.outputs ?? {};
  const name = (output: string) => output.replace(/^\.\//, '');
  const byName = new Map(Object.entries(outputs).map(([output, entry]) => [name(output), entry]));
  const closure = (start: string): string[] => {
    const seen: string[] = [];
    const visit = (output: string) => {
      if (seen.includes(output) || !byName.has(output)) return;
      seen.push(output);
      for (const imported of byName.get(output)?.imports ?? []) {
        if (imported.external || imported.kind !== 'import-statement') continue;
        visit(name(imported.path));
      }
    };
    visit(start);
    return seen.map((output) => `/${subdir}/${output}`);
  };
  const root = canonicalPath(workspaceRoot);
  const byModule: Record<string, string[]> = {};
  let entry: string[] = [];
  for (const [output, record] of byName) {
    if (!output.endsWith('.js') || !record.entryPoint) continue;
    if (output.startsWith(`${targetBase}.`)) {
      entry = closure(output);
      continue;
    }
    byModule[canonicalPath(resolvePath(root, record.entryPoint))] = closure(output);
  }
  return { byModule, entry };
}

/**
 * Which stylesheets each lazily loaded module needs, from the metafile: Bun gives the chunk each
 * dynamic import starts the stylesheet of every CSS its module graph imports. The entry's own
 * stylesheets, built apart from what the entry imports statically, go to every page.
 */
export function bundleStyles(
  metafile: StyleMetafile,
  workspaceRoot: string,
  subdir: string,
  targetBase: string,
  report: Pick<ClientBuildReport, 'cssModules' | 'eagerStylesheets' | 'eagerModules'>,
): BundleStyles {
  const byModule: Record<string, string[]> = {};
  // The worker runs in the workspace root, and Bun names each module from its resolved form: the
  // modules compare in their canonical form, whatever symbolic link the root path goes through.
  const root = canonicalPath(workspaceRoot);
  const eagerModules = new Set(report.eagerModules.map((path) => canonicalPath(path)));
  const route = (output: string) => `/${subdir}/${output.replace(/^\.\//, '')}`;
  for (const [name, output] of Object.entries(metafile.outputs ?? {})) {
    if (!name.endsWith('.js') || !output.cssBundle || !output.entryPoint) continue;
    if (name.replace(/^\.\//, '').startsWith(`${targetBase}.`)) continue;
    const modulePath = canonicalPath(resolvePath(root, output.entryPoint));
    // A module the entry imports eagerly (a not-found page) has its CSS in the eager stylesheets.
    if (eagerModules.has(modulePath)) continue;
    byModule[modulePath] = [route(output.cssBundle)];
  }
  return { byModule, entry: report.eagerStylesheets.map(route), cssModules: report.cssModules };
}

/** The command that runs the client build worker on a request: the Bun that runs this build. */
export function clientWorkerCommand(worker: string, requestPath: string): string[] {
  return [process.execPath, worker, requestPath];
}

/**
 * Run the client build worker on a request in a Bun process of its own, from the workspace root,
 * and read the report it writes. `what` names the build in its errors.
 */
async function runClientWorker<Report>(
  request: { reportPath: string },
  requestPath: string,
  what: string,
): Promise<{ report: Report; workspaceRoot: string }> {
  const projectRoot = getProjectRoot();
  // A project with no putnami.workspace.json above it bundles from its own root.
  const workspaceRoot = getWorkspaceRoot(false, projectRoot);
  // The package this module belongs to, from its source or from the bundle the npm package job emits.
  const webPackage = findWebPackage(import.meta.dir);
  const extensionNodeModules = joinPath(webPackage.root, 'node_modules');

  // Build NODE_PATH to help resolve packages from both workspace and project node_modules
  // This is needed in fresh workspaces and isolated linkers where dependencies may
  // only be present under the extension package itself.
  const nodePaths = Array.from(
    new Set([joinPath(workspaceRoot, 'node_modules'), joinPath(projectRoot, 'node_modules'), extensionNodeModules]),
  ).join(pathDelimiter);

  await Bun.write(requestPath, JSON.stringify(request));
  const args = clientWorkerCommand(webPackage.clientBuildWorker, requestPath);

  const proc = Bun.spawn(args, {
    // Use workspace root so Bun can resolve dependencies from workspace node_modules
    cwd: workspaceRoot,
    env: {
      ...process.env,
      NODE_PATH: nodePaths,
      // The bundle folds NODE_ENV to production itself; the worker's own environment says the
      // same, so a plugin that reads it builds for production too.
      NODE_ENV: 'production',
    },
    stderr: 'pipe',
    stdout: 'pipe',
  });

  // Add timeout to detect hanging builds
  const timeout = 60_000; // 60 seconds
  const timeoutPromise = new Promise<never>((_, reject) => {
    setTimeout(() => reject(new Error(`${what} timed out after ${timeout}ms`)), timeout);
  });

  try {
    await Promise.race([proc.exited, timeoutPromise]);
  } catch (error) {
    proc.kill();
    throw error;
  }

  if (proc.exitCode !== 0) {
    const err = await new Response(proc.stderr).text();
    const out = await new Response(proc.stdout).text();
    // `@import "tailwindcss"` resolves only through Tailwind's bundler plugin.
    const hint = /Could not resolve: "tailwindcss"/.test(err)
      ? '\nTailwind compiles through its Bun plugin: install it with `bun add -d tailwindcss bun-plugin-tailwind`.'
      : '';
    throw new Error(`${what} failed (exit code ${proc.exitCode}):\nstderr: ${err}\nstdout: ${out}${hint}`);
  }

  const report = JSON.parse(await Bun.file(request.reportPath).text()) as Report;
  rmSync(request.reportPath);
  rmSync(requestPath, { force: true });
  return { report, workspaceRoot };
}
