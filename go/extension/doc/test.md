# Test

**Command:** `putnami test [project]`

Runs Go tests with `go test -json`, parses results into structured metrics, and optionally generates a coverage profile and HTML report.

## Overview

- Runs `go test ./...` across all packages
- Coverage is instrumented by default over the packages the module owns, listed with `go list ./...` and passed as `-coverpkg`; a module nested under the project directory is not one of them. The configured `coverage-threshold` is enforced; opt out of failing with `--no-enforce-coverage`, or out of measuring with `--coverage=false`
- Parses `go test -json` output into pass/fail/skip counts
- Parses `coverage.out` for per-file statement coverage
- Emits metrics for test counts and coverage percentage
- Warns on files with zero coverage
- Runs the race detector on the packages a change touched, after the test run (see [Race detector on changed packages](#race-detector-on-changed-packages))

**Activation:** Any project containing `go.mod` or `*_test.go` files.

## Execution Flow

1. **Discover**: check for `go.mod` to identify the project as a Go module; skip if not found
2. **Run**: execute `go test ./... -json [flags]`, capturing output
3. **Parse**:
   - Parse JSON test events (one object per line) → pass/fail/skip counts
   - Parse `coverage.out` → per-file statement coverage
   - Emit metrics and diagnostics
   - Generate HTML report if `--coverhtml` is set

The `config-merge`, `generate`, `describe` and `test-identity` steps of `test` declare `commandLayerInputs: false`: a project's `options.test.filePatterns` and `options.test.envInputs` key and select the steps that run the tests, not the steps that prepare the project (the config merge, generation, describe and the [test identity](#test-identity)). A dependent's tests therefore do not run again when a file only this project's tests read changes. Declare an input those steps read in the extension layer (`options."@putnami/go"`), which still reaches every step.

### Test identity

The `test` step keys on the identity of what its binaries link from outside
the project, not on the keys of the steps before it.
Those keys move with every Go source of the dependency closure, so without the
identity an end-of-line comment in a library re-ran the tests of every project
that depends on it.

1. The `test-identity` step lists the packages of the project's direct Go
   dependencies, and of each module its `go.mod` replaces with a local
   directory, with
   `go list -e -trimpath -buildvcs=false -pgo=off -export -deps <dir>/...`, in the
   environment the test step runs `go test` with, and with `-race` when the
   run passes it. It reads with `go list -m` the version the build selects of
   each other module `go.mod` requires.
2. It writes `test-identity.json` into the command output: the Go version,
   `GOOS`, `GOARCH`, the flags, the content ID of each listed package, and the
   selected version of each such module. A content ID is the hash of a
   package's compiled output.
3. The test step folds that file instead of the keys of `generate`,
   `describe` and `test-identity` (an artifact input, CLI contract 32). It
   also folds the `.gen` tree its project's `generate` wrote and the outputs
   its `describe` declares, the emitted feature evidence left out of the
   `.gen/schema` tree, and keeps its own inputs: the project's Go sources and
   `testdata`, its modules, config, parameters and environment.

The identity names no package of the project: the test step keys on the
project's own files. So the `test-identity` step keys on no Go source of the
project either. It folds the keys of the dependencies' `generate` steps, the
project's modules, the workspace modules, the Go settings, `-race` and the host
platform. An edit in a project that nothing depends on serves its identity from
the cache: the run compiles that project once for `build` and once for `test`.

| Edit | Its content ID | The dependent's tests |
|---|---|---|
| A comment within a line of a dependency | Unchanged | Served from the cache |
| A line-shifting edit of a dependency, such as a comment on a line of its own | Changes, and so does the content ID of a package that inlines from it | Run |
| A change of a body or a signature in a dependency | Changes | Run |
| A change in a package of a dependency that the project does not import | Changes | Run |

The identity names every package of each dependency, not only the ones the
project imports, because the import list follows the project's own sources.

The `test-identity` steps ready together share one runtime process, as tests
do, with the same `batch-max-projects` cap and the same wait for the peers of
their first wave. Per Go workspace and environment, the process runs one
`go env`, one `go list -m` and one `go list -export -deps` in the workspace
root, then cuts each project's manifest from them: the modules its `go.mod`
requires, and the packages its own patterns match with every package they
import. The manifest is the one the project writes alone: a content ID does
not depend on the other packages a listing names, and a Go workspace selects
one version of each module. `-pgo=off` keeps it so: under `-pgo=auto`, a main
package with a `default.pgo` gives its dependencies profiled copies, which
another project's test binaries never link. One listing compiles each shared dependency
package once, where one listing per project compiled it in each go process.
A project outside a Go workspace, and every project of a workspace whose
shared listing fails, lists alone.

An end-of-line comment in `go/framework/errors` re-runs 1 of the 24
`go/framework` test runs, its own, against 21 before.

The listing compiles a trimmed variant of each dependency package into the Go
build cache. No coverage flag applies: coverage adds counters to the packages
`-coverpkg` names, a dependency in the same batch among them, for the run's
report; the counters change no behaviour. `-trimpath` keeps the checkout path
out of every content ID, so two machines whose workspace roots differ write
the same identity; the test step still runs untrimmed binaries, which differ
from the listed ones by their embedded paths and by a profile. The identity
lists with `-pgo=off`, so a profile, from a `default.pgo` or from `-pgo` in
`GOFLAGS`, moves no content ID: a profile changes how the compiler optimizes,
never what the code does.

A listing that fails, a package that does not compile, a module the build
cannot select, a job context that does not name the project's dependencies,
or a dependency that imports the project writes an identity no other run
shares and reports the step skipped, which the cache never stores, and the
test step runs and reports the failure. The identity folds the host platform,
so a test result is not served to another operating system or architecture.

A module that `go.mod` or `go.work` replaces with a local directory that is
no project is in no key: its packages are listed, but an edit there does not
list again. Make that directory a project the project depends on.

The test step keeps the project's own files as inputs. A dependency's source
that a test reads or compiles at run time, outside the binaries it links, is
keyed only when the project declares it in `options.test.filePatterns`.

A project whose dependency closure commits an `infra/requirements.json` plans
`test-env` before the test step, and the test step folds that step's action.
`test-env` reads and keys the closure's `infra/requirements.json` files after
`describe` converged them, and binds the outputs of `describe` the test step
binds, so its action folds what `describe` wrote, not the key of `describe`.

### Workspace batching

Go projects with the same effective test flags, toolchain, workspace, and
synthesized test environment may share one multi-package `go test -json`
invocation, within the batch cap. The policy sets `waitsForPeers`: a ready test waits for the tests
of its batch family that are not ready yet and that depend on no test. Two
concurrent `go test` processes on an empty build cache compile the same
packages twice; one process compiles each package of the batch once. Package events are
attributed back to the owning module, so every project still gets its own
status, diagnostics, metrics, cache entry, and terminal row. Without coverage,
a package belongs to the `go.work` module whose path is its longest prefix, and
no member lists its packages. With coverage, each member lists its packages,
which `-coverpkg` names.

The extension derives the subprocess environment through `WorkspaceTestEnv`,
the build environment without the `-buildvcs=false` a worktree adds: `go test`
stamps no test binary, and the test processes inherit this environment. That
shared policy maps the CLI's managed Go cache, pins
`GOTOOLCHAIN=local`, applies the Putnami proxy/checksum defaults, and removes an
inherited `GOWORK=off` before invoking packages governed by a `go.work` file.
Coverage writes a temporary profile, then a module-filtered `coverage.out` (and
optional HTML) under each project's output directory before applying that
project's coverage threshold. Whether one profile covers the whole group or
each project gets its own `go test` process is the
[coverage scope](#coverage-scope-in-a-batch).

Projects remain separate when their effective flags or
`DATABASE_TEST_BINDINGS` differ. Options that cannot be attributed safely—such
as disabled JSON output, fail-fast execution, or absolute shared profile/output
paths—also keep singleton execution. Go's default `go test` vet analysis remains
enabled; this extension does not define a separate vet task.

#### Batch size

By default a batch has no size limit: it takes every compatible project that is
ready. A batch finishes when its slowest project finishes, and until then
`go test` keeps each package's linked test binary and build files in its
scratch directory. A large batch can therefore hold a lot of disk, and the
dependants of its fast projects wait for its slowest one.

Set `batch-max-projects` to cap how many projects share one `go test`
invocation:

```jsonc
// putnami.workspace.json
{
  "options": {
    "@putnami/go:test": { "batch-max-projects": 6 }
  }
}
```

- The value must be a positive integer written as a JSON number. Any other
  value, such as `0`, `-1`, `2.5` or `"6"`, fails the run before any task
  starts.
- `1` runs every project in its own `go test` invocation.
- When the option is unset, batches stay unlimited and group exactly as they
  did before the option existed.
- A project can set its own value in its `putnami.json` options. It then
  batches only with projects that resolve the same value.
- When a cap applies, the scheduler pairs the longest-running ready project
  with the shortest ones, so two slow projects do not share one batch.

The option only decides how projects are grouped. It is not a `putnami test`
flag, and it never enters a test task's cache key, so changing it keeps every
cached test result.

A smaller cap has three costs:

- More `go test` invocations, each paying a few seconds of process start and
  package graph load.
- Two batches that compile the same dependency at the same instant both compile
  it. The Go build cache is shared, so only exact overlaps pay.
- The test PostgreSQL connection budget is split over more processes.

### Structured outcome and transcript

The default output is summary-first. Go reports one deterministic recap such as
`20/22 passed, 1 failed, 1 skipped, 85.2% coverage`; the same counts live in
`result.data.testSummary` for machine clients. Every non-empty `go test` output
line is still emitted as a `debug` log event, including successful test detail.
A runtime-event session recorder can therefore retain the complete transcript
without copying it into the result or the diagnostics. `--test-verbose` promotes
those lines to `info` and passes Go's `-v` switch. It changes visibility and
available verbose detail, never the structured counts, coverage verdict, job
status, or exit code. Normal machine output suppresses the debug transcript and
reports those omitted records and bytes; the complete sanitized transcript is
retained in the session's `events.jsonl` artifact.

Failure diagnostics are a bounded causal view of that transcript. At most 16
are emitted, including an accounting diagnostic when more exist, and each
message is at most 1,024 bytes of valid UTF-8. The omitted count is recorded as
`testSummary.failureDetailsTruncated`; the complete transcript remains in the
debug event stream and the session artifact. Transcript logs are deliberately
absent from action-cache entries: a warm cache hit replays the structured
summary and verdict, but not the transcript, so `--test-verbose` exposes full
detail only when the test task executes.

A test binary that exceeds its `--timeout`, or Go's 10-minute default, prints
`panic: test timed out after <duration>`. If it is still running a minute
later, `go test` kills it and prints `*** Test killed: ran too long
(<duration>).` or `*** Test killed with quit: ran too long (<duration>).`.
When a failed run's output carries one of these lines, the job marks its
result timed out: `error.timedOut` on a solo result. A batch item gets
`timedOut` when its own output carries the line, or when the batch charged it
a failure that no failing test of its own explains and the `go test`
invocation that ran it carries the line. A line indented by four spaces or a
tab, such as a test's own log output, never counts. A timeout depends on host load, not on the
inputs, so the CLI does not record that failure for replay, and the next run
executes the tests again.

## Usage

### Basic

```bash
putnami test .
```

### Race detector

```bash
putnami test . --race
```

`--race` runs every package under the race detector, in the test run itself.

### Race detector on changed packages

When the run measured a diff, as `putnami test --impacted` does, `test` also
runs a `test-race` step in each project that owns a changed Go or testdata
file outside `.gen`. The step runs `go test -race` on the packages the change
touched:

- the directory of each changed `.go` file the project owns;
- for a changed file under a `testdata` directory, the package that holds that
  directory.

The step runs after `test`, once it passed. It measures no coverage, writes no
file, runs no benchmark and reports no test counts: its counts are a log line,
and the command's test totals are the test step's. A project the change
reaches only through a dependency runs no race step, and a run without a diff
(`--all`, `--projects`) runs none. No package list is maintained: the change
decides the packages.

The CLI binds the changed Go and testdata files to the step, so they key its
cache entry: the same change answers from the cache, another change runs
again, and an edit to another file, such as a README, does not.

`--timeout` does not apply to the step. Its deadline is the task's,
`tasks["test~test-race"].timeoutMs` in `putnami.json` (600000 ms by default),
and the step passes `go test -timeout` below it.

`--race` replaces the step, because it already runs every package under the
detector. `--no-race-changed` turns the step off. With either flag, the step
skips itself.

The race detector needs a supported platform and, everywhere except macOS, cgo
and a C compiler. Off macOS, the step sets `CGO_ENABLED=1`. When the platform
has no race detector, `go env CC` names a compiler that is not on `PATH`, or no
test runs under the detector, the step fails with a diagnostic that names
`--no-race-changed`. Putnami does not cache that failure: the next run tries
again.

```bash
# Skip the race step on a host without a C compiler
putnami test --impacted --no-race-changed
```

### Filter tests

```bash
# Run only tests matching a pattern
putnami test . --run TestMyFunction

# Run only short tests
putnami test . --short
```

### Package and test concurrency

`--package-parallel N` maps to Go's `-p N` and limits how many packages are
built and tested concurrently. It is independent from `--parallel N`, which
maps to `-parallel N` and limits `t.Parallel` tests inside each test binary.
`package-parallel` has no default, so projects that omit it retain Go's native
package scheduling. Native scheduling follows the job's CPU budget: the scheduler
exports it as `GOMAXPROCS`, which sets the default of both `-p` and
`-parallel`, and which an operator-set `GOMAXPROCS` replaces.

```bash
# Test at most four packages at once, with up to eight parallel tests per binary
putnami test . --package-parallel 4 --parallel 8
```

### Coverage output

```bash
# Write coverage profile and HTML report to a directory
putnami test . --outputdir coverage

# Custom coverage file name
putnami test . --coverprofile coverage.txt

# Atomic coverage mode (required for race detector + coverage)
putnami test . --race --covermode atomic
```

### Benchmark tests

```bash
# Run all benchmarks
putnami test . --bench .

# Run benchmarks for 5 seconds
putnami test . --bench BenchmarkMyFunc --benchtime 5s

# Run benchmarks N times
putnami test . --bench . --benchtime 100x
```

### Flaky test detection

```bash
# Run each test 5 times in randomised order
putnami test . --count 5 --shuffle
```

### Two coverage cadences

Coverage has two independent switches. `coverage` (default `true`) decides
whether the run **measures**; `enforce-coverage` (default `true`) decides
whether a configured `coverage-threshold` may **fail** it.

Both default on so a coverage drop fails the run that caused it instead of
surfacing later in CI. That costs CPU: instrumentation forces `-count 1`, which
bypasses Go's test result cache.

```bash
# Default: instrument, report, and enforce the threshold
putnami test .

# Keep measuring and reporting, but never fail on the threshold
putnami test . --no-enforce-coverage

# Skip instrumentation entirely — the fast inner loop
putnami test . --coverage=false
```

A project opts out of coverage entirely with `coverage: false` in its config.
That opt-out is authoritative: `enforce-coverage` never overrides it, so an
opted-out project is neither measured nor gated.

### Enforce a minimum coverage threshold

Fail the test job when total statement coverage drops below a percentage. No
threshold is configured by default (`0`, which disables the gate); it accepts an
integer or decimal percentage. Once set, it is enforced on every run unless you
pass `--no-enforce-coverage`. A configured threshold does not turn coverage on
by itself — that is the `coverage` policy's job.

```bash
# Fail if statement coverage is below 80%
putnami test . --coverage-threshold 80
```

The threshold can also be configured — and shared — at the workspace, language,
or project level via the standard option-merging rules (more specific scopes win):

```jsonc
// putnami.workspace.json — applies to every project's test job
{
  "options": {
    "test": { "coverage-threshold": 80 },          // all languages
    "@putnami/go:test": { "coverage-threshold": 85 } // Go only
  }
}
```

```jsonc
// <project>/putnami.json — applies to this project only
{
  "options": {
    "test": { "coverage-threshold": 90 }
  }
}
```

When the threshold is set but no coverage data is produced, the job fails rather
than passing silently.

A `coverage.out` that exists but cannot be read to its end gives no percentage:
the job reports a `COVERAGE_PROFILE_UNREADABLE` diagnostic that names the file
and the read error. With a threshold the diagnostic is an error and the job
fails; without one it is a warning. A solo run's summary says
`coverage profile unreadable`; a batched run's summary omits coverage. Profile
lines have no length limit.

### Coverage scope in a batch

When several projects share one batched `go test`, `coverage-scope` decides
whose tests count toward each project's coverage. A solo run always counts the
project's own tests only; the scope matters only when the scheduler batches.

| Scope | What runs | What counts toward project `a` |
|-------|-----------|--------------------------------|
| `batch` (default) | One `go test` over every batched project, with `-coverpkg` naming the packages of all of them, as an explicit list | The tests of every project in the batch. A line of `a` that another project's test reaches counts as covered. |
| `project` | One `go test` per batched project, each with `-coverpkg` naming that project's own packages only, as an explicit list | The tests of `a` only, the same as a solo run |

With `project` scope, a project's `coverage.out` is the same whichever projects
share its batch. Its `-coverpkg` no longer names its batch mates, which should
let the Go build cache reuse its instrumented packages across batches; that
reuse is not measured yet. A project whose threshold relied on lines that another
project's tests reach measures lower under `project` scope; it must add its own
tests to keep its threshold.

```jsonc
// putnami.workspace.json — measure every Go project against its own tests
{
  "options": {
    "@putnami/go:test": { "coverage-scope": "project" }
  }
}
```

The scope keys the test task's cache entry, and projects with different scopes
never share a batch. Any value other than `batch` or `project` fails the test
job before `go test` starts.

### Test process environment

A cached test task runs in the environment the CLI builds for it, not your
shell's: the machine base, the Go settings of
`options["@putnami/go"].environment`, `TZ=UTC` and `LANG=C.UTF-8`, so a test
that formats a time or a number gives the same answer on every machine. A
variable your tests read reaches them only when the project declares it: in
`envInputs`, which puts its value in the test key, or, for a credential such
as a private test key, in `options.test.capabilities`, which keys its presence
only. `GORACE` and `GOTRACEBACK` are settings of the test runs.

The `go test` subprocess inherits that environment with two deliberate edits.

`GOWORK` is re-pointed at the governing `go.work` (a leaked `GOWORK=off` would
send each framework `require ... v0.0.0` placeholder to the proxy as a doomed
404), and the **host platform identity block is removed**: `K_SERVICE`,
`K_REVISION`, `K_CONFIGURATION`, the `CLOUD_RUN_*`, `GAE_*` and `AWS_LAMBDA_*`
families, and the rest of the list in
[`hostenv`](../../../tooling/extension-sdk/doc/06-hostenv.md). Those variables
describe the machine that launched the harness — a CI worker that is itself a
Cloud Run service, say — not the code under test, and application code that
reads them as a production signal would otherwise refuse test-only behavior
inside a test.

On a hosted run, `PUTNAMI_OFFLINE_DEPENDENCIES` and `PUTNAMI_JOB_CREDENTIAL_FD`
are removed too. They describe the job to the extension, and your tests are not
jobs of the run. Module downloads stay off in the test process: it keeps
`GOPROXY=off`, `GONOPROXY=none`, and `-mod=readonly` in `GOFLAGS`.

Credentials are **not** scrubbed: `GOOGLE_APPLICATION_CREDENTIALS`, the AWS
credential variables, `GOOGLE_CLOUD_PROJECT` and `DATABASE_TEST_BINDINGS` all
survive, so an integration test that talks to a real backend still can. The
scrub applies to the inherited environment only — `APP_ENV=test`, `FORCE_COLOR`,
`CGO_ENABLED=1` under `--race`, and the resolved database binding are all set
afterwards and still win.

The `config-merge` task is unaffected: it is a separate extension process
launched with the CLI's own environment, and it still reads `K_SERVICE` (and
declares it as a cache-key input) to skip merging on a cloud deployment.

### Test database bindings

Go test jobs run with `APP_ENV=test`. Before launching `go test`, the extension
resolves `DATABASE_TEST_BINDINGS` in this order:

1. An externally set `DATABASE_TEST_BINDINGS` — forwarded untouched, always wins.
2. The binding this invocation provisioned. When the project commits an
   `infra/requirements.json` declaring a database, the `test` pipeline runs a
   `test-env-up` step that reads the `--infra` mode (`auto` by default,
   `require` by default on CI, `skip` to opt out) and, in `auto` mode, starts a throwaway
   Postgres and writes the resolved binding into a private, owner-only file
   for this run alone. The server is a Docker container when a Docker daemon
   answers; otherwise it is the PostgreSQL installed on the machine (`initdb`,
   `pg_ctl` and `postgres` on `PATH` or in a usual install directory such as
   `/usr/lib/postgresql/<version>/bin`), started on a loopback port in a data
   directory under the temporary directory, as the `postgres` OS user when the
   run is root. A `runOn: finally` `test-env-down` step closes the lifecycle;
   the server itself is deliberately kept running so the next run reuses it,
   and `--infra-down` stops every server it started. The credential never travels
   as an inherited environment variable and never reaches a cache key, a log
   line, a container label, or a session record.
3. The project's test config (`conf/.env.test.yaml`, merged config under
   `.gen/conf/.env.test.yaml`, and adjacent secrets), when it declares a test
   database. When the config states no `mode`, the binding carries the run's:
   `require` under `--require-test-db`, the `--infra` mode otherwise.
4. Under `--require-test-db` and none of the above, an empty binding in the
   `require` mode, so a suite that asks for a test database fails.

`--require-test-db` puts the `require` mode on whichever binding the run
hands `go test`, the provisioned one included, while the run still starts the
local server it may start. The `infra` mode and `--require-test-db` are
parameters of the test tasks, so they are in their keys; `CI` reaches no test
task, and only its default for `--infra` differs on CI. The test process reads
the resolved mode from `PUTNAMI_TEST_DB_MODE`, and test code reads that
variable, never `CI`. A suite that provisions through `testprovider.ForTest`
fails, naming the binding it tried, when its database does not answer and the
mode is `require`; otherwise it is skipped. After the
run, `putnami test` names the suites skipped that way in one warning (read
from the `go test -json` transcript, so `--test-json=false` drops it; it shows
with `--verbose` and in the run's JSON output and session):

```text
2 suite(s) skipped because their test database did not answer, so their SQL did not run: example.com/svc/store.TestRepo, example.com/svc/store.TestTx. Start the database, or pass --require-test-db to fail them.
```

The warning carries the code `service-unavailable`, so the CLI stores no cache
entry for the result and records no successful-run marker: the next run
executes the tests again. A batched run charges each suite to the member that
owns its package, and a suite no member owns to every member of the group.
The race step reports its skips the same way. Under `--test-json=false` the
transcript names no suite, so a run that may skip one carries an unnamed
warning with the same code.

A run may skip such a suite when its module is or requires
`go.putnami.dev/database`, the run's mode is not `require`, and there is no
binding, one in the `auto` mode, or one in the `skip` mode that names a
database. Go's own test cache keys on the binding a suite reads, not on
whether its database answered, so such a run passes `-count 1` unless
`--count` is set: a run once the database answers runs the suite instead of
replaying the skip.

Use the canonical test binding shape when you need full control:

```yaml
databaseTest:
  protocolVersion: 1
  mode: skip
  isolation: database
  reuse: bundle-template
  applyMigrations: true
  databases:
    default:
      engine: postgres
      schema: public
      connection:
        host: localhost
        port: 5432
        database: myapp_test
        user: postgres
        password: postgres
        ssl: false
```

For the common case, put connection fields under `database` and policy under
`databaseTest`; the extension wraps them in the canonical binding. `engine`
defaults to `postgres`, and `schema` defaults to `public` when omitted.

```yaml
databaseTest:
  mode: skip
  isolation: database
  applyMigrations: true
database:
  default:
    schema: public
    host: localhost
    port: 5432
    database: myapp_test
    user: postgres
    password: postgres
    ssl: false
```

If `DATABASE_TEST_BINDINGS` is already set in the environment, the extension
preserves it and derives nothing — neither from a provisioned container nor
from config.

## API Reference

### Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--enforce-coverage` | `true` | Enforce each project's `coverage-threshold`. On by default so a drop fails the run that caused it. `--no-enforce-coverage` keeps measuring and reporting but never fails. Distinct from `--coverage`, so it never overrides a project's `coverage: false` opt-out |
| `--coverage` | `true` | Per-project coverage policy, and the sole authority on whether a run instruments. Set `false` (typically in project config) to opt a project out of coverage entirely and skip the instrumentation cost |
| `--race` | `false` | Enable race detector |
| `--race-changed` | `true` | Run the race detector on the packages a change touched, in a step after the test run. Planned only when the run measured a diff and the project owns a changed Go or testdata file outside `.gen`; `--race` replaces it. `--no-race-changed` turns it off. See [Race detector on changed packages](#race-detector-on-changed-packages) |
| `--timeout <duration>` | — | Test timeout (e.g. `30s`, `5m`) |
| `--require-test-db` | `false` | Fail a suite whose test database does not answer instead of skipping it: the test binding carries the `require` mode. On CI the binding already carries it, and `testprovider.ForTest` fails a suite on CI that has no binding. See [Test database bindings](#test-database-bindings) |
| `--infra <mode>` | `require` on CI, `auto` otherwise | How the test database of a project that declares one in `infra/requirements.json` is provisioned: `auto`, `require` or `skip`. The `test.infra` option sets it too. See [Test database bindings](#test-database-bindings) |
| `--infra-down` | `false` | Stop every test database server this workspace started, and provision none for this run. It acts in the `auto` mode, which a CI run resolves only when asked, through a selected project whose closure declares a database in `infra/requirements.json`; elsewhere it does nothing. That project's tests run under keys of their own, since their keys fold the test environment's inputs; every other task keeps its cache entry |
| `--short` | `false` | Run only tests that check `testing.Short()` |
| `--run <pattern>` | — | Run only tests matching this regex pattern |
| `--count <n>` | — | Run each test `n` times |
| `--shuffle` | `false` | Randomise test execution order (Go 1.17+) |
| `--bench <pattern>` | — | Run benchmarks matching this regex pattern |
| `--benchtime <duration>` | — | Duration per benchmark (e.g. `1s`, `100x`) |
| `--test-verbose` | `false` | Show the complete transcript at info level and pass `-v` to `go test`; changes visibility, not the verdict |
| `--test-json` | `true` | Run `go test` with `-json` for structured parsing |
| `--parallel <n>` | GOMAXPROCS | Maximum test parallelism |
| `--failfast` | `false` | Stop on first test failure |
| `--coverprofile <file>` | `coverage.out` | Coverage profile output file name |
| `--covermode <mode>` | `set` | Coverage mode: `set`, `count`, or `atomic` |
| `--outputdir <dir>` | job output path | Directory for coverage profile and HTML |
| `--coverhtml` | `false` | Generate HTML coverage report alongside the profile |
| `--coverage-threshold <pct>` | `0` | Minimum required statement coverage percentage; fails the job when coverage is below it (`0` disables the gate). Enforced on every run unless `--no-enforce-coverage`; a configured threshold does not turn coverage on by itself. Configurable per workspace, language, or project. |
| `--coverage-scope <scope>` | `batch` | Whose tests count toward a batched project's coverage: `batch` counts every batched project's tests, `project` counts the project's own tests only. Keys the task's cache entry; any other value fails the job. See [Coverage scope in a batch](#coverage-scope-in-a-batch) |
| `--remote-build-cache` | `true` | Back the Go build cache with the run's shared object cache when a cache provider offers one. `--remote-build-cache=false` keeps the local Go cache alone. See [Remote build cache](./build.md#remote-build-cache) |

### Emitted metrics

| Metric | Unit | Description |
|--------|------|-------------|
| `tests-total` | count | Total number of tests |
| `tests-passed` | count | Tests that passed |
| `tests-failed` | count | Tests that failed |
| `tests-skipped` | count | Tests that were skipped |
| `coverage` | percent | Overall statement coverage percentage |
| `coverage-statements-total` | count | Total Go statements across all packages |
| `coverage-statements-covered` | count | Statements executed by at least one test |

### Summary label

The job recap shows:

```
20/20 passed, 85.2% coverage
```

### Result data

The job outputs a structured result:

```json
{
  "status": "FAILED",
  "data": {
    "testSummary": {
      "passed": 4,
      "failed": 18,
      "skipped": 0,
      "total": 22,
      "failureDetailsTruncated": 4
    },
    "coverageSummary": {
      "totalStatements": 420,
      "coveredStatements": 357,
      "percentage": 85.0,
      "files": [
        {
          "file": "internal/handler/handler.go",
          "totalStatements": 42,
          "coveredStatements": 42,
          "percentage": 100.0
        }
      ]
    }
  }
}
```

### Test cases

With `--test-json` on, the default, `result.data.testCases` lists one entry per
test that reached a result, subtests included:

| Field | Value |
|-------|-------|
| `name` | The test name as `go test` reports it, such as `TestParse/empty` for a subtest |
| `suite` | The package import path |
| `status` | `passed`, `failed` or `skipped` |
| `durationMs` | The run time `go test` reports |
| `output` | For a failed or skipped test, the lines it printed, without the `=== RUN` and `--- FAIL` lines |
| `file`, `line` | For a failed or skipped test, the first `name_test.go:N` location in its output, workspace-relative, when that file exists in the package directory |

The list keeps at most 1,000 entries and at most 1 MiB of encoded entries:
failed first, then skipped, then the tests that observe a declared check
through `spectest.Proves` or `spectest.ObserveMeasurement`, then the slowest
passed tests. Passed tests under 10 ms come last, in run order. In a batch, the
members share 8 MiB equally, since their entries travel in one result line.
`result.data.testCasesDropped` counts the entries left out, and
`result.data.testCasesDroppedDurationMs` sums their run time. The CLI turns each
entry into one `test:case` record of the session stream. With
`--test-json=false` the job reports no entries.

## Coverage Details

Coverage is measured using Go's native coverage tool. Before `go test`, the
job lists the packages the module owns with `go list ./...` and passes that
list as `-coverpkg` (`-cover -coverpkg=example.com/a,example.com/a/x,...`); `./...`
still selects the tests to run:

- **Profile format**: `pkg:file.go:start.column,end.column:statements:execCount`
- **Percentage**: weighted by statement count, not line count
- **Scope**: every package of the project's module, including those with no
  tests. A module nested under the project directory with its own `go.mod`,
  for example a generated `clients/go`, is a different project: its packages
  are not part of this project's coverage even when a test imports them, and
  `coverage.out` carries none of their blocks. A directory pattern would
  instrument them, because `go test` matches `-coverpkg` by directory prefix,
  which is why the list is explicit. In a batched run with the default
  `coverage-scope: batch`, the tests of the other batched projects also count;
  see [Coverage scope in a batch](#coverage-scope-in-a-batch)
- **Each block once**: `go test -coverpkg` writes every instrumented block once
  per test binary, so a module with 60 test packages gets a profile 60 times
  the size of its blocks. The job merges the repeats before it parses the
  profile, the way `go tool cover` merges them: ORed in `set` mode, added in
  `count` and `atomic` modes. `coverage.out` lists each block once, on the solo
  path and for each batch member, and the percentage and the HTML report do not
  change. A block listed once keeps its line as `go test` wrote it
- **HTML report**: generated by `go tool cover -html` when `--coverhtml` is set
- **Zero-coverage files**: emitted as warnings in the diagnostics output
- **Location**: `coverage.out` and `coverage.html` in the per-command output
  directory (`.putnami/out/{project}/~test/`), which the manifest declares as
  this task's only outputs — see [Declared Outputs](build.md#declared-outputs).
  Both are optional: a project with `coverage: false` (and no explicit
  `--coverprofile`/`--covermode`/`--coverhtml`) produces no profile at all.

### Coverage modes

| Mode | Description | Use case |
|------|-------------|----------|
| `set` | Whether each statement was executed (default) | Standard coverage reports |
| `count` | How many times each statement was executed | Hot-path identification |
| `atomic` | Thread-safe count (required with `-race`) | Concurrent test suites |

## Boundaries

- **Scope**: project-only — workspace-level runs are not supported
- **Test discovery**: Go's `*_test.go` convention; no additional configuration required
- **Coverage**: statement-level (not branch or decision coverage)
- **Benchmarks**: run in the same `go test` invocation as regular tests; use `--run ^$` to skip regular tests when benchmarking
