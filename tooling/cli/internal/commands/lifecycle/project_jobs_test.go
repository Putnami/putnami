package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/fixtureproc"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchainpins"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// noProjectJob is the job runner of a workspace whose extensions declare no
// project job: no extension provides the job it is asked for.
func noProjectJob(context.Context, WorkspaceJobRequest) (WorkspaceJobResult, error) {
	return WorkspaceJobResult{Outcome: WorkspaceJobMissing}, nil
}

// jobRecorder is a job runner that records every request and answers each
// with outcome.
type jobRecorder struct {
	outcome  WorkspaceJobOutcome
	mu       sync.Mutex
	requests []WorkspaceJobRequest
}

func (r *jobRecorder) run(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req)
	return WorkspaceJobResult{Outcome: r.outcome}, nil
}

// asked returns the requests recorded so far.
func (r *jobRecorder) asked() []WorkspaceJobRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]WorkspaceJobRequest(nil), r.requests...)
}

// paramsJSON is the JSON document of a job request's params, the bytes the job
// context hands the extension.
func paramsJSON(t *testing.T, req WorkspaceJobRequest) string {
	t.Helper()
	data, err := json.Marshal(req.Params)
	if err != nil {
		t.Fatalf("encode the params of %s: %v", req.Job, err)
	}
	return string(data)
}

// starterWorkspace writes a workspace with an empty lock and the template
// starter of the extension @acme/app in its acme domain.
func starterWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	// The template's extension is a local entry of the workspace, so a create
	// installs nothing.
	writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), `{"name":"starter-ws","extensions":["/acme"]}`)
	writeRawFile(t, filepath.Join(root, "acme", "putnami.extension.json"), `{"name":"@acme/app","version":"0.1.0","cliContract":4}`)
	if err := lockfile.WriteLockFile(root, lockfile.NewLockFile()); err != nil {
		t.Fatal(err)
	}
	template := filepath.Join(root, "acme", "templates", "starter")
	writeRawFile(t, filepath.Join(template, "putnami.template.json"),
		`{"name":"starter","description":"Starter","extension":"@acme/app","version":"0.1.0"}`)
	writeRawFile(t, filepath.Join(template, "putnami.json.template"), `{"name":"<%= projectName %>"}`)
	workspace.InvalidateLoadCache(root)
	t.Cleanup(func() { workspace.InvalidateLoadCache(root) })
	return root
}

// recordExtensionInstalls swaps the extension install for one that records
// its arguments and installs nothing, so a create from a template whose
// extension the workspace lacks needs no registry. It answers the recorded
// arguments.
func recordExtensionInstalls(t *testing.T) *[]string {
	t.Helper()
	var installed []string
	orig := installExtension
	installExtension = func(_ context.Context, _ string, _ *wsproto.Config, args []string, _ string) error {
		installed = append(installed, args...)
		return nil
	}
	t.Cleanup(func() { installExtension = orig })
	return &installed
}

// projectIDAt is the ID of the project the workspace at root lists at path.
func projectIDAt(t *testing.T, root, path string) string {
	t.Helper()
	workspace.InvalidateLoadCache(root)
	ws, err := workspace.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	project := projectAtPath(ws, path)
	if project == nil {
		t.Fatalf("the workspace lists no project at %s", path)
	}
	return project.ID
}

// Create renders the template, then runs the project-setup job for the new
// project only, with the project's path and, for the create of an init that
// chose a channel, that channel.
func TestCreateRunsProjectSetupWithThePathAndTheChannel(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"create-runs-project-setup-with-the-path-and-the-channel")
	spectest.Proves(t, "cli/init-channel", "every-resolution-reads-the-channel", "project-setup-receives-the-channel")

	for _, channel := range []string{"", candidateChannel} {
		t.Run("channel "+channel, func(t *testing.T) {
			t.Parallel()
			root := starterWorkspace(t)
			recorder := &jobRecorder{outcome: WorkspaceJobOK}
			var out bytes.Buffer
			env := LifecycleEnv{Out: &out, RunJob: recorder.run, channel: channel}
			if err := createInitProjectFiles(context.Background(), root, wsproto.Load(root),
				[]string{"api", "--template", "starter"}, env); err != nil {
				t.Fatalf("create: %v\n%s", err, out.String())
			}
			asked := recorder.asked()
			if len(asked) != 1 {
				t.Fatalf("create ran %d jobs, want the project-setup job once: %+v", len(asked), asked)
			}
			want := `{"path":"api"}`
			if channel != "" {
				want = `{"path":"api","` + initChannelJobOption + `":"` + channel + `"}`
			}
			req := asked[0]
			if got := paramsJSON(t, req); req.Job != toolchain.ProjectSetupCommand || req.Projects != projectIDAt(t, root, "api") || got != want {
				t.Fatalf("create ran %s for %q with %s, want %s for the new project with %s",
					req.Job, req.Projects, got, toolchain.ProjectSetupCommand, want)
			}
		})
	}
}

