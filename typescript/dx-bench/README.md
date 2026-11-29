# @putnami/typescript-dx-bench

Measures, against a tree of this repository (by default the one it runs from), what a developer and a coding agent pay to ship a Putnami TypeScript app. A change that claims a developer-experience gain quotes it from two runs of this benchmark on one host: one on `main`, one on its branch.

Nothing here runs in CI, and no timing it measures gates a change: rounds on one host spread, by up to a quarter of the median with a warm cache and more with a cold one (see the baselines).

## Comparing two runs

```bash
bun run typescript/dx-bench/bin/compare.ts <base.json> <head.json>
```

It prints each metric's medians, its change and a verdict, and refuses, with exit 2, two results of another kind, benchmark version, runner, machine, install cache mode, round or run count, corpus or mode, or an incomplete agent result. Its verdicts are conservative, since later changes quote their gains from them:

- a timing, a token count or an iteration count is `real` only when each side has at least 3 samples, the two [min, max] ranges are apart, and the median moved by more than the larger side's range; with fewer samples it is `inconclusive`, otherwise `within the spread`;
- a task's success is `real` only when Fisher's exact test, two-sided, on the decided runs of both sides gives p < 0.05, and the p-value is printed; otherwise it is `inconclusive` when the rates differ. At 3 runs a side no success change can be real (the smallest p is 0.1), and at 5 runs a side only a change of four or five successes is; a success claim needs 5 runs a side or more.

A child of #1733 quotes a gain only when `compare.ts` calls it real. With three rounds, about two comparisons in five of two runs of an unchanged tree show at least one `real` timing among their ten metrics; quote a dev gain from runs of 5 rounds or more on each side.

## Dev metrics

```bash
bun run typescript/dx-bench/bin/dev.ts [--rounds 3] [--templates typescript-server,typescript-web] [--cold-install] \
  [--runner cli] [--root <checkout>] [--out <file>]
```

Each round creates a new throwaway workspace from a template with the runner, and times:

| Metric | What it times, with the `cli` runner |
|---|---|
| `install` | `putnami install`: the extensions and the dependencies. With `--cold-install`, every round starts from an empty package cache of its own, so the downloads count too. |
| `coldStart` | `putnami serve` until the template's first page answers 200. |
| `rebuild` | An edit of a source file while the project serves, until the page answers with the edit. |
| `build` | `putnami build --no-cache`, the production build. |
| `typecheck` | The `build~types` task of that build. |

`--root` measures another checkout of this repository with this benchmark, which is how a change compares itself with `main`:

```bash
git worktree add ../putnami-main origin/main
bun run typescript/dx-bench/bin/dev.ts --root ../putnami-main --out main.json
bun run typescript/dx-bench/bin/dev.ts --out branch.json
```

A first round warms the caches the runner keeps across workspaces and is not reported.

