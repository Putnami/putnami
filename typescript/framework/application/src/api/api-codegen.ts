import { Glob } from 'bun';
import { readdirSync, readFileSync } from 'node:fs';
import { isAbsolute } from 'node:path';
import type { SchemaDefinition } from '@putnami/runtime';
import { formatMistake, mistakeOf } from '@putnami/runtime';
import {
  emitAcceptedInput,
  fileExists,
  GeneratorHelper,
  getBaseName,
  getDirectoryName,
  getProjectRoot,
  joinPath,
  joinPosixPath,
  relativePath,
  toPosixPath,
} from '@putnami/utils';
import type { GenerateResult } from '../application';
import { API_ROUTE_FILES } from '../bundled/missing-routes';
import { loadRegisteredModule } from '../bundled/module-registry';
import type { HttpMethod } from '../http/http-method.type';
import { applyPrefix, asRoute } from './api.utils';
import type { ClientServiceContract } from './client-contract';
import { type EndpointDefinition, isEndpointDefinition } from './route/endpoint.types';
import { checkingSchemaFields } from './route/schema-mistakes';
import { isFormContentType } from './route/uploaded-files';
import { isStreamEndpointDefinition } from './route/stream-endpoint';
import {
  exportedNames,
  findMisnamedRouteFiles,
  type MisnamedRouteFile,
  misnamedRouteFileMistake,
} from './route-file-mistakes';
import { type GeneratedHttpRoute, normalizeGeneratedHttpRoutePath } from '../http-routes/generation';

/** File suffix to HTTP method mapping */
export const FILE_METHOD_MAP: Record<string, HttpMethod | 'ws' | 'multi'> = {
  'get.ts': 'GET',
  'post.ts': 'POST',
  'put.ts': 'PUT',
  'patch.ts': 'PATCH',
  'delete.ts': 'DELETE',
  'ws.ts': 'ws',
  'route.ts': 'multi',
  'routes.ts': 'multi',
};

/**
 * Export key of the first scanning `api()` plugin's generated route loader. The
 * others take `generatedLoaderKey('api', slot)` (see ApiPlugin).
 */
const API_LOADER_KEY = 'api-loader';

/** Folder under `.gen/` that holds the loaders of scan roots outside the project. */
const EXTERNAL_SCAN_ROOTS = '@external';

/**
 * The generated route loader of an absolute scan root: the generate step writes
 * it there and the runtime looks it up there, so both derive it here. A scan
 * root inside the project keeps its path under `.gen/`, but a first folder
 * whose name starts with `@` takes one more, so no project folder lands in
 * `@external`. A root outside the project, such as a workspace library's
 * `src/api`, goes under `.gen/@external/<n>/`, `n` being the count of `..` of
 * its project-relative path, followed by the rest of that path; a root on
 * another drive, which has no relative path, under `.gen/@external/drive/`
 * followed by its absolute path without the drive's colon. Distinct scan roots
 * get distinct loaders, and no loader leaves `.gen/`.
 */
export function apiLoaderPathOf(scanPath: string): string {
  const root = getProjectRoot();
  const relative = toPosixPath(relativePath(root, scanPath));
  const segments = relative.split('/').filter((segment) => segment !== '' && segment !== '.');
  let key: string[];
  if (isAbsolute(relative)) {
    key = [EXTERNAL_SCAN_ROOTS, 'drive', ...segments.map((segment) => segment.replace(/:$/, ''))];
  } else if (segments[0] === '..') {
    const ups = segments.findIndex((segment) => segment !== '..');
    const count = ups === -1 ? segments.length : ups;
    key = [EXTERNAL_SCAN_ROOTS, String(count), ...segments.slice(count)];
  } else {
    key = segments[0]?.startsWith('@') ? [`@${segments[0]}`, ...segments.slice(1)] : segments;
  }
  return joinPath(root, '.gen', ...key, '.api-application.gen.ts');
}

/**
 * Generate the API route loader file by scanning the filesystem.
 * Returns the generated loader path and an export map for the build.
 */
export async function generateApiLoader(
  scanPath: string,
  prefix: string | undefined,
  csrf = false,
  aot = true,
  implicitHead = true,
  clientContract?: ClientServiceContract,
  loaderKey: string = API_LOADER_KEY,
): Promise<{ apiLoaderPath: string; result: GenerateResult }> {
  return checkingSchemaFields(() =>
    writeApiLoader(scanPath, prefix, csrf, aot, implicitHead, clientContract, loaderKey),
  );
}