// syncWorkspace writes a workspace with an empty lock whose path extension
// @fixture/ts declares the workspace sync task, and its template library.
func syncWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), `{"name":"sync-ws","includes":["ts-extension"]}`)
	if err := lockfile.WriteLockFile(root, lockfile.NewLockFile()); err != nil {
		t.Fatal(err)
	}
	writeRawFile(t, filepath.Join(root, "package.json"), `{"name":"sync-ws","workspaces":[]}`)
	writeRawFile(t, filepath.Join(root, "ts-extension", "putnami.json"), `{"name":"@fixture/ts"}`)
	writeRawFile(t, filepath.Join(root, "ts-extension", "putnami.extension.json"), adapterExtensionManifest)
	template := filepath.Join(root, "fixture", "templates", "library")
	writeRawFile(t, filepath.Join(template, "putnami.template.json"),
		`{"name":"library","description":"Library","extension":"@fixture/ts","version":"0.1.0"}`)
	writeRawFile(t, filepath.Join(template, "putnami.json.template"), `{"name":"<%= projectName %>"}`)
	writeRawFile(t, filepath.Join(template, "package.json.template"), `{"name":"<%= projectName %>","version":"0.0.1"}`)
	workspace.InvalidateLoadCache(root)
	t.Cleanup(func() { workspace.InvalidateLoadCache(root) })
	return root
}

// Create runs the workspace sync task of the template's extension after the
// project-setup job, which pins the toolchains the sync runs on, so the new
// project is a member where its package manager reads the members before the
// command returns, and a deps add that follows resolves its package in the
// workspace. A failed sync keeps the created project and names the install.
// It is not parallel: it captures os.Stderr, where the warning goes.
func TestCreateRunsTheWorkspaceSyncTaskAfterTheSetup(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"create-runs-the-workspace-sync-task-after-the-setup")
	root := syncWorkspace(t)

	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	var out bytes.Buffer
	if err := ProjectsCreate(context.Background(), root, wsproto.Load(root),
		[]string{"domain", "--template", "library", "--path", "libs/domain"}, LifecycleEnv{Out: &out, RunJob: recorder.run}); err != nil {
		t.Fatalf("create: %v\n%s", err, out.String())
	}
	var jobs []string
	for _, req := range recorder.asked() {
		jobs = append(jobs, req.Job)
	}
	if !slices.Equal(jobs, []string{toolchain.ProjectSetupCommand, "workspace-sync"}) {
		t.Fatalf("create ran %v, want the project setup, then the workspace sync", jobs)
	}

	// A failed sync keeps the created project and names the install.
	failing := &jobRecorder{outcome: WorkspaceJobFailed}
	var createErr error
	warning := captureStderr(t, func() {
		createErr = createInitProjectFiles(context.Background(), root, wsproto.Load(root),
			[]string{"core", "--template", "library", "--path", "libs/core"}, LifecycleEnv{Out: &out, RunJob: failingSyncOnly(failing)})
	})
	if createErr != nil {
		t.Fatalf("create with a failed sync = %v, want the project kept", createErr)
	}
	if !strings.Contains(warning, "run putnami install") {
		t.Fatalf("create with a failed sync warned %q on stderr, want the install named", warning)
	}
}

// failingSyncOnly answers the project-setup job OK and records every job
// with r, whose outcome answers the others.
func failingSyncOnly(r *jobRecorder) WorkspaceJobRunner {
	return func(ctx context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
		result, err := r.run(ctx, req)
		if req.Job == toolchain.ProjectSetupCommand {
			return WorkspaceJobResult{Outcome: WorkspaceJobOK}, nil
		}
		return result, err
	}
}

// A failed project-setup keeps the rendered project, runs the job once, and
// names the create to run again with --force.
func TestCreateKeepsTheProjectWhenTheSetupFails(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"a-failed-setup-keeps-the-project-and-names-the-create-to-run-again")
	root := starterWorkspace(t)
	recorder := &jobRecorder{outcome: WorkspaceJobFailed}
	var out bytes.Buffer
	err := ProjectsCreate(context.Background(), root, wsproto.Load(root),
		[]string{"api", "--template", "starter"}, LifecycleEnv{Out: &out, RunJob: recorder.run})
	if err == nil || !strings.Contains(err.Error(), "set up project api") {
		t.Fatalf("create = %v, want the failed setup of api", err)
	}
	if next := protocolcli.SuggestedNext(err); !strings.Contains(next, "projects create api") || !strings.Contains(next, "--force") {
		t.Fatalf("suggested next = %q, want the create of api with --force", next)
	}
	if got := len(recorder.asked()); got != 1 {
		t.Fatalf("create ran %d jobs, want project-setup once", got)
	}
	if _, statErr := os.Stat(filepath.Join(root, "api", "putnami.json")); statErr != nil {
		t.Fatalf("the failed setup removed the rendered project: %v", statErr)
	}
}

