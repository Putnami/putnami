/**
 * The Docker build context of the distroless image `putnami package --docker`
 * assembles (the TypeScript extension's `pkg.dockerSpec`): the same base, the
 * executable at `/app/<project name>`, the client assets under
 * `/app/.gen/public`, the cache folder `/app/.putnami` the image's user owns,
 * the build stamp at `/app/.gen/version.json`, and the same environment,
 * working directory, port and entrypoint. A corpus both test
 * suites read (`test/fixtures/image-parity.json`) holds the two to one image.
 */
import { createHash } from 'node:crypto';
import {
  chmodSync,
  cpSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { basename, isAbsolute, join, relative, resolve } from 'node:path';

/** The pinned distroless base the CLI's image starts from. */
export const IMAGE_BASE =
  'gcr.io/distroless/cc-debian12:nonroot@sha256:b0ae8e989418b458e0f25489bc3be523718938a2b70864cc0f6a00af1ddbd985';

/** The port an image serves on when nothing names one. */
export const DEFAULT_IMAGE_PORT = 3000;

/** The build stamp's file in the build context; the image holds it at /app/.gen/version.json. */
export const IMAGE_STAMP_FILE = 'putnami-buildinfo.json';

/**
 * The user and the group of the distroless :nonroot base. The image keeps the
 * base user, so its process runs as this user.
 */
export const IMAGE_USER = '65532:65532';

/**
 * The empty folder in the build context that becomes `/app/.putnami`, the
 * folder the image's user writes the disk cache in: the disk cache writes
 * `.putnami/cache` under the working folder `/app`, and the image's user
 * cannot create a folder in `/app`.
 */
export const IMAGE_CACHE_FOLDER = 'putnami-cache-folder';

/** The config environment an image runs in. */
const IMAGE_CONFIG_ENV = 'production';

function parsePort(value: unknown): number {
  let port: number;
  if (typeof value === 'number') port = value;
  else if (typeof value === 'string' && /^\s*[+-]?\d+\s*$/.test(value)) port = Number.parseInt(value.trim(), 10);
  else return 0;
  return Number.isInteger(port) && port >= 1 && port <= 65_535 ? port : 0;
}

/** `putnami.port` of the image's config environment, else of the base config, else 0. */
function configuredPort(projectRoot: string): number {
  for (const name of [`.env.${IMAGE_CONFIG_ENV}.yaml`, '.env.yaml']) {
    const path = join(projectRoot, 'conf', name);
    if (!existsSync(path)) continue;
    let doc: unknown;
    try {
      doc = Bun.YAML.parse(readFileSync(path, 'utf8'));
    } catch {
      continue;
    }
    const putnami = doc && typeof doc === 'object' ? (doc as Record<string, unknown>)['putnami'] : undefined;
    const port = putnami && typeof putnami === 'object' ? parsePort((putnami as Record<string, unknown>)['port']) : 0;
    if (port > 0) return port;
  }
  return 0;
}

/** `options.serve.port` of the project's putnami.json, else 0. */
function servePort(projectRoot: string): number {
  for (const name of ['putnami.json', '.putnamirc.json']) {
    const path = join(projectRoot, name);
    if (!existsSync(path)) continue;
    try {
      const config = JSON.parse(readFileSync(path, 'utf8')) as { options?: { serve?: { port?: unknown } } };
      return parsePort(config.options?.serve?.port);
    } catch {
      return 0;
    }
  }
  return 0;
}

/**
 * The port the image serves on, as `putnami package` resolves it: the one
 * named, else `putnami.port` of the production or base config, else the
 * project's `options.serve.port`, else 3000.
 */
export function imagePort(projectRoot: string, named?: number): number {
  if (named !== undefined && parsePort(named) > 0) return named;
  return configuredPort(projectRoot) || servePort(projectRoot) || DEFAULT_IMAGE_PORT;
}

export interface DockerfileOptions {
  /** The executable's file name in the build context. */
  binary: string;
  /** The project name: the executable's name in the image. */
  projectName: string;
  port: number;
  platform: string;
  hasAssets: boolean;
}

/** The Dockerfile of the image. */
export function dockerfile(options: DockerfileOptions): string {
  const entrypoint = `/app/${options.projectName}`;
  return [
    '# The distroless image `putnami package --docker` builds, from the executable putnami-build compiled.',
    `FROM --platform=${options.platform} ${IMAGE_BASE}`,
    `COPY --chmod=0755 ${options.binary} ${entrypoint}`,
    // The staged assets carry their modes (directories 0755, files 0644): a
    // --chmod on a directory COPY would set the directories' mode too.
    ...(options.hasAssets ? ['COPY .gen/public /app/.gen/public'] : []),
    `COPY --chown=${IMAGE_USER} --chmod=0755 ${IMAGE_CACHE_FOLDER} /app/.putnami`,
    `COPY --chmod=0644 ${IMAGE_STAMP_FILE} /app/.gen/version.json`,
    `ENV NODE_ENV=production PORT=${options.port} PWD=/app`,
    'WORKDIR /app',
    `EXPOSE ${options.port}/tcp`,
    `ENTRYPOINT ${JSON.stringify([entrypoint])}`,
    '',
  ].join('\n');
}

/**
 * Give the staged assets the modes the CLI's image gives them, whatever the
 * host's umask: 0755 for each directory, which the image's non-root user must
 * traverse, and 0644 for each file.
 */
export function setAssetModes(dir: string): void {
  chmodSync(dir, 0o755);
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) setAssetModes(path);
    else chmodSync(path, 0o644);
  }
}

