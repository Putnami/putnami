//go:build unix

package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// A hosted run starts a path extension's code only after custody ended, and
// the first start records repository code that names the extension, before
// the first spawn: the probe of a runtime toolchain its manifest declares,
// which runs the candidate and arguments the manifest chooses, and the
// preparation of its runtime. From then on every handoff of the run credential
// is refused: the job credential of a workspace-fetch, a cache provider's
// authenticate (StartProvider), and a credential provider's
// initialize.runCredential, whose start goes through the same
// runcredential.StartHolder.
func TestAHandoffAfterAPathExtensionRuntimeIsRefused(t *testing.T) {
	spectest.Proves(t, "cli/credential-custody", "hostile-process-finds-nothing", "no-credential-after-repository-code")
	fixtureproc.Prepare(t)

	// pathExtension is the path extension @acme/local of a new workspace,
	// whose runtime executable is missing.
	pathExtension := func(t *testing.T) (string, *extensionmodel.ExtensionDescription) {
		t.Helper()
		wsRoot := t.TempDir()
		rel := filepath.Join("tools", "local")
		ext := &extensionmodel.ExtensionDescription{
			Name: "@acme/local", Version: "1.0.0", Path: filepath.Join(wsRoot, rel), RelPath: rel, LocalSource: true,
			Runtime: &extensionmodel.RuntimeDefinition{Executable: "missing-runtime"},
		}
		if err := os.MkdirAll(ext.Path, 0o755); err != nil {
			t.Fatal(err)
		}
		if !extension.WorkspacePathExtension(wsRoot, ext) {
			t.Fatalf("%s is not a path extension of %s", ext.Path, wsRoot)
		}
		return wsRoot, ext
	}

	for _, c := range []struct {
		name, reason string
		// before runs before the run is hosted, and returns what start runs
		// once it is.
		before func(t *testing.T) (start func(t *testing.T))
	}{
		{
			name:   "toolchain probe",
			reason: "runtime toolchain probe of @acme/local",
			before: func(t *testing.T) func(t *testing.T) {
				bin, record := t.TempDir(), filepath.Join(t.TempDir(), "runs.jsonl")
				fixtureproc.Write(t, filepath.Join(bin, "compiler"), fixtureproc.Program{Record: record, Stdout: "1.2.3\n"})
				return func(t *testing.T) {
					wsRoot, ext := pathExtension(t)
					ext.Runtime.Toolchains = map[string]extensionproto.RuntimeToolchain{"compiler": runtimeToolchainFixture("compiler")}
					ext.Runtime.Prepare = &extensionproto.RuntimePrepare{Toolchains: []string{"compiler"}}
					writeRuntimeToolchainLock(t, wsRoot, "compiler", "1.2.3", "integrity-a")
					if err := toolchain.ResolveRuntimeToolchainsForPreparation(t.Context(), wsRoot, []*extensionmodel.ExtensionDescription{ext}, []string{"PATH=" + bin}, false); err != nil {
						t.Fatal(err)
					}
					if runs := fixtureproc.Runs(t, record); len(runs) != 1 {
						t.Fatalf("the toolchain probe ran %d times, want once", len(runs))
					}
				}
			},
		},
		{
			name:   "runtime preparation",
			reason: "extension runtime of @acme/local",
			before: func(t *testing.T) func(t *testing.T) {
				return func(t *testing.T) {
					wsRoot, ext := pathExtension(t)
					// The runtime is missing, so the preparation fails before any
					// spawn; the record comes first.
					if err := SynchronizeExtensionRuntimes(t.Context(), &workspacemodel.Workspace{Root: wsRoot}, []*extensionmodel.ExtensionDescription{ext}, nil); err == nil {
						t.Fatal("preparing a missing runtime succeeded")
					}
				}
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The fixture programs are written before hostedJobTest moves
			// TMPDIR into this test's own directory, which later tests no
			// longer see.
			remote, spawns := custodyProviderCache(t, "run-bearer", nativeProviderExtension(t))
			start := c.before(t)
			hostedJobTest(t)
			calls := installCountingJobReadCredential(t, testJobCredential(), nil)
			fetch := extensionproto.WorkspaceFetchCommand
			ws, job := jobCredentialFixture(t, fetch, fetch, nil)
			start(t)

			refused := func(what string, err error, holder string) {
				t.Helper()
				var refusal *runcredential.CustodyError
				if !errors.As(err, &refusal) || refusal.Holder != holder || refusal.Reason != c.reason {
					t.Errorf("%s = %v, want the refusal of %q after %q", what, err, holder, c.reason)
				}
			}

			result, err := RunJob(WithDependencyFetch(t.Context()), ws, job, nil, nil, nil, nil)
			refused("the job credential", err, "job "+job.Key())
			if result != nil || calls.Load() != 0 {
				t.Errorf("the fetch ran (%+v) or the provider was asked %d times, want neither", result, calls.Load())
			}

			refused("the cache provider's authenticate", remote.StartProvider(t.Context(), nil, nil), "the cache provider of "+fakeProviderExtensionName)
			if n := spawns.Load(); n != 0 {
				t.Errorf("the cache provider was started %d times, want never", n)
			}

			started := false
			err = runcredential.StartHolder("the credential provider of @acme/cloud", func() error { started = true; return nil })
			refused("the credential provider's initialize", err, "the credential provider of @acme/cloud")
			if started {
				t.Error("the credential provider started after the path extension's code")
			}
		})
	}
}