// A create whose template's extensions declare no project-setup needs none.
func TestCreateWithoutAProjectSetupJobSucceeds(t *testing.T) {
	t.Parallel()
	root := starterWorkspace(t)
	if err := createInitProjectFiles(context.Background(), root, wsproto.Load(root),
		[]string{"api", "--template", "starter"}, LifecycleEnv{Out: &bytes.Buffer{}, RunJob: noProjectJob}); err != nil {
		t.Fatalf("create: %v", err)
	}
}

// setupToolchainRelease is the release of the toolchain acme that
// setupToolchainWorkspace pins.
const setupToolchainRelease = "1.2.3"

// setupToolchainWorkspace writes a workspace whose path extension @acme/app
// declares project-setup and a runtime that runs each task with the toolchain
// compiler, locked as acme and found at tools/acme in the workspace, and the
// project api that lists @acme/app. When pinned, the lock pins acme and
// tools/acme runs that release; otherwise the lock pins nothing and the
// workspace holds no tool.
func setupToolchainWorkspace(t *testing.T, pinned bool) string {
	t.Helper()
	root := t.TempDir()
	writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), `{"name":"setup-ws","includes":["ext","api"]}`)
	writeRawFile(t, filepath.Join(root, "ext", "putnami.json"), `{"name":"@acme/app"}`)
	writeRawFile(t, filepath.Join(root, "ext", "putnami.extension.json"), `{
  "name": "@acme/app",
  "version": "0.1.0",
  "cliContract": 4,
  "runtime": {
    "executable": "bin/runtime",
    "toolchains": {
      "compiler": {
        "lock": "acme",
        "candidates": [{"from": "environment", "environment": "PUTNAMI_WORKSPACE_ROOT", "path": "tools/acme"}],
        "probe": {"args": ["--version"], "expect": "{version}"}
      }
    },
    "runToolchains": ["compiler"]
  },
  "commands": {
    "project-setup": {
      "description": "Set a created project up.",
      "visibility": "internal",
      "run": [{ "id": "project-setup", "task": "project-setup-exec" }]
    }
  },
  "tasks": { "project-setup-exec": { "kind": "command", "command": "{extensionRuntime}", "cache": false } }
}`)
	writeRawFile(t, filepath.Join(root, "api", "putnami.json"), `{"name":"api","extensions":["@acme/app"]}`)
	// pinSetupToolchain writes a toolchain pin without archives, which lock
	// format version 4 records.
	lock := lockfile.NewLockFile()
	lock.Version = lockfile.FormatVersionV4
	if pinned {
		pinSetupToolchain(lock, "acme")
		fixtureproc.Write(t, filepath.Join(root, "tools", "acme"), fixtureproc.Program{Stdout: setupToolchainRelease + "\n"})
	}
	if err := lockfile.WriteLockFile(root, lock); err != nil {
		t.Fatal(err)
	}
	workspace.InvalidateLoadCache(root)
	t.Cleanup(func() { workspace.InvalidateLoadCache(root) })
	return root
}

// pinSetupToolchain pins name in lock at setupToolchainRelease, with an
// integrity for this host.
func pinSetupToolchain(lock *lockfile.LockFile, name string) {
	lock.SetToolchain(name, lockfile.LockEntry{
		Version:     setupToolchainRelease,
		Integrities: map[string]string{lockfile.PlatformKey(runtime.GOOS, runtime.GOARCH): "integrity-a"},
	})
}

// toolchainPinning is the toolchain pins phase of a create whose setup
// toolchain does not resolve: it pins the toolchain named lock, as an
// extension answers one from the file the prepare stage wrote, or nothing when
// lock is empty, and counts its runs. A run asked as an implicit install fails
// the test: create is explicit.
type toolchainPinning struct {
	t    *testing.T
	lock string
	runs atomic.Int32
}

func (p *toolchainPinning) pin(_ context.Context, root string, opts toolchainpins.Options) (toolchainpins.Result, error) {
	p.runs.Add(1)
	if opts.Implicit {
		p.t.Errorf("create ran the toolchain pins phase as an implicit install")
	}
	if p.lock == "" {
		return toolchainpins.Result{}, nil
	}
	lock, err := lockfile.ReadLockFile(root)
	if err != nil {
		return toolchainpins.Result{}, err
	}
	pinSetupToolchain(lock, p.lock)
	if err := lockfile.WriteLockFile(root, lock); err != nil {
		return toolchainpins.Result{}, err
	}
	return toolchainpins.Result{Toolchains: lock.Toolchains, Added: []string{p.lock}, Written: true}, nil
}

// jobsAsked names each job request the recorder received with its params.
func jobsAsked(t *testing.T, recorder *jobRecorder) []string {
	t.Helper()
	var asked []string
	for _, req := range recorder.asked() {
		asked = append(asked, req.Job+" "+paramsJSON(t, req))
	}
	return asked
}

