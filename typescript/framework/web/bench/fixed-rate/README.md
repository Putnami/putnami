# Fixed rate

The latency of one page served at a fixed rate, in the shape of the `fixed-rate`
scenario of the [`web` benchmark](https://github.com/Putnami/bench/tree/main/web):
a warm-up with 64 requests in flight, then an open loop at a fixed rate over 64
keep-alive connections, the latency counted from the time each request was due
to the last byte of its body. At a low rate the CPU time of a request sets the
median, and what stalls a request now and then sets the 99th percentile: this
bench tells which requests ran during a garbage collection.

Latency depends on the machine, so this bench gates nothing: no test, build or
CI run executes it. Compare subjects on one host in one session, rounds
alternated.

| File | What it does |
| --- | --- |
| `subject.ts` | Builds a page project against this workspace's framework sources, under the ignored `node_modules/.putnami-test/` |
| `load.ts` | The fixed-rate client: raw sockets, requests spread over the connections in turn, only the head and chunk sizes of each answer decoded |
| `request-marks.ts` | Preload for the served process: one `R` line on stderr when a request arrives and one `E` when its response is ready, in order with JSC's collection log |
| `gc-overlap.ts` | Splits the window's latencies by the collection each request met: full or eden before its response was ready, full or eden after it and before the next request, or none |
| `tail.ts` | Writes `fixed-rate.baseline.json`, the record the decision `web-fixed-rate-tail-is-kept` reads, from rounds of `load.ts` |
| `bound-variant.patch` | The bound variant: `main` with the page handler's fixed work stubbed out and the providers around the page removed |

## Run

With the Bun the workspace pins, which `./putnamiw` installs under
`~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`, and the
[benchmark](https://github.com/Putnami/bench) cloned beside the workspace; on
Linux x64 with Bun 1.4.5.

### The subjects

The record measures the shape the benchmark's image runs for `@putnami/web`,
the compiled executable, each in its own directory:

- `main`: add the benchmark's `web/subjects/putnami-web/render/web` as a
  project of the workspace (its `package.json` naming `@putnami/web`,
  `@putnami/application` and `@putnami/runtime` as `workspace:*`, its
  directory listed in `typescript/putnami.json`), run
  `./putnamiw build --compile --projects <it>`, and copy the executable as
  `web` beside its `.gen/public` and `.gen/version.json`.
- 0.6.2: in a copy of the same subject on the published 0.6.2 packages,
  `bun install --frozen-lockfile`, then generate with the packages' own hooks,
  `NODE_ENV=production $BUN run node_modules/@putnami/web/bin/generate.js` and
  `NODE_ENV=production $BUN run node_modules/@putnami/application/bin/putnami-generate.js`,
  and compile with that release's `internal/build/bun-compile.ts`
  (`git show ts/v0.6.2:typescript/extension/internal/build/bun-compile.ts`):
  `NODE_ENV=production $BUN --no-install bun-compile.ts .gen/src/serve.bundled.ts --outfile web --target bun-linux-x64 --bytecode`,
  `.gen/public` beside it. The 0.6.2 `putnami-build` bin cannot do it: it
  names a `bin/bun-compile.ts` its package lacks.
- React alone: `web/subjects/react-floor/render` with react and react-dom
  19.3.1 in its `node_modules` and an empty `client.js`, served uncompiled,
  `bun server.tsx`. Compiled the same way, it takes 1,600 and 1,706 µs of CPU
  per request against 1,690 and 1,778 uncompiled (see the cuts below): the
  uncompiled run does not favour it.

- The bound variant: `main` with `bound-variant.patch` applied (it stubs out
  the page handler's fixed work and removes the providers around the page,
  and renders the same table bytes without the page title), compiled as
  `main` is.

`subject.ts` builds the same page from this workspace's sources, as `bun run`
does, for a quicker look; the record does not use it.

### One round

```bash
cd typescript/framework/web
unset BUN_OPTIONS # a shell that sets --smol there changes the collector
BUN=~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun
MAIN=/path/to/main V062=/path/to/v062 BOUND=/path/to/bound FLOOR=/path/to/react-floor/render
MARKS=$PWD/bench/fixed-rate/request-marks.ts
# round <main|v062|bound|floor> <pair> [instrumented]: one 60-second round, one JSON line on stdout.
round() {
  local dir cmd port env=()
  case $1 in
    main) dir=$MAIN cmd=./web port=8701 ;;
    v062) dir=$V062 cmd=./web port=8704 ;;
    bound) dir=$BOUND cmd=./web port=8712 ;;
    floor) dir=$FLOOR cmd="$BUN server.tsx" port=8703 ;;
  esac
  # A compiled executable takes no --preload flag: Bun reads it from BUN_OPTIONS.
  [ -n "$3" ] && env=(BUN_JSC_logGC=1 "BUN_OPTIONS=--preload=$MARKS")
  (cd "$dir" && exec env "${env[@]}" NODE_ENV=production PROFILE=minimal PORT=$port \
    taskset -c 0 $cmd 2> /tmp/server.log > /dev/null) &
  local pid=$! line
  line=$(SERVER_PID=$pid SERVER_LOG=/tmp/server.log LATENCIES=/tmp/latencies.json \
    taskset -c 2,3 $BUN run bench/fixed-rate/load.ts http://127.0.0.1:$port/table/1000 18 60 5)
  kill -9 $pid; wait $pid 2> /dev/null
  local gc=null
  [ -n "$3" ] && gc=$($BUN run bench/fixed-rate/gc-overlap.ts /tmp/server.log /tmp/latencies.json --json)
  $BUN -e 'const [l, g, p, s] = process.argv.slice(1); const r = { ...JSON.parse(l), pair: Number(p), subject: s };
    if (g !== "null") r.gc = JSON.parse(g); console.log(JSON.stringify(r))' "$line" "$gc" "$2" "$1"
}
```

`SERVER_PID` must be the served process itself, hence the `exec`: the report
adds its CPU time per request over the window. The report also counts
`reconnections`: connections the server closed during the window, each counted
in the latency of its request. `@putnami/web` keeps an idle connection 35
seconds, and no round of the record reopened one. Pin the server to one CPU,
as the benchmark does, and the client to others. Without the third argument,
the server runs as it ships, and `load.ts` alone gives the latencies;
`gc-overlap.ts` without `--json` prints the same split for a person.

### A pass

A pass runs ten triplets in rotating order, each subject first in turn, all
three as they ship. In each of the first five triplets, right after its three
rounds as shipped, the same three subjects run again in the same order,
instrumented. The
record's pass runs `main`, the bound variant and React alone; earlier passes
ran 0.6.2 or another variant in the bound's place:

```bash
orders=("main bound floor" "bound floor main" "floor main bound")
for pair in $(seq 1 10); do
  for s in ${orders[$(((pair - 1) % 3))]}; do round $s $pair >> rounds.jsonl; done
  if [ $pair -le 5 ]; then
    for s in ${orders[$(((pair - 1) % 3))]}; do round $s $pair on >> gc-rounds.jsonl; done
  fi
done
grep -v '"subject": *"bound"' rounds.jsonl > record-rounds.jsonl # the record's rounds hold main and React alone
grep -v '"subject": *"bound"' gc-rounds.jsonl > record-gc-rounds.jsonl
$BUN bench/fixed-rate/tail.ts record-rounds.jsonl record-gc-rounds.jsonl bench/fixed-rate/fixed-rate.baseline.json
```

Before it writes the record, move its `rounds` into `passes`, as
`{ "name": ..., "commit": ..., "rounds": [...] }` with each round's
`histogram` and `histogramStepMs` dropped, so that the kept level covers
every pass, and put the bound's rounds of the new pass, without histograms,
in `boundVariant.rounds`. Name the `load.ts` that ran it in the pass's
`client`, the record's in `client`: the record says whether its passes mix
clients (`clientsMixed`). `tail.ts` writes the record in the shape the
workspace's formatter gives it: a new pass changes only its own lines.

## The `/table/1000` tail

In campaign `2026-12-07-web-bun`, on the benchmark's reference machine,
`@putnami/web` 0.6.2 answered `/table/1000` at 18 requests per second with a
99th percentile of 5.14 ms, against 3.49 ms for React alone (`react-floor`):
0.6.2's ratio there is 47 %.

`fixed-rate.baseline.json` is the record this bench keeps of it, on a 4-vCPU
Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, 2026-12-10, as the
procedure above runs it: `main` at 7ee7bce5d and the bound variant compiled,
React alone uncompiled, `BUN_OPTIONS` unset. Its `rounds` are ten triplets as
shipped; `tail.ts` pools the latencies of `main` and React alone:

| Subject | p50 | p98 | p99 | p99.9 | CPU per request |
| --- | --- | --- | --- | --- | --- |
| `@putnami/web` `main` | 2.70 ms | 6.25 ms | 7.70 ms | 14.65 ms | 3,829 µs |
| React alone | 2.15 ms | 4.55 ms | 5.20 ms | 8.80 ms | 2,824 µs |

`main`'s p99 is above React alone's in all ten pairs: the median of the
pairs' differences is 2.87 ms (bootstrap 95 % interval 1.39 to 3.65 ms,
one-sided sign-flip p 0.001).

The subject's `minimal` profile leaves page compression on at this commit,
and `load.ts` sends `Accept-Encoding: identity`: `main` runs each page
through its compression handler and sends it plain, as it does for a client
that accepts no coding.

An earlier pass, at f0b9ca5b, ran 0.6.2 in the triplets, compiled with its
own release's `bun-compile.ts`. The record keeps its rounds
(`previousRelease.rounds`) and `tail.ts` computes `previousReleaseGap` from
them: 0.6.2's pooled p50 2.90, p99 7.80 ms and 3,736 µs of CPU per request;
`main`'s paired p99 gap to it −0.24 ms (interval −1.54 to 0.82 ms, two-sided
sign-flip p 0.63) and its paired CPU gap −264 µs (interval −449 to
−143 µs): the same tail, with less CPU per request, which the changes since
0.6.2 bought.