async function writeApiLoader(
  scanPath: string,
  prefix: string | undefined,
  csrf: boolean,
  aot: boolean,
  implicitHead: boolean,
  clientContract: ClientServiceContract | undefined,
  loaderKey: string,
): Promise<{ apiLoaderPath: string; result: GenerateResult }> {
  // scanPath is project configuration, so a relative value is anchored to the
  // project being built rather than the CLI/agent process working directory.
  scanPath = isAbsolute(scanPath) ? scanPath : joinPath(getProjectRoot(), scanPath);
  const relativeScanPath = relativePath(getProjectRoot(), scanPath);
  const apiLoaderPath = apiLoaderPathOf(scanPath);
  const genDirPath = getDirectoryName(apiLoaderPath);

  // A misnamed route file is a hint, never a failure: warned once per generation.
  const misnamed = misnamedApiRoutes(scanPath);
  const mistakes = misnamed.length > 0 ? [misnamedRouteFileMistake('api', misnamed as [MisnamedRouteFile])] : [];
  for (const mistake of mistakes) process.stderr.write(`warning: ${formatMistake(mistake)}\n`);

  const generator = new GeneratorHelper(apiLoaderPath);
  generator.appendHead(`// generated by the ApiPlugin exploring '${toPosixPath(relativeScanPath)}'`);
  generator.appendHead(`import { ApiPlugin } from "@putnami/application";`);
  const genOptions: Record<string, unknown> = { autoScan: false };
  if (prefix) {
    genOptions['prefix'] = prefix;
  }
  if (csrf) {
    genOptions['csrf'] = true;
  }
  // The scanned routes are registered on the plugin this file constructs, not
  // on the one the application declared, so the first-party client contract has
  // to travel with them. Without it a scanned stream route falls back to the
  // untyped WebSocket bridge while the same provider still publishes
  // x-putnami-client, and every generated client fails on its first frame.
  const contractArgument = clientContract ? `, undefined, undefined, ${JSON.stringify(clientContract)}` : '';
  generator.append(`export default new ApiPlugin(${JSON.stringify(genOptions)}${contractArgument})`);

  const relativeGenScanDir = relativePath(genDirPath, scanPath);
  const apiScanner = new Glob(API_ROUTE_FILES);
  const httpRoutes: GeneratedHttpRoute[] = [];

  for (const scanned of apiScanner.scanSync(scanPath)) {
    // The scan yields native separators. Route keys, import specifiers and
    // provenance paths are written into generated source, so they take the
    // forward-slash form on every platform.
    const f = toPosixPath(scanned);
    if (!servesRouteFile(joinPath(scanPath, f))) continue;
    const fileName = joinPosixPath(relativeGenScanDir, f);
    const moduleName = generator.addImportModule(fileName);
    const route = asRoute(f);
    const evidencePath = toPosixPath(relativePath(getProjectRoot(), joinPath(scanPath, f)));
    const designProvenance = JSON.stringify({ path: evidencePath });

    const method = Object.entries(FILE_METHOD_MAP).find(([suffix]) => fileName.endsWith(suffix))?.[1];

    const methods = await discoverHttpRouteMethods(joinPath(scanPath, f), method, implicitHead);
    const nativePath = applyPrefix(route, prefix);
    const normalized = normalizeGeneratedHttpRoutePath(nativePath);
    if (methods.length > 0) {
      httpRoutes.push({
        ...normalized,
        methods,
        publicEdge: true,
        provenance: {
          package: '@putnami/application',
          sourceKind: 'typed-api',
          // The route inventory names evidence inside the project only: a
          // route file of a scan root outside it, such as a workspace
          // library's, is reported without one.
          ...(evidencePath.startsWith('../') ? {} : { evidencePath }),
        },
      });
    }

    if (method === 'multi') {
      // Build-time AOT: the checks of each method's endpoint, by method.
      const aotArg = aot ? await compileMultiRouteAot(joinPath(scanPath, f)) : '';
      generator.append(
        `  .register('${route}', ${moduleName}, undefined, ${aotArg || 'undefined'}, ${designProvenance}) `,
      );
    } else if (method === 'ws') {
      generator.append(`  .register('${route}', ${moduleName}, undefined, undefined, ${designProvenance}) `);
    } else if (method) {
      // Build-time AOT (api({ aot }), on by default): introspect the endpoint and inline its input checks.
      const aotArg = aot ? await compileRouteAot(joinPath(scanPath, f), method) : '';
      const designArgs = aotArg ? `, ${designProvenance}` : `, undefined, ${designProvenance}`;
      generator.append(`  .register('${route}', ${moduleName}, '${method}'${aotArg}${designArgs}) `);
    }
  }
  generator.append('  ;');
  generator.write();

  return {
    apiLoaderPath,
    result: { exports: { [loaderKey]: apiLoaderPath }, httpRoutes, ...(mistakes.length > 0 ? { mistakes } : {}) },
  };
}

