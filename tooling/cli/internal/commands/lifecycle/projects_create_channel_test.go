package lifecycle

import (
	"context"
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
		out, err := captureStdout(t, func() error {
			return ProjectsCreate(context.Background(), root, wsproto.Load(root),
				[]string{"web", "--template", "starter-app"}, LifecycleEnv{Out: io.Discard, RunJob: noProjectJob})
		})
		if err != nil {
			t.Fatalf("ProjectsCreate: %v\n%s", err, out)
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
			if len(asked) != 1 {
				t.Fatalf("create ran %d jobs, want the project-setup job once: %+v", len(asked), asked)
			}
			want := `{"path":"web","` + initChannelJobOption + `":"` + candidateChannel + `"}`
			if got := paramsJSON(t, asked[0]); got != want {
				t.Fatalf("project-setup params = %s, want %s", got, want)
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

// A template's putnamiVersion names the channel the create resolves on, and
// latest without one, so the version a template writes follows the channel
// its extensions and template came from.
func TestATemplatePutnamiVersionNamesTheChannel(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "every-resolution-reads-the-channel", "a-template-putnami-version-names-the-channel")
	if got := projectRenderVars("web", "apps/web", candidateChannel).PutnamiVersion; got != candidateChannel {
		t.Errorf("putnamiVersion on %s = %q", candidateChannel, got)
	}
	if got := projectRenderVars("web", "apps/web", "").PutnamiVersion; got != "latest" {
		t.Errorf("putnamiVersion without a channel = %q, want latest", got)
	}
	vars := projectRenderVars("my-app", "apps/my-app", "")
	if vars.ProjectModule != "my_app" || vars.WorkspaceRelativePath != "../.." || vars.ProjectPath != "apps/my-app" {
		t.Errorf("render vars = %+v", vars)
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
