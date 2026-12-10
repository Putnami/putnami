# Live heap

`live-heap.ts` decides whether the size of the live heap costs a Bun server
CPU per request. It serves the plain Bun server of `subject/serve.ts`, one
`GET /health` route answered by `Response.json` per request, in two
configurations:

| Configuration | What the server holds |
| --- | --- |
| `plain` | the server alone |
| `ballast` | the same server, after it imported `@putnami/application` and `@putnami/database`, started neither, and kept them alive |

The request path is the same in both: only the live heap differs.

## Run

With the Bun the workspace pins (`packageManager` in the root `package.json`):

```bash
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun typescript/bench/live-heap/live-heap.ts \
  --rounds 24 --out typescript/bench/live-heap/live-heap.baseline.json
```

Each round serves six windows, each from a fresh server process:

1. the CPU A/B pair, `plain` and `ballast`, in an order that alternates
   between rounds;
2. the CPU A/A pair, `ballast` against `ballast`;
3. the collection pair, `plain` and `ballast` in the round's order, with
   JavaScriptCore's collection log on (`BUN_JSC_logGC=1`).

The collection log writes each collection in many small unbuffered writes,
which the server's CPU time would count, more for the configuration that
collects more often: CPU windows run without it.

A window warms up for 4 s, then measures (10 s for CPU, 5 s for collections)
under keep-alive load from one load process per load CPU, enough to keep the
server's CPU near saturation. The server runs on CPU 0 and the load on the
others when the host has `taskset` and two CPUs or more. `uptime` is recorded
before and after each round.

| Flag | Meaning |
| --- | --- |
| `--rounds N` | rounds (6) |
| `--seconds S` | measured seconds per CPU window (10) |
| `--warmup S` | unmeasured seconds before each measure (4) |
| `--gc-seconds S` | measured seconds per collection window (5) |
| `--connections C` | keep-alive connections over all load processes (96) |
| `--out PATH` | write the result as JSON to PATH; without it, print it |
| `--no-pin` | leave the server and the load unpinned |

## Measures

- **CPU per request**: the server's user and system time from
  `/proc/<pid>/stat` (at the host's `CLK_TCK`) over the measure, divided by
  the requests answered 200. Each CPU window also records the server's CPU
  use, to show it was saturated.
- **Full and eden collections** per second of a collection window.
- **Collection time per request**: the cycle times the collection log
  reports, over the requests of the window. An approximation: a cycle is
  wall time and includes the log's own writes.
- **Live heap**: the heap left after the last full collection of the
  window; a window with no full collection reports none and is left out.

## Verdict

For CPU per request, the per-round A/B difference is `ballast` minus `plain`,
and the per-round A/A difference is the second `ballast` minus the first.
The A/A band is how far noise alone moves the median of that many
differences: the 95th percentile of the absolute median of 10 000 resamples
of the A/A differences, each drawn with a random sign. The live heap costs
CPU per request when the median A/B difference lies above the band
(`live-heap-costs-cpu`); otherwise the verdict is
`live-heap-cost-within-noise`.

The result also reports, for the A/B differences, the distribution-free
95 % interval of their median (order statistics; `cpuMedianInterval`) and a
two-sided sign test (`cpuSignTest`). They state what a run allows; they do
not change the verdict. `cpuUsPerRequest.abInterval`, a bootstrap interval,
covers less than 95 % at a few dozen rounds.

The A/A pair runs after the A/B pair on even rounds and before it on odd
ones (`aaFirst`). The committed runs predate that alternation: their A/A
pair always ran after the A/B pair.

`live-heap.baseline.json` is the run the decision
`decisions/live-heap-cpu-cost-per-request.json` reads, and
`live-heap.run-12.baseline.json` an earlier run of 12 rounds, each exactly as the
bench wrote it: every window, the host load around each round, and the
verdict.

## Result

Measured on 2026-12-10, Bun 1.4.5, a 4-vCPU Linux host, server pinned to
CPU 0 and saturated (93 % or more), 3 load processes. The host was not
quiet: its one-minute load average, read around each round, ranged from
1.39 to 5.61 over the 24-round run and from 1.75 to 5.02 over the 12-round
one.

24 rounds, `live-heap.baseline.json`:

| Measure | `plain` | `ballast` | A/B median | Note |
| --- | ---: | ---: | ---: | --- |
| CPU per request | 8.78 us | 9.02 us | +0.54 us | A/A band 0.55 us; median interval -0.05 to 0.67 us (97.7 %); 17 of 24 rounds above zero, sign test p = 0.064 |
| full collections per second | 65.9 | 13.8 | -51.1 | |
| collection time per request | 0.88 us | 1.36 us | +0.49 us | between -0.07 and +0.78 per round |
| live heap | 804 kB | 3 563 kB | +2 758 kB | |

The median A/B difference lies inside the A/A band, and the interval of the
median includes zero: the verdict is `live-heap-cost-within-noise`. A cost of
about 0.5 us per request (6 %) is not shown by this run, nor ruled out.

12 rounds, `live-heap.run-12.baseline.json`: CPU per request 8.93 against 9.81 us,
median A/B difference +0.80 us inside a 0.91 us A/A band (verdict
`live-heap-cost-within-noise`); median interval 0.11 to 1.89 us (96.1 %);
12 of 12 rounds above zero, sign test p = 0.0005.
