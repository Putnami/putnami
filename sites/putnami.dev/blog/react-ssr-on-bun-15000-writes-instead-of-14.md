---
title: 15,000 writes instead of 14: React SSR on Bun
description: Why React Router's default server spends four times more CPU per element on Bun than on Node.js, and two ways to fix it in your own entry.
author: Fabien Dumay
date: 2026-12-18
---

On Bun, React Router’s default server spends four times more CPU per rendered element than on Node.js. The same React DOM version selects a different server build on Bun: it hands every small piece of HTML to the stream on its own, and each piece then crosses a chain of stream adapters. In a standalone reproduction, a 1000-row table makes 15,016 writes to the rendering destination on Bun and 14 on Node.js. These are stream writes, not system calls or TCP packets.

## The symptom: four times slower per element, on one runtime only

A useful way to read a framework’s server cost is per element: render the same table with 100 rows and with 1000, and divide the difference in CPU time by 900. In these five setups, moving from Node.js to Bun makes that number go down or stay close for four of them. For React Router, it goes up almost four times.

![CPU time per extra table row on Node.js 24 and Bun 1.4.5 for five setups: lower or equal on Bun for four of them, but 5.3 µs on Node.js and 20.7 µs on Bun for React Router](/assets/blog/react-ssr-on-bun-15000-writes-instead-of-14/bun-per-row.svg)

| Framework | CPU per extra row, Node.js 24 | CPU per extra row, Bun 1.4.5 |
| --- | --- | --- |
| React alone, no framework | 2.2 µs | 1.9 µs |
| Next.js Pages Router | 3.6 µs | 2.0 µs |
| TanStack Start | 3.1 µs | 2.6 µs |
| Vike | 4.2 µs | 4.0 µs |
| React Router 8.5.4 | 5.3 µs | 20.7 µs |