async function discoverHttpRouteMethods(
  absolutePath: string,
  method: HttpMethod | 'ws' | 'multi' | undefined,
  implicitHead: boolean,
): Promise<HttpMethod[]> {
  if (!method) return [];
  try {
    const mod = (await import(absolutePath)) as Record<string, unknown>;
    // A scanned stream answers GET, so it carries the same HEAD companion every
    // other GET route carries when the server serves implicit HEAD. The route
    // inventory has three producers for one route shape — this scan, the
    // registered path in ApiPlugin.generate, and the Go emitter — and they must
    // agree: a gateway that default-denies on the inventory refuses a method the
    // server answers whenever one of them under-reports.
    if (method === 'ws') {
      if (!isStreamEndpointDefinition(mod['default'])) return [];
      return implicitHead ? ['GET', 'HEAD'] : ['GET'];
    }
    if (method === 'multi') {
      const methods = (['GET', 'POST', 'PUT', 'DELETE', 'PATCH'] as HttpMethod[]).filter((candidate) =>
        isEndpointDefinition(mod[candidate]),
      );
      return methods.flatMap((candidate) =>
        candidate === 'GET' && implicitHead ? (['GET', 'HEAD'] as HttpMethod[]) : [candidate],
      );
    }
    const target = mod[method] ?? mod['default'];
    // A stream declared in `get.ts` is a route like any other: it answers GET
    // and negotiates SSE or a WebSocket upgrade from the request headers, and it
    // reports the HEAD companion on the same rule as a unary GET below.
    if (isStreamEndpointDefinition(target)) {
      if (method !== 'GET') return [];
      return implicitHead ? ['GET', 'HEAD'] : ['GET'];
    }
    if (!isEndpointDefinition(target)) return [];
    return method === 'GET' && implicitHead ? ['GET', 'HEAD'] : [method];
  } catch (error) {
    const evidencePath = relativePath(getProjectRoot(), absolutePath);
    const message = error instanceof Error ? error.message : String(error);
    const wrapped = new Error(`inspect typed API route module ${evidencePath}: ${message}`, { cause: error });
    // A framework mistake raised by the module (an invalid schema field) keeps its structured value.
    const mistake = mistakeOf(error);
    throw mistake ? Object.assign(wrapped, { mistake }) : wrapped;
  }
}

/** The exports that make a module an API route: a default endpoint or a method's. */
const ROUTE_EXPORTS: ReadonlySet<string> = new Set(['default', 'GET', 'POST', 'PUT', 'DELETE', 'PATCH']);

/** Whether a module exports a default or a method endpoint, read from its parsed exports. */
function exportsRoute(absolutePath: string): boolean {
  return (exportedNames(absolutePath) ?? []).some((name) => ROUTE_EXPORTS.has(name));
}

/**
 * Whether the scanners serve a scanned route file: every route file name, and
 * a `routes.ts` only when it exports a default or a method (a helper of that
 * name stays out of the loader, the OpenAPI document, the proto and the start
 * guard), or when it re-exports a whole module. Decided from the source, never
 * by running the module.
 */
export function servesRouteFile(absolutePath: string): boolean {
  return getBaseName(absolutePath) !== 'routes.ts' || exportsRoute(absolutePath) || reExportsAll(absolutePath);
}

/**
 * Whether a module re-exports another whole module (`export * from`), whose
 * names a parse of this source alone cannot list: it is served, and generation
 * reads its methods as it reads every route file's.
 */
function reExportsAll(absolutePath: string): boolean {
  try {
    return /^\s*export\s*\*\s*from\s/m.test(readFileSync(absolutePath, 'utf8'));
  } catch {
    return false;
  }
}

/**
 * The misnamed route files of an API scan folder that export a route (a
 * default or a method) the scanner would not serve, read from their parsed
 * exports and never run: a helper with a route-like name (`soft.delete.ts`,
 * `user.routes.ts`, a shared `[id].ts`) exports none and is left alone. A
 * candidate beside the exact route file it reads as is another module: the
 * directory listing decides, since on a case-insensitive file system `GET.ts`
 * makes `get.ts` exist.
 */
