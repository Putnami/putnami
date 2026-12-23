package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/hometest"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchainpins"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// templateRegistry is a put registry that serves one template per channel and
// records the channel of every download it is asked.
type templateRegistry struct {
	*httptest.Server
	mu       sync.Mutex
	channels []string
}

// newTemplateRegistry starts a registry that serves the template starter-app
// at versions[channel], points the installers at it, and isolates their home,
// store and credential lookup.
func newTemplateRegistry(t *testing.T, versions map[string]string) *templateRegistry {
	t.Helper()
	registry := &templateRegistry{}
	registry.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		channel := r.URL.Query().Get("channel")
		registry.mu.Lock()
		registry.channels = append(registry.channels, r.URL.Path+" "+channel)
		registry.mu.Unlock()
		version, ok := versions[channel]
		if !ok || r.URL.Path != "/putnami/starter-app/download" {
			http.NotFound(w, r)
			return
		}
		archive := buildManifestArchive(t, "putnami.template.json",
			`{"name":"starter-app","description":"Starter `+version+`","extension":"@acme/app","version":"`+version+`"}`)
		w.Header().Set("X-Resolved-Version", version)
		w.Header().Set("X-Integrity", sha256Hex(archive))
		_, _ = w.Write(archive)
	}))
	t.Cleanup(registry.Close)
	hometest.Temp(t)
	t.Setenv(extension.PutRegistryURLEnv, registry.URL)
	t.Cleanup(extension.SetHTTPRetryBackoff(0))
	t.Setenv("PUTNAMI_ARTIFACT_DIR", t.TempDir())
	t.Setenv("PUTNAMI_STORE_DIR", t.TempDir())
	recordExtensionInstalls(t)
	return registry
}

// asked returns "<path> <channel>" for every download asked so far.
func (r *templateRegistry) asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.channels)
}

// emptyWorkspace writes a workspace that declares nothing and has an empty
// lock.
func emptyWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), `{"name":"channel-ws"}`)
	if err := lockfile.WriteLockFile(root, lockfile.NewLockFile()); err != nil {
		t.Fatal(err)
	}
	workspace.InvalidateLoadCache(root)
	return root
}

// The install create falls back to for a template the workspace does not hold
// resolves on the channel of the init that runs it, and never on latest: it
// succeeds with the channel's release while latest is empty, and it fails
// instead of installing the release latest names when the channel is empty.
func TestInitProjectCreateInstallsAMissingTemplateOnTheChannel(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "every-resolution-reads-the-channel", "the-fallback-template-install-resolves-on-the-channel")

	t.Run("the channel serves the template and latest does not", func(t *testing.T) {
		registry := newTemplateRegistry(t, map[string]string{candidateChannel: "0.4.0"})
		root := emptyWorkspace(t)
		out, err := captureStdout(t, func() error {
			return createInitProjectFiles(context.Background(), root, wsproto.Load(root),
				[]string{"web", "--template", "starter-app"}, LifecycleEnv{Out: io.Discard, RunJob: noProjectJob, channel: candidateChannel})
		})
		if err != nil {
			t.Fatalf("createInitProjectFiles: %v\n%s", err, out)
		}
		for _, asked := range registry.asked() {
			if strings.HasSuffix(asked, " latest") {
				t.Fatalf("the registry was asked %v: the fallback install resolved on latest", registry.asked())
			}
		}
		if got := registry.asked(); len(got) == 0 || got[0] != "/putnami/starter-app/download "+candidateChannel {
			t.Fatalf("the registry was asked %v, want the template on %s first", got, candidateChannel)
		}
		lock, err := lockfile.ReadLockFile(root)
		if err != nil || lock == nil {
			t.Fatalf("read the lock: %v", err)
		}
		pin, ok := lock.GetTemplate("starter-app")
		if !ok || pin.Version != "0.4.0" || strings.Contains(pin.Source, candidateChannel) {
			t.Fatalf("templates.starter-app = %+v (present %v), want the exact version 0.4.0 and a source that names no channel", pin, ok)
		}
		if data, _ := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename)); strings.Contains(string(data), candidateChannel) {
			t.Fatalf("the workspace config names the channel:\n%s", data)
		}
	})

	t.Run("only latest serves the template", func(t *testing.T) {
		registry := newTemplateRegistry(t, map[string]string{"latest": "0.3.0"})
		root := emptyWorkspace(t)
		_, err := captureStdout(t, func() error {
			return createInitProjectFiles(context.Background(), root, wsproto.Load(root),
				[]string{"web", "--template", "starter-app"}, LifecycleEnv{Out: io.Discard, RunJob: noProjectJob, channel: candidateChannel})
		})
		if err == nil {
			t.Fatal("createInitProjectFiles succeeded with the release latest names, want the template not found on the channel")
		}
		if got := registry.asked(); !slices.Equal(got, []string{"/putnami/starter-app/download " + candidateChannel}) {
			t.Fatalf("the registry was asked %v, want the template on %s only", got, candidateChannel)
		}
		if _, statErr := os.Stat(filepath.Join(root, "web")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("a failed install left %s behind (stat: %v)", filepath.Join(root, "web"), statErr)
		}
	})

	t.Run("a create without a channel installs on latest", func(t *testing.T) {
		spectest.Proves(t, "cli/init-channel", "projects-create-takes-a-channel", "create-without-a-choice-installs-on-latest")
		registry := newTemplateRegistry(t, map[string]string{"latest": "0.3.0", candidateChannel: "0.4.0"})
		root := emptyWorkspace(t)
		noInstallRecord(t)
		t.Setenv(initChannelEnv, "")
		recorder := &jobRecorder{outcome: WorkspaceJobMissing}
		out, err := captureStdout(t, func() error {
			return ProjectsCreate(context.Background(), root, wsproto.Load(root),
				[]string{"web", "--template", "starter-app"}, LifecycleEnv{Out: io.Discard, RunJob: recorder.run})
		})
		if err != nil {
			t.Fatalf("ProjectsCreate: %v\n%s", err, out)
		}
		for _, req := range recorder.asked() {
			if req.Job == "workspace-install" || len(req.Params) > 1 {
				t.Fatalf("a create on latest ran %s with %s, want only the project-setup job and no channel option", req.Job, paramsJSON(t, req))
			}
		}
		if got := registry.asked(); len(got) == 0 || got[0] != "/putnami/starter-app/download latest" {
			t.Fatalf("the registry was asked %v, want the template on latest first", got)
		}
		lock, err := lockfile.ReadLockFile(root)
		if err != nil || lock == nil {
			t.Fatalf("read the lock: %v", err)
		}
		if pin, ok := lock.GetTemplate("starter-app"); !ok || pin.Version != "0.3.0" {
			t.Fatalf("templates.starter-app = %+v (present %v), want the version latest names", pin, ok)
		}
	})
}

