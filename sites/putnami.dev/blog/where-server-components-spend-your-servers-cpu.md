---
title: Where Server Components spend your server’s CPU
description: A table row through the Next.js App Router costs about 7 times the server CPU of the same row through the Pages Router, and a profile shows where it goes.
author: Fabien Dumay
date: 2026-12-17
---

In Next.js 16.5.2, a table row rendered through the App Router costs about 7 times the server CPU time of the same row through the Pages Router. On this page, a CPU profile shows why: the table’s Server Component output is serialized, parsed back and rendered to HTML, and the garbage collector pays for the additional allocations.

## The measure: cost per rendered element

A page’s server cost has two parts: a fixed cost per request (routing, layouts, the document shell) and a cost per element it renders. The second decides what a long list, a big table or a long article costs you, and it is easy to measure: render the same page with 100 rows and with 1000 rows, and divide the difference in CPU time by 900.

Next.js lets you compare the same framework version, runtime and table through its App Router, which uses React Server Components, and its Pages Router, which does not. The two routers have different rendering pipelines, including the React canary vendored by Next.js for the App Router.

| Router | CPU per request, 100 rows | CPU per request, 1000 rows | CPU per extra row |
| --- | --- | --- | --- |
| React alone, no framework | 263 µs | 2273 µs | 2.2 µs |
| Next.js Pages Router | 1175 µs | 4410 µs | 3.6 µs |
| Next.js App Router | 4311 µs | 27174 µs | 25.4 µs |

