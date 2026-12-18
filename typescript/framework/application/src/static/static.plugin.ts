import { file, Glob, gzipSync, write } from 'bun';
import { copyFileSync, mkdirSync, readdirSync, realpathSync, statSync } from 'node:fs';
import { basename, dirname, resolve } from 'node:path';
import { useConfig, useLogger, type InferConfig } from '@putnami/runtime';
import {
  fileExists,
  GeneratorHelper,
  getDirectoryName,
  getProjectRoot,
  getWorkspaceRoot,
  isAbsolutePath,
  joinPath,
  joinPosixPath,
  readFileContent,
  readProjectConfigFile,
  relativePath,
  toPosixPath,
} from '@putnami/utils';
import { applyPrefix } from '../api/api.utils';
import type { GenerateResult, Module, Plugin } from '../application';
import { negotiateContentEncoding } from '../http/content-coding';
import { HttpPlugin } from '../http/http.plugin';
import { HttpResponse } from '../http/http-response';
import { PutnamiConfig } from '../application/putnami.config';
import { loadRegisteredModule } from '../bundled/module-registry';
import { generatedLoaderKey, generatedLoaderSlot } from '../bundled/loader-slot';
import { getMimeFromPath } from './mime-types';
import { StaticConfig, type StaticConfigExtras } from './static.config';
import { publicFolder } from './static.utils';
import { warnMissingPublicFiles } from './missing-files';
import type { GeneratedHttpRoute } from '../http-routes/generation';

/** Name of the plugin variable the generated static loader declares and default-exports. */
const LOADER_VARIABLE = 'staticPlugin';

/** Loader family: `static-loader` for the first loading StaticPlugin, `static-<n>-loader` after it. */
const LOADER_FAMILY = 'static';

/**
 * Where the StaticPlugin at `slot` stages its files and writes its loader.
 *
 * Slot 0 keeps the historical `.gen/public/` root and `.static.gen.ts`, so a
 * workload with one StaticPlugin builds the same bytes. Any other slot stages
 * under its own hidden folder of that root, `.static-<n>/`: the slot-0 scan
 * never matches a hidden entry, two plugins never overwrite each other's
 * `index.html`, and every file still ships inside the one public folder that
 * packaging copies and `publicFolder()` serves from.
 */
function slotLayout(slot: number): { publicSubdir: string; loaderFile: string } {
  return slot === 0
    ? { publicSubdir: '', loaderFile: '.static.gen' }
    : { publicSubdir: `.static-${slot}`, loaderFile: `.static-${slot}.gen` };
}

/**
 * Static file serving plugin.
 * Scans a directory for static files and registers routes for them.
 *
 * @example Basic usage
 * ```typescript
 * const app = application()
 *   .use(http())
 *   .use(staticFiles());
 * ```
 *
 * @example With prefix
 * ```typescript
 * app.use(staticFiles({ prefix: '/assets' }));
 * ```
 *
 * @example Custom cache duration
 * ```typescript
 * app.use(staticFiles({ cacheMaxAge: 604800 })); // 1 week
 * ```
 */
type StaticPluginConfig = InferConfig<typeof PutnamiConfig> & InferConfig<typeof StaticConfig>;

/** One body of a static file: the file itself, or the gzip copy the build wrote beside it. */
interface StaticBody {
  filePath: string;
  /** The response headers, its ETag included when it has one. */
  headers: Record<string, string>;
  etag: string;
  size: number;
  lastModified: string;
}

/** A static file: its plain body, and its gzip body when the build compressed it. */
interface StaticRoute {
  plain: StaticBody;
  gzip?: StaticBody;
}

const GZIP = ['gzip'] as const;

export class StaticPlugin implements Plugin {
  config: StaticPluginConfig;
  private staticRoutes: Map<string, StaticRoute> = new Map();
  /**
   * Pre-loaded module to use instead of dynamic import.
   * When provided, warmup() skips the `import()` call and uses this module directly.
   * This enables bundled builds where dynamic imports cannot be resolved.
   */
  private preloadedModule?: Record<string, unknown>;

