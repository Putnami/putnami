package finalize

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	wire "go.putnami.dev/protocol/extension/hostrpc"

	"go.putnami.dev/sdk/extension/gittest"
	"go.putnami.dev/tooling/contributor/internal/host"
)

// ownersHost serves workspace.owners on a Unix socket from a fixed table of
// owners, or refuses every call. It records the paths each call asked about.
type ownersHost struct {
	socket, token string
	owners        map[string][]wire.OwningProject
	refuse        *wire.Error

	mu    sync.Mutex
	asked [][]string
}

func newOwnersHost(t *testing.T, owners map[string][]wire.OwningProject, refuse *wire.Error) *ownersHost {
	t.Helper()
	// A Unix socket path is limited to about 100 bytes, shorter than a
	// test's temporary directory on macOS.
	dir, err := os.MkdirTemp("/tmp", "po")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	h := &ownersHost{socket: filepath.Join(dir, "host.sock"), token: "launch-token", owners: owners, refuse: refuse}
	listener, err := net.Listen("unix", h.socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go h.serve(conn)
		}
	}()
	return h
}

func (h *ownersHost) serve(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		frame, err := wire.ReadFrame(reader, wire.MaxFrameBytes)
		if err != nil {
			return
		}
		var request wire.Request
		var params wire.WorkspaceOwnersParams
		if json.Unmarshal(frame, &request) != nil {
			return
		}
		response := wire.Response{JSONRPC: wire.JSONRPCVersion, ID: request.ID}
		switch {
		case request.Token != h.token || request.Method != wire.MethodWorkspaceOwners || json.Unmarshal(request.Params, &params) != nil:
			response.Error = &wire.Error{Code: wire.CodeUnauthorized, Message: "refused"}
		case h.refuse != nil:
			h.record(params.Paths)
			response.Error = h.refuse
		default:
			h.record(params.Paths)
			result := wire.WorkspaceOwnersResult{}
			for _, path := range params.Paths {
				projects := h.owners[path]
				if projects == nil {
					projects = []wire.OwningProject{}
				}
				result.Owners = append(result.Owners, wire.PathOwners{Path: path, Projects: projects})
			}
			response.Result, _ = json.Marshal(result)
		}
		reply, err := wire.EncodeFrame(response)
		if err != nil {
			return
		}
		if _, err := conn.Write(reply); err != nil {
			return
		}
	}
}

func (h *ownersHost) record(paths []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, slices.Clone(paths))
}

func (h *ownersHost) calls() [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asked)
}

// channel returns the host.Channel a launch on h takes from its environment.
func (h *ownersHost) channel(t *testing.T) *host.Channel {
	t.Helper()
	t.Setenv(wire.SocketEnv, h.socket)
	t.Setenv(wire.TokenEnv, h.token)
	channel := host.Take("run `putnami change finalize`")
	t.Cleanup(func() { _ = channel.Close() })
	return channel
}

// ownersRepo is a Git repository whose workspace is the directory ws below
// its top level. Its base commit holds four featureless projects (lib,
// changed, manifest and mistyped), one feature owner (owner) and one
// featureless project with a feature manifest (former). Its head commit makes
// changed featureless only on the branch, adds a feature manifest to
// manifest, removes the one of former, gives the putnami.json of mistyped a
// type error outside featureAuthority, adds the new featureless project
// fresh, and adds a feature document under features/ to the featureless
// project documents.
type ownersRepo struct {
	top, root, base string
}

const (
	featurelessConfig = `{"name":"%s","featureAuthority":{"none":"Internal plumbing with no user-facing feature."}}`
	ownerConfig       = `{"name":"%s","featureAuthority":{"owner":"cli/contributor-workflows"}}`
)

func newOwnersRepo(t *testing.T) ownersRepo {
	t.Helper()
	top := t.TempDir()
	repo := ownersRepo{top: top, root: filepath.Join(top, "ws")}
	write := func(file, content string) {
		t.Helper()
		path := filepath.Join(repo.root, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(file string) {
		t.Helper()
		if err := os.Remove(filepath.Join(repo.root, filepath.FromSlash(file))); err != nil {
			t.Fatal(err)
		}
	}
	project := func(name, config string) {
		write(name+"/putnami.json", strings.ReplaceAll(config, "%s", name))
		write(name+"/source.go", "package "+name+"\n")
	}
	project("lib", featurelessConfig)
	project("changed", ownerConfig)
	project("manifest", featurelessConfig)
	project("owner", ownerConfig)
	project("former", featurelessConfig)
	project("mistyped", featurelessConfig)
	project("documents", featurelessConfig)
	write("former/putnami.features.json", "{}\n")
	write("../outside.txt", "outside the workspace\n")
	repo.git(t, "init", "-q", top)
	repo.git(t, "add", "-A")
	repo.git(t, "commit", "-q", "-m", "chore: base")
	repo.base = strings.TrimSpace(repo.git(t, "rev-parse", "HEAD"))
	project("changed", featurelessConfig)
	write("manifest/putnami.features.json", "{}\n")
	remove("former/putnami.features.json")
	write("documents/features/export.json", "{}\n")
	project("fresh", featurelessConfig)
	write("mistyped/putnami.json", `{"name":"mistyped","tags":"x","featureAuthority":{"none":"Internal plumbing with no user-facing feature."}}`)
	repo.git(t, "add", "-A")
	repo.git(t, "commit", "-q", "-m", "feat: head")
	return repo
}

func TestNewOwnersRepoIsTheSameOnAForeignMachine(t *testing.T) {
	gittest.AssertMachineIndependent(t, func() string { return newOwnersRepo(t).top })
}

// git runs git in the workspace with a fixed identity and no signing.
func (r ownersRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	command := gittest.Command(r.root, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
	command.Env = gittest.Environ(os.Environ())
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return string(output)
}

// TestFileAtReadsTheBaseRevision pins the base reads: a file at base, a file
// that base lacks, and a revision that could read as a flag.
func TestFileAtReadsTheBaseRevision(t *testing.T) {
	t.Parallel()
	repo := newOwnersRepo(t)
	content, found, err := fileAt(repo.root, repo.base, "changed/putnami.json")
	if err != nil || !found || !strings.Contains(string(content), `"owner"`) {
		t.Fatalf("fileAt = %q, %t, %v, want the base config", content, found, err)
	}
	if _, found, err := fileAt(repo.root, repo.base, "fresh/putnami.json"); err != nil || found {
		t.Fatalf("fileAt of a file base lacks = %t, %v", found, err)
	}
	for _, revision := range []string{"", "-p", " HEAD", "HEAD\n", strings.Repeat("a", 1025)} {
		if _, _, err := fileAt(repo.root, revision, "lib/putnami.json"); err == nil || !strings.HasPrefix(err.Error(), "invalid revision") {
			t.Errorf("fileAt(%q) error %v, want an invalid revision", revision, err)
		}
	}
	if prefix, err := workspacePrefix(repo.root); err != nil || prefix != "ws/" {
		t.Errorf("workspacePrefix = %q, %v, want ws/", prefix, err)
	}
}
