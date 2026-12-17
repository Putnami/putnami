# Caching & Dependencies

Go jobs are cache-aware and keep Go module metadata aligned with workspace dependencies.

## Cache inputs

| Job | Selected file inputs |
|-----|--------|
| `build` | `**/*.go`, `!**/*_test.go`, `go-embed:build` (source links, referents, and embedded assets), `go.mod`, `go.sum`, `go.work`, `go.work.sum` |
| `test` | `**/*.go`, `go-embed:test` (including test-source links, referents, and embedded assets), `**/testdata/**`, `go.mod`, `go.sum`, `go.work`, `go.work.sum` |
| `lint` | `**/*.go`, `go-embed:test` (source links, referents, and embedded assets), `go.mod`, `go.work`, `go.work.sum`; `golangci-lint` also reads every `.golangci.yml` and `.golangci.yaml` of the workspace, and `staticcheck` every `staticcheck.conf` |
| `serve` | depends on build, never cached |

The Go embed selectors read actual `//go:embed` directives in potentially
buildable sources. An asset-only edit changes the job key even when no `.go`
file changes. A missing or unsafe embedded input fails before an old cached
result can be restored. Tasks also declare other configuration, parameters,
and runtime inputs; the table focuses on Go sources, modules, and lint config.

The Go settings are inputs too: `options["@putnami/go"].environment` (such as
`GOFLAGS` or `CGO_CFLAGS`) keys the tasks that run a Go tool, and
`registries.go` (`origin`, `proxy`, `private`, `sumdb`) keys the tidy, which
resolves modules through it. The other tasks download through the same
routing, and `go.sum` verifies what they download, so a registry change
re-keys none of them. The shell's Go settings never reach a cached task; see
[Settings the Go tools read](../../../extension/doc/build.md#settings-the-go-tools-read).

Files under a `testdata` directory, at any depth, key the `test` job. A test
reads them at run time, so a fixture edit re-runs the tests. A project does not
declare them in `filePatterns`. The cache skips a `node_modules`, `.git`,
`.putnami`, `out`, `dist` or `vendor` directory, inside `testdata` too, so keep
fixtures out of directories with those names.

A test that reads any other file keys it only when the project declares it in
`options.test.filePatterns` of its `putnami.json`: a corpus beside the
package, such as `conformance/manifest.json`, or a fixture of another project.
Without the declaration, an edit of that file replays the cached verdict.

```json
{
  "options": {
    "test": { "filePatterns": ["conformance/**", "../../protocols/shared/fixtures/**"] }
  }
}
```

## Go build cache

The task cache above decides whether a job RUNS. Inside a job that does run, the
`go` command keeps its own cache of compiled packages, and that one is machine
local: `<cache root>/build` by default.

When the run is served by a cache provider, the extension points Go's
`GOCACHEPROG` at `putnami-go gocacheprog`, a helper that answers from
`<cache root>/prog` first and asks the provider's object cache on a miss. A
machine that starts cold is then served the packages another machine already
compiled, instead of rebuilding the standard library and every dependency from
zero. Uploads happen behind the compiler, a missing or slow provider costs the
build nothing, and `--remote-build-cache=false` turns the whole thing off for a
run.

See the extension's [remote build cache](../../../extension/doc/build.md#remote-build-cache)
for the trust rules and for what is shared between machines.

## Dependency sync

Build can refresh dependencies unless `--skip-deps` is set. That keeps:

- `go.mod`
- `go.sum`
- workspace dependency metadata

aligned with the Putnami project graph.

## Final branch check

Use the workspace-level impacted command before merging:

```bash
putnami lint,test,build --impacted
```
