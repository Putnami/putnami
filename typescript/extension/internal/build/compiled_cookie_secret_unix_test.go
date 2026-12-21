//go:build unix

package build

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	stdexec "os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

// TestCompiledExecutableReadsTheCookieSecretFromAnEnvironmentVariable compiles
// a service whose conf/.env.yaml sets `cookieSecret: ${AUTH_SECRET}`, then
// runs the executable away from its project: the session it writes reads back
// under the same AUTH_SECRET, reads as empty under another, and with
// AUTH_SECRET unset the first cookie access fails and names the variable.
func TestCompiledExecutableReadsTheCookieSecretFromAnEnvironmentVariable(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "the-compiled-executable-reads-the-cookie-secret-from-an-environment-variable")
	if testing.Short() {
		t.Skip("compiles an executable")
	}
	bun, err := stdexec.LookPath("bun")
	if err != nil {
		t.Skip("bun is not installed")
	}
	port := freeTCPPort(t)
	executable := compileSessionService(t, bun, port)
	base := fmt.Sprintf("http://localhost:%d", port)

	const secret = "an-auth-secret-of-more-than-32-characters"
	var cookie string
	runSessionService(t, executable, port, secret, func(logs func() string) {
		status, body, header := sessionRequest(t, base+"/write", "")
		if status != http.StatusOK || header == "" {
			t.Fatalf("GET /write = %d %q, Set-Cookie %q:\n%s", status, body, header, logs())
		}
		cookie, _, _ = strings.Cut(header, ";")
		if _, body, _ := sessionRequest(t, base+"/read", cookie); body != "signed-in" {
			t.Fatalf("GET /read under the same AUTH_SECRET = %q, want signed-in", body)
		}
	})
	runSessionService(t, executable, port, "another-auth-secret-of-more-than-32-chars", func(func() string) {
		if _, body, _ := sessionRequest(t, base+"/read", cookie); body != "empty" {
			t.Fatalf("GET /read under another AUTH_SECRET = %q, want empty", body)
		}
	})
	runSessionService(t, executable, port, "", func(logs func() string) {
		status, _, _ := sessionRequest(t, base+"/write", "")
		if status != http.StatusInternalServerError {
			t.Fatalf("GET /write without AUTH_SECRET = %d, want 500", status)
		}
		want := "it reads the environment variable AUTH_SECRET, which is not set"
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(logs(), want) {
			if time.Now().After(deadline) {
				t.Fatalf("the executable did not log %q:\n%s", want, logs())
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
}

// compileSessionService compiles a service listening on port whose
// conf/.env.yaml reads the session secret from AUTH_SECRET, with a route that
// writes a session and one that reads it, and removes its conf/ directory, as
// an image holds none. It answers the executable.
func compileSessionService(t *testing.T, bun string, port int) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "api")
	files := map[string]string{
		"package.json": `{"name":"api","private":true,"main":"src/main.ts","exports":{"./serve":"src/serve.ts"}}`,
		"src/main.ts": "import { application, cookies, http } from '@putnami/application';\n" +
			"export const app = () =>\n" +
			"  application().use(\n" +
			"    http()\n" +
			"      .get('/write', () => {\n" +
			"        cookies().set('session', 'signed-in');\n" +
			"        return 'written';\n" +
			"      })\n" +
			"      .get('/read', () => cookies().get('session') ?? 'empty'),\n" +
			"  );\n",
		"src/serve.ts":   "import { bootstrapServe } from '@putnami/application';\nimport { app } from './main';\nawait bootstrapServe(app);\n",
		"conf/.env.yaml": fmt.Sprintf("putnami:\n  port: %d\nsession:\n  cookieSecret: ${AUTH_SECRET}\n", port),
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
	if err := os.RemoveAll(filepath.Join(project, "conf")); err != nil {
		t.Fatal(err)
	}
	return executables[0]
}

// runSessionService runs executable from an empty directory with AUTH_SECRET
// set to authSecret, or unset when it is empty, waits until it listens on
// port, calls use with a reader of its output so far, and stops it.
func runSessionService(t *testing.T, executable string, port int, authSecret string, use func(logs func() string)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := stdexec.CommandContext(ctx, executable)
	cmd.Dir = t.TempDir()
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "PORT", "NODE_ENV", "APP_ENV", "K_SERVICE", "CONFIG_DATA", "PUTNAMI_PROJECT_ROOT", "PWD", "AUTH_SECRET":
			continue
		}
		env = append(env, kv)
	}
	if authSecret != "" {
		env = append(env, "AUTH_SECRET="+authSecret)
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
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	lines := make(chan string, 256)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	var output []string
	drain := func() string {
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					return strings.Join(output, "\n")
				}
				output = append(output, line)
			default:
				return strings.Join(output, "\n")
			}
		}
	}
	want := fmt.Sprintf("listening http://localhost:%d", port)
	for !strings.Contains(drain(), want) {
		select {
		case <-ctx.Done():
			t.Fatalf("the executable never listened on %d:\n%s", port, drain())
		case line, ok := <-lines:
			if !ok {
				t.Fatalf("the executable exited before it listened:\n%s", strings.Join(output, "\n"))
			}
			output = append(output, line)
		}
	}
	use(drain)
}

// sessionRequest sends GET url with the Cookie header cookie, when not empty,
// and answers the status, the body and the first Set-Cookie header.
func sessionRequest(t *testing.T, url, cookie string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	// A direct call: the executable listens on localhost, behind no proxy.
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 10 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(body), res.Header.Get("Set-Cookie")
}
