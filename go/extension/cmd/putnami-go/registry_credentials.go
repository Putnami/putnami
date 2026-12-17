package main

import (
	"context"
	"os"

	"go.putnami.dev/go/extension/internal/toolchain"
	"go.putnami.dev/sdk/extension/cli"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/registrycred"
)

// moduleFetchingJobs names the jobs whose `go` commands can reach the module
// origin over the network: they resolve, download, or build against the
// workspace's own published modules.
//
// The dispatch table is the single choke point. Every `go` command this binary
// runs happens inside one of these handlers, and each handler builds its
// environment with toolchain.GoCommandEnv, so hooking here covers `go build`,
// `go mod tidy`, `go mod download`, `go test`, the linters' package loads, and
// the tool installs at once — without putting a subprocess call inside an
// environment builder that pure unit tests invoke thousands of times.
//
// config-extract fetches too: a config type of another module is read from
// the directory `go list` resolves, which downloads a module the cache lacks.
//
// The remaining jobs are excluded because they never fetch: config-merge reads
// files, the cache phases manage local state, and the infra and
// test-environment jobs are the SDK's own bodies.
var moduleFetchingJobs = map[string]bool{
	"config-extract": true,
	"build":          true,
	"build-generate": true,
	"build-describe": true,
	"test":           true,
	"test-identity":  true,
	"test-race":      true,
	"lint":           true,
	"serve":          true,
	"run":            true,
	"package":        true,
	"publish":        true,
	"workspace-sync": true,
}

// streamingJobs run a program that writes its own log lines, such as the server
// `serve` and `run` start. A 403 in those lines is the program's answer to its
// own client, not a module fetch, so the refusal check leaves them alone.
var streamingJobs = map[string]bool{"serve": true, "run": true}

// ensureGoRegistryCredential is a package var so tests exercise every outcome
// class without a `putnami` binary.
var ensureGoRegistryCredential = registrycred.EnsureNativeCredential

// withDeclaredRegistries wraps EVERY job so the project's effective
// `registries.go` entry — the module origin and the proxy chain — is in force
// before the job builds a single Go environment.
//
// The entry reaches an extension through the job context and only through it,
// because it is deliberately kept out of the resolved parameter bag the cache
// key hashes: pointing a workspace at a mirror must not evict a store that
// holds the same bytes. The dispatch table is therefore the one place that can
// hand it to the environment builder, and it wraps every job rather than the
// module-fetching subset: the entry is also what a project OVERRIDES, so a job
// that only reads the declaration (publish resolving its origin) needs it too.
func withDeclaredRegistries(job cli.JobFunc) cli.JobFunc {
	return func(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
		if ctx != nil {
			toolchain.UseContextRegistries(ctx.Params["registries"])
		}
		return job(ctx, emit, args)
	}
}

// withRegistryCredential wraps a job so the user's credential for the module
// origin is refreshed before the job runs any `go` command.
//
// The refresh is best effort by construction: it returns an outcome, never an
// error, and the job runs either way. A missing credential matters only when the
// origin refuses a module fetch, and most jobs fetch public modules only, so the
// warning is held (refreshModuleOriginCredential) and logged only when a message
// the job reports shows a 401 or 403 (registrycred.ReportRefusal).
func withRegistryCredential(name string, job cli.JobFunc) cli.JobFunc {
	if !moduleFetchingJobs[name] {
		return job
	}
	return func(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
		refreshModuleOriginCredential(ctx, emit)
		// The output of a failed `go` command reaches the job's log and
		// diagnostic events, wherever the job runs it. ReportRefusal forgets a
		// warning once it logs it, so the message it emits finds nothing held.
		if !streamingJobs[name] {
			emit.Observe(func(message string) { registrycred.ReportRefusal(message, emit.Log) })
			defer emit.Observe(nil)
		}
		status, data, err := job(ctx, emit, args)
		// A job can also return the go command's output in its error, which
		// the SDK emits only after this wrapper returned and stopped
		// observing: config-extract and build-generate return an extraction
		// failure that way. Read it here too.
		if err != nil && !streamingJobs[name] {
			registrycred.ReportRefusal(err.Error(), emit.Log)
		}
		return status, data, err
	}
}

// refreshModuleOriginCredential asks @putnami/cloud to write the user's .netrc
// entry for the declared Go module origin.
//
// Nothing wrote a credential for private Go modules before: the extension
// pointed NETRC at ~/.putnami/.netrc, a path no code has ever created, so a
// `go` command fetching from the origin presented nothing. GoCommandEnv now
// leaves NETRC alone, `go` reads the standard ~/.netrc, and the cloud writes
// the `machine <host>` entry there.
//
// Each task that runs one of moduleFetchingJobs declares the origin in its
// manifest (nativeRegistryCredential), so in a run the engine has written the
// entry once for the run before it started the job, and the refresh starts no
// CLI while that answer holds.
//
// A caller that pinned NETRC is refreshed too: the cloud writes the entry into
// the file NETRC names, the one `go` reads, so skipping the refresh would leave
// that file's entry to expire.
//
// On a hosted run the engine sets the offline signal
// (registrycred.OfflineDependencies) in every job, and the refresh is skipped:
// no go command of a job downloads a module there, so no credential is needed,
// and no job may write one where a repository-controlled process could read
// it. Only workspace-fetch reads a credential on such a run, from the
// descriptor the engine hands it.
func refreshModuleOriginCredential(ctx *pctx.Context, emit *jsonl.Emitter) {
	if registrycred.OfflineDependencies() {
		return
	}
	// The host is registries.go.origin, the entry GoCommandEnv routes with, so
	// it is the host the built environment resolves to. The job context
	// supplies the workspace root when the environment does not.
	host := toolchain.RegistryCredentialHost(os.Environ(), ctx.WorkspaceRoot)
	if host == "" {
		return
	}
	outcome := refreshHostCredential(context.Background(), ctx.WorkspaceRoot, host)
	if outcome.Message == "" {
		return
	}
	if outcome.Level == "warn" {
		registrycred.HoldWarning(host, outcome.Message)
		return
	}
	emit.Log(outcome.Level, outcome.Message)
}

// refreshHostCredential asks @putnami/cloud to write the user's .netrc entry
// for host: the declared module origin of a build job, or the origin
// project-setup reads a framework module from. The jobs that call it skip it
// on a hosted run.
func refreshHostCredential(ctx context.Context, workspaceRoot, host string) registrycred.Outcome {
	return ensureGoRegistryCredential(ctx, workspaceRoot, host)
}
