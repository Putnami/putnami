# Standard Schema CPU

`standard-schema-cpu.ts` measures the server CPU one request costs when the
same endpoint is validated three ways: the native compiled schemas, a Zod
validator and a Valibot validator. The operation is
`POST /<kind>/:id?verbose=yes` with a three-field JSON body: params, query and
body validated, a small JSON answer.

The server runs in its own process with `NODE_ENV=production`; a separate load
process drives one route at a time over keep-alive connections, and the
server's user and system CPU time is read from `/proc/<pid>/stat` around each
measured window. Rounds rotate the route order, and each route reports the
median of its rounds. With two CPUs or more and `taskset`, the server runs on
CPU 0 and the load on the others. Timing depends on the machine, so no test,
build or CI run executes it: it compares routes, or one route on two commits,
measured on one host in one session.

## Run

From the repository root, with the Bun the workspace pins (`packageManager` in
the root `package.json`), which `./putnamiw` installs under
`~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`; on Linux x64 with
Bun 1.4.5:

```bash
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun typescript/framework/application/bench/standard-schema/standard-schema-cpu.ts
```

| Flag | Meaning |
| --- | --- |
| `--routes a,b` | routes to drive, among `native`, `zod` and `valibot` (all three) |
| `--rounds N` | rounds over the routes (3) |
| `--seconds S` | measured seconds per route and round (10) |
| `--warmup S` | unmeasured seconds before each window (3) |
| `--connections C` | keep-alive connections (64) |
| `--json` | print the result as one JSON object |
| `--no-pin` | leave the server and the load unpinned |

## Last reference result

Bun 1.4.5, a shared 4-vCPU Intel Xeon @ 2.10 GHz Linux container, highest
load1 3.1, 3 rounds of 10 s:

| Validation | CPU per request | Rounds |
| --- | --- | --- |
| Native, compiled | 18.0 µs | 16.3, 18.9, 18.0 |
| Zod 4.6 | 18.3 µs | 17.3, 18.3, 24.1 |
| Valibot 1.5 | 19.3 µs | 19.3, 19.0, 20.5 |

The rounds of one route spread wider than the differences between the
medians: the three paths cost the same order of CPU for this operation, and
the run ranks none of them. [Standard Schema](../../doc/standard-schema.md#cost)
quotes this result.

## Last run

2026-12-01, at `81797b09`, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, pinned, highest load1 3.16: native
16.4 µs, Zod 15.9 µs, Valibot 16.0 µs per request, rounds within 2.5 µs of each
other, so the run again ranks none of them.