// When every toolchain project-setup requires resolves as it does for the
// job, create runs the job once, with no stage, and pins and installs nothing.
func TestCreateRunsTheSetupOnceWhenItsToolchainsResolve(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"create-runs-the-setup-once-when-its-toolchains-resolve")
	root := setupToolchainWorkspace(t, true)
	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	pinning := &toolchainPinning{t: t, lock: "acme"}
	var out bytes.Buffer
	installErr, err := setUpProject(context.Background(), root, "api",
		LifecycleEnv{Out: &out, RunJob: recorder.run, pinToolchains: pinning.pin})
	if err != nil || installErr != nil {
		t.Fatalf("setup = %v, install %v\n%s", err, installErr, out.String())
	}
	if got, want := jobsAsked(t, recorder), []string{`project-setup {"path":"api"}`}; !slices.Equal(got, want) {
		t.Fatalf("jobs = %v, want %v", got, want)
	}
	if runs := pinning.runs.Load(); runs != 0 {
		t.Fatalf("the toolchain pins phase ran %d times, want none", runs)
	}
}

// When a toolchain project-setup requires does not resolve, create runs the
// job's prepare stage, then the toolchain pins phase, then the job once. Only
// after the job, which rewrites the template's placeholder requirements, does
// it run the workspace installers, and only when that phase pinned a toolchain
// the extension's runtime locks.
func TestCreatePreparesPinsAndInstallsOnlyAToolchainTheExtensionLocks(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"create-prepares-pins-and-installs-only-a-toolchain-the-extension-locks")
	const (
		prepare = `project-setup {"path":"api","stage":"prepare"}`
		install = "workspace-install null"
		setup   = `project-setup {"path":"api"}`
	)
	cases := []struct {
		name, pins string
		want       []string
	}{
		{"a pin of the toolchain the extension locks", "acme", []string{prepare, setup, install}},
		{"a pin of a toolchain the extension does not lock", "other", []string{prepare, setup}},
		{"no pin", "", []string{prepare, setup}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := setupToolchainWorkspace(t, false)
			recorder := &jobRecorder{outcome: WorkspaceJobOK}
			pinning := &toolchainPinning{t: t, lock: tc.pins}
			var out bytes.Buffer
			installErr, err := setUpProject(context.Background(), root, "api",
				LifecycleEnv{Out: &out, RunJob: recorder.run, pinToolchains: pinning.pin})
			if err != nil || installErr != nil {
				t.Fatalf("setup = %v, install %v\n%s", err, installErr, out.String())
			}
			if got := jobsAsked(t, recorder); !slices.Equal(got, tc.want) {
				t.Fatalf("jobs = %v, want %v", got, tc.want)
			}
			if runs := pinning.runs.Load(); runs != 1 {
				t.Fatalf("the toolchain pins phase ran %d times, want once", runs)
			}
		})
	}
}

// A template's extension that declares no project-setup job pins nothing in its
// setup, so create pins what a job of that extension lacks before it runs the
// member sync, and installs once it pinned one.
func TestCreatePinsTheMissingToolchainsBeforeTheMemberSync(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/init-channel", "projects-create-ends-ready-to-build",
		"create-pins-the-missing-toolchains-before-the-member-sync")
	// The sync task runs in the extension's runtime, on a toolchain no lock pins.
	runtimeManifest := strings.NewReplacer(`"cliContract": 4,`, `"cliContract": 4,
  "runtime": {
    "executable": "bin/runtime",
    "toolchains": {"compiler": {
      "lock": "acme",
      "candidates": [{"from": "environment", "environment": "PUTNAMI_WORKSPACE_ROOT", "path": "tools/acme"}],
      "probe": {"args": ["--version"], "expect": "{version}"}
    }},
    "runToolchains": ["compiler"]
  },`, `"command": "echo"`, `"command": "{extensionRuntime}"`).Replace(adapterExtensionManifest)
	// Only the tests run on it: the member sync would pass without the pin, and
	// the project's first test run would fail.
	testOnlyManifest := strings.NewReplacer(`"command": "{extensionRuntime}"`, `"command": "echo"`,
		`,
    "runToolchains": ["compiler"]`, ``,
		`"commands": {`, `"commands": {
    "test": {"description": "Test.", "run": [{"id": "test", "task": "test-run"}]},`,
		`"tasks": {`, `"tasks": {
    "test-run": {"kind": "command", "command": "echo", "toolchains": ["compiler"], "cache": false},`).Replace(runtimeManifest)
	for _, tc := range []struct {
		name     string
		manifest string
		want     []string
	}{
		{"a missing pin of a task the sync does not run", testOnlyManifest, []string{"project-setup", "workspace-install", "workspace-sync"}},
		{"a missing pin", runtimeManifest, []string{"project-setup", "workspace-install", "workspace-sync"}},
		{"nothing missing", adapterExtensionManifest, []string{"project-setup", "workspace-sync"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := syncWorkspace(t)
			writeRawFile(t, filepath.Join(root, "ts-extension", "putnami.extension.json"), tc.manifest)
			workspace.InvalidateLoadCache(root)
			recorder := &jobRecorder{outcome: WorkspaceJobOK}
			pinned := 0
			var out bytes.Buffer
			pin := func(context.Context, string, toolchainpins.Options) (toolchainpins.Result, error) {
				pinned++
				return toolchainpins.Result{Added: []string{"acme"}}, nil
			}
			if err := createInitProjectFiles(context.Background(), root, wsproto.Load(root),
				[]string{"domain", "--template", "library", "--path", "libs/domain"},
				LifecycleEnv{Out: &out, RunJob: recorder.run, pinToolchains: pin}); err != nil {
				t.Fatalf("create: %v\n%s", err, out.String())
			}
			var jobs []string
			for _, req := range recorder.asked() {
				jobs = append(jobs, req.Job)
				// The sync runs the task of the template's extension alone.
				if req.Job == "workspace-sync" && (len(req.Providers) != 1 || req.Providers[0].Name != "@fixture/ts") {
					t.Errorf("the member sync plans %v, want the template's extension alone", req.Providers)
				}
			}
			if !slices.Equal(jobs, tc.want) || pinned != len(tc.want)-2 {
				t.Fatalf("jobs = %v after %d pins phases, want %v", jobs, pinned, tc.want)
			}
		})
	}
}