function misnamedApiRoutes(scanPath: string): MisnamedRouteFile[] {
  const root = getProjectRoot();
  return findMisnamedRouteFiles(scanPath, Object.keys(FILE_METHOD_MAP), 'get.ts', { dotted: true }).filter(
    (candidate) => !listsExactly(joinPath(root, candidate.expected)) && exportsRoute(joinPath(root, candidate.file)),
  );
}

/** Whether a file exists under exactly this name, letter case included. */
function listsExactly(absolutePath: string): boolean {
  try {
    return readdirSync(getDirectoryName(absolutePath)).includes(getBaseName(absolutePath));
  } catch {
    return false;
  }
}

/**
 * Import a route module at build time and, when its endpoint declares an input
 * schema, emit the fourth `register(...)` argument: the checks of its inputs,
 * written as code, which the server binds to the schemas at start without
 * building a function from source. Any failure (unresolvable import, throwing
 * module, a schema the checks do not cover) yields `''` for the route or the
 * input, which the server then compiles when it starts.
 */
async function compileRouteAot(absFilePath: string, method: HttpMethod): Promise<string> {
  try {
    const mod = (await import(absFilePath)) as Record<string, unknown>;
    // Resolve the SAME endpoint the runtime register() picks: method export first,
    // then default. A mismatch would compile checks for the wrong schema, which
    // the digest of each check then refuses.
    const def = mod[method] ?? mod['default'];
    const checks = emitInputChecks(def);
    return checks ? `, ${checks}` : '';
  } catch {
    return '';
  }
}

/**
 * The checks of a multi-method route module (`route.ts`), by method:
 * `{ methods: { GET: { checks: … }, … } }`, or `''` when no method declares an
 * input schema or the module cannot be imported.
 */
async function compileMultiRouteAot(absFilePath: string): Promise<string> {
  try {
    const mod = (await import(absFilePath)) as Record<string, unknown>;
    const methods = (['GET', 'POST', 'PUT', 'DELETE', 'PATCH'] as const).flatMap((method) => {
      const checks = emitInputChecks(mod[method]);
      return checks ? [`${method}: ${checks}`] : [];
    });
    return methods.length > 0 ? `{ methods: { ${methods.join(', ')} } }` : '';
  } catch {
    return '';
  }
}

/** Emit `{ checks: { params: …, query: …, headers: …, body: … } }` for an endpoint, or `undefined`. */
function emitInputChecks(def: unknown): string | undefined {
  if (!isEndpointDefinition(def) || !def.schemas) return undefined;
  const schemas: EndpointDefinition['schemas'] = def.schemas;
  const parts: string[] = [];
  appendCheck(parts, 'params', schemas.params, true);
  appendCheck(parts, 'query', schemas.query, true);
  appendCheck(parts, 'headers', schemas.headers, true);
  if (!schemas.bodyBinary) appendCheck(parts, 'body', schemas.body, isFormContentType(schemas.bodyContentType));
  return parts.length > 0 ? `{ checks: { ${parts.join(', ')} } }` : undefined;
}

function appendCheck(parts: string[], key: string, schema: SchemaDefinition | undefined, coerce: boolean): void {
  if (!schema) return;
  const emitted = emitAcceptedInput(schema, { coerce, typed: true });
  if (emitted) parts.push(`${key}: { digest: '${emitted.digest}', create: ${emitted.source} }`);
}

/**
 * Resolve the API route module from available sources.
 * Priority: preloaded → loader registered under `loaderKey` → dynamic import.
 */
export async function resolveApiModule(
  preloadedModule: Record<string, unknown> | undefined,
  apiLoaderPath: string | undefined,
  scanPath: string | undefined,
  loaderKey: string = API_LOADER_KEY,
): Promise<Record<string, unknown> | undefined> {
  if (preloadedModule) return preloadedModule;

  const registered = await loadRegisteredModule(loaderKey);
  if (registered) return registered;

  // Determine loader path (set eagerly in the constructor, or inferred at runtime)
  let loaderPath = apiLoaderPath;
  if (!loaderPath && scanPath) loaderPath = apiLoaderPathOf(scanPath);

  if (loaderPath && fileExists(loaderPath)) {
    return import(loaderPath);
  }

  return undefined;
}