  constructor(config?: Partial<StaticPluginConfig> & StaticConfigExtras) {
    const putnami = useConfig(PutnamiConfig, { confInit: config });
    const staticConf = useConfig(StaticConfig, { confInit: config });
    this.config = { ...putnami, ...staticConf };
    this.preloadedModule = config?.preloadedModule;

    // Auto-detect scanPath if not provided
    if (!this.config.scanPath) {
      const pathToScan = joinPath(getProjectRoot(), this.config.publicFolder);
      if (fileExists(pathToScan)) {
        this.config.scanPath = pathToScan;
      }
    }
  }

  /**
   * Apply prefix to a route path.
   */
  private prefixPath(path: string): string {
    return applyPrefix(path, this.config.prefix);
  }

  /**
   * Generate ETag from file path and modification time.
   */
  private generateETag(filePath: string): string {
    try {
      const content = readFileContent(filePath);
      const hasher = new Bun.CryptoHasher('md5');
      hasher.update(content);
      const hash = hasher.digest('hex').substring(0, 16);
      return `"${hash}"`;
    } catch {
      return '';
    }
  }

  /**
   * Register a static file route. With `gzip`, `staticFile` names the gzip copy
   * and the plain file sits beside it without `.gz`: the route answers either,
   * by the request's Accept-Encoding.
   */
  routeStatic(path: string, staticFile: string, options: { gzip: boolean; mime: string }): this {
    const pub = publicFolder();
    const filePath = options.gzip ? joinPath(pub, staticFile.replace(/\.gz$/, '')) : joinPath(pub, staticFile);
    // The ETag names the content: the gzip body, another representation of it, takes another one.
    const etag = this.generateETag(filePath);

    const headers: Record<string, string> = {
      'Cache-Control': `public, max-age=${this.config.cacheMaxAge ?? 86_400}`,
      'Content-Type': options.mime,
    };
    if (options.gzip) {
      headers['Vary'] = 'Accept-Encoding';
    }

    // Pre-compute file metadata at registration time (not per-request)
    const route: StaticRoute = { plain: this.staticBody(filePath, headers, etag) };
    if (options.gzip) {
      const gzipHeaders = {
        ...headers,
        'Content-Encoding': 'gzip',
        'Content-Disposition': `inline; filename="${basename(filePath)}"`,
      };
      route.gzip = this.staticBody(joinPath(pub, staticFile), gzipHeaders, etag && `${etag.slice(0, -1)}-gzip"`);
    }

    this.staticRoutes.set(path, route);
    return this;
  }

  private staticBody(filePath: string, headers: Record<string, string>, etag: string): StaticBody {
    const stat = this.tryStatSync(filePath);
    return {
      filePath,
      headers: etag ? { ...headers, ETag: etag } : headers,
      etag,
      size: stat?.size ?? 0,
      lastModified: stat?.mtime.toUTCString() ?? '',
    };
  }

  private tryStatSync(filePath: string): { size: number; mtime: Date } | undefined {
    try {
      return statSync(filePath);
    } catch {
      return undefined;
    }
  }

  /**
   * Warmup: Register static routes with the HttpPlugin.
   */
  async warmup(app: Module): Promise<void> {
    const httpPlugin = await app.ensurePlugin(HttpPlugin);

    // Register all static routes
    const registered: StaticRoute[] = [];
    for (const [path, route] of this.staticRoutes) {
      const routePath = this.prefixPath(path);
      httpPlugin.route('GET', routePath, (ctx) => serveStatic(ctx, route), {
        headMeta: (ctx) => buildStaticHeadResponse(ctx, route),
      });
      registered.push(route);
    }

    // Load generated static routes if they exist
    if (this.config.skipLoading) {
      warnMissingFiles(registered);
      return;
    }

    const slot = this.loaderSlot(app);
    const routeLoaders = await this.resolveRouteLoaders(slot);

    if (routeLoaders) {
      for (const loadedPlugin of Object.values(routeLoaders)) {
        if (loadedPlugin instanceof StaticPlugin) {
          // Apply this plugin's prefix to loaded routes
          for (const [path, route] of loadedPlugin.staticRoutes) {
            const routePath = this.prefixPath(path);
            httpPlugin.route('GET', routePath, (ctx) => serveStatic(ctx, route), {
              headMeta: (ctx) => buildStaticHeadResponse(ctx, route),
            });
            registered.push(route);
          }
        }
      }
    }
    warnMissingFiles(registered);

    // A deployment that generated static assets but registered no routes for
    // them serves 404s for every public file — surface it instead of staying
    // silent. Typical cause: the generated static loader was not registered
    // for a bundled build and the dynamic-import fallback found nothing.
    if (registered.length === 0 && this.hasGeneratedAssets(slot)) {
      useLogger('@putnami/application').warn(
        'StaticPlugin: no static routes registered (static loader missing); files under the public folder will 404',
      );
    }
  }

