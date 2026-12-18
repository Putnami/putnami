/**
 * Performance benchmarks for the @putnami/web SSR render path.
 *
 * Run:  bun run bench/ssr-render/bench.ts        (from typescript/framework/web)
 *
 * Measures in-process SSR render throughput (render-to-completion) for
 * representative pages. No network, no server, so the numbers compare between
 * two runs on one host, which makes render-cost regressions measurable instead
 * of qualitative. No test, build or CI run executes it (see README.md).
 */

import React from 'react';
import type { HttpResponse } from '@putnami/application';
// putnami:allow-import white-box: reads the source module, not the package entry
import { runInContext } from '../../../runtime/src/context/context.utils';
import RootHtml from '../../src/ssr/default.html';
import { pageRenderer } from '../../src/ssr/page.renderer';
import { RouteStylesheets } from '../../src/ssr/route-stylesheets';
import { createStaticHandlerCache } from '../../src/ssr/static-handlers';

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

interface BenchResult {
  name: string;
  ops: number;
  avgNs: number;
  p99Ns: number;
}

async function bench(name: string, iterations: number, fn: () => void | Promise<void>): Promise<BenchResult> {
  // Warmup
  const warmup = Math.min(1000, Math.floor(iterations / 10));
  for (let i = 0; i < warmup; i++) await fn();

  // Measure
  const timings: number[] = [];
  const batchSize = 50;
  const batches = Math.ceil(iterations / batchSize);

  for (let b = 0; b < batches; b++) {
    const count = Math.min(batchSize, iterations - b * batchSize);
    const start = performance.now();
    for (let i = 0; i < count; i++) await fn();
    const elapsed = performance.now() - start;
    timings.push(elapsed / count);
  }

  timings.sort((a, b) => a - b);
  const avg = timings.reduce((s, t) => s + t, 0) / timings.length;
  const p99 = timings[Math.floor(timings.length * 0.99)] ?? timings[timings.length - 1];

  return {
    name,
    ops: Math.round(1000 / avg),
    avgNs: Math.round(avg * 1_000_000),
    p99Ns: Math.round(p99 * 1_000_000),
  };
}

function printResults(results: BenchResult[]) {
  const nameWidth = Math.max(40, ...results.map((r) => r.name.length + 2));
  const sep = '-'.repeat(nameWidth + 40);

  const log = (msg: string) => process.stdout.write(`${msg}\n`);

  log(sep);
  log(`${'Benchmark'.padEnd(nameWidth)}${'ops/s'.padStart(12)}${'avg (ns)'.padStart(14)}${'p99 (ns)'.padStart(14)}`);
  log(sep);
  for (const r of results) {
    log(
      `${r.name.padEnd(nameWidth)}${r.ops.toLocaleString().padStart(12)}${r.avgNs.toLocaleString().padStart(14)}${r.p99Ns.toLocaleString().padStart(14)}`,
    );
  }
  log(sep);
}

// ---------------------------------------------------------------------------
// SSR render harness — drives the real pageRenderer to completion
// ---------------------------------------------------------------------------

function createMockContext(overrides: Record<string, unknown> = {}) {
  return {
    req: new Request('http://localhost/'),
    headers: new Headers(),
    params: {},
    queryParams: () => ({}),
    body: async () => undefined,
    statusCode: 0,
    ...overrides,
  } as never;
}

/**
 * A renderer for a route tree, built once as the application builds one per
 * page: `cached` gives it the application's static handler cache, otherwise
 * the router's static handler is rebuilt on every request.
 */
function createRenderer(routes: Record<string, unknown>[], cached = true, stylesheets?: RouteStylesheets) {
  const tree = routes as never[];
  return pageRenderer(
    () => tree,
    () => RootHtml,
    () => 'hydrate.js',
    5000,
    undefined,
    undefined,
    undefined,
    undefined,
    cached ? createStaticHandlerCache() : undefined,
    stylesheets ? () => stylesheets : undefined,
  );
}

/** Render one request to completion (streams the full document body). */
async function renderToCompletion(handler: ReturnType<typeof createRenderer>): Promise<void> {
  const ctx = createMockContext();
  const response = await runInContext(ctx, async () => (await handler(ctx)) as HttpResponse);
  // Drain the streamed body so we measure render-to-completion, not just TTFB.
  await response?.get().text();
}

/** A root route with an index page and five sibling pages, as a small application has. */
function sixRoutes(): Record<string, unknown>[] {
  const page = (text: string) => React.createElement('div', null, text);
  return [
    {
      path: '/',
      children: [
        { index: true, element: page('Hello SSR') },
        ...['about', 'pricing', 'docs/:slug', 'users/:id', 'settings'].map((path) => ({ path, element: page(path) })),
      ],
    },
  ];
}

/** A component that re-executes per render (representative of a real page). */
function Table({ rows }: { rows: number }) {
  return React.createElement(
    'table',
    null,
    React.createElement(
      'tbody',
      null,
      Array.from({ length: rows }, (_, i) =>
        React.createElement(
          'tr',
          { key: i },
          React.createElement('td', null, String(i + 1)),
          React.createElement('td', null, `Item ${i + 1}`),
          React.createElement('td', null, (i * 1.5).toFixed(2)),
        ),
      ),
    ),
  );
}

// ---------------------------------------------------------------------------
// Benchmarks
// ---------------------------------------------------------------------------

async function benchSsrRender(): Promise<BenchResult[]> {
  const results: BenchResult[] = [];

  const minimal = createRenderer([{ path: '/', element: React.createElement('div', null, 'Hello SSR') }]);
  results.push(await bench('SSR render: minimal page', 5000, () => renderToCompletion(minimal)));

  const six = createRenderer(sixRoutes());
  results.push(await bench('SSR render: minimal page, six routes', 5000, () => renderToCompletion(six)));

  // The same page with the stylesheets a CSS-importing application registers: the head links
  // the root's and the page's, and the hydration script carries every route's.
  const styledRoutes = sixRoutes();
  const root = styledRoutes[0] as { id?: string; children: { id?: string; path?: string }[] };
  root.id = 'root-layout';
  for (const child of root.children) child.id = `root-${child.path ?? 'index'}-page`;
  const stylesheets = new RouteStylesheets(
    Object.fromEntries([root, ...root.children].map((route, i) => [route.id, [`/react/chunk.${i}.css`]])),
  );
  const styled = createRenderer(styledRoutes, true, stylesheets);
  results.push(await bench('SSR render: six routes, route stylesheets', 5000, () => renderToCompletion(styled)));

  const sixUncached = createRenderer(sixRoutes(), false);
  results.push(await bench('SSR render: six routes, handler per request', 5000, () => renderToCompletion(sixUncached)));

  const table100 = createRenderer([{ path: '/', element: React.createElement(Table, { rows: 100 }) }]);
  results.push(await bench('SSR render: 100-row table', 3000, () => renderToCompletion(table100)));

  const table1000 = createRenderer([{ path: '/', element: React.createElement(Table, { rows: 1000 }) }]);
  results.push(await bench('SSR render: 1000-row table', 800, () => renderToCompletion(table1000)));

  return results;
}

async function main() {
  const log = (msg: string) => process.stdout.write(`${msg}\n`);

  log('Running: SSR render throughput...');
  const allResults = await benchSsrRender();

  log('\n');
  printResults(allResults);
}

// biome-ignore lint/suspicious/noConsole: benchmark output tool
main().catch(console.error);