// A create run on its own chooses its channel as init does: the flag, the
// variable, then the install record. The template install it falls back to and
// the project-setup job read that channel, and neither the workspace config nor
// the lock names it.
func TestProjectsCreateResolvesOnTheChannelInitWould(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "projects-create-takes-a-channel", "create-resolves-on-the-channel-init-would")

	for _, choice := range []struct {
		name     string
		args     []string
		variable string
		record   string
	}{
		{name: "by flag", args: []string{"--channel", candidateChannel}, variable: "next"},
		{name: "by attached flag", args: []string{"--channel=" + candidateChannel}},
		{name: "by variable", variable: candidateChannel},
		{name: "by install record", record: "putnami-go-" + candidateChannel},
	} {
		t.Run(choice.name, func(t *testing.T) {
			registry := newTemplateRegistry(t, map[string]string{"latest": "0.3.0", candidateChannel: "0.4.0"})
			root := emptyWorkspace(t)
			noInstallRecord(t)
			if choice.record != "" {
				installedAs(t, choice.record)
			}
			t.Setenv(initChannelEnv, choice.variable)
			recorder := &jobRecorder{outcome: WorkspaceJobOK}

			args := append([]string{"web", "--template", "starter-app"}, choice.args...)
			out, err := captureStdout(t, func() error {
				return ProjectsCreate(context.Background(), root, wsproto.Load(root), args,
					LifecycleEnv{Out: io.Discard, RunJob: recorder.run})
			})
			if err != nil {
				t.Fatalf("ProjectsCreate: %v\n%s", err, out)
			}
			if !strings.Contains(out, "Channel: "+candidateChannel) {
				t.Errorf("create output does not state its channel:\n%s", out)
			}
			for _, asked := range registry.asked() {
				if strings.HasSuffix(asked, " latest") {
					t.Fatalf("the registry was asked %v: the template install resolved on latest", registry.asked())
				}
			}
			lock, err := lockfile.ReadLockFile(root)
			if err != nil || lock == nil {
				t.Fatalf("read the lock: %v", err)
			}
			pin, ok := lock.GetTemplate("starter-app")
			if !ok || pin.Version != "0.4.0" || strings.Contains(pin.Source, candidateChannel) {
				t.Fatalf("templates.starter-app = %+v (present %v), want the exact version 0.4.0 and a source that names no channel", pin, ok)
			}
			if data, _ := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename)); strings.Contains(string(data), candidateChannel) {
				t.Fatalf("the workspace config names the channel:\n%s", data)
			}
			asked := recorder.asked()
			if len(asked) != 2 || asked[1].Job != "workspace-install" {
				t.Fatalf("create ran %d jobs, want the project-setup job then the workspace installers: %+v", len(asked), asked)
			}
			want := `{"path":"web","` + initChannelJobOption + `":"` + candidateChannel + `"}`
			if got := paramsJSON(t, asked[0]); got != want {
				t.Fatalf("project-setup params = %s, want %s", got, want)
			}
			if got, want := paramsJSON(t, asked[1]), `{"`+initChannelJobOption+`":"`+candidateChannel+`"}`; got != want {
				t.Fatalf("workspace-install params = %s, want %s", got, want)
			}
		})
	}

	t.Run("a channel outside the portable alphabet", func(t *testing.T) {
		root := emptyWorkspace(t)
		noInstallRecord(t)
		recorder := &jobRecorder{outcome: WorkspaceJobOK}
		err := ProjectsCreate(context.Background(), root, wsproto.Load(root),
			[]string{"web", "--template", "starter-app", "--channel", "Canary"}, LifecycleEnv{Out: io.Discard, RunJob: recorder.run})
		if err == nil || !strings.Contains(err.Error(), "invalid channel") {
			t.Fatalf("ProjectsCreate = %v, want the usage error init raises", err)
		}
		if _, statErr := os.Stat(filepath.Join(root, "web")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("a refused channel left %s behind (stat: %v)", filepath.Join(root, "web"), statErr)
		}
		if got := len(recorder.asked()); got != 0 {
			t.Fatalf("a refused channel ran %d jobs, want none", got)
		}
	})
}