  /**
   * This plugin's slot among the application's StaticPlugins that load a
   * generated route module — every one without `skipLoading` — in module-tree
   * registration order. Configuration only: the packaged binary has no scan
   * folder, so `scanPath` would give the build and the binary different slots.
   */
  private loaderSlot(owner: Module | undefined): number {
    return generatedLoaderSlot(
      owner,
      this,
      (plugin): plugin is StaticPlugin => plugin instanceof StaticPlugin && !plugin.config.skipLoading,
    );
  }

  /**
   * Resolve the generated static route module of the plugin at `slot`:
   * preloaded > the loader registered under its own key > dynamic import of its
   * `.gen/src/static/.static[-<n>].gen.{js,ts}`.
   */
  private async resolveRouteLoaders(slot: number): Promise<Record<string, unknown> | undefined> {
    if (this.preloadedModule) {
      return this.preloadedModule;
    }
    const registered = await loadRegisteredModule(generatedLoaderKey(LOADER_FAMILY, slot));
    if (registered) {
      return registered;
    }
    // Try both .js (transpiled) and .ts (source) extensions
    const genBasePath = joinPath(getProjectRoot(), '.gen/src/static/', slotLayout(slot).loaderFile);
    const genPath = fileExists(`${genBasePath}.js`) ? `${genBasePath}.js` : `${genBasePath}.ts`;
    if (fileExists(genPath)) {
      return await import(genPath);
    }
    return undefined;
  }

  /**
   * Whether the generated public folder contains any files to serve.
   * A missing folder has none; an empty one neither.
   */
  private hasGeneratedAssets(slot: number): boolean {
    const { publicSubdir } = slotLayout(slot);
    try {
      return readdirSync(publicSubdir ? joinPath(publicFolder(), publicSubdir) : publicFolder()).length > 0;
    } catch {
      return false;
    }
  }

  /** The project's public folder as it is now, or undefined when the project has none. */
  private projectPublicFolder(projectRoot: string): string | undefined {
    const projectPublic = joinPath(projectRoot, this.config.publicFolder);
    return fileExists(projectPublic) ? projectPublic : undefined;
  }

