# A batched artifact task keys each project alone

## Context

A cold `build,test --all` of a 140-project Go workspace starts one
`go build` per project. Each `go` process probes its tools (`compile`,
`asm`, `link` with `-V=full`) before it compiles, and parallel `go`
processes on an empty build cache compile the same standard-library
package again. The trace of the scale bench counts 140 `go build`
processes, 672 tool probes and about 400 duplicate standard-library
compiles. Only fewer `go` processes remove both.

The engine already runs a batchable task as one subprocess for a group of
ready jobs: Go tests, lint, and the TypeScript build steps, which write
declared outputs. Each member of a batch gets its own result, its own
output directory and its own cache entry.

## Decision

**Grouping decides only which ready jobs share a subprocess.** A member's
cache key is computed from that member alone, as for a job that runs
alone. A member's result and outputs must be the ones its solo run gives,
whatever its batch neighbors are.

**A Go batch waits for its first-wave peers.** Two concurrent `go`
processes on an empty build cache compile the same packages: Go does not
share an action between processes that run it at once. So the Go compile
and test policies set `waitsForPeers`. A ready job waits while a peer of
its batch family, with no peer among its prerequisites, is not ready yet
and other work is in flight. A member that hits the cache ends before the
command of the members that miss. The wait changes when a member runs,
never its key or its result.

**A job whose key embeds a version runs alone.** A batch is one
subprocess with one job context, which carries the leader's version only.
A task that declares `cache.versionAware`, or reads a `version-var`
parameter that is set, stamps its own version into its output. The engine
never batches such a job. A task the cache serves without a version in
its key reads the tree version `0.0.0`, the same for every member.

**`build~compile` of `@putnami/go` is batchable**, with tool `go-build`
and the cap parameter `batch-max-projects`, as `test` is. The runtime
splits the members into groups that one `go build` can serve:

| A group shares | Because |
|---|---|
| The governing `go.work`, or the module root without one | One `go` process has one main module set |
| The Go environment of the build | `GOOS`, `CGO_ENABLED` and the other settings change the compiled files |
| The binary name of each app target in it | `go build -o <dir>/` names a binary by its package, and two packages of one name overwrite each other with exit 0 |

- **Library members** compile-check in one `go build` of their own,
  without `-o`, with the directory pattern `./<project>/...` of each member
  from the `go.work` directory. That pattern stops at a nested module, as
  the solo `./...` does. With `-o`, a library's main package would write a
  binary that can take an application's name.
- **App targets** link in one `go build -o <tmp>/`, then each binary
  moves to its member's own output directory. The members share one
  `-ldflags`: the batch key folds it, and no member stamps its own
  version.
- **A failed group runs each of its members alone**, with the solo path.
  A member's diagnostics and outputs then never depend on a neighbor.
- **A member outside the common shape runs alone**: an explicit
  `platforms` or `target`, an `entrypoint`, an `output_path`, an
  `install`, or a target with build tags of its own.

**`test~test-identity` of `@putnami/go` is batchable**, with tool
`go-test-identity`, the same cap parameter and the same wait for its
first-wave peers. A group shares the governing `go.work` and the Go
environment of the test run. Per group, one `go env`, one `go list -m` and
one `go list -trimpath -pgo=off -export -deps` run in the `go.work`
directory.

- **Each member's manifest is cut from the group's answers**: the modules
  its `go.mod` requires, and the packages its own patterns match with every
  package they import. It is byte for byte the solo manifest: a Go
  workspace selects one version of each module, and a content ID names a
  package's compiled output whatever else the listing names. `-pgo=off`
  keeps a main package's `default.pgo` from giving its dependencies profiled
  copies, which another project's test binaries never link.
- **A member outside a `go.work`, a group of one, and every member of a
  group whose shared listing fails list alone**, with the solo path.

## Consequences

- A cold run starts at most two `go build` per group, one for its libraries
  and one per binary name round, not one per project. The cold floor test
  bounds it at one per project; the manifest test holds that
  `build-compile` batches.
- A neighbor can make a group fail. The cost is one solo run per member
  of that group, never a wrong result.
- A project with `version-var` set builds alone, as before.
- A cold run starts three go processes per Go workspace for the test
  identities, not three per project, and each shared dependency package
  compiles once for them.

## Checks

- `TestAColdGoRunStartsTheFloorOfGoProcesses` bounds the `go build`
  processes of a cold run; `TestGoBuildCompileBatchesWithTheGoBuildTool`
  holds the batch policy.
- `TestGoTestIdentityBatchesWithTheGoTestIdentityTool` holds the test
  identity's batch policy. `TestABatchedIdentityWritesEachMembersSoloManifest`
  and `TestABatchedIdentityHoldsAtTheWorkspaceRootAndUnderAProfile` hold
  that each batched manifest equals the solo one;
  `TestAFailedSharedListingRunsEachMemberAlone` holds the fallback.
- The scheduler tests hold that a job whose key embeds a version does not
  batch.
- The Go build tests hold that a failed group runs each member alone, and
  that a group's binaries reach their own member, never a library's main.

## What reopens it

A Go release whose `go build` serves several main modules in one process,
or a cost a batch adds that one solo compile per project does not have,
reopens the grouping. The per-member key and the version rule stay.