### One ratio, two levels

The record holds one ratio: each pair's p99 gap over its React alone p99,
and the median over the pairs, `p99GapRatio`, 61.5 % here. `budgetRatio` is
the level the gap is aimed at, the owner's 20 %, and the tail misses it.
`keptRatio` is the level the decision `web-fixed-rate-tail-is-kept` keeps,
85 % per pass: the owner chose to keep the tail, and the level was set once,
at the predictive bound below, and frozen. The record also holds four
earlier passes at f0b9ca5b (`passes`: 10, 10, 10 and 5 pairs, at 70.5, 62.7,
82.5 and 75.2 %): single passes measured 62 to 83 %, and every pass's 45
pairs together give a median of 67.7 % (bootstrap 95 % interval 55 to
74.3 %). From those pairs `tail.ts` computes `predictiveBound`: 10,000
seeded draws of one new pass of ten pairs, the 95th percentile of their
medians, rounded up to 5 %, 85 % here. The record's test requires the frozen
level to stay at or above that bound: a new pass that goes into `passes` and
raises the bound above 85 % fails it and reopens the decision for review.
Noise alone can raise the bound, so a failure calls for a look at the new
pass, not a proof that the tail regressed.

The reference machine's ratio, `reference.mainP99GapRatio`, is held to both
levels too. It stays null, and checks nothing, until a campaign measures
`main`: whoever publishes the benchmark's next campaign writes there its
published `@putnami/web` p99 at `/table/1000` less its `react-floor` p99,
over its `react-floor` p99 (`reference.filledBy`).