// The lock of a workspace set to canary pins its extensions at canary builds:
// a create that names no channel follows them. The flag and the variable still
// win, and a release, a release candidate or another tag chooses nothing.
func TestCreateChannelFollowsTheCanaryBuildsTheLockPins(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "projects-create-takes-a-channel", "create-follows-the-canary-builds-the-lock-pins")
	const canary = "0.8.0-20261222150103-bedf64841"
	for _, tt := range []struct {
		name, pinned, variable, record string
		args                           []string
		want                           string
	}{
		{name: "a canary build", pinned: canary, want: "canary"},
		{name: "a canary build under another install record", pinned: canary, record: "putnami-go-" + candidateChannel, want: "canary"},
		{name: "the flag", pinned: canary, args: []string{"--channel", "stable"}, want: ""},
		{name: "the variable", pinned: canary, variable: candidateChannel, want: candidateChannel},
		{name: "a release", pinned: "0.8.0", want: ""},
		{name: "a release under an install record", pinned: "0.8.0", record: "putnami-go-" + candidateChannel, want: candidateChannel},
		{name: "a release candidate", pinned: "0.8.0-rc.1", want: ""},
		{name: "no extension", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := emptyWorkspace(t)
			noInstallRecord(t)
			if tt.record != "" {
				installedAs(t, tt.record)
			}
			t.Setenv(initChannelEnv, tt.variable)
			if tt.pinned != "" {
				lock := lockfile.NewLockFile()
				lock.Extensions["@acme/app"] = lockfile.LockEntry{Version: tt.pinned}
				if err := lockfile.WriteLockFile(root, lock); err != nil {
					t.Fatal(err)
				}
			}
			channel, rest, err := createChannel(root, append([]string{"web"}, tt.args...))
			if err != nil || channel != tt.want || !slices.Equal(rest, []string{"web"}) {
				t.Fatalf("createChannel = %q, %v, %v; want %q and the flag removed", channel, rest, err, tt.want)
			}
		})
	}
}

