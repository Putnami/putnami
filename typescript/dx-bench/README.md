# @putnami/typescript-dx-bench

Measures, against a tree of this repository (by default the one it runs from), what a developer and a coding agent pay to ship a Putnami TypeScript app. A change that claims a developer-experience gain quotes it from two runs of this benchmark on one host: one on `main`, one on its branch.

Nothing here runs in CI, and no timing it measures gates a change: rounds on one host spread by several percent.

## Dev metrics

```bash
bun run typescript/dx-bench/bin/dev.ts [--rounds 3] [--templates typescript-server,typescript-web] [--cold-install] [--root <checkout>] [--out <file>]
```

Each round renders a template into a new throwaway workspace and times, with the CLI `./putnamiw` builds from the measured tree:

| Metric | What it times |
|---|---|
| `install` | `putnami install`: the extensions and the dependencies. With `--cold-install`, every round starts from an empty package cache, so the downloads count too. |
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

The workspace measures a tree, not a release: it loads the TypeScript extension and `@putnami/dev` from their source, and installs the framework packages from archives `bun pm pack` makes of `typescript/framework/*`. A first round warms the caches the CLI and Bun keep across workspaces and is not reported.

The result is one JSON document, by default under `.putnami/dx-bench/`: each round's metrics and load, the median, bounds and spread of each metric, the commit and whether the tree was dirty, the machine, the Bun that runs the benchmark and the Bun the workspace's lock pins, which runs serve, build and typecheck, and the load ratio (one-minute load average over the CPUs) at the start and the end. Compare two results of one host only, run while the host is otherwise idle.

## Agent metrics

```bash
bun run typescript/dx-bench/bin/agent.ts --harness '<command>' --model <model> \
  [--runs 3] [--tasks <id>,<id>] [--mode cli|bun] [--usage file|result-json] [--keep] [--root <checkout>] [--out <file>]
bun run typescript/dx-bench/bin/agent.ts --self-check [--tasks <id>,<id>]
```

Agent runs are on demand, never in CI: three runs per task on one model. The harness and the model are parameters of the run; the repository names neither.

The corpus under `fixtures/corpus/` holds four tasks, each a directory with its `task.json`, its `prompt.md`, optional starting files in `setup/` and a reference solution in `solution/`; its hidden check is `check/<task>.check.ts`, beside the helper every check imports. The corpus type-checks with this project's tests against the framework of the tree, so a framework change that breaks a reference solution fails here:

| Task | Template | What the agent does |
|---|---|---|
| `server-endpoint-table` | server | An endpoint with validation backed by a new table and its migration |
| `server-repair-test` | server | Repairs the code a failing test describes, without changing the test |
| `server-secure-endpoint` | server | An endpoint behind `.secure()` with bearer tokens and a role |
| `web-page-loader-action` | web | A page with a loader and an action |

Each run gets a new workspace created as the dev metrics create it, with the task's starting state committed. The harness is a shell command run in that workspace: it gets the prompt on its standard input and in `$DX_BENCH_PROMPT_FILE`, and the model in `$DX_BENCH_MODEL`. It reports what it spent in one of two ways:

- `--usage file` (the default): it writes `{ "inputTokens", "outputTokens", "cacheReadTokens"?, "cacheWriteTokens"?, "iterations" }` to `$DX_BENCH_USAGE_FILE`;
- `--usage result-json`: it prints, as the last JSON object of its standard output, a result with `num_turns` and a `usage` object of `input_tokens`, `output_tokens`, `cache_read_input_tokens` and `cache_creation_input_tokens`.

A harness that reports nothing leaves the run's tokens and iterations unknown, never zero.

`--mode cli` puts the CLI of the tree on the harness's PATH as `putnami`. `--mode bun` runs the same task with no `putnami` on PATH and without the agent guidance the CLI writes, so a change can compare both paths.

Once the harness exits, a checker decides success without a model: the task's protected files are unchanged, `putnami test` passes with the hidden check copied into `test/dx-bench-check/` and the check has recorded that every one of its cases passed, and `putnami build` passes. The checker runs the CLI in both modes; the database task's check gets a PostgreSQL database `putnami test` provisions.

The result records, per task, each run's success and checks, tokens, iterations, wall time, files changed and load, and the success rate and the median tokens, iterations and wall time of its runs, with the machine, the commit, the mode and the model. `--keep` keeps each run's workspace; each run's transcript lands next to the result.

`--self-check` runs every checker twice, once over the task's reference solution and once over the untouched task, and fails unless it accepts the first and refuses the second.

## Commands

```bash
putnami test @putnami/typescript-dx-bench  # the benchmark's own unit tests, no measurement
```

## Baseline of #1733

The dev metrics of `main` at `d856c2b0`, measured with `--root` on a worktree of that commit, are the baseline every child of #1733 quotes its gain against:

- [`baselines/1733-main-dev.json`](baselines/1733-main-dev.json): warm package cache;
- [`baselines/1733-main-dev-cold-install.json`](baselines/1733-main-dev-cold-install.json): `--cold-install`.

Medians of 3 rounds on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container, 16 GiB, Bun 1.4.5 in the workspace (the benchmark ran on Bun 1.4.4), load ratio 0.41 to 0.54:

| Template | install | install, cold | coldStart | rebuild | build | typecheck |
|---|---|---|---|---|---|---|
| typescript-server | 427 ms | 1,098 ms | 720 ms | 107 ms | 4,507 ms | 4,178 ms |
| typescript-web | 469 ms | 2,387 ms | 1,532 ms | 241 ms | 6,935 ms | 6,340 ms |

`coldStart` and `rebuild` come from the warm run. The cold run's `coldStart` reads 1,470 and 2,892 ms: its rounds also start without the cache Bun keeps beside its packages, which then serves no transpiled file either. A gain quoted against this baseline is measured on the same host class, with both runs taken the same way; the agent metrics have no committed baseline, since the harness and the model are the owner's run-time parameters.