CPU time per request on one pinned core, same sources and lockfile on both runtimes, median of 5 rounds ([Putnami/bench, 2026-12-16-web-reference and 2026-12-16-web-bun](https://github.com/Putnami/bench/tree/main/results)). On the 1000-row page, React Router spends 21.5 ms per request on Bun and 6.1 ms on Node.js.

The growth is per element: the more the page renders, the wider the gap. A small page hides it.

## What the profile shows: the bridge, not the render

Profiled on `/table/1000`, React Router on Bun spends almost nothing rendering. The time goes into moving the HTML to the socket.

| Share of busy CPU, `/table/1000` | Node.js | Bun |
| --- | --- | --- |
| `writeReadableStreamToWritable` (React Router’s bridge to the response) | about 2 % | 48 % |
| The response’s `write` |  | 22 % |
| React’s `writeChunk` | 9 % | 17 % |
| The render itself | 39 % | about 7 % |
| Loader data encoding (turbo-stream) | 24 % | 9.5 % |

Bun’s profiler records no idle samples and repeats frames on recursion, so these shares are approximate and the profiles should not be read as a precise cross-runtime accounting.

React Router’s default server entry renders with `renderToPipeableStream`, pipes it into a Node.js `PassThrough`, turns that into a Web `ReadableStream` with `createReadableStreamFromReadable`, and writes that to the response with `writeReadableStreamToWritable`. For each piece that goes through, the bridge does a `Buffer.from`, an `enqueue`, a `reader.read()`, about three promises (`Promise.race`, `.finally`) and a native `res.write`: about 1.9 µs of CPU on Bun.

That is cheap for one piece. The question is how many pieces reach the bridge. In the standalone reproduction below, React DOM emits 14 writes for the whole table on Node.js and 15,016 on Bun. In the full application, the response receives 21 and 15,300 writes respectively in the separate fixes experiment.

![React Router's default server entry, from renderToPipeableStream through PassThrough, createReadableStreamFromReadable and writeReadableStreamToWritable to res.write; the standalone reproduction measures 14 React DOM writes with the Node.js build and 15,016 with the Bun build](/assets/blog/react-ssr-on-bun-15000-writes-instead-of-14/bun-adapter-chain.svg)

## The cause: two React DOM builds, one buffers and one does not

`react-dom` ships one server build per platform and picks it through the `exports` field of its `package.json`. On Node.js, `react-dom/server` resolves to `server.node.js`; on Bun, the `"bun"` condition matches first and it resolves to `server.bun.js`. Same API, same version, different code.

The Node.js build gathers the HTML React produces into a 4 KB buffer, and flushes the buffer as it fills or when the stream needs to flush:

```js
// react-dom-server.node.production.js, abridged
function writeChunk(destination, chunk) {
  // ...
  target = textEncoder.encodeInto(chunk, currentView.subarray(writtenBytes));
  writtenBytes += target.written;
  // ...
  4096 === writtenBytes &&
    (writeToDestination(destination, currentView),
    (currentView = new Uint8Array(4096)),
    (writtenBytes = 0));
}
```

The Bun build writes every piece as it comes:

```js
// react-dom-server.bun.production.js
function writeChunk(destination, chunk) {
  0 !== chunk.length && destination.write(chunk);
}
```

React produces many small pieces per element: an opening tag, a text, a closing tag. On the 1000-row table, that is about 15 per row. With a buffer, they become 14 writes for the page; without one, 15,016.

Each build is reasonable on its own. Unbuffered writes cost little when the destination is a fast native sink. They become expensive when the destination is a chain of adapters that pays its full price for every write, which is what a framework’s Node.js-style server entry puts there. Neither React nor React Router is wrong alone; the cost comes from the two meeting.

## Reproduce it in thirty lines

No framework is needed. Render a table, pipe it into a `Writable` that counts its writes, and run the same file with `NODE_ENV=production` under `node` and `bun`:

```js
import { Writable } from "node:stream";
import { createElement as h } from "react";
import { renderToPipeableStream } from "react-dom/server";

function Table({ rows }) {
  const items = [];
  for (let i = 1; i <= rows; i++)
    items.push(h("tr", { key: i }, h("td", null, i), h("td", null, `Item ${i}`), h("td", null, (i * 1.5).toFixed(2))));
  return h("html", null, h("body", null, h("table", null, h("tbody", null, items))));
}

let writes = 0;
const sink = new Writable({ write(chunk, encoding, callback) { writes++; callback(); } });
sink.on("finish", () => console.log("writes:", writes));
const { pipe } = renderToPipeableStream(h(Table, { rows: 1000 }), { onAllReady() { pipe(sink); } });
```

With React DOM 19.3.1, timed over a few hundred renders after a warm-up:

| Runtime and React DOM build | Writes per render | CPU per extra row, straight to the `Writable` | CPU per extra row, through `PassThrough` and `Readable.toWeb` |
| --- | --- | --- | --- |
| Node.js 22, Node.js build | 14 | 1.7 µs | 1.6 µs |
| Bun 1.4.4, Bun build (the default) | 15,016 | 4.4 µs | 14.5 µs |
| Bun 1.4.4, Node.js build loaded by its path | 14 | 2.1 µs | 2.3 µs |

The canary of 2026-12-16 gives the same counts. Loading the Node.js build on Bun nearly eliminates the gap in the standalone reproduction, isolating the interaction between the build and its destination. In a separate run of the full React Router application on the shared machine, pointing its server build at React DOM’s Node.js build took `/table/1000` from 40.8 ms to 8.7 ms of CPU per request, with the same HTML.

## What to take away, whatever your framework

1. **Count the writes, not only the render.** Server rendering cost is not only React’s work. Put a counting `Writable` behind your render, as above: if the count grows with the page, every adapter between React and the socket multiplies it.
2. **The same package can run different code on another runtime.** Export conditions (`"bun"`, `"deno"`, `"worker"`, `"edge-light"`) select other files. A benchmark on Node.js may be measuring a different implementation from the one that runs on Bun.
3. **Buffer at the boundary you own.** If your server bridges a Node.js stream to a Web stream, or the other way, gather small pieces before the bridge. Coalescing small chunks reduces how often the bridge pays its per-write cost; preserve flush boundaries and test streaming behavior.
4. **Pair the API with the platform.** On a runtime built around Web streams, `renderToReadableStream` avoids the Node.js-to-Web bridge altogether.
5. **Measure on the runtime you deploy.** Switching runtimes for speed is a reasonable bet, but a single unbuffered path can turn it around, and only on pages large enough to show it.

## Reported upstream

Both sides are reported, with the reproduction:

- [React’s issue](https://github.com/react/react/issues/38817): the Bun build of `react-dom/server` writes every chunk unbuffered.
- [React Router’s issue](https://github.com/remix-run/react-router/issues/15971): the default Node.js entry pays the bridge for every chunk on Bun.

Until either changes, an application can fix it in its own `entry.server.tsx`. We measured two ways, on the same application and machine, median of 5 alternating repetitions:

| Server entry on Bun | CPU per extra row | Writes to the response, 1000 rows |
| --- | --- | --- |
| Default Node.js entry | 35.6 µs | 15,300 |
| A: the same entry, with a `Transform` that gathers chunks into 16 KB before the bridge | 9.4 µs | 7 |
| B: React Router’s own entry for other runtimes, `renderToReadableStream`, unchanged | 8.5 µs | 1 |
| For comparison, Node.js with the default entry | 5.0 µs | 21 |

Both preserved streaming in our test: on a page with a Suspense boundary, the fallback and the resolved content arrived at about the same times with every entry. B is the simplest: it is a file React Router already ships, and on Bun its stream reaches Bun’s native sink, which gathers the writes by itself. Both leave Bun 1.7 to 1.9 times Node.js per row, a remainder this investigation does not explain.

## How this was measured

The per-row costs of the first table come from [Putnami/bench](https://github.com/Putnami/bench): a reference machine with dedicated, pinned cores, released versions of every framework, each framework’s code published and open to its maintainers’ corrections. The application profiles and fixes ran on a shared 4-core machine, React Router 8.5.4 with React DOM 19.3.1, in containers of Node.js 24.24.0 and Bun 1.4.5 pinned to one core, one keep-alive connection. The standalone reproduction used Node.js 22.23.5 and Bun 1.4.4. Absolute times on the shared machine are noisier than the bench’s; compare variants measured in the same session rather than comparing absolute times across experiments. The reproduction, the profiles, both server entries and their runs are in [Putnami/field-notes](https://github.com/Putnami/field-notes/tree/main/react-ssr-on-bun).

We found this while measuring `@putnami/web`, a React framework that runs on Bun and whose cost per row on the same bench is React’s own, 1.8 µs.