// A create on a channel runs the workspace installers on it, so what the new
// project adds, such as the @putnami catalog entries a TypeScript install
// seeds, resolves on that channel and not on the latest a later install reads.
// A failed install keeps the project and names the create to run again on the
// channel.
func TestProjectsCreateOnAChannelRunsTheInstallersOnIt(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "projects-create-takes-a-channel", "create-on-a-channel-runs-the-installers-on-it")
	root := starterWorkspace(t)
	noInstallRecord(t)
	var asked []WorkspaceJobRequest
	failInstall := func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
		asked = append(asked, req)
		if req.Job == "workspace-install" {
			return WorkspaceJobResult{Outcome: WorkspaceJobFailed}, nil
		}
		return WorkspaceJobResult{Outcome: WorkspaceJobOK}, nil
	}
	_, err := captureStdout(t, func() error {
		return ProjectsCreate(context.Background(), root, wsproto.Load(root),
			[]string{"api", "--template", "starter", "--channel", candidateChannel}, LifecycleEnv{Out: io.Discard, RunJob: failInstall})
	})
	if err == nil || !strings.Contains(err.Error(), "install workspace dependencies on "+candidateChannel+" after creating api") {
		t.Fatalf("create = %v, want the failed install on the channel", err)
	}
	if len(asked) == 0 || asked[len(asked)-1].Job != "workspace-install" || paramsJSON(t, asked[len(asked)-1]) != `{"`+initChannelJobOption+`":"`+candidateChannel+`"}` {
		t.Fatalf("jobs = %+v, want the workspace installers last, on the channel", asked)
	}
	if _, statErr := os.Stat(filepath.Join(root, "api")); statErr != nil {
		t.Fatalf("a failed install removed the project: %v", statErr)
	}
	want := "putnami projects create api --template starter --channel " + candidateChannel + " --force"
	if next := protocolcli.SuggestedNext(err); next != want {
		t.Fatalf("suggested next = %q, want %q", next, want)
	}
}

// pinsNothing is the toolchain pins phase of a workspace whose lock pins every
// toolchain its extensions need.
func pinsNothing(context.Context, string, toolchainpins.Options) (toolchainpins.Result, error) {
	return toolchainpins.Result{}, nil
}