// editorWorkspace writes a workspace whose path extension @acme/go declares
// the deps-edit job, with the project api that lists it and the project web
// that lists no extension.
func editorWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), `{"name":"edit-ws","includes":["ext","api","web"]}`)
	writeRawFile(t, filepath.Join(root, "ext", "putnami.json"), `{"name":"@acme/go"}`)
	writeRawFile(t, filepath.Join(root, "ext", "putnami.extension.json"), `{
  "name": "@acme/go",
  "version": "0.1.0",
  "cliContract": 4,
  "commands": {
    "deps-edit": {
      "description": "Edit a project's requirements.",
      "visibility": "internal",
      "run": [{ "id": "deps-edit", "task": "deps-edit-exec" }]
    }
  },
  "tasks": { "deps-edit-exec": { "kind": "command", "command": "echo", "cache": false } }
}`)
	writeRawFile(t, filepath.Join(root, "api", "putnami.json"), `{"name":"api","extensions":["@acme/go"]}`)
	writeRawFile(t, filepath.Join(root, "web", "putnami.json"), `{"name":"web"}`)
	workspace.InvalidateLoadCache(root)
	t.Cleanup(func() { workspace.InvalidateLoadCache(root) })
	return root
}

// deps add and deps remove run the deps-edit job of the project's extension
// for that project only, with the action and one edit that names the project,
// its path and the modules. A failed job fails the command.
func TestDepsAddAndRemoveRunTheDepsEditJobOfTheProject(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"deps-add-and-remove-run-the-deps-edit-job-of-the-project")
	root := editorWorkspace(t)
	apiID := projectIDAt(t, root, "api")
	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	env := LifecycleEnv{Out: &bytes.Buffer{}, RunJob: recorder.run}
	if err := DepsAdd(context.Background(), root, []string{"example.com/x@v1.2.3"}, "", false, false, env); err != nil {
		t.Fatalf("deps add: %v", err)
	}
	if err := DepsRemove(context.Background(), root, []string{"example.com/y"}, "api", false, env); err != nil {
		t.Fatalf("deps remove: %v", err)
	}
	asked := recorder.asked()
	if len(asked) != 2 {
		t.Fatalf("deps ran %d jobs, want one per command: %+v", len(asked), asked)
	}
	for i, want := range []struct {
		action, module string
	}{{"add", "example.com/x@v1.2.3"}, {"remove", "example.com/y"}} {
		params := `{"action":"` + want.action + `","edits":[{"modules":["` + want.module + `"],"path":"api","project":"api"}]}`
		if req := asked[i]; req.Job != depsEditJob || req.Projects != apiID || paramsJSON(t, req) != params {
			t.Errorf("deps %s ran %s for %q with %s, want %s for %s with %s",
				want.action, req.Job, req.Projects, paramsJSON(t, req), depsEditJob, apiID, params)
		}
	}

	failing := LifecycleEnv{Out: &bytes.Buffer{}, RunJob: (&jobRecorder{outcome: WorkspaceJobFailed}).run}
	if err := DepsAdd(context.Background(), root, []string{"example.com/x"}, "api", false, false, failing); err == nil ||
		!strings.Contains(err.Error(), "the deps-edit job of @acme/go failed") {
		t.Fatalf("deps add with a failed job = %v, want the failure of the @acme/go job", err)
	}
	if err := DepsAdd(context.Background(), root, []string{"example.com/x"}, "web", false, false, env); err == nil ||
		!strings.Contains(err.Error(), "cannot edit web") {
		t.Fatalf("deps add for web = %v, want web refused", err)
	}
}