  /**
   * Generate: Scan for static files, copy/compress to .gen, and create route loader.
   *
   * This method:
   * 1. Scans the configured scanPath for static files
   * 2. Copies and optionally compresses files to .gen/public/
   * 3. Generates a route loader TypeScript file
   * 4. Returns assets map for Phase 3 copy task to copy to dist
   *
   * Every loading plugin writes its loader. Without a `scanPath`, it scans the
   * project's public folder as it is when generate runs, so a folder added
   * after the plugin was made is staged; without that folder, it serves the
   * files `options.generate.assets` copied under `.gen/public/`.
   */
  async generate(owner?: Module): Promise<GenerateResult> {
    if (this.config.skipLoading) {
      return {};
    }

    const slot = this.loaderSlot(owner);
    const { publicSubdir, loaderFile } = slotLayout(slot);
    /** A staged file's path relative to `publicFolder()`, which serves every slot. */
    const publicRef = (file: string): string => (publicSubdir ? `${publicSubdir}/${file}` : file);
    const projectRoot = getProjectRoot();
    const genSrcDir = '.gen/src/static/';
    const genPublicDir = publicSubdir ? `.gen/public/${publicSubdir}/` : '.gen/public/';

    // Anchored to the project like every path below: the working directory is
    // not the project when a test or another tool builds it.
    mkdirSync(joinPath(projectRoot, genSrcDir), { recursive: true });
    mkdirSync(joinPath(projectRoot, genPublicDir), { recursive: true });

    const generatedPublicPath = joinPath(projectRoot, genPublicDir);
    const scanPath = this.config.scanPath ?? this.projectPublicFolder(projectRoot);
    const sourcePath =
      scanPath === undefined
        ? generatedPublicPath
        : isAbsolutePath(scanPath)
          ? scanPath
          : joinPath(projectRoot, scanPath);
    // Without a folder to scan, the plugin serves the files options.generate.assets
    // declared under public/, and nothing else other hooks wrote into .gen/public/.
    const declaredFiles = scanPath === undefined ? (slot === 0 ? declaredPublicAssets(projectRoot) : []) : undefined;

    const source = declaredFiles
      ? { exists: true, isDirectory: true, files: declaredFiles }
      : discoverStaticSource(sourcePath);
    const stagesSource =
      source.exists && sourcePath !== generatedPublicPath && !sourcePath.startsWith(generatedPublicPath);
    if (stagesSource) {
      // The workspace bound holds inside the build's pre-build hook, the run whose key it guards.
      const hookWorkspaceRoot =
        process.env['PUTNAMI_PREBUILD_CONTEXT'] === 'true' ? process.env['PUTNAMI_WORKSPACE_ROOT'] : undefined;
      assertKeyedScanRoot(sourcePath, projectRoot, hookWorkspaceRoot);
      const sourceStat = statSync(sourcePath);
      if (sourceStat.isDirectory()) {
        copyDirRecursive(sourcePath, generatedPublicPath);
      } else {
        const targetPath = joinPath(generatedPublicPath, basename(sourcePath));
        mkdirSync(getDirectoryName(targetPath), { recursive: true });
        copyFileSync(sourcePath, targetPath);
      }
    }

    const staticLoaderPath = joinPath(projectRoot, genSrcDir, `${loaderFile}.ts`);

    const generator = new GeneratorHelper(staticLoaderPath);
    generator.appendHead(
      `// generated by the StaticPlugin exploring '${toPosixPath(relativePath(projectRoot, sourcePath))}'`,
    );
    generator.appendHead(`import { StaticPlugin } from "@putnami/application";`);
    // One statement per route, never a `new StaticPlugin().routeStatic(...).routeStatic(...)`
    // chain: the TypeScript checker recurses once per link when it resolves a chained
    // call, so a site with a few hundred assets overflows the Node stack during
    // `build~types`. Separate statements cost the checker constant depth each.
    generator.append(`const ${LOADER_VARIABLE} = new StaticPlugin();`);

    const assets: Record<string, string> = {};

    // Sort the scan: `Glob.scanSync` yields directory order, which differs between
    // machines and even between runs on the same machine. An unstable route order
    // rewrites this file on every generate, which misses the `build~types` cache
    // every run and makes the emitted bytes unreviewable. The scan yields native
    // separators; the paths become route keys and asset names in generated
    // source, so they take the forward-slash form on every platform.
    const scanner = new Glob('**/*.*');
    const stagedFiles = declaredFiles ?? [...scanner.scanSync({ cwd: generatedPublicPath })].map(toPosixPath).sort();
    for (const fileRelativePath of stagedFiles) {
      if (fileRelativePath.endsWith('.gz')) {
        continue;
      }
      const fileAbsolutePath = joinPath(generatedPublicPath, fileRelativePath);
      const f = file(fileAbsolutePath);
      // A boolean, never the threshold itself: the loader writes it verbatim into
      // `routeStatic(..., { gzip })`, which takes a boolean, so `compress: 0` must
      // emit `gzip: false`, not `gzip: 0`, or the loader does not type-check.
      const compressed: boolean = Boolean(this.config.compress) && f.size > this.config.compress;

      const targetFile = compressed ? `${fileRelativePath}.gz` : fileRelativePath;
      // Copy to .gen/public/ (will be copied to dist by Phase 3)
      const targetFilePath = joinPath(projectRoot, genPublicDir, targetFile);
      mkdirSync(getDirectoryName(targetFilePath), { recursive: true });

      if (compressed) {
        // Keep both original and gzip so the server can negotiate encoding
        const originalTargetPath = joinPath(projectRoot, genPublicDir, fileRelativePath);
        if (originalTargetPath !== f.name) {
          await write(originalTargetPath, f);
        }
        await write(targetFilePath, gzipSync(await f.arrayBuffer()));
      } else if (targetFilePath !== f.name) {
        await write(targetFilePath, f);
      }

      const mime = getMimeFromPath(fileRelativePath);

      // Register index.html at folder root
      if (fileRelativePath.endsWith('index.html')) {
        generator.append(
          `${LOADER_VARIABLE}.routeStatic('${fileRelativePath.substring(0, fileRelativePath.length - 11)}', '${publicRef(targetFile)}', { gzip: ${compressed}, mime: '${mime}' });`,
        );
      }

      // Register .html without extension
      if (fileRelativePath.endsWith('.html')) {
        generator.append(
          `${LOADER_VARIABLE}.routeStatic('${fileRelativePath.substring(0, fileRelativePath.length - 5)}', '${publicRef(targetFile)}', { gzip: ${compressed}, mime: '${mime}' });`,
        );
      }

      // Register assets: relative path in dist -> absolute path in .gen
      // Phase 3 will copy from .gen/public/ to dist/public/
      assets[joinPosixPath(this.config.publicFolder, publicRef(targetFile))] = targetFilePath;
      if (compressed) {
        // Also include the original uncompressed file for clients that don't accept gzip
        const originalTargetPath = joinPath(projectRoot, genPublicDir, fileRelativePath);
        assets[joinPosixPath(this.config.publicFolder, publicRef(fileRelativePath))] = originalTargetPath;
      }

      // Register with full path
      generator.append(
        `${LOADER_VARIABLE}.routeStatic('${fileRelativePath}', '${publicRef(targetFile)}', { gzip: ${compressed}, mime: '${mime}' });`,
      );
    }

    generator.append(`export default ${LOADER_VARIABLE};`);
    generator.write();

    return {
      assets,
      httpRoutes: buildStaticHttpRoutes({
        projectRoot,
        sourcePath,
        sourceIsDirectory: source.isDirectory,
        prefix: this.config.prefix,
        files: source.files,
      }),
      exports: {
        [generatedLoaderKey(LOADER_FAMILY, slot)]: staticLoaderPath,
      },
    };
  }
}

