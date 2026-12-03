# @putnami/typescript-dx-bench

Measures, against a tree of this repository (by default the one it runs from), what a developer and a coding agent pay to ship a Putnami TypeScript app. A change that claims a developer-experience gain quotes it from two runs of this benchmark on one host: one on `main`, one on its branch.

Nothing here runs in CI, and no timing it measures gates a change: rounds on one host spread, by up to a quarter of the median with a warm cache and more with a cold one (see the baselines).

Run every command below from the repository root with the Bun the workspace pins (`packageManager` in the root `package.json`), which `./putnamiw` installs under `~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`: `bun` in the commands stands for it.

## Comparing two runs

```bash
bun run typescript/bench/dx/bin/compare.ts <base.json> <head.json>
```

It prints each metric's medians, its change and a verdict, and refuses, with exit 2, two results of another kind, benchmark version, runner, machine, install cache mode, round or run count or mode, or an incomplete agent result. An agent result records a digest of each task it ran (its directory, its hidden check and the helper checks import): two results that both record them compare task by task, each task only when both ran it with the same digest, and the others are listed as not compared, so adding a task to the corpus leaves the other tasks comparable. A result that records none, such as one taken before digests were recorded, compares only with a result of the same whole corpus; `compare.ts` says to re-run that side with the current corpus. Its verdicts are conservative, since later changes quote their gains from them:

- a timing, a token count or an iteration count is `real` only when each side has at least 3 samples, the two [min, max] ranges are apart, and the median moved by more than the larger side's range; with fewer samples it is `inconclusive`, otherwise `within the spread`;
- a task's success is `real` only when Fisher's exact test, two-sided, on the decided runs of both sides gives p < 0.05, and the p-value is printed; otherwise it is `inconclusive` when the rates differ. At 3 runs a side no success change can be real (the smallest p is 0.1), and at 5 runs a side only a change of four or five successes is; a success claim needs 5 runs a side or more.

For two agent results, it then prints each task's activity (see Where an agent run spends its turns), run by run and side by side, under `activity per run, side by side, not compared`. No verdict rests on it, and a side without one, such as the committed baseline, prints `none`, so a result with activities still compares with one without.

A change that claims a developer-experience gain quotes it only when `compare.ts` calls it real. With three rounds, about two comparisons in five of two runs of an unchanged tree show at least one `real` timing among their ten metrics; quote a dev gain from runs of 5 rounds or more on each side.

## Dev metrics

```bash
bun run typescript/bench/dx/bin/dev.ts [--rounds 3] [--templates typescript-server,typescript-web] [--cold-install] \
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
bun run typescript/bench/dx/bin/dev.ts --root ../putnami-main --out main.json
bun run typescript/bench/dx/bin/dev.ts --out branch.json
```

A first round warms the caches the runner keeps across workspaces and is not reported.

### Iterations