Next.js 16.5.2 and React 19 on Node.js 24, one pinned core, ETag, compression and the powered-by header turned off, median of 5 rounds ([Putnami/bench, 2026-12-16-web-reference](https://github.com/Putnami/bench/tree/main/results/2026-12-16-web-reference)). On Bun, the App Router costs 14.7 µs per row and the Pages Router 2.0 µs ([2026-12-16-web-bun](https://github.com/Putnami/bench/tree/main/results/2026-12-16-web-bun)). Waku, which is built on Server Components too, costs 21.6 µs per row on Node.js.

The Pages Router stays close to React alone. The App Router pays about 22 µs more for every row.

## One element, three passes

We profiled both routers serving `/table/1000` under load and compared each function’s cost at 1000 rows and at 100 rows. In this run the App Router costs 34.3 µs per row and the Pages Router 4.0 µs. On this shared machine, the ratio is 8.6 rather than the reference benchmark's 7.1. The extra 30.3 µs of profiled main-thread time per row splits like this:

![The App Router's 34.3 µs of CPU time per table row, split against the Pages Router's 4.0: garbage collection, Flight client, Flight server, extra HTML render, inlining and the rest](/assets/blog/where-server-components-spend-your-servers-cpu/rsc-extra-per-row.svg)

| Where the time goes | Extra CPU per row | Share |
| --- | --- | --- |
| Garbage collection | 12.7 µs | 42 % |
| Flight client: parsing the payload back into elements (`parseModel`, `reviveModel`) | 6.1 µs | 20 % |
| Flight server: serializing the tree into the payload (`resolveModel`, `renderModelDestructive`, `writeToDedupeMap`, `emitChunk`) | 6.0 µs | 20 % |
| HTML render in `react-dom/server`, beyond the Pages Router’s | 2.3 µs | 8 % |
| Next.js inlining the payload into the HTML (`readInlineFlightData`) | 1.0 µs | 3 % |
| Streams and page code | 1.1 µs | 4 % |
| Other / unattributed | 1.1 µs | 3 % |

In the Pages Router, a row goes through React once: `react-dom/server` turns the element into HTML. In the App Router, it goes through three passes, in one process, for one request:

1. **Serialize.** React’s Flight server walks the Server Component tree and writes it as the RSC payload, a text format that describes every element, its props and its children.
2. **Parse back.** To produce HTML, the server reads that payload with the Flight client, the same decoder the browser uses, and rebuilds the elements from it.
3. **Render.** `react-dom/server` renders the rebuilt elements to HTML, as the Pages Router does once.

The first two passes cost as much as each other, and together about 3 times the App Router’s HTML render itself.

![One table row through each Next.js router: one render in the Pages Router; serialize, parse back and render in the App Router, with the extra CPU time per row of each step](/assets/blog/where-server-components-spend-your-servers-cpu/rsc-three-passes.svg)

## The largest cost: the garbage collector

None of the three passes is the biggest cost. Garbage collection is: 42 % of the App Router’s extra cost per row. Each pass allocates, and some of these allocations can remain alive concurrently while the request runs: the payload being written, the payload being read, the rebuilt tree and the HTML.

| At 1000 rows, per request | Pages Router | App Router |
| --- | --- | --- |
| Memory allocated | about 3.2 MB | about 9.4 MB |
| Memory still alive after each young-generation collection | about 95 KB | about 2.1 MB |
| Full collections, per 1000 requests | 2 | 81 |
| Time paused for garbage collection | 0.35 ms | 11.3 ms |

A young-generation collection is cheap when almost everything it scans is dead, and expensive when a lot survives: survivors are copied, then promoted to the old generation, which ends in full collections. The Pages Router keeps about 95 KB alive; the App Router keeps 22 times that.

This was measured with one request at a time. Concurrent requests could keep more objects alive at once, but we have not measured the impact on garbage collection under concurrent load.

## The table crosses the wire twice

The browser uses the RSC payload to reconcile the Server and Client Component tree and hydrate the Client Components, so the App Router inlines it in the initial document as an escaped JavaScript string. For `/table/1000`:

| Part of the response | Pages Router | App Router |
| --- | --- | --- |
| HTML of the page | 54,729 B | 54,581 B |
| Data for hydration | 46,270 B (`__NEXT_DATA__`: the rows as JSON) | 191,019 B (the RSC payload: the rows as a tree of elements) |
| Total | 101,059 B | 245,617 B |

Uncompressed. The HTML is the same size in both. The difference is what each sends to hydrate it: the Pages Router sends the data, the App Router sends the tree, every `<tr>` and `<td>` with its props. Decoded, that tree is 157,435 B, 3.4 times the JSON of the same rows. Escaping it into a script adds the rest.

The server pays for it too: building, escaping and writing those bytes is the 1.0 µs per row of inlining and part of the stream cost above.

## What to take away for your own app

This benchmark isolates one trade-off: the server cost of producing the initial HTML for a large tree. On smaller pages, the per-row cost can account for less of the total request cost. Five checks help decide whether that trade-off matters for your application:

1. **Measure the cost per element, not per page.** Two runs of one page, at two sizes, give the slope. A framework that looks fine on a small page can cost ten times React’s own render per element.
2. **With Server Components, count the elements that cross the boundary, not the data.** The payload represents the rendered Server Component output and references to Client Components. A big list rendered by a Server Component crosses as a tree; the same list passed as props to a Client Component can cross as data. On the 1000-row table, that one change takes the App Router from 36.0 to 6.8 µs per row (Pages Router: 4.0), garbage collection from 12.6 to 0.8 µs per row, and the HTML from 246 KB to 115 KB. The initial HTML is still rendered on the server; the browser now also needs the table component’s code to hydrate it. The additional client chunk in this experiment is 655 B (332 B gzip).
3. **Look at memory, not only CPU.** Run the server with `--trace-gc`, or read `process.memoryUsage()` around a request, and compare what survives a collection on your largest page.
4. **Size what you hydrate.** View the source of your biggest page and measure the inline payload against the HTML it accompanies.
5. **Measure under concurrency.** Test whether overlapping requests increase allocation pressure, live memory and GC pauses in your workload.

## What this means for a framework

Server Components can keep component code off the client and enable server-side composition that can be transported independently of HTML for navigation. This experiment does not measure those benefits, nor does it compare client-side navigation or browser execution costs.

If the goal is to fetch data and run business logic on the server, render initial HTML efficiently, and then hydrate only the interactive parts, those concerns can also be handled separately: server-side loaders and actions, direct SSR, and islands. That is the choice we made in `@putnami/web`. It avoids the Flight round trip on the server, but it does not offer the same component-tree transport or composition model as RSC. The right comparison depends on what the application needs, not just how much CPU one initial render consumes.

## How this was measured

The per-row costs in the first table come from [Putnami/bench](https://github.com/Putnami/bench): a reference machine with dedicated, pinned cores, released versions of every framework, each framework’s code published and open to its maintainers’ corrections.

The profile was a separate run, on a shared 4-core machine: the `minimal` build of both routers from the bench, served by `node server.js` from the standalone output on Node.js 24.24.0, pinned to one core, one keep-alive connection, 1,500 warm-up requests, then 1,000 to 3,000 measured requests. The V8 profiler sampled every 250 µs, from after the warm-up. The main-thread profile and the reference benchmark are distinct measurements on different machines; both show a large per-row gap. The scripts, the profiles, the Client Component variant and its runs are in [Putnami/field-notes](https://github.com/Putnami/field-notes/tree/main/rsc-per-element).

We found this while building `@putnami/web`, a React framework that renders without Server Components; on the same bench, its cost per row is React’s own, 1.8 µs.