/**
 * The files the project's `options.generate.assets` copied under `.gen/public/`,
 * relative to it, sorted: what a plugin without a public folder serves. Each
 * entry's files are listed from its source, then placed under its destination,
 * and kept only when the copy is staged. So a copy whose source is gone, and
 * what other hooks wrote into `.gen/public/` (the web framework's client
 * scripts and sitemap, which it serves itself), are not served, even under a
 * destination of `public` itself.
 */
function declaredPublicAssets(projectRoot: string): string[] {
  const declared = readProjectConfigFile(projectRoot)?.options?.['generate']?.['assets'];
  if (!Array.isArray(declared)) return [];
  const generatedPublic = joinPath(projectRoot, '.gen', 'public');
  const files = new Set<string>();
  for (const entry of declared as Array<{ from?: unknown; to?: unknown }>) {
    if (typeof entry?.from !== 'string' || typeof entry.to !== 'string') continue;
    const to = toPosixPath(entry.to).replace(/^\/+/, '');
    if (to !== 'public' && to !== 'public/' && !to.startsWith('public/')) continue;
    const destination = to.slice('public'.length).replace(/^\/+/, '');
    const source = entry.from.startsWith('/')
      ? joinPath(getWorkspaceRoot(false, projectRoot), entry.from.replace(/^\/+/, ''))
      : joinPath(projectRoot, entry.from);
    if (!fileExists(source)) continue;
    const listed: string[] = [];
    if (statSync(source).isDirectory()) {
      const base = destination.replace(/\/+$/, '');
      for (const file of new Glob('**/*.*').scanSync({ cwd: source })) {
        listed.push(base ? `${base}/${toPosixPath(file)}` : toPosixPath(file));
      }
    } else if (destination === '' || destination.endsWith('/')) {
      // A file copied into a folder keeps its name, as the generate hook copies it.
      listed.push(`${destination}${basename(source)}`);
    } else {
      listed.push(destination);
    }
    for (const file of listed) {
      if (!file.endsWith('.gz') && fileExists(joinPath(generatedPublic, file))) files.add(file);
    }
  }
  return [...files].sort();
}