`--iterations client-add-field` also times a change across projects, from the edit to a passing type-check; `--templates none` skips the templates. Each round prepares the workspace of the agent task of that name as an agent run does (the provider, its generated client project and the consumer, with the provider's contract committed), builds it once with `putnami build`, then lays the source files of the task's reference solution over the project, so the provider's endpoint gains its field and the consumer reads it, and runs `putnami build` again until one passes, at most 3 times:

| Metric | What it measures |
|---|---|
| `edit` | From the edit to the first build that passes, its type-check of the consumer against the client included |
| `builds` | How many builds that took |
| `refresh` | The time of the builds that stopped on the drift of a generated output before the one that passed; a build that fails for another reason fails the round |

Before CLI ADR 0142, a change to the provider's contract took two builds: the first refreshed the committed `schema/openapi.json` and stopped on its drift, the next regenerated the client and type-checked the consumer against it. Since, a text build that stops only on that drift runs the command once more itself, so the iteration passes in one build, and `refresh` is 0. The result records each iteration under `iterations`, beside `templates`, and `compare.ts` compares both.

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
bun run typescript/bench/dx/bin/agent.ts --harness '<command>' --model <model> --label <name> \
  [--runs 3] [--tasks <id>,<id>] [--mode cli|bun] [--usage file|result-json] [--transcript none|jsonl] [--keep] \
  [--runner cli] [--root <checkout>] [--out <file>]
bun run typescript/bench/dx/bin/agent.ts --self-check [--tasks <id>,<id>]
```

Agent runs are on demand, never in CI: three runs per task on one model. The harness and the model are parameters of the run; the repository names neither, and the result records only the opaque `--label` the run was given.

The corpus under `fixtures/corpus/` holds seven tasks, each a directory with its `task.json`, its `prompt.md`, optional starting files in `setup/` and a reference solution in `solution/`; its hidden check is `check/<task>.check.ts`, beside the helper every check imports. The corpus type-checks with this project's tests against the framework of the tree, so a framework change that breaks a reference solution fails here, except for `client-add-field`, whose setup and solution import the generated client, and `web-app-from-scratch`, whose solution is a whole project: both are skipped (see below), and only `--self-check` proves them:

| Task | Template | What the agent does |
|---|---|---|
| `client-add-field` | server | Adds a response field to a provider endpoint, and uses it in a consumer that calls the provider through its generated client |
| `server-endpoint-table` | server | An endpoint with validation backed by a new table and its migration |
| `server-repair-test` | server | Repairs the code a failing test describes, without changing the test |
| `server-secure-endpoint` | server | An endpoint behind `.secure()` with bearer tokens and a role |
| `web-app-from-scratch` | none | From a workspace with no project, a server-rendered app of its own: a table and its migration, a page whose loader reads it, a form action with validation, its own tests against PostgreSQL, and a production build |
| `web-page-loader-action` | web | A page with a loader and an action |
| `web-style-a-page` | web | A page styled with Tailwind classes and a CSS Module, with Tailwind installed in the starting project |

A task's `task.json` may also name `projects`, more projects of the workspace nested in its project that its setup writes, and `extensions`, more extensions the workspace loads among the ones the benchmark links (`PROJECT_EXTENSIONS` in `src/workspace.ts`, today the client generator). `client-add-field` nests its generated client project in `clients/items` and loads the client generator; its setup commits the provider's contract, and its setup and solution each hold the project's `putnami.json`, so this project's type-check skips them: their sources import the generated client, which exists only once a run generates it.

A task whose `template` is `none` starts from a workspace with no project: the benchmark writes the workspace as for the others (the manifest that loads the extensions of the tree, the lock, the root `package.json` that resolves the framework to the tree's archives) and declares `app/`, but renders nothing there, and links the tree's `typescript/templates` where the CLI finds a workspace's own templates, so `putnami projects create` renders the tree's templates, not a release's. Such a task declares no dependency, nested project, protected file or `setup/`, and runs only in `cli` mode. Its workspace's integrity leaves out the projects the manifest lists, which `putnami projects create` adds to, and holds, for the `@putnami/*` packages the agent installs, whether each one's content is still its archive's. Its reference solution is the whole project, which `--self-check` copies and installs, and which holds its own tests: the benchmark's `bunfig.toml` limits its own tests to `test/`. `web-app-from-scratch` is that task: what an agent pays to learn Putnami, which no task in an existing app measures (see the learning in Where an agent run spends its turns). Its hidden check provisions the database, starts the application `src/main.ts` exports, posts to the form, reads the table, and starts the application again to find the books there.

Each run gets a new workspace the runner creates and installs, with the task's starting state committed. The harness is a shell command run in that workspace, in its own process group: it gets the prompt on its standard input and in `$DX_BENCH_PROMPT_FILE`, and the model in `$DX_BENCH_MODEL`. At the task's `timeoutMinutes` the whole group is ended and the run fails; whatever the harness leaves running when it exits is ended too. The harness runs with the benchmark's environment, home directory included, so its own settings apply. It is not sandboxed: it runs as the user who runs the benchmark and can reach anything that user can, this checkout included. The benchmark judges each run with a snapshot of the corpus, outside the run's directory and without the reference solutions (only `--self-check`, which runs no harness, copies them), whose digest it checks after every run, and stops when it changed; a hidden check is copied into the project only once the harness has exited, and removed once judged. The harness gets no variable and no PATH entry that names the checkout the benchmark runs from or the one it measures; a run that changes the copy of the sources fails, and the copy is written again from the measured tree only if that tree still matches the start of the run; it does not stop a harness from reaching outside its workspace, so run it only with a harness you trust. What it does not guard against yet: a harness can still read the corpus, solutions included, in this checkout, and the snapshot's hidden checks, by their absolute paths; it can choose the Bun the checker runs by rewriting the lock's Bun pin; only the project's direct `@putnami/*` packages are digested, not the transitive ones under `node_modules/.bun/`; the template a run starts from is read from the measured checkout, which no digest covers; and a step of the benchmark that throws after the harness ran leaves the run undecided even when the agent's changes caused it. It reports what it spent in one of two ways:

- `--usage file` (the default): it writes `{ "inputTokens", "outputTokens", "cacheReadTokens"?, "cacheWriteTokens"?, "iterations" }` to `$DX_BENCH_USAGE_FILE`;
- `--usage result-json`: it prints on its standard output a result with `num_turns` and a `usage` object of `input_tokens`, `output_tokens`, `cache_read_input_tokens` and `cache_creation_input_tokens`: in a stream of JSON lines, the last line whose `type` is `result`, wherever it stands; otherwise the last JSON object of the output. Its standard error is not read.

A harness that reports nothing leaves the run's tokens and iterations unknown, never zero.

### Where an agent run spends its turns

`--transcript jsonl` reads what the agent did from its harness's transcript, a reader the run names like `--usage`; the default, `none`, reads nothing. The transcript is a stream of JSON objects, one per line, on the harness's standard output or in `$DX_BENCH_TRANSCRIPT_FILE` when the harness writes it there. A line of `type` `assistant` carries a `message` with an optional `id` and a `content` array whose `tool_use` blocks are the tool calls (`id`, `name`, `input`); a line of `type` `user` carries `tool_result` blocks (`tool_use_id`, `content`, optional `is_error`, true when the call failed). Lines with one message `id` are one turn; every other line, such as system lines, partial stream events or the result, is skipped. A harness whose result line closes that stream serves `--usage result-json` and `--transcript jsonl` from one standard output.

Each run then records an `activity`, versioned apart from the agent benchmark (`version` 3):

- `turns`, the distinct assistant message ids, which may differ from the iteration count the harness reports (a real run counted 4 turns against 5 iterations), and `toolCalls`, the tool calls by kind, never by the harness's tool names: `read` (a `file_path` or `path` input and a name with read, view or open, or a `view` command), `command` (a `command` input and no path), `search`, `edit` and `other`;
- `files`, the distinct files read, with their bytes at the end of the run (what the tool returned, for a file gone by then) and their read count, and `filesByArea`, their count and bytes in the task's workspace, in `node_modules/@putnami/*/AI.md`, in other `node_modules/@putnami/*` files, and elsewhere. A file keeps its path relative to the workspace, or from `@putnami/`; a file elsewhere keeps none, since its path can name the harness or the user;
- `commands`, each command's turn, its kind (`test`, else `build` for a build or `tsc`, else `install`, else `other`, from what it runs through the Putnami CLI, Bun or a package manager, not the paths it names) and its exit code (the code the result states as an `exit_code` field or, for an error result, in its text, else 1 for an error result and 0 otherwise, with `exitFrom` saying `stated` or `flag`), and for a test whether its tests passed: unknown when a later command of a pipe or a `;` list, such as `bun test | tail`, sets the exit code; and `commandsByKind`;
- `firstPassingTestTurn`, the turn of the first test command whose tests passed, or null;
- `learning`, what the agent did before it wrote its first source file: `firstSourceTurn`, the turn of the call that wrote it, or null when none did, and `toolCalls` and `outputBytes`, the calls before that one and the bytes of their results, which the agent's context carries on every later turn, or every call of the run when it wrote none. A source file is a `.ts`, `.tsx`, `.js`, `.jsx`, `.mjs`, `.cjs`, `.css` or `.sql` file of the workspace, outside `node_modules`, `.git` and `.putnami`, that an edit call names or a shell command writes, by an output redirection (`cat > src/a.ts <<EOF`) or `tee` (words split on blanks: a quoted path with a blank is cut there, and a `>` inside a quoted argument reads as a redirection); a file a command renders from a template, such as `putnami projects create`, is not the agent's, and a call whose result is an error wrote none;
- `documents`, the distinct Markdown and text files read (`.md`, `.mdx`, `.txt`) and their bytes, and the calls that fetched a URL (a `url` input, or a command that runs `curl` or `wget` on an http(s) address) and the bytes of their results;
- `regeneration`, the turns spent regenerating a generated client: a turn with a command that names `client-generate`, including one that only looks it up with `--help`, or a command whose output reports that a build refreshed a generated output and stopped on its drift (`generated-output-drift`), and `tokens`, the sum of the usage (input, output and cache) the transcript gives for those turns' messages, or null when one of them has none.

A file a shell command prints with `cat`, `head`, `tail`, `less`, `more`, `bat`, `nl` or `sed -n` also counts as read, following the command's `cd` steps from the workspace, when it still exists at the end of the run; a glob, standard input, a redirection and its target (`> b.ts`, `>> b.ts`, `2> err.log`, `< in.ts`) and a here-document's body name no file, and the command still counts as a command. A here-document's body is no command either. A partial read counts the whole file, a read whose result is an error counts no file, and a path is placed after resolving `.`, `..`, `~`, `$HOME` and symbolic links, another user's home or another variable placing it elsewhere, so the workspace's real path and the link it was made under are one workspace. A tool call a streaming harness prints again in a later line of its message counts once, and the lines of a sub-agent, which name the call that started it in `parent_tool_use_id`, count in no turn, call or command. A test started in the background, by the call's `run_in_background` input or a lone `&`, or with `--help`, `-h` or `--dry-run`, never counts as passing. The task summary lists each run's figures under `activity`, learning and documents included, in run order with `-` for a run that recorded none, and the run prints them per task. Only that aggregate enters the result, with no command text and no tool name: the transcript can name the harness and the model, and stays in `<result>.transcripts/` as `<task>-<run>.jsonl` when the harness wrote the file.

To say where a change's turns go, run the corpus on `main` and on the branch with `--transcript jsonl`, then quote the activity rows `compare.ts` prints beside the measures, for example: "on `server-repair-test`, the first passing test came at turns 4, 5, 4 on main and 3, 3, 4 on the branch, and the runs read 0 bytes of AI.md files on main and 9,000 to 12,000 on the branch". The rows are per run and carry no verdict: quote them as what the runs did, and quote a gain in tokens or iterations only where `compare.ts` calls it real.

`--mode cli` puts the CLI of the tree on the harness's PATH as `putnami`. `--mode bun` puts first on PATH a `putnami` and a `putnamiw` that only answer "command not found", keeps every other tool, and removes the agent guidance the CLI writes, so a change can compare both paths.

Once the harness exits, the runner settles the workspace and a checker decides success without a model: the run finished in time; what the workspace loads its tooling and framework from (with `cli`, the copy of the extensions, the workspace's links to it, its manifest, the framework entries of its root package.json and the installed `@putnami/*` packages) and the task's protected files are unchanged; the source holds what the task's `requires` names, such as a `.secure(` guard; the runner's tests pass with the hidden check copied into `test/dx-bench-check/`, and the check has recorded that every one of its cases passed; and the runner's build passes. The database task's check also reads the framework's migration history, so a table created another way fails it. The checker uses the runner in both modes; with `cli`, the database task's check gets a PostgreSQL database `putnami test` provisions, and the local server `putnami test` starts stays up after the run, as it does for any test run.

The result records, per task, each run's success and checks, tokens, iterations, wall time, files changed (committed or not), activity when the run read a transcript, load and runner facts, and the success rate and the median tokens, iterations and wall time of its runs, with the version of the agent benchmark, the corpus digest and the digest of each task, the runner, the machine, the commit, the mode and the label. A step of the benchmark that fails, such as an install or a check that crashes, leaves that run undecided: it counts in no success rate, the summary counts it apart, and the wall time, tokens and iterations its harness measured stay in. The result is written after every run, with `complete` false until the last. `--keep` keeps each run's workspace. Each run's transcript lands in `<result>.transcripts/`, which the result names by file name only; a transcript can name the harness and the model, so never commit one.

`--self-check` runs every checker twice, once over the task's reference solution and once over the untouched task, and fails unless it accepts the first and refuses the second.

## Commands

Coverage is off for this project: most of its code drives processes the unit tests do not start, and the real runs (`--self-check`, the dev metrics) are what prove it. Its `bunfig.toml` keeps its tests to `test/`, away from the tests a reference solution holds.

```bash
./putnamiw test --projects @putnami/typescript-dx-bench  # the benchmark's own unit tests, no measurement
```

## Baseline of the DX work

Each baseline file keeps only what `compare.ts` reads, the header that says what it measured (kind, version, commit, host, runner, options, corpus and task digests) and the summary of each metric or task; per-round and per-run records, activities and transcripts are not committed, and the tables below are their summary.

The runs of `main` at `d856c2b0`, measured with `--root` on a worktree of that commit, are the baseline the dev metrics quote their gains against. The agent run below, of `main` at `c4c1b744`, records a digest per task, so a later result compares with it task by task; a change still quotes its agent gains against a run of `main` on its own machine and model.

The last run, on 2026-12-01 at `81797b09`, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, load ratio 0.64 to 0.85: `bin/dev.ts` with its defaults, against `baselines/main-dev.json`: `compare.ts` calls typescript-server coldStart 834 → 980 ms (+17.5 %), its rebuild 107 → 136 ms (+27.1 %) and typescript-web install 407 → 569 ms (+39.8 %) real and every other metric within the spread, at a load ratio above the baseline's 0.07 to 0.45, with no change to the framework or the templates, so the baseline is not refreshed; `bin/agent.ts --self-check` accepted five of six solutions and refused every unsolved task, `server-endpoint-table` failing its tests on `main` too, its test database named no `database`.

### Dev metrics

[`baselines/main-dev.json`](baselines/main-dev.json) with a warm package cache and [`baselines/main-dev-cold-install.json`](baselines/main-dev-cold-install.json) with `--cold-install`: medians of 3 rounds with the `cli` runner, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container with 16 GiB, the benchmark and the workspace on Bun 1.4.5, load ratio 0.07 to 0.45.

| Template | install | install, cold | coldStart | rebuild | build | typecheck |
|---|---|---|---|---|---|---|
| typescript-server | 484 ms | 1,192 ms | 834 ms | 107 ms | 4,863 ms | 4,535 ms |
| typescript-web | 407 ms | 3,953 ms | 1,587 ms | 311 ms | 7,322 ms | 6,682 ms |

`coldStart`, `rebuild`, `build` and `typecheck` come from the warm run.

### Agent metrics

[`baselines/main-agent.json`](baselines/main-agent.json): main at c4c1b744, 3 runs per task in `cli` mode with the run-time harness and model labeled `reference`, agent benchmark version 3, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container with 16 GiB, the benchmark on Bun 1.4.4, load at most 1.26 (4 vCPU) throughout. It records a digest per task, so a later result compares with it task by task. The success rate is 1, 15 of 15 runs:

| Task | Succeeded | Tokens | Iterations | Wall time |
|---|---|---|---|---|
| `server-endpoint-table` | 3 of 3 | 1,830,720 | 29 | 199.4 s |
| `server-repair-test` | 3 of 3 | 165,268 | 5 | 19.3 s |
| `server-secure-endpoint` | 3 of 3 | 739,616 | 14 | 57.8 s |
| `web-page-loader-action` | 3 of 3 | 765,155 | 16 | 72.4 s |
| `web-style-a-page` | 3 of 3 | 562,147 | 12 | 49.1 s |

Tokens, iterations and wall time are the medians of the runs. At 3 runs a task, no later success rate compares with this one as `real`: a different rate is `inconclusive` (see Comparing two runs); its tokens, iterations and wall times compare under the rule for measures. A result from another CPU model does not compare with it: re-run both sides on one machine.

### Changing an endpoint and its TypeScript caller

The runs of `main` at `23c5d8a3`, measured with `--root` on a worktree of that commit, on a 4-vCPU Intel Xeon @ 2.30 GHz Linux container with 16 GiB, the benchmark on Bun 1.4.4 and the workspace on Bun 1.4.5. A change to the client workflow, such as `bun dev` regenerating a client when its provider's endpoints change, quotes its gain against them.

[`baselines/main-dev-client-iteration.json`](baselines/main-dev-client-iteration.json): `--templates none --iterations client-add-field --rounds 5`, load ratio 0.28 to 0.53.

| Iteration | edit | builds | refresh |
|---|---|---|---|
| `client-add-field` | 2,587 ms (2,267 to 2,865) | 2 in every round | 414 ms (358 to 532) |

[`baselines/main-agent-client-add-field.json`](baselines/main-agent-client-add-field.json): `--tasks client-add-field --runs 3 --mode cli --usage result-json --transcript jsonl`, with the run-time harness and model labeled `reference`, load ratio 0.35 to 0.49. The three runs succeeded:

| Task | Succeeded | Tokens | Iterations | Wall time |
|---|---|---|---|---|
| `client-add-field` | 3 of 3 | 527,183 (434,186 to 781,738) | 12 (10 to 17) | 30.7 s |

What the client regeneration accounts for on `main`:

- for a developer, one build of two: the first build after the change refreshes the committed contract and stops on its drift, which takes 414 ms of the 2,587 ms from the edit to a passing type-check, and the second regenerates the client and type-checks the consumer;
- for the agent, 3 turns in each run (in the runs whose transcripts were read: looking up `client-generate`, running it, and the build that stopped on the drift; the build run again after it is not counted), of 17, 12 and 10, and 129,053, 131,893 and 133,590 tokens, of 781,738, 527,183 and 434,186: a median of 3 of 12 iterations and 131,893 of 527,183 tokens, a quarter of each.

A later run quotes its gain only where `compare.ts` calls it real, on the same machine and the same model: the iterations and the agent run each need 3 rounds or runs a side, and the success rate cannot compare as `real` at 3 runs.

### Learning Putnami from an empty workspace

The runs of `web-app-from-scratch` at `5dc833e5`, `main` at `ef8f21a3` with this task, measured from that commit, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container with 16 GiB, the benchmark and the workspace on Bun 1.4.5. A change to what an agent reads to learn Putnami, such as the guidance `init` writes, a template, the docs or the agent content, quotes its gain against them.

[`baselines/main-agent-web-app-from-scratch.json`](baselines/main-agent-web-app-from-scratch.json): `--tasks web-app-from-scratch --runs 3 --mode cli --usage result-json --transcript jsonl`, with the run-time harness and model labeled `reference`, load ratio 0.60 at the start, just after `--self-check`, and 0.29 at the end. The three runs succeeded:

| Task | Succeeded | Tokens | Iterations | Wall time |
|---|---|---|---|---|
| `web-app-from-scratch` | 3 of 3 | 486,424 (392,821 to 572,616) | 17 (15 to 19) | 90.6 s (78.1 to 92.5) |

What learning Putnami cost, from each run's activity:

| Run | Turns | Calls before the first source file | Their output | Documents read |
|---|---|---|---|---|
| 1 | 17 | 9, first source file at turn 10 | 38,891 bytes | 2, 15,714 bytes |
| 2 | 19 | 9, at turn 10 | 40,735 bytes | 1, 7,201 bytes |
| 3 | 15 | 8, at turn 9 | 35,428 bytes | 0 |

- Every run listed the templates, created the project from `typescript-web-database` and replaced its table, page and form with the books: every tool call was a shell command.
- Every run read the web-app guide of `@putnami/web`, about 14 KB: run 1 with `cat`, run 2 as the output of `putnami context pack --task web-app`, run 3 with `cat` of a path a `find` printed. Only run 1's read counts as a document: the activity counts neither a command's output nor a path held in a variable. Run 2 also read `test-database.md` of `@putnami/database`.
- `firstPassingTestTurn` is null in every run: each test command piped its output to `tail`, so its exit code says nothing of the tests (see Where an agent run spends its turns).
- In every run `putnami install` removed the `go` pin of the workspace's lock, and the agent restored it with `git checkout`, in one or two calls.
