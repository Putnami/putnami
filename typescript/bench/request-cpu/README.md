# CPU per request

`request-cpu.ts` measures what one request costs the server's CPU on the
framework's request path (application, database and runtime), on four routes
of the `typescript/samples/06-database` sample, and compares it with `request-cpu.baseline.json`:

| Route | Request | What it exercises |
| --- | --- | --- |
| health | `GET /livez` | the HTTP pipeline alone, no database |
| get | `GET /users/:id` | a validated path parameter and a point read |
| list | `GET /users?limit=20` | query validation, a 20-row read and a count |
| insert | `POST /users` | body validation and an insert |

## Run

Run it with the Bun the workspace pins (`packageManager` in the root
`package.json`), which `./putnamiw` installs under
`~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`; on Linux x64 with
Bun 1.4.5:

```bash
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun typescript/bench/request-cpu/request-cpu.ts
```

The bench stops with the pinned version in its message when it runs on another Bun.

The command builds the sample with `./putnamiw build`, starts a throwaway
PostgreSQL cluster, serves the sample with `NODE_ENV=production`, and seeds 20
users. With `--database-url`, it uses that database instead, and deletes only
the rows it wrote, all under the `request-cpu.bench.example` email domain,
and runs `VACUUM ANALYZE users` on it after each insert round. Each round drives every route
for 3 s of warm-up and 10 s of measure, with 64 keep-alive connections from a
separate load process, and reads the server's user and system CPU time from
`/proc/<pid>/stat` around the measure. CPU per request is that time divided
by the requests answered with the expected status; a route with any other
answer stops the run. Rounds rotate the route order, and each route reports
the median of its rounds. When the host has two CPUs or more and `taskset`,
the server runs on CPU 0 and the load on the others. Rows the insert added
are deleted and vacuumed after it, so the list and the next insert see the
same table each round.

It prints one line per route: the median, the baseline and the change, then
the host, the commit and the highest one-minute load of the run. The baseline
file keeps the median per route and what it was measured on (commit, date,
Bun, PostgreSQL, host, pinning, load, settings); the rounds are summarized
below, not committed.

| Flag | Meaning |
| --- | --- |
| `--rounds N` | rounds over every route (3) |
| `--seconds S` | measured seconds per route and round (10) |
| `--warmup S` | unmeasured seconds before each measure (3) |
| `--connections C` | keep-alive connections (64) |
| `--baseline PATH` | baseline to compare with (`request-cpu.baseline.json`) |
| `--write-baseline` | record this run as the baseline |
| `--max-regression-percent P` | exit 1 when a route costs more than P % over the baseline |
| `--json` | print the result as one JSON object |
| `--no-pin` | leave the server and the load unpinned |
| `--no-build` | serve the sample as last built |
| `--database-url URL` | use this database instead of a throwaway cluster |

## Reading a result

CPU time depends on the machine, so this bench is not part of the gate, and
the baseline is a reference for its own host only: the output says when the
host differs. A change on the request path quotes its numbers against `main`
measured on one machine in the same session: run the bench on `main`, then
on the change, alternate the two for at least three runs each, and state the
host load. A difference under about 1 µs on health and 3 µs on the database
routes is within the spread of rounds on a shared 4-CPU host.

Refresh the baseline when a measured change lands, on the host the baseline
names, with `--write-baseline`, and commit it with the change.

## Baseline

`request-cpu.baseline.json` measures the request path of `main` at
`d856c2b0` (this change touches none of it), and records that commit: Bun
1.4.5, PostgreSQL 16.15, 4 vCPU Intel Xeon @ 2.10 GHz shared container,
pinned, 3 rounds, highest load1 3.9.

| Route | CPU per request | Rounds |
| --- | --- | --- |
| health | 11.9 µs | 12.3, 11.4, 11.9 |
| get | 41.8 µs | 44.2, 41.5, 41.8 |
| list | 107.2 µs | 115.0, 105.5, 107.2 |
| insert | 47.7 µs | 47.7, 47.9, 47.1 |

Its unit tests (the `/proc` parser, the round order, the comparison and the
baseline's shape) run with `./putnamiw test --projects @putnami/typescript-request-cpu-bench`;
no test runs the measure.

## Last run

2026-12-01, at `81797b09`, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, PostgreSQL 16, pinned, highest load1
3.54, against the baseline above: health 11.8 µs (-0.8 %), get 36.9 µs
(-11.7 %), list 103.7 µs (-3.3 %), insert 43.3 µs (-9.2 %). The baseline was
not refreshed: a run that changes no request path quotes no gain.