// Under --dry-run, deps add and deps remove hand the deps-edit job the param
// dry-run, true, beside the action and the edit, so the job writes no file.
func TestDepsAddAndRemoveForwardDryRunToTheDepsEditJob(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"deps-add-and-remove-forward-dry-run-to-the-deps-edit-job")
	root := editorWorkspace(t)
	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	env := LifecycleEnv{Out: &bytes.Buffer{}, RunJob: recorder.run}
	if err := DepsAdd(context.Background(), root, []string{"example.com/x@v1.2.3"}, "api", true, false, env); err != nil {
		t.Fatalf("deps add --dry-run: %v", err)
	}
	if err := DepsRemove(context.Background(), root, []string{"example.com/y"}, "api", true, env); err != nil {
		t.Fatalf("deps remove --dry-run: %v", err)
	}
	asked := recorder.asked()
	if len(asked) != 2 {
		t.Fatalf("deps --dry-run ran %d jobs, want one per command: %+v", len(asked), asked)
	}
	for i, want := range []struct {
		action, module string
	}{{"add", "example.com/x@v1.2.3"}, {"remove", "example.com/y"}} {
		params := `{"action":"` + want.action + `","dry-run":true,"edits":[{"modules":["` + want.module + `"],"path":"api","project":"api"}]}`
		if got := paramsJSON(t, asked[i]); got != params || !asked[i].DryRun {
			t.Errorf("deps %s --dry-run params = %s (dry run %t), want %s (dry run)", want.action, got, asked[i].DryRun, params)
		}
	}
}

// deps add --dev hands the deps-edit job the param dev, true, beside the
// action and the edit; an add without it sends no dev param.
func TestDepsAddForwardsDevToTheDepsEditJob(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"deps-add-forwards-dev-to-the-deps-edit-job")
	root := editorWorkspace(t)
	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	env := LifecycleEnv{Out: &bytes.Buffer{}, RunJob: recorder.run}
	if err := DepsAdd(context.Background(), root, []string{"example.com/x"}, "api", false, true, env); err != nil {
		t.Fatalf("deps add --dev: %v", err)
	}
	asked := recorder.asked()
	if len(asked) != 1 {
		t.Fatalf("deps add --dev ran %d jobs, want one: %+v", len(asked), asked)
	}
	want := `{"action":"add","dev":true,"edits":[{"modules":["example.com/x"],"path":"api","project":"api"}]}`
	if got := paramsJSON(t, asked[0]); got != want {
		t.Errorf("deps add --dev params = %s, want %s", got, want)
	}
}

// A deps add or remove that wrote refreshes the workspace graph after its
// job; a dry run, and an edit whose job failed, refresh nothing after it. A
// deps add also refreshes it before its job, to find a cycle in the edges the
// tree states now. A refresh that fails keeps the edit and warns.
func TestADepsEditRefreshesTheWorkspaceIndex(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"a-deps-edit-refreshes-the-workspace-index")
	root := editorWorkspace(t)
	var order []string
	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	out := &bytes.Buffer{}
	env := LifecycleEnv{
		Out: out,
		RunJob: func(ctx context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
			order = append(order, "job")
			return recorder.run(ctx, req)
		},
		RefreshGraph: func(context.Context) error {
			order = append(order, "refresh")
			return nil
		},
	}
	if err := DepsAdd(context.Background(), root, []string{"example.com/x"}, "api", false, false, env); err != nil {
		t.Fatalf("deps add: %v", err)
	}
	if err := DepsRemove(context.Background(), root, []string{"example.com/x"}, "api", false, env); err != nil {
		t.Fatalf("deps remove: %v", err)
	}
	if err := DepsAdd(context.Background(), root, []string{"example.com/x"}, "api", true, false, env); err != nil {
		t.Fatalf("deps add --dry-run: %v", err)
	}
	if got, want := strings.Join(order, ","), "refresh,job,refresh,job,refresh,refresh,job"; got != want {
		t.Errorf("deps add, remove and a dry-run add ran %s, want %s", got, want)
	}

	order = nil
	failing := env
	failing.RunJob = (&jobRecorder{outcome: WorkspaceJobFailed}).run
	if err := DepsAdd(context.Background(), root, []string{"example.com/x"}, "api", false, false, failing); err == nil {
		t.Fatal("deps add with a failed job succeeded")
	}
	if got := strings.Join(order, ","); got != "refresh" {
		t.Errorf("a failed edit ran %v, want no refresh after its job", order)
	}

	broken := env
	broken.RefreshGraph = func(context.Context) error { return errors.New("no provider answered") }
	if err := DepsAdd(context.Background(), root, []string{"example.com/x"}, "api", false, false, broken); err != nil {
		t.Fatalf("deps add with a failed refresh = %v, want the edit kept", err)
	}
	if !strings.Contains(out.String(), "warning: the workspace graph was not refreshed after the edit: no provider answered") {
		t.Errorf("output = %q, want a warning naming the failed refresh", out.String())
	}
}