function filesUnder(dir: string): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) files.push(...filesUnder(path));
    else files.push(path);
  }
  return files.sort();
}

/**
 * Refuse an output directory whose `.gen` is the project's own `.gen`, or that
 * lies inside it: staging the image context there would remove or copy into
 * the client assets the image ships.
 */
export function assertImageOutdir(projectRoot: string, outdir: string): void {
  const projectGen = resolve(projectRoot, '.gen');
  const stagedGen = resolve(outdir, '.gen');
  const inside = (child: string, parent: string): boolean => {
    const rel = relative(parent, child);
    return rel === '' || (!rel.startsWith('..') && !isAbsolute(rel));
  };
  if (inside(stagedGen, projectGen) || inside(resolve(outdir), projectGen)) {
    throw new Error(
      `the image output directory ${outdir} would stage over the project's .gen: choose another --outdir, such as dist`,
    );
  }
}

export interface ImageContextOptions {
  projectRoot: string;
  /** The compiled executable, inside outdir. */
  binary: string;
  outdir: string;
  projectName: string;
  platform: string;
  port?: number;
}

/**
 * Copy the project's `.gen/public`, the client files of the generate step, to
 * `.gen/public` of outdir, beside the executable, which serves them from there:
 * a later build, test or generate of the project changes only its own copy.
 * Answer the copy, or undefined when the project has none.
 */
export function stagePublicFiles(projectRoot: string, outdir: string): string | undefined {
  const source = join(projectRoot, '.gen', 'public');
  const target = join(outdir, '.gen', 'public');
  // An executable written to the project's root already has them beside it.
  const real = (path: string): string => (existsSync(path) ? realpathSync(path) : resolve(path));
  if (real(source) === real(target)) return existsSync(source) ? source : undefined;
  rmSync(target, { recursive: true, force: true });
  if (!existsSync(source) || !statSync(source).isDirectory()) return undefined;
  cpSync(source, target, { recursive: true });
  setAssetModes(target);
  return target;
}

/**
 * Stage the image's build context in outdir beside the executable: the
 * project's `.gen/public`, the empty cache folder, the build stamp and the
 * Dockerfile. Answer the Dockerfile's path. `docker build <outdir>` builds the
 * image.
 */
export function writeImageContext(options: ImageContextOptions): string {
  assertImageOutdir(options.projectRoot, options.outdir);
  rmSync(join(options.outdir, '.gen'), { recursive: true, force: true });
  const publicTarget = stagePublicFiles(options.projectRoot, options.outdir);
  const hasAssets = publicTarget !== undefined;

  // The stamp carries no git-derived bytes, so identical content builds an
  // identical image: a digest of the executable and the assets.
  const hash = createHash('sha256');
  const contents = [options.binary, ...(publicTarget ? filesUnder(publicTarget) : [])];
  for (const file of contents) {
    hash.update(relative(options.outdir, file));
    hash.update('\0');
    hash.update(readFileSync(file));
  }
  const contentHash = hash.digest('hex').slice(0, 12);
  const cacheFolder = join(options.outdir, IMAGE_CACHE_FOLDER);
  rmSync(cacheFolder, { recursive: true, force: true });
  mkdirSync(cacheFolder);
  writeFileSync(
    join(options.outdir, IMAGE_STAMP_FILE),
    `${JSON.stringify({ name: options.projectName, contentHash }, null, 2)}\n`,
  );

  const path = join(options.outdir, 'Dockerfile');
  writeFileSync(
    path,
    dockerfile({
      binary: basename(options.binary),
      projectName: options.projectName,
      port: imagePort(options.projectRoot, options.port),
      platform: options.platform,
      hasAssets,
    }),
  );
  return path;
}