/** The folder of a project whose files the build-generate key reads, in every project of the dependency closure. */
const KEYED_PUBLIC_FOLDER = 'public';

/**
 * Refuses a scan root the build-generate cache key does not read.
 *
 * The key of the task that runs this hook reads the `public/` folder of every
 * project in the workload's dependency closure, the workload included, the
 * workspace lockfiles, which pin every installed package, and the workload's
 * own `.gen/`. A scan root anywhere else, such as a library's `fonts/` folder
 * or a workload's `assets/`, would stage new bytes only when something else
 * moved the key, and a cache hit would ship the old ones. So the scan root
 * lies under the workload's generated public folder, inside an installed
 * package, or under a `public/` folder whose parent is the workload's root or a
 * project of the workspace: a directory whose `putnami.json` is no scope
 * configuration. The hook cannot see the dependency closure, so a project's
 * `public/` counts even when the workload does not depend on it; a scan root
 * that the workload's own code computes lies in a project it imports.
 */
function assertKeyedScanRoot(scanRoot: string, projectRoot: string, workspaceRoot: string | undefined): void {
  // Every test reads real paths: a workspace package that the package manager
  // links into node_modules is a project the lockfile does not pin, and its
  // real path is the project's own.
  const root = realPath(scanRoot);
  const workloadRoot = realPath(projectRoot);
  if (isWithin(root, realPath(resolve(workloadRoot, '.gen', 'public')))) return;
  if (root.split(/[\\/]/).includes('node_modules')) return;
  const relativeToWorkload = (path: string) => toPosixPath(relativePath(workloadRoot, path)) || '.';
  const workspace = workspaceRoot ? realPath(workspaceRoot) : undefined;
  if (workspace && !isWithin(root, workspace)) {
    throw new Error(
      `StaticPlugin: the scan root '${relativeToWorkload(root)}' lies outside the workspace, whose files the build-generate cache key reads; ` +
        `move it under the ${KEYED_PUBLIC_FOLDER}/ folder of a workspace project.`,
    );
  }
  const isProject = (dir: string) => dir === workloadRoot || isProjectConfig(joinPath(dir, 'putnami.json'));
  let owner: string | undefined;
  for (let current = root; ; current = dirname(current)) {
    const parent = dirname(current);
    if (basename(current) === KEYED_PUBLIC_FOLDER && isProject(parent)) return;
    if (owner === undefined && isProject(current)) owner = current;
    if (parent === current || current === workspace) break;
  }
  const target = joinPath(owner ?? workloadRoot, KEYED_PUBLIC_FOLDER);
  throw new Error(
    `StaticPlugin: the scan root '${relativeToWorkload(root)}' lies outside every project's ${KEYED_PUBLIC_FOLDER}/ folder, ` +
      `so the build-generate cache key does not read it, and a change to its files would not rebuild the workload. ` +
      `Move it under '${relativeToWorkload(target)}'.`,
  );
}

/** The real path of `path`, symbolic links resolved, or its resolved form when it does not exist. */
function realPath(path: string): string {
  try {
    return realpathSync(path);
  } catch {
    return resolve(path);
  }
}

/** Whether `path` is `dir` or lies under it; both are resolved. */
function isWithin(path: string, dir: string): boolean {
  const relativeToDir = relativePath(dir, path);
  return relativeToDir === '' || (!relativeToDir.startsWith('..') && !isAbsolutePath(relativeToDir));
}

/**
 * Whether the `putnami.json` at `path` configures a project rather than a
 * scope: a scope's names the putnami-scope schema or lists the projects it
 * includes. An unreadable or malformed file configures nothing.
 */
