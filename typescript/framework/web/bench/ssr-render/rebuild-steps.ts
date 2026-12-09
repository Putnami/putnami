/**
 * The steps of an ISR page rebuild, timed one by one in one process.
 *
 * Run:  NODE_ENV=production bun run bench/ssr-render/rebuild-steps.ts   (from typescript/framework/web)
 *
 * The page is the `/tagged` page of the `web` benchmark's part B: a heading and a
 * 1,000-row table behind a lazy route, so React renders it in a Suspense boundary
 * that resolves after the shell. Each row of the output is the mean CPU time of
 * one step, on the main thread:
 *
 * - `renderStaticDocument`: the framework's static render of the page, as a
 *   rebuild runs it;
 * - React alone, with the boundary kept in order or outlined, and the splice that
 *   put an outlined boundary back in order;
 * - the steps after the render: the ETag, the in-memory copy a mutable value
 *   gets, and the JSON the disk layer writes.
 *
 * No test, build or CI run executes it (see README.md).
 */

import { createHash } from 'node:crypto';
import React from 'react';
import { renderToReadableStream } from 'react-dom/server';
import type { RouteObject } from '../../src/shared/router.types';
import { inlineDeferredBoundaries, renderStaticDocument } from '../../src/ssr/static-render';

const ROWS = Array.from({ length: 1000 }, (_, i) => ({
  id: i + 1,
  name: `Item ${i + 1}`,
  price: ((i + 1) * 1.5).toFixed(2),
}));

function Table() {
  return React.createElement(
    'table',
    null,
    React.createElement(
      'tbody',
      null,
      ROWS.map((row) =>
        React.createElement(
          'tr',
          { key: row.id },
          React.createElement('td', null, row.id),
          React.createElement('td', null, row.name),
          React.createElement('td', null, row.price),
        ),
      ),
    ),
  );
}

const LazyPage = React.lazy(async () => ({
  default: () =>
    React.createElement(React.Fragment, null, React.createElement('h1', null, 'Tagged'), React.createElement(Table)),
}));

function Shell() {
  return React.createElement(
    'div',
    { id: 'root' },
    React.createElement(
      'main',
      null,
      React.createElement(React.Suspense, { fallback: null }, React.createElement(LazyPage)),
    ),
    React.createElement('footer', null, 'Rendered on the server'),
  );
}

const routes: RouteObject[] = [{ path: '/tagged', element: React.createElement(Shell) }];

async function reactAlone(progressiveChunkSize?: number): Promise<string> {
  const stream = await renderToReadableStream(React.createElement(Shell), { progressiveChunkSize });
  await stream.allReady;
  return new Response(stream).text();
}

async function step(name: string, run: () => unknown, iterations = 400): Promise<void> {
  for (let i = 0; i < 100; i++) await run();
  const start = Bun.nanoseconds();
  for (let i = 0; i < iterations; i++) await run();
  process.stdout.write(`${name.padEnd(44)} ${((Bun.nanoseconds() - start) / iterations / 1000).toFixed(1)} µs\n`);
}

const outlined = await reactAlone();
const inOrder = await reactAlone(Number.POSITIVE_INFINITY);
const page = Object.freeze({ html: inOrder, status: 200 });

await step('renderStaticDocument', () => renderStaticDocument({ routes, route: '/tagged', pathname: '/tagged' }));
await step('React alone, boundary in order', () => reactAlone(Number.POSITIVE_INFINITY));
await step('React alone, boundary outlined', () => reactAlone());
await step('splice of the outlined boundary', () => inlineDeferredBoundaries(outlined));
await step('splice check of an in-order document', () => inlineDeferredBoundaries(inOrder));
await step('ETag (MD5 of the document)', () => createHash('md5').update(inOrder).digest('hex'));
await step('in-memory copy (structuredClone)', () => structuredClone({ ...page }));
await step('disk layer JSON', () => JSON.stringify({ value: page, expiresAt: null }));