// deps add refuses a spec at the version none with a usage error before any
// job runs, and suggests the deps remove command for that module with the
// selector it was given.
func TestDepsAddRefusesTheVersionNoneBeforeAnyJob(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"deps-add-refuses-the-version-none-before-any-job")
	root := editorWorkspace(t)
	for selector, want := range map[string]string{
		"api": "putnami deps remove example.com/lib --projects api",
		"":    "putnami deps remove example.com/lib",
	} {
		recorder := &jobRecorder{outcome: WorkspaceJobOK}
		err := DepsAdd(context.Background(), root, []string{"example.com/lib@none", "example.com/other@v1.0.0"}, selector, false, false,
			LifecycleEnv{Out: &bytes.Buffer{}, RunJob: recorder.run})
		if code := protocolcli.ExitCodeForError(err); code != protocolcli.ExitUsage {
			t.Fatalf("deps add example.com/lib@none = %v (exit %d), want a usage error", err, code)
		}
		if !strings.Contains(err.Error(), "deps add does not drop a module: example.com/lib names the version none") {
			t.Errorf("error = %v, want it to say deps add does not drop example.com/lib", err)
		}
		if got := protocolcli.SuggestedNext(err); got != want {
			t.Errorf("next command = %q, want %q", got, want)
		}
		if asked := recorder.asked(); len(asked) != 0 {
			t.Errorf("deps add ran %d jobs before it refused the spec", len(asked))
		}
	}
}

// deps add refuses a workspace project that depends back on the edited one,
// before its job runs, and names the cycle by the project names; a dev add,
// which adds no edge, and a dependency that closes no cycle run the job.
func TestDepsAddRefusesADependencyThatClosesACycle(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"deps-add-refuses-a-dependency-that-closes-a-cycle")
	root := editorWorkspace(t)
	writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), `{"name":"edit-ws","includes":["ext","api","web","shared","leaf"]}`)
	writeRawFile(t, filepath.Join(root, "web", "putnami.json"), `{"name":"web","dependencies":["shared"]}`)
	writeRawFile(t, filepath.Join(root, "shared", "putnami.json"), `{"name":"shared","dependencies":["api"]}`)
	writeRawFile(t, filepath.Join(root, "leaf", "putnami.json"), `{"name":"leaf"}`)
	workspace.InvalidateLoadCache(root)

	for _, dryRun := range []bool{false, true} {
		for module, want := range map[string]string{
			"web":      "deps add: web would close a dependency cycle: api → web → shared → api; nothing was changed",
			"/shared":  "deps add: /shared would close a dependency cycle: api → shared → api; nothing was changed",
			"api":      "deps add: api cannot depend on itself; nothing was changed",
			"shared@1": "deps add: shared would close a dependency cycle: api → shared → api; nothing was changed",
		} {
			recorder := &jobRecorder{outcome: WorkspaceJobOK}
			err := DepsAdd(context.Background(), root, []string{"leaf", module}, "api", dryRun, false,
				LifecycleEnv{Out: &bytes.Buffer{}, RunJob: recorder.run})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("deps add %s (dry run %t) = %v, want %q", module, dryRun, err, want)
			}
			if code := protocolcli.ExitCodeForError(err); code != protocolcli.ExitUsage {
				t.Errorf("deps add %s exits %d, want %d", module, code, protocolcli.ExitUsage)
			}
			if asked := recorder.asked(); len(asked) != 0 {
				t.Errorf("deps add %s ran %d jobs before it refused the cycle", module, len(asked))
			}
		}
	}

	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	env := LifecycleEnv{Out: &bytes.Buffer{}, RunJob: recorder.run}
	if err := DepsAdd(context.Background(), root, []string{"leaf"}, "api", false, false, env); err != nil {
		t.Errorf("deps add leaf = %v, want it added", err)
	}
	if err := DepsAdd(context.Background(), root, []string{"web"}, "api", false, true, env); err != nil {
		t.Errorf("deps add --dev web = %v, want it added", err)
	}
	if asked := recorder.asked(); len(asked) != 2 {
		t.Errorf("the two adds that close no cycle ran %d jobs, want 2", len(asked))
	}
}