The passes mix two clients (`clients`): the four at f0b9ca5b ran `load.ts`
as of 40c96313, which spun through the last millisecond before each due
time; the record's pass ran it as of 6c2e0612, which sleeps to the due time,
so a timer that fires late counts in each latency of both subjects.

The servers must run without `--smol`: with `BUN_OPTIONS=--smol`, which some
shells set, React alone collects about fifteen times as often and its tail
grows to `main`'s.

### The timing loop

About half of the tail is a timing loop of the collector. The record's
`gcRounds`, five instrumented triplets, tell what the slowest requests met
(`cause`). Of `main`'s 103 requests above its pooled p98, 59 met a collection
before their response was ready (43 full, 16 eden), 10 one that started after
it and before the next request, and 34 none; of React alone's 107, 27, 32 and
48.

`main` does not keep what a request leaves: a heap snapshot 5 ms after a
response differs from one at rest by 16 KB. What its collections promote is
the request in flight. 248 of `main`'s 1,321 eden collections started during
a request, against 78 of React alone's 2,025; they last 0.97 against
0.39 ms on average and promote 55 against 11.3 KB per request into the old
generation, and `main` runs a full collection every 115 requests against 257.
An eden collection that runs during a request visits what is live, and JSC
then schedules its idle eden collection later, so the next one falls in a
render again. At rest, `main`'s live heap is 6.7 MB, mostly code: 3.0 MB of
bytecode of the functions that ran and one 2.4 MB module record, against
2.45 MB for React alone.