// A create on a channel of a template whose language init declares a registry
// for, such as @putnami/typescript and the Putnami npm registry, declares it in
// a workspace that lacks it before the installers resolve on the channel, and
// keeps one the workspace declares. A create on latest declares nothing.
func TestProjectsCreateOnAChannelDeclaresTheStarterRegistry(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "projects-create-takes-a-channel", "create-on-a-channel-runs-the-installers-on-it")
	for _, tc := range []struct{ name, config, channel, want string }{
		{name: "missing", config: `{"name":"mono"}`, channel: candidateChannel, want: "https://npm.putnami.dev"},
		{name: "declared", config: `{"name":"mono","registries":{"npm":{"scopes":{"@putnami":"https://mirror.example"}}}}`, channel: candidateChannel, want: "https://mirror.example"},
		{name: "on latest", config: `{"name":"mono"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), tc.config)
			if err := lockfile.WriteLockFile(root, lockfile.NewLockFile()); err != nil {
				t.Fatal(err)
			}
			template := filepath.Join(root, "ts", "templates", "web")
			writeRawFile(t, filepath.Join(template, "putnami.template.json"),
				`{"name":"web","description":"Web","extension":"@putnami/typescript","version":"0.1.0"}`)
			writeRawFile(t, filepath.Join(template, "putnami.json.template"), `{"name":"<%= projectName %>"}`)
			workspace.InvalidateLoadCache(root)
			t.Cleanup(func() { workspace.InvalidateLoadCache(root) })
			noInstallRecord(t)
			t.Setenv(initChannelEnv, "")
			args := []string{"app", "--template", "web"}
			if tc.channel != "" {
				args = append(args, "--channel", tc.channel)
			}
			var installedWith, setUpWith []byte
			run := func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
				config, _ := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename))
				switch req.Job {
				case "workspace-install":
					installedWith = config
				default:
					setUpWith = config
				}
				return WorkspaceJobResult{Outcome: WorkspaceJobOK}, nil
			}
			out, err := captureStdout(t, func() error {
				return ProjectsCreate(context.Background(), root, wsproto.Load(root), args,
					LifecycleEnv{Out: io.Discard, RunJob: run, pinToolchains: pinsNothing})
			})
			if err != nil {
				t.Fatalf("ProjectsCreate: %v\n%s", err, out)
			}
			workspace.InvalidateLoadCache(root)
			raw := wsproto.Load(root).Registries["npm"]
			if tc.want == "" {
				if raw != nil || installedWith != nil {
					t.Fatalf("a create on latest declared %s or ran the installers", raw)
				}
				return
			}
			var npm struct {
				Scopes map[string]string `json:"scopes"`
			}
			if err := json.Unmarshal(raw, &npm); err != nil || npm.Scopes["@putnami"] != tc.want {
				t.Fatalf("registries.npm = %s (%v), want @putnami on %s", raw, err, tc.want)
			}
			if !strings.Contains(string(installedWith), tc.want) || !strings.Contains(string(setUpWith), tc.want) {
				t.Fatalf("the setup or the installers ran before the registry was declared:\n%s\n%s", setUpWith, installedWith)
			}
			if got := strings.Contains(out, "Declared registries.npm"); got != (tc.name == "missing") {
				t.Fatalf("create says it declared the registry = %v:\n%s", got, out)
			}
		})
	}

	// An npm entry the workspace declares otherwise is kept whole: a failed
	// install names what the starter maps, to add to it.
	t.Run("an entry without the scope", func(t *testing.T) {
		root := t.TempDir()
		config := `{"name":"mono","registries":{"npm":{"publish":"https://npm.pkg.example"}}}`
		writeRawFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), config)
		if err := lockfile.WriteLockFile(root, lockfile.NewLockFile()); err != nil {
			t.Fatal(err)
		}
		template := filepath.Join(root, "ts", "templates", "web")
		writeRawFile(t, filepath.Join(template, "putnami.template.json"),
			`{"name":"web","description":"Web","extension":"@putnami/typescript","version":"0.1.0"}`)
		writeRawFile(t, filepath.Join(template, "putnami.json.template"), `{"name":"<%= projectName %>"}`)
		workspace.InvalidateLoadCache(root)
		t.Cleanup(func() { workspace.InvalidateLoadCache(root) })
		noInstallRecord(t)
		run := func(_ context.Context, req WorkspaceJobRequest) (WorkspaceJobResult, error) {
			if req.Job == "workspace-install" {
				return WorkspaceJobResult{Outcome: WorkspaceJobFailed}, nil
			}
			return WorkspaceJobResult{Outcome: WorkspaceJobOK}, nil
		}
		_, err := captureStdout(t, func() error {
			return ProjectsCreate(context.Background(), root, wsproto.Load(root),
				[]string{"app", "--template", "web", "--channel", candidateChannel},
				LifecycleEnv{Out: io.Discard, RunJob: run, pinToolchains: pinsNothing})
		})
		want := `registries.npm keeps its own value, and @putnami/typescript installs from {"scopes":{"@putnami":"https://npm.putnami.dev"}}`
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("create = %v, want the starter entry named", err)
		}
		if data, _ := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename)); !strings.Contains(string(data), "npm.pkg.example") || strings.Contains(string(data), "npm.putnami.dev") {
			t.Fatalf("the declared entry was merged or replaced:\n%s", data)
		}
	})
}

// A create whose setup fails names the create to run again on the same
// channel, so the retry does not fall back to another one.
func TestProjectsCreateRetryNamesTheChannel(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "projects-create-takes-a-channel", "the-create-to-run-again-names-the-channel")
	root := starterWorkspace(t)
	noInstallRecord(t)
	recorder := &jobRecorder{outcome: WorkspaceJobFailed}
	_, err := captureStdout(t, func() error {
		return ProjectsCreate(context.Background(), root, wsproto.Load(root),
			[]string{"api", "--template", "starter", "--channel", candidateChannel}, LifecycleEnv{Out: io.Discard, RunJob: recorder.run})
	})
	if err == nil {
		t.Fatal("create succeeded, want the failed setup")
	}
	want := "putnami projects create api --template starter --channel " + candidateChannel + " --force"
	if next := protocolcli.SuggestedNext(err); next != want {
		t.Fatalf("suggested next = %q, want %q", next, want)
	}
}

// A create over a directory that exists, such as an app init --project names,
// stops before it renders anything: the app keeps its own tsconfig.json.
func TestACreateOverAnExistingAppKeepsItsFiles(t *testing.T) {
	newTemplateRegistry(t, map[string]string{"latest": "0.3.0"})
	root := emptyWorkspace(t)
	noInstallRecord(t)
	t.Setenv(initChannelEnv, "")
	tsconfig := `{"compilerOptions":{"jsx":"preserve","plugins":[{"name":"next"}]}}`
	writeRawFile(t, filepath.Join(root, "web", "tsconfig.json"), tsconfig)
	before, _ := os.ReadFile(filepath.Join(root, "web", "tsconfig.json"))
	recorder := &jobRecorder{outcome: WorkspaceJobOK}
	_, err := captureStdout(t, func() error {
		return ProjectsCreate(context.Background(), root, wsproto.Load(root), []string{"web", "--template", "starter-app"},
			LifecycleEnv{Out: io.Discard, RunJob: recorder.run})
	})
	if err == nil || !strings.Contains(err.Error(), "directory already exists") {
		t.Fatalf("ProjectsCreate = %v, want the existing directory refused", err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "web", "tsconfig.json")); string(data) != string(before) {
		t.Fatalf("tsconfig.json = %s, want the app's own", data)
	}
	if got := len(recorder.asked()); got != 0 {
		t.Fatalf("a refused create ran %d jobs", got)
	}
}