The result is one JSON document, by default under `.putnami/dx-bench/`: each round's metrics, load and facts (with the `cli` runner, the Bun the workspace's lock pins, which runs serve, build and typecheck), the median, bounds and spread of each metric, the version of the dev metrics, the runner and what it reports about itself (with `cli`, the CLI's content key and the Go toolchain), the commit and whether the tree was dirty, the machine, the Bun that runs the benchmark, and the load ratio (one-minute load average over the CPUs) at the start and the end. Two results compare when they share that version, the runner and the host, and were taken while the host was otherwise idle; `compare.ts` checks the first three.

## Runners

A runner is how a project is created, installed, served, built and tested: `src/runner.ts` holds the contract, `Runner`, and the one runner there is today, `cli`. The dev metrics and the agent corpus use the contract only, so another runner, such as one that drives Bun alone, plugs in without reshaping either:

1. implement `Runner`: `create` renders the template into the workspace with `renderTemplate` and installs the framework from the archives of the tree it is given; `install`, `serve`, `build` and `test` are the steps a developer takes; `settle` restores what the runner's own steps need after an agent's steps, such as a pin `putnami install` rewrites; `facts` and `describe` say what a result records; `integrity` digests what the workspace loads its tooling and framework from, which no step may change;
2. register its factory in `RUNNERS` under its name;
3. select it with `--runner <name>` on either command.

Its `test` must provision the databases a project's `infra/requirements.json` declares, as `putnami test` does, or the database task's check cannot pass.

The `cli` runner uses the CLI `./putnamiw` builds from the measured tree. Its workspace loads the TypeScript extension and `@putnami/dev` from a private copy of the files Git tracks in them, so the CLI prepares their runtime from that source and nothing a run does reaches the repository; it installs the framework packages from archives `bun pm pack` makes of `typescript/framework/*`.

## Agent metrics

```bash
bun run typescript/dx-bench/bin/agent.ts --harness '<command>' --model <model> --label <name> \
  [--runs 3] [--tasks <id>,<id>] [--mode cli|bun] [--usage file|result-json] [--keep] \
  [--runner cli] [--root <checkout>] [--out <file>]
bun run typescript/dx-bench/bin/agent.ts --self-check [--tasks <id>,<id>]
```

Agent runs are on demand, never in CI: three runs per task on one model. The harness and the model are parameters of the run; the repository names neither, and the result records only the opaque `--label` the run was given.

The corpus under `fixtures/corpus/` holds four tasks, each a directory with its `task.json`, its `prompt.md`, optional starting files in `setup/` and a reference solution in `solution/`; its hidden check is `check/<task>.check.ts`, beside the helper every check imports. The corpus type-checks with this project's tests against the framework of the tree, so a framework change that breaks a reference solution fails here:

| Task | Template | What the agent does |
|---|---|---|
| `server-endpoint-table` | server | An endpoint with validation backed by a new table and its migration |
| `server-repair-test` | server | Repairs the code a failing test describes, without changing the test |
| `server-secure-endpoint` | server | An endpoint behind `.secure()` with bearer tokens and a role |
| `web-page-loader-action` | web | A page with a loader and an action |

Each run gets a new workspace the runner creates and installs, with the task's starting state committed. The harness is a shell command run in that workspace, in its own process group: it gets the prompt on its standard input and in `$DX_BENCH_PROMPT_FILE`, and the model in `$DX_BENCH_MODEL`. At the task's `timeoutMinutes` the whole group is ended and the run fails; whatever the harness leaves running when it exits is ended too. The harness runs with the benchmark's environment, home directory included, so its own settings apply. It is not sandboxed: it runs as the user who runs the benchmark and can reach anything that user can, this checkout included. The benchmark judges each run with a snapshot of the corpus, outside the run's directory and without the reference solutions (only `--self-check`, which runs no harness, copies them), whose digest it checks after every run, and stops when it changed; a hidden check is copied into the project only once the harness has exited, and removed once judged. The harness gets no variable and no PATH entry that names the checkout the benchmark runs from or the one it measures; a run that changes the copy of the sources fails, and the copy is written again from the measured tree only if that tree still matches the start of the run; it does not stop a harness from reaching outside its workspace, so run it only with a harness you trust. What it does not guard against yet: a harness can still read the corpus, solutions included, in this checkout, and the snapshot's hidden checks, by their absolute paths; it can choose the Bun the checker runs by rewriting the lock's Bun pin; only the project's direct `@putnami/*` packages are digested, not the transitive ones under `node_modules/.bun/`; the template a run starts from is read from the measured checkout, which no digest covers; and a step of the benchmark that throws after the harness ran leaves the run undecided even when the agent's changes caused it. It reports what it spent in one of two ways:

- `--usage file` (the default): it writes `{ "inputTokens", "outputTokens", "cacheReadTokens"?, "cacheWriteTokens"?, "iterations" }` to `$DX_BENCH_USAGE_FILE`;
- `--usage result-json`: it prints, as the last JSON object of its standard output, a result with `num_turns` and a `usage` object of `input_tokens`, `output_tokens`, `cache_read_input_tokens` and `cache_creation_input_tokens`. Its standard error is not read.

A harness that reports nothing leaves the run's tokens and iterations unknown, never zero.

`--mode cli` puts the CLI of the tree on the harness's PATH as `putnami`. `--mode bun` puts first on PATH a `putnami` and a `putnamiw` that only answer "command not found", keeps every other tool, and removes the agent guidance the CLI writes, so a change can compare both paths.

Once the harness exits, the runner settles the workspace and a checker decides success without a model: the run finished in time; what the workspace loads its tooling and framework from (with `cli`, the copy of the extensions, the workspace's links to it, its manifest, the framework entries of its root package.json and the installed `@putnami/*` packages) and the task's protected files are unchanged; the source holds what the task's `requires` names, such as a `.secure(` guard; the runner's tests pass with the hidden check copied into `test/dx-bench-check/`, and the check has recorded that every one of its cases passed; and the runner's build passes. The database task's check also reads the framework's migration history, so a table created another way fails it. The checker uses the runner in both modes; with `cli`, the database task's check gets a PostgreSQL database `putnami test` provisions, and the local server `putnami test` starts stays up after the run, as it does for any test run.

The result records, per task, each run's success and checks, tokens, iterations, wall time, files changed (committed or not), load and runner facts, and the success rate and the median tokens, iterations and wall time of its runs, with the version of the agent benchmark, the corpus digest, the runner, the machine, the commit, the mode and the label. A step of the benchmark that fails, such as an install or a check that crashes, leaves that run undecided: it counts in no success rate, the summary counts it apart, and the wall time, tokens and iterations its harness measured stay in. The result is written after every run, with `complete` false until the last. `--keep` keeps each run's workspace. Each run's transcript lands in `<result>.transcripts/`, which the result names by file name only; a transcript can name the harness and the model, so never commit one.

`--self-check` runs every checker twice, once over the task's reference solution and once over the untouched task, and fails unless it accepts the first and refuses the second.

## Commands

Coverage is off for this project: most of its code drives processes the unit tests do not start, and the real runs (`--self-check`, the dev metrics) are what prove it.

```bash
./putnamiw test --projects @putnami/typescript-dx-bench  # the benchmark's own unit tests, no measurement
```

## Baseline of #1733

The runs of `main` at `d856c2b0`, measured with `--root` on a worktree of that commit, are the baseline every child of #1733 quotes its gain against.

### Dev metrics

[`baselines/1733-main-dev.json`](baselines/1733-main-dev.json) with a warm package cache and [`baselines/1733-main-dev-cold-install.json`](baselines/1733-main-dev-cold-install.json) with `--cold-install`: medians of 3 rounds with the `cli` runner, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container with 16 GiB, the benchmark and the workspace on Bun 1.4.5, load ratio 0.07 to 0.45.

| Template | install | install, cold | coldStart | rebuild | build | typecheck |
|---|---|---|---|---|---|---|
| typescript-server | 484 ms | 1,192 ms | 834 ms | 107 ms | 4,863 ms | 4,535 ms |
| typescript-web | 407 ms | 3,953 ms | 1,587 ms | 311 ms | 7,322 ms | 6,682 ms |

`coldStart`, `rebuild`, `build` and `typecheck` come from the warm run.

### Agent metrics

[`baselines/1733-main-agent.json`](baselines/1733-main-agent.json): 3 runs per task in `cli` mode with the run-time harness and model labeled `reference`, agent benchmark version 1, on a 4-vCPU Intel Xeon @ 2.30 GHz Linux container with 16 GiB, the benchmark on Bun 1.4.4. The success rate is 0.917, 11 of 12 runs:

| Task | Succeeded | Tokens | Iterations |
|---|---|---|---|
| `server-endpoint-table` | 3 of 3 | 2,317,477 | 34 |
| `server-repair-test` | 3 of 3 | 164,344 | 4 |
| `server-secure-endpoint` | 3 of 3 | 742,316 | 15 |
| `web-page-loader-action` | 2 of 3 | 805,281 | 14 |

Tokens and iterations are the medians of the runs. The failed run's own test did not type-check. The wall times of this run do not compare: the host's one-minute load average rose to 45 on 4 CPUs (a load ratio above 11) while it ran, because other gates ran on the same machine. Tokens, iterations and success do not depend on the load. This run is of agent benchmark version 1, before the checks of later versions (time limit, runner integrity, the `requires` patterns, the migration history, undecided runs); a result of a later version does not compare with it, and a run on `main` with the current version replaces it.