// The version of a spec follows its last "@" that is not its first character:
// @scope/pkg@none is refused as @scope/pkg, and the scoped name @scope/pkg,
// which has no version, is not refused.
func TestDepsAddSplitsAScopedSpecAtItsLastAt(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/job-planning-execution", "project-extension-jobs",
		"deps-add-splits-a-scoped-spec-at-its-last-at")
	err := refuseDropOnAdd([]string{"@scope/pkg@none", "@scope/other", "@scope/third@1.0.0", "plain@none"}, "api")
	if code := protocolcli.ExitCodeForError(err); code != protocolcli.ExitUsage {
		t.Fatalf("refuseDropOnAdd = %v (exit %d), want a usage error", err, code)
	}
	if !strings.Contains(err.Error(), "deps add does not drop a module: @scope/pkg, plain names the version none") {
		t.Errorf("error = %v, want it to name @scope/pkg and plain only", err)
	}
	if got, want := protocolcli.SuggestedNext(err), "putnami deps remove @scope/pkg plain --projects api"; got != want {
		t.Errorf("next command = %q, want %q", got, want)
	}
	if err := refuseDropOnAdd([]string{"@scope/pkg", "@scope/pkg@latest", "example.com/lib@v1.0.0"}, ""); err != nil {
		t.Errorf("refuseDropOnAdd refused a spec that names no version none: %v", err)
	}
}

// manifestPruneWorkspace is a project tool whose putnami.json declares
// acme/core and whose language manifest declares acme/lib, and no import backs
// either.
func manifestPruneWorkspace(t *testing.T) (root string, ws *workspacemodel.Workspace) {
	t.Helper()
	root = t.TempDir()
	writeRawFile(t, filepath.Join(root, "tools", "cli", "putnami.json"),
		"{\n  \"name\": \"acme/tool\",\n  \"dependencies\": [\"acme/core\"]\n}\n")
	tool := &workspacemodel.Project{
		ID: "/tools/cli", Name: "acme/tool", Path: "tools/cli",
		Config:       &wsproto.ProjectConfig{Name: "acme/tool", Dependencies: []string{"acme/core"}},
		Dependencies: []string{"acme/core", "acme/lib"},
		DependencySources: map[string]wsproto.DependencySource{
			"acme/lib": wsproto.DependencySourceDeclared,
		},
	}
	return root, workspacemodel.NewWorkspace(root, nil, []*workspacemodel.Project{
		{ID: "/libs/core", Name: "acme/core", Path: "libs/core"},
		{ID: "/libs/lib", Name: "acme/lib", Path: "libs/lib"},
		tool,
	})
}

// prune hands a manifest finding to the deps-edit job of the importer's
// extension, with the directory of each target whose requirement it drops,
// after it edits the importer's putnami.json.
func TestDepsPruneHandsAManifestFindingToTheDepsEditJob(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/workspace-discovery-selection", "declared-edge-check",
		"prune-hands-a-manifest-finding-to-the-importers-deps-edit-job")
	root, ws := manifestPruneWorkspace(t)
	editors := map[string]string{"/tools/cli": "@acme/go"}
	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	env := LifecycleEnv{RunJob: recorder.run}

	var out bytes.Buffer
	if err := prunePlan(context.Background(), root, ws, editors, "", true, &out, env); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if want := "prune acme/tool → acme/lib [manifest] in the manifest @acme/go edits"; !strings.Contains(out.String(), want) {
		t.Fatalf("dry run = %q, want the line %q", out.String(), want)
	}
	if got := len(recorder.asked()); got != 0 {
		t.Fatalf("the dry run ran %d jobs", got)
	}

	out.Reset()
	if err := prunePlan(context.Background(), root, ws, editors, "", false, &out, env); err != nil {
		t.Fatalf("prune: %v\n%s", err, out.String())
	}
	asked := recorder.asked()
	const params = `{"action":"prune","edits":[{"modules":["libs/lib"],"path":"tools/cli","project":"acme/tool"}]}`
	if len(asked) != 1 || asked[0].Job != depsEditJob || asked[0].Projects != "/tools/cli" || paramsJSON(t, asked[0]) != params {
		t.Fatalf("prune ran %+v, want one %s for /tools/cli with %s", asked, depsEditJob, params)
	}
	if got := readToolConfig(t, root); strings.Contains(got, "acme/core") {
		t.Fatalf("putnami.json still declares acme/core:\n%s", got)
	}
}

// A failed deps-edit job puts back the putnami.json prune edited before it, so
// a rerun reads the provider view this run read.
func TestDepsPrunePutsPutnamiJSONBackWhenTheDepsEditJobFails(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/workspace-discovery-selection", "declared-edge-check",
		"a-failed-deps-edit-puts-putnami-json-back")
	root, ws := manifestPruneWorkspace(t)
	before := readToolConfig(t, root)
	env := LifecycleEnv{RunJob: (&jobRecorder{outcome: WorkspaceJobFailed}).run}
	var out bytes.Buffer
	err := prunePlan(context.Background(), root, ws, map[string]string{"/tools/cli": "@acme/go"}, "", false, &out, env)
	if err == nil || !strings.Contains(err.Error(), "the deps-edit job of @acme/go failed") {
		t.Fatalf("prune = %v, want the failure of the @acme/go job", err)
	}
	if after := readToolConfig(t, root); after != before {
		t.Fatalf("putnami.json after the failed job =\n%s\nwant it as it was:\n%s", after, before)
	}
}