// An extension installed from the artifact store is registry code: on a
// hosted run, probing a runtime toolchain its manifest declares and starting
// its runtime record no repository code, so the run keeps custody and a
// credential holder still starts afterwards.
func TestAStoreExtensionToolchainProbeAndRuntimeKeepCustody(t *testing.T) {
	spectest.Proves(t, "cli/credential-custody", "hostile-process-finds-nothing", "no-credential-after-repository-code")
	fixtureproc.Prepare(t)
	// The fixture programs are written before hostedJobTest moves TMPDIR.
	ext := storeRuntimeProviderExtension(t)
	runtimeRecord := filepath.Join(t.TempDir(), "runtime.jsonl")
	fixtureproc.Write(t, filepath.Join(ext.Path, filepath.FromSlash(providerRuntimeExecutable)),
		fixtureproc.Program{Record: runtimeRecord, Stdout: runtimeInfoFor(t, ext)})
	bin, probeRecord := t.TempDir(), filepath.Join(t.TempDir(), "probe.jsonl")
	fixtureproc.Write(t, filepath.Join(bin, "compiler"), fixtureproc.Program{Record: probeRecord, Stdout: "1.2.3\n"})
	hostedJobTest(t)

	wsRoot := t.TempDir()
	if !extension.InArtifactStore(wsRoot, ext) {
		t.Fatalf("%s is not installed from the artifact store", ext.Path)
	}
	ext.Runtime.Toolchains = map[string]extensionproto.RuntimeToolchain{"compiler": runtimeToolchainFixture("compiler")}
	writeRuntimeToolchainLock(t, wsRoot, "compiler", "1.2.3", "integrity-a")
	// A command that requires the compiler makes the strict resolution probe
	// it; the extension's own jobs are restored afterwards.
	jobs := ext.Jobs
	ext.Jobs = map[string]*extensionmodel.JobDefinition{"probe": {Toolchains: []string{"compiler"}}}
	err := toolchain.ResolveRuntimeToolchainsForCommandsMode(t.Context(), wsRoot, []*extensionmodel.ExtensionDescription{ext}, map[string]bool{"probe": true}, []string{"PATH=" + bin}, toolchain.ResolveStrict)
	ext.Jobs = jobs
	if err != nil {
		t.Fatal(err)
	}
	if runs := fixtureproc.Runs(t, probeRecord); len(runs) != 1 {
		t.Fatalf("the toolchain probe ran %d times, want once", len(runs))
	}
	if err := SynchronizeExtensionRuntimes(t.Context(), &workspacemodel.Workspace{Root: wsRoot}, []*extensionmodel.ExtensionDescription{ext}, nil); err != nil {
		t.Fatalf("starting the store runtime: %v", err)
	}
	if runs := fixtureproc.Runs(t, runtimeRecord); len(runs) == 0 {
		t.Fatal("the store runtime never started")
	}

	if err := runcredential.RequireCustody("the cache provider of " + ext.Name); err != nil {
		t.Errorf("RequireCustody = %v after registry code only, want nil", err)
	}
	started := false
	if err := runcredential.StartHolder("the credential provider of "+ext.Name, func() error { started = true; return nil }); err != nil || !started {
		t.Errorf("StartHolder = %v (started %v) after registry code only, want the holder started", err, started)
	}
}
