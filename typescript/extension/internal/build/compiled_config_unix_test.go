//go:build unix

package build

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	stdexec "os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

// linkFrameworkPackages links the workspace's @putnami/application and
// @putnami/runtime into nodeModules, as an install links them into a
// project. It skips the test when the workspace is not installed.
func linkFrameworkPackages(t *testing.T, nodeModules string) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "putnami.workspace.json")); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Skip("no Putnami workspace holds this test")
		}
		dir = parent
	}
	if err := os.MkdirAll(filepath.Join(nodeModules, "@putnami"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"application", "runtime"} {
		source := filepath.Join(dir, "typescript", "framework", name)
		if _, err := os.Stat(filepath.Join(source, "node_modules")); err != nil {
			t.Skipf("@putnami/%s is not installed: run `putnami install`", name)
		}
		if err := os.Symlink(source, filepath.Join(nodeModules, "@putnami", name)); err != nil {
			t.Fatal(err)
		}
	}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

// heldByAnother reports whether a socket holds port on 127.0.0.1.
func heldByAnother(port int) bool {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return true
	}
	_ = listener.Close()
	return false
}

// TestCompiledExecutableListensOnTheConfiguredPort compiles a service whose
// conf/.env.yaml and conf/.env.production.yaml set putnami.port, then runs the
// executable from another directory, as an image does: it listens on the
// base port, never the machine-local conf/.env.local.yaml one, and with
// NODE_ENV=production on the production port. Its src/serve.ts runs too, as
// under `putnami serve`, though the project marks itself "sideEffects": false.
func TestCompiledExecutableListensOnTheConfiguredPort(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "the-compiled-executable-listens-on-the-configured-port")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "the-compile-reads-node-env-at-run-time")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "the-compiled-entry-runs-the-project-serve-entry")
	if testing.Short() {
		t.Skip("compiles an executable")
	}
	bun, err := stdexec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	// The configured ports are free when picked, and the executable binds
	// them later: an executable that cannot listen on a port another process
	// holds is compiled again on new ports, at most three times.
	const attempts = 3
	for attempt := 1; ; attempt++ {
		basePort, productionPort := freeTCPPort(t), freeTCPPort(t)
		executable := compileConfiguredService(t, bun, basePort, productionPort)
		taken := 0
		for _, run := range []struct {
			nodeEnv string
			port    int
		}{{"", basePort}, {"production", productionPort}} {
			if !listensOn(t, executable, run.nodeEnv, run.port) {
				taken = run.port
				break
			}
		}
		if taken == 0 {
			return
		}
		if attempt == attempts {
			t.Fatalf("another process held a configured port at each of %d compiles, the last %d", attempts, taken)
		}
	}
}

// compileConfiguredService compiles a service whose conf/.env.yaml sets
// putnami.port to basePort and conf/.env.production.yaml to productionPort,
// and removes its conf/ directory, as an image holds none. It answers the
// executable.
func compileConfiguredService(t *testing.T, bun string, basePort, productionPort int) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "api")
	files := map[string]string{
		"package.json":              `{"name":"api","private":true,"sideEffects":false,"main":"src/main.ts","exports":{"./serve":"src/serve.ts"}}`,
		"src/main.ts":               "import { application, http } from '@putnami/application';\nexport const app = () => application().use(http());\n",
		"src/serve.ts":              "import { bootstrapServe } from '@putnami/application';\nimport { app } from './main';\nconsole.log('serve entry ran');\nawait bootstrapServe(app);\n",
		"conf/.env.yaml":            fmt.Sprintf("putnami:\n  port: %d\n", basePort),
		"conf/.env.production.yaml": fmt.Sprintf("putnami:\n  port: %d\n", productionPort),
		// A machine-local override stays out of the executable.
		"conf/.env.local.yaml": fmt.Sprintf("putnami:\n  port: %d\n", freeTCPPort(t)),
	}
	for rel, body := range files {
		path := filepath.Join(project, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linkFrameworkPackages(t, filepath.Join(project, "node_modules"))
	manifest := writeCapabilityActivationManifest(t, project, `{"protocolVersion":1,"project":"api"}`)
	entry, err := GenerateBundledServe(project, manifest, nil)
	if err != nil || entry == "" {
		t.Fatalf("GenerateBundledServe = %q, %v; want an entry", entry, err)
	}
	target, err := ImageCompileTarget(runtime.GOOS + "/" + runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	executables, failures, err := RunCompile(bun, project, filepath.Join(root, "out"), entry, []string{target}, false)
	if err != nil || len(failures) > 0 || len(executables) != 1 {
		t.Fatalf("RunCompile = %v, %v, %v; want one executable", executables, failures, err)
	}
	// The project moves away: the executable runs from a directory that holds
	// no conf/, as in an image.
	if err := os.RemoveAll(filepath.Join(project, "conf")); err != nil {
		t.Fatal(err)
	}
	return executables[0]
}

// listensOn runs executable with NODE_ENV set to nodeEnv, when not empty, and
// fails the test unless it logs that it listens on port, after its
// src/serve.ts ran. The executable logs the port it bound itself. It answers
// false when the executable never listened while another process holds port.
func listensOn(t *testing.T, executable, nodeEnv string, port int) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := stdexec.CommandContext(ctx, executable)
	cmd.Dir = t.TempDir()
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "PORT", "NODE_ENV", "APP_ENV", "K_SERVICE", "CONFIG_DATA", "PUTNAMI_PROJECT_ROOT", "PWD":
			continue
		}
		env = append(env, kv)
	}
	if nodeEnv != "" {
		env = append(env, "NODE_ENV="+nodeEnv)
	}
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	defer stop()
	want := fmt.Sprintf("listening http://localhost:%d", port)
	var lines []string
	serveEntryRan := false
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := scanner.Text()
		lines = append(lines, line)
		serveEntryRan = serveEntryRan || strings.Contains(line, "serve entry ran")
		if strings.Contains(line, "listening http://") {
			if !strings.Contains(line, want) {
				t.Fatalf("NODE_ENV=%s: the executable logged %q, want %q", nodeEnv, line, want)
			}
			if !serveEntryRan {
				t.Fatalf("NODE_ENV=%s: the executable listened before src/serve.ts ran:\n%s", nodeEnv, strings.Join(lines, "\n"))
			}
			return true
		}
	}
	stop()
	if heldByAnother(port) {
		return false
	}
	t.Fatalf("NODE_ENV=%s: the executable never listened:\n%s", nodeEnv, strings.Join(lines, "\n"))
	return false
}
