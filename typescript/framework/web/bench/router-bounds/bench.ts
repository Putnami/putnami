/**
 * Measures the router `@putnami/web` ships against the bounds of the ADR
 * `web-owns-its-router`:
 *
 * - client: the gzip bytes the router's kept API, the router core with its
 *   React bindings, adds to a bundle of React and React DOM alone, built with
 *   the flags of the client build (Bun, browser target, minified, NODE_ENV
 *   production), gzip -6: at most 14 KiB;
 * - server: the match-and-load time of one request on the six-route page of
 *   `bench/ssr-render`: at most 7 µs.
 *
 * Run:  bun run bench/router-bounds/bench.ts   (from typescript/framework/web)
 *
 * `REACT_ROUTER_ROOT=<folder of a react-router package>` adds React Router's
 * rows and a match-and-load parity check: the workspace no longer installs
 * one. No test, build or CI run executes it (see README.md).
 */

import { readFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { gzipSync } from 'node:zlib';
import type { BunPlugin } from 'bun';
import React from 'react';
import { localizedBuildDefine } from '../../src/ssr/generator/localized-build';
import { packageRootFrom, productionBuildOf } from '../../src/ssr/generator/production-builds';
import type { createStaticHandler, data, RouteObject, redirect } from '../../src/shared/router';

const here = import.meta.dir;
const log = (msg: string) => process.stdout.write(`${msg}\n`);

/**
 * The React Router the comparison rows measure: `REACT_ROUTER_ROOT`, or one installed above the bench.
 * Without one, the bench measures the shipped router alone.
 */
const reactRouterRoot = process.env['REACT_ROUTER_ROOT'] ?? packageRootFrom('react-router', here);
const reactRouterVersion =
  reactRouterRoot &&
  (JSON.parse(readFileSync(join(reactRouterRoot, 'package.json'), 'utf8')) as { version: string }).version;

// ---------------------------------------------------------------------------
// Client bytes
// ---------------------------------------------------------------------------

/** The React Router symbols `@putnami/web` imported in the browser and kept, by the names the router exports. */
const KEPT = [
  'createBrowserRouter',
  'RouterProvider',
  'Outlet',
  'Link',
  'Form',
  'matchRoutes',
  'generatePath',
  'parsePath',
  'createPath',
  'data',
  'redirect',
  'redirectDocument',
  'isRouteErrorResponse',
  'useActionData',
  'useFetcher',
  'useHref',
  'useInRouterContext',
  'useLoaderData',
  'useLocation',
  'useMatch',
  'useNavigate',
  'useNavigation',
  'useParams',
  'useRevalidator',
  'useRouteError',
  'useRouteLoaderData',
  'useSearchParams',
];
/** React Router internals the framework read before the swap, and the shipped router's equivalents. */
const KEPT_INTERNALS: [string, string][] = [
  ['UNSAFE_DataRouterContext', 'RouterContext'],
  ['UNSAFE_DataRouterStateContext', 'RouterStateContext'],
  ['UNSAFE_RouteContext', 'RouteContext'],
  ['UNSAFE_useScrollRestoration', 'useScrollRestoration'],
];
/** The ten re-exported hooks no consumer used: the shipped router drops them. */
const DROPPED = [
  'useBlocker',
  'useBeforeUnload',
  'useRoutes',
  'useOutlet',
  'useOutletContext',
  'useNavigationType',
  'useLinkClickHandler',
  'useResolvedPath',
  'useFormAction',
  'useSubmit',
];

/** A page entry that hydrates React, as every client bundle does. */
const HYDRATE = `import React from 'react';
import { hydrateRoot } from 'react-dom/client';
hydrateRoot(document.getElementById('root'), React.createElement('div'));
`;

/**
 * The router client the `router` rows weigh: the shipped router core with its React bindings, or the module
 * `ROUTER_CLIENT_ENTRY` names, which must export the kept API by the same names.
 */
const routerClient = process.env['ROUTER_CLIENT_ENTRY']
  ? resolve(process.env['ROUTER_CLIENT_ENTRY'])
  : join(here, '../../src/client/bindings/index.ts');
const ROUTER_KEPT = [...KEPT, ...KEPT_INTERNALS.map(([, own]) => own)];
/** The kept names a router without React exports, weighed for information in the `core-alone` row. */
const ROUTER_CORE = [
  'createBrowserRouter',
  'matchRoutes',
  'generatePath',
  'parsePath',
  'createPath',
  'data',
  'redirect',
  'redirectDocument',
  'isRouteErrorResponse',
];
/**
 * The router core without React the `core-alone` row weighs: the shipped core, or the module
 * `ROUTER_CORE_ENTRY` names.
 */
const routerCore = process.env['ROUTER_CORE_ENTRY']
  ? resolve(process.env['ROUTER_CORE_ENTRY'])
  : join(here, '../../src/shared/router/index.ts');

/**
 * The router server the server rows time: the shipped core, or the module `ROUTER_SERVER_ENTRY` names, which
 * must export `createStaticHandler`, `data` and `redirect`.
 */
const routerServer = process.env['ROUTER_SERVER_ENTRY']
  ? resolve(process.env['ROUTER_SERVER_ENTRY'])
  : join(here, '../../src/shared/router/index.ts');

/** Fails the run when a router module misses a name it must export: a bundler drops it in silence. */
async function requireExports(module: string, names: string[]): Promise<Record<string, unknown>> {
  const loaded = (await import(module)) as Record<string, unknown>;
  const missing = names.filter((name) => !(name in loaded));
  if (missing.length) throw new Error(`${module} does not export ${missing.join(', ')}`);
  return loaded;
}

const ENTRIES: Record<string, string> = {
  react: HYDRATE,
  ...(reactRouterRoot && {
    'react-router-kept': `${HYDRATE}export { ${[...KEPT, ...KEPT_INTERNALS.map(([rr]) => rr)].join(', ')} } from 'react-router';\n`,
    'react-router-all': `${HYDRATE}export { ${[...KEPT, ...KEPT_INTERNALS.map(([rr]) => rr), ...DROPPED].join(', ')} } from 'react-router';\n`,
    'react-router-provider': `${HYDRATE}export { createBrowserRouter, RouterProvider } from 'react-router';\n`,
  }),
  router: `${HYDRATE}export { ${ROUTER_KEPT.join(', ')} } from '${routerClient}';\n`,
  'router-provider': `${HYDRATE}export { createBrowserRouter, RouterProvider } from '${routerClient}';\n`,
  'core-alone': `${HYDRATE}export { ${ROUTER_CORE.join(', ')} } from '${routerCore}';\n`,
};

/** Resolves the virtual entries and React Router's production build. */
const entriesPlugin: BunPlugin = {
  name: 'router-bench-entries',
  setup(build) {
    build.onResolve({ filter: /^entry:/ }, (args) => ({
      path: args.path.slice('entry:'.length),
      namespace: 'router-bench',
    }));
    build.onLoad({ filter: /.*/, namespace: 'router-bench' }, (args) => ({
      contents: ENTRIES[args.path] as string,
      loader: 'tsx',
      resolveDir: here,
    }));
    if (reactRouterRoot) {
      const root = reactRouterRoot;
      build.onResolve({ filter: /^react-router$/ }, () => ({ path: productionBuildOf(root, '.') as string }));
    }
    // Every row bundles the workspace's React, React Router from another root included.
    build.onResolve({ filter: /^react(-dom)?(\/.*)?$/ }, (args) => ({ path: Bun.resolveSync(args.path, here) }));
  },
};

/**
 * The bytes of one entry, built as the client build of an application is
 * (`localized-build.ts`): of a localized application, with the locale code,
 * or of an application without locales, which drops it.
 */
async function clientBytes(entry: string, localized = true): Promise<{ raw: number; gzip: number }> {
  const result = await Bun.build({
    entrypoints: [`entry:${entry}`],
    target: 'browser',
    format: 'esm',
    minify: true,
    define: { 'process.env.NODE_ENV': '"production"', ...localizedBuildDefine(localized) },
    sourcemap: 'none',
    conditions: ['browser'],
    plugins: [entriesPlugin],
  });
  if (!result.success) throw new AggregateError(result.logs, `building ${entry} failed`);
  let raw = 0;
  let gzip = 0;
  for (const output of result.outputs) {
    const bytes = new Uint8Array(await output.arrayBuffer());
    raw += bytes.length;
    gzip += gzipSync(bytes, { level: 6 }).length;
  }
  return { raw, gzip };
}

const kib = (bytes: number) => `${(bytes / 1024).toFixed(1)} KiB`;
/** The client bound of the kept API, gzip added to React and React DOM (see the ADR `web-owns-its-router`). */
const CLIENT_BOUND = 14 * 1024;
/** The server bound of the six-route match-and-load, in microseconds (see the same ADR). */
const SERVER_BOUND_MICROSECONDS = 7;

async function benchClient() {
  await requireExports(routerClient, ROUTER_KEPT);
  await requireExports(routerCore, ROUTER_CORE);
  const sizes: Record<string, { raw: number; gzip: number }> = {};
  for (const entry of Object.keys(ENTRIES)) sizes[entry] = await clientBytes(entry);
  const base = sizes['react'] as { raw: number; gzip: number };
  log(
    `\nClient bundle${reactRouterVersion ? `, React Router ${reactRouterVersion}` : ''} (gzip -6, minified, production)`,
  );
  log(`${'Entry'.padEnd(44)}${'raw'.padStart(12)}${'gzip'.padStart(12)}${'added gzip'.padStart(14)}`);
  // The bound holds for every application: the rows above keep the locale code, this one shows what an application without locales ships.
  sizes['router, application without locales'] = await clientBytes('router', false);
  for (const [entry, size] of Object.entries(sizes)) {
    log(
      `${entry.padEnd(44)}${kib(size.raw).padStart(12)}${kib(size.gzip).padStart(12)}${(entry === 'react' ? '' : `+${kib(size.gzip - base.gzip)}`).padStart(14)}`,
    );
  }
  return {
    added: (sizes['router'] as { gzip: number }).gzip - base.gzip,
    withoutLocales: (sizes['router, application without locales'] as { gzip: number }).gzip - base.gzip,
  };
}

// ---------------------------------------------------------------------------
// Server match-and-load
// ---------------------------------------------------------------------------

/** The route tree of `bench/ssr-render`'s six-route page: a root with an index page and five siblings. */
function sixRoutes(withLoaders = false): RouteObject[] {
  const page = (text: string) => React.createElement('div', null, text);
  const loader = withLoaders ? async () => ({ ok: true }) : undefined;
  return [
    {
      path: '/',
      loader,
      children: [
        { index: true, element: page('Hello SSR'), loader },
        ...['about', 'pricing', 'docs/:slug', 'users/:id', 'settings'].map((path) => ({
          path,
          element: page(path),
          loader,
        })),
      ],
    },
  ];
}

interface Query {
  query(request: Request): Promise<unknown>;
}

/** Median over rounds of the mean time of one `query`, in microseconds. */
async function timeQuery(handler: Query, url: string, iterations: number, rounds: number): Promise<number> {
  for (let i = 0; i < 2000; i++) await handler.query(new Request(url));
  const means: number[] = [];
  for (let r = 0; r < rounds; r++) {
    const start = performance.now();
    for (let i = 0; i < iterations; i++) await handler.query(new Request(url));
    means.push(((performance.now() - start) * 1000) / iterations);
  }
  means.sort((a, b) => a - b);
  return means[Math.floor(means.length / 2)] as number;
}

/** A tree that exercises ranking, optional segments, splats, nested layouts, loader errors and redirects. */
function parityRoutes(redirectTo: typeof redirect, withStatus: typeof data): RouteObject[] {
  const boom = () => {
    throw new Error('boom');
  };
  return [
    {
      path: '/',
      errorElement: 'root error',
      loader: () => ({ root: true }),
      children: [
        { index: true, loader: () => 'home' },
        { path: 'users/new', loader: () => 'new' },
        { path: 'users/:id', loader: ({ params }) => params['id'] },
        { path: 'about', loader: () => 'plain about' },
        { path: ':lang?/about', loader: ({ params }) => params['lang'] ?? 'none' },
        { path: 'docs/*', loader: ({ params }) => params['*'] },
        // An error thrown two levels below its boundary: the layout between keeps its data.
        { path: 'deep', loader: () => 'layout', children: [{ index: true, loader: boom }] },
        {
          path: 'w/:workspace',
          loader: ({ params }) => params['workspace'],
          errorElement: 'workspace error',
          children: [
            { index: true },
            { path: 'settings', loader: boom },
            { path: 'old', loader: () => redirectTo('/w/x/settings') },
            { path: 'gone', loader: () => withStatus({ missing: true }, 404) },
          ],
        },
      ],
    },
  ];
}

/** The router whose server rows are timed: the shipped core, or the module `ROUTER_SERVER_ENTRY` names. */
let ours: { createStaticHandler: typeof createStaticHandler; redirect: typeof redirect; data: typeof data };

/** What each router answers for a set of URLs: the shipped router must agree with React Router. */
async function parity(rr: {
  createStaticHandler: (routes: never[]) => Query;
  redirect: typeof redirect;
  data: typeof data;
}) {
  const shape = async (ctx: unknown) => {
    if (ctx instanceof Response) return JSON.stringify({ redirect: ctx.status, location: ctx.headers.get('Location') });
    const c = ctx as {
      statusCode: number;
      matches: { route: { id: string }; params: object; pathname: string; pathnameBase: string }[];
      loaderData: object;
      errors: Record<string, unknown> | null;
    };
    const errors =
      c.errors &&
      Object.fromEntries(
        Object.entries(c.errors).map(([id, e]) => [
          id,
          (e as { status?: number; message?: string }).status ?? (e as Error).message,
        ]),
      );
    return JSON.stringify({
      status: c.statusCode,
      matches: c.matches.map((m) => [m.route.id, m.params, m.pathname, m.pathnameBase]),
      loaderData: c.loaderData,
      errors,
    });
  };
  const trees: [string, (r: typeof redirect, d: typeof data) => RouteObject[], string[]][] = [
    [
      'six routes',
      () => sixRoutes(),
      [
        '/',
        '/about',
        '/ABOUT',
        '/pricing/',
        '/docs/intro',
        '/docs/a%20b',
        '/users/42',
        '/settings',
        '/missing',
        '/docs',
      ],
    ],
    [
      'parity tree',
      (r, d) => parityRoutes(r, d),
      [
        '/',
        '/users/new',
        '/users/7',
        '/about',
        '/fr/about',
        '/docs',
        '/docs/a/b%2Fc',
        '/w/acme',
        '/w/acme/',
        '/w/acme/settings',
        '/w/acme/old',
        '/w/acme/gone',
        '/W/Acme/Settings',
        '/nope/nope/nope',
        '/deep',
      ],
    ],
  ];
  let agree = 0;
  let total = 0;
  for (const [, tree, urls] of trees) {
    // Each router reads redirects and data of its own making.
    const theirs = rr.createStaticHandler(tree(rr.redirect, rr.data) as never[]);
    const handler = ours.createStaticHandler(tree(ours.redirect, ours.data));
    for (const url of urls) {
      const a = await shape(await theirs.query(new Request(`http://localhost${url}`)));
      const b = await shape(await handler.query(new Request(`http://localhost${url}`)));
      total++;
      if (a === b) agree++;
      else log(`  mismatch ${url}:\n    react-router ${a}\n    router       ${b}`);
    }
  }
  log(`Match-and-load parity with React Router: ${agree}/${total} URLs`);
  return agree === total;
}

async function benchServer() {
  ours = (await requireExports(routerServer, ['createStaticHandler', 'data', 'redirect'])) as typeof ours;
  const rr =
    reactRouterRoot &&
    ((await import(
      process.env['REACT_ROUTER_ROOT'] ? join(reactRouterRoot, 'dist/development/index.mjs') : 'react-router'
    )) as { createStaticHandler: (routes: never[]) => Query; redirect: typeof redirect; data: typeof data });
  const agrees = rr ? await parity(rr) : true;
  const rows: [string, Query, string][] = [];
  for (const withLoaders of [false, true]) {
    const label = withLoaders ? 'six routes, two loaders' : 'six routes';
    if (rr) {
      rows.push([
        `react-router: ${label}`,
        rr.createStaticHandler(sixRoutes(withLoaders) as never[]),
        'http://localhost/',
      ]);
    }
    rows.push([`router: ${label}`, ours.createStaticHandler(sixRoutes(withLoaders)), 'http://localhost/']);
  }
  const rounds = Number(process.env['ROUNDS'] ?? 9);
  // Rounds alternate between the routers, so a drift of the host weighs on both.
  const results = new Map<string, number[]>();
  for (let r = 0; r < rounds; r++) {
    for (const [name, handler, url] of rows) {
      const list = results.get(name) ?? [];
      list.push(await timeQuery(handler, url, 20_000, 1));
      results.set(name, list);
    }
  }
  log(`\nServer match-and-load, one request (median of ${rounds} alternated rounds of 20,000)`);
  const medians: Record<string, number> = {};
  for (const [name, list] of results) {
    list.sort((a, b) => a - b);
    medians[name] = list[Math.floor(list.length / 2)] as number;
    log(`${name.padEnd(44)}${`${(medians[name] as number).toFixed(2)} µs`.padStart(12)}`);
  }
  return { sixRoutes: medians['router: six routes'] as number, agrees };
}

async function main() {
  log(
    `Bun ${Bun.version}, ${process.platform}-${process.arch}, ${reactRouterRoot ? `React Router ${reactRouterVersion} from ${reactRouterRoot}` : 'no React Router (set REACT_ROUTER_ROOT to compare)'}`,
  );
  const client = await benchClient();
  const server = await benchServer();
  const clientHolds = client.added <= CLIENT_BOUND;
  const serverHolds = server.sixRoutes <= SERVER_BOUND_MICROSECONDS;
  log('\nBounds');
  log(
    `client router, kept API: +${kib(client.added)} gzip (bound ${kib(CLIENT_BOUND)}): ${clientHolds ? 'holds' : 'missed'}; +${kib(client.withoutLocales)} without locales`,
  );
  log(
    `server match-and-load, six routes: ${server.sixRoutes.toFixed(2)} µs (bound ${SERVER_BOUND_MICROSECONDS} µs): ${serverHolds ? 'holds' : 'missed'}`,
  );
  // A missed bound or a parity mismatch fails the run, so a quote cannot read a miss as a pass.
  if (!clientHolds || !serverHolds || !server.agrees) process.exitCode = 1;
}

main().catch((error) => {
  // biome-ignore lint/suspicious/noConsole: benchmark output tool
  console.error(error);
  process.exit(1);
});