function isProjectConfig(path: string): boolean {
  if (!fileExists(path)) return false;
  try {
    const config = JSON.parse(readFileContent(path, 'utf8')) as { $schema?: unknown; includes?: unknown };
    const schema = typeof config.$schema === 'string' ? config.$schema : '';
    return !schema.endsWith('putnami-scope.json') && config.includes === undefined;
  } catch {
    return false;
  }
}

function discoverStaticSource(sourcePath: string): {
  exists: boolean;
  isDirectory: boolean;
  files: string[];
} {
  if (!fileExists(sourcePath)) return { exists: false, isDirectory: true, files: [] };
  const sourceStat = statSync(sourcePath);
  if (!sourceStat.isDirectory()) {
    return { exists: true, isDirectory: false, files: [basename(sourcePath)] };
  }
  const files = [...new Glob('**/*.*').scanSync({ cwd: sourcePath })].filter((path) => !path.endsWith('.gz')).sort();
  return { exists: true, isDirectory: true, files };
}

export function buildStaticHttpRoutes(input: {
  projectRoot: string;
  sourcePath: string;
  sourceIsDirectory: boolean;
  prefix?: string;
  files: readonly string[];
}): GeneratedHttpRoute[] {
  if (input.files.length === 0) return [];
  const routes: GeneratedHttpRoute[] = [];
  const seen = new Set<string>();
  const sourceEvidence = safeEvidencePath(input.projectRoot, input.sourcePath);
  const normalizedPrefix = input.prefix ? applyPrefix('/', input.prefix) : '/';

  const add = (
    match: 'exact' | 'prefix',
    path: string,
    sourceKind: 'static-mount' | 'public-file',
    evidencePath?: string,
  ) => {
    const key = `${match}\0${path}`;
    if (seen.has(key)) return;
    seen.add(key);
    routes.push({
      match,
      path,
      methods: ['GET', 'HEAD'],
      publicEdge: true,
      provenance: {
        package: '@putnami/application',
        sourceKind,
        ...(evidencePath ? { evidencePath } : {}),
      },
    });
  };

  if (!input.sourceIsDirectory) {
    for (const file of input.files) {
      for (const route of staticFileAliases(file)) {
        add('exact', applyPrefix(route, input.prefix), 'public-file', sourceEvidence);
      }
    }
    return routes;
  }

  if (normalizedPrefix !== '/') {
    add('prefix', `${normalizedPrefix.replace(/\/+$/, '')}/`, 'static-mount', sourceEvidence);
    if (input.files.includes('index.html')) add('exact', normalizedPrefix, 'public-file', sourceEvidence);
    return routes;
  }

  const topLevelDirectories = new Set<string>();
  for (const file of input.files) {
    const normalized = file.replaceAll('\\', '/').replace(/^\/+/, '');
    const slash = normalized.indexOf('/');
    if (slash >= 0) {
      topLevelDirectories.add(normalized.slice(0, slash));
      continue;
    }
    const evidence = safeEvidencePath(input.projectRoot, joinPath(input.sourcePath, normalized));
    for (const route of staticFileAliases(normalized)) add('exact', route, 'public-file', evidence);
  }
  for (const directory of [...topLevelDirectories].sort()) {
    const indexFile = `${directory}/index.html`;
    if (input.files.includes(indexFile)) {
      add(
        'exact',
        `/${directory}`,
        'public-file',
        safeEvidencePath(input.projectRoot, joinPath(input.sourcePath, indexFile)),
      );
    }
    add(
      'prefix',
      `/${directory}/`,
      'static-mount',
      safeEvidencePath(input.projectRoot, joinPath(input.sourcePath, directory)),
    );
  }
  return routes;
}

function staticFileAliases(file: string): string[] {
  const route = `/${file.replaceAll('\\', '/').replace(/^\/+/, '')}`;
  const aliases = [route];
  if (route.endsWith('.html')) aliases.push(route.slice(0, -5) || '/');
  if (route.endsWith('/index.html')) aliases.push(route.slice(0, -'index.html'.length));
  return aliases;
}

function safeEvidencePath(projectRoot: string, path: string): string | undefined {
  const evidence = relativePath(projectRoot, path).replaceAll('\\', '/');
  if (!evidence || evidence === '..' || evidence.startsWith('../') || isAbsolutePath(evidence)) return undefined;
  return evidence;
}