The other half lies in requests that met no collection (`instrumentation`,
`remainder`): their p99 is 6.63 against 5.07 ms, 1.56 of the 3.25 ms
instrumented p99 gap. `main` also takes 903 µs more CPU per request than
React alone in the median pair, which this split does not place. The
instrumentation itself adds 0.9 ms to `main`'s pooled p99 and 0.15 ms to
React alone's.

### Cuts tried

Each measured compiled, in triplets against `main` and React alone unless
said otherwise:

- **The router swap**, on `main`: against 0.6.2 at f0b9ca5b, p50 −0.25 ms
  and 264 µs less CPU per request in the median pair; the tail is the same.
- **The document through a Bun direct stream**, with no `TextEncoder` copy and
  no second queue (five triplets): p99 8.8 against 7.8 ms for `main` (paired
  +1.35 ms, p 0.09), 29 full collections against 30. No gain.
- **An eden collection forced once no request is in flight**, after each
  response (one round): 18 full collections against 12. Worse.
- **The framework packages side-effect free and the server pages imported
  statically in a build**: 507 to 335 modules bundled, the heap at rest 6.74
  to 6.65 MB, the paired p99 gap to `main` +1.1 ms (interval −0.84 to 2.18 ms,
  p 0.20, ten triplets), and −0.6 ms in an earlier pass of the same cut. No
  tail gain.
- **The framework's own allocation**: about 27 KB per request over React
  alone on the minimal page, against 2 to 4 MB for the table's render.
- **The compile shape**: React alone compiled the same way takes 1,600 and
  1,706 µs of CPU per request, against 1,690 and 1,778 uncompiled. Not a
  cause.
- **The framework's render path**, in process on the same 1,000-row table:
  `pageRenderer` within 5 to 15 % of React alone; four context providers add
  25 to 75 µs; `AsyncLocalStorage` adds nothing measurable. Of `main`'s
  extra CPU per request in the server, the page handler takes about 185 µs,
  the document stream about 115, the JIT thread 50, the collections 49.
- **The bound variant**, at 7ee7bce5d in the record's triplets: the page
  handler's fixed work stubbed out (logger, CSP nonce, CSRF token, telemetry
  spans, document meta, a document helper made once) and the providers around
  the page removed. Over `main`, it gains 0.54 ms of p99 in the median pair
  (interval −1.21 to 1.01 ms, p 0.28) and −9 µs of CPU per request
  (interval −167 to 320 µs, p 0.34); its ratio to React alone is 46.6 %
  against `main`'s 61.5 %. It did not measurably move the tail, and its
  intervals cannot tell a gain of a few hundred µs from none.

The framework parts the decision keeps uncut are named in the record
(`keptParts`): the page handler's fixed work and the providers around the
page. Their bound is the variant that removes them all: `bound` in the
record, recomputed by its test from `boundVariant.rounds`. Its gains in p99
and in CPU per request each have an interval that holds zero: the variant did
not measurably move either, within intervals as wide as the parts' expected
cost.

### The document stream

By `strace` on the server, one `/table/1000` answer reaches the socket in three
writes on `main` (46,492 bytes for the head and the hydration data, 54,604 for
React's body, 133 for the tail), against two for React alone (100,108 and 100).