/**
 * Factory function for creating a StaticPlugin with auto-scanning.
 *
 * During build, scans the configured public folder for static files,
 * optionally compresses them, and generates route registrations.
 *
 * @example Basic usage
 * ```typescript
 * app.use(staticFiles());
 * ```
 *
 * @example With prefix
 * ```typescript
 * app.use(staticFiles({ prefix: '/assets' }));
 * ```
 *
 * @example Custom cache duration (1 week)
 * ```typescript
 * app.use(staticFiles({ cacheMaxAge: 604800 }));
 * ```
 */
export function staticFiles(config: Partial<StaticPluginConfig> & StaticConfigExtras = {}): StaticPlugin {
  // Auto-detect scanPath if not provided in config
  if (!config.scanPath) {
    const resolvedConfig = useConfig(PutnamiConfig, { confInit: config });
    const pathToScan = joinPath(getProjectRoot(), resolvedConfig.publicFolder);
    if (fileExists(pathToScan)) {
      config.scanPath = pathToScan;
    }
  }

  return new StaticPlugin(config);
}

/** The body a request gets: the gzip body when its Accept-Encoding accepts gzip, the plain body otherwise. */
function negotiatedBody(ctx: { headers: Headers }, route: StaticRoute): StaticBody {
  return route.gzip && negotiateContentEncoding(ctx.headers.get('Accept-Encoding'), GZIP) ? route.gzip : route.plain;
}

/** A 304 for a request whose If-None-Match names the body's ETag. */
function notModified(ctx: { headers: Headers }, body: StaticBody): HttpResponse | undefined {
  if (!body.etag || ctx.headers.get('If-None-Match') !== body.etag) return undefined;
  const headers: Record<string, string> = { ETag: body.etag };
  const vary = body.headers['Vary'];
  if (vary) headers['Vary'] = vary;
  return new HttpResponse(undefined, { status: 304, headers });
}

function buildStaticHeadResponse(ctx: { headers: Headers }, route: StaticRoute): HttpResponse | undefined {
  const body = negotiatedBody(ctx, route);
  if (!fileExists(body.filePath)) return HttpResponse.notFound();
  const responseHeaders: Record<string, string> = {
    ...body.headers,
    'Content-Length': String(body.size),
    'Last-Modified': body.lastModified,
  };
  return notModified(ctx, body) ?? new HttpResponse(undefined, { status: 200, headers: responseHeaders });
}

/**
 * A static file's response. A file that is not on disk answers 404, never the
 * 500 a body read of a missing file would end with: an executable started
 * outside its project directory, or a file deleted since the routes were
 * registered.
 */
function serveStatic(ctx: { headers: Headers }, route: StaticRoute): HttpResponse {
  const body = negotiatedBody(ctx, route);
  if (!fileExists(body.filePath)) return HttpResponse.notFound();
  return notModified(ctx, body) ?? new HttpResponse(file(body.filePath), { headers: body.headers });
}

/** Logs one warning when registered static files are not on disk: {@link warnMissingPublicFiles}. */
function warnMissingFiles(routes: StaticRoute[]): void {
  const missing = routes.filter((route) => !fileExists(route.plain.filePath)).map((route) => route.plain.filePath);
  warnMissingPublicFiles(missing, publicFolder(), useConfig(PutnamiConfig).assetsDir !== undefined);
}

function copyDirRecursive(sourceDir: string, destDir: string, destRoot: string = resolve(destDir)): void {
  mkdirSync(destDir, { recursive: true });
  for (const entry of readdirSync(sourceDir)) {
    const sourcePath = joinPath(sourceDir, entry);
    // A slot's staging folder can sit inside the folder it copies (a scanPath
    // of `.gen/public`): never copy the destination into itself.
    if (resolve(sourcePath) === destRoot) continue;
    const destPath = joinPath(destDir, entry);
    const stat = statSync(sourcePath);
    if (stat.isDirectory()) {
      copyDirRecursive(sourcePath, destPath, destRoot);
    } else {
      mkdirSync(getDirectoryName(destPath), { recursive: true });
      copyFileSync(sourcePath, destPath);
    }
  }
}
