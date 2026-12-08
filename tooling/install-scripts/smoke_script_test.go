package installscript

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

var smokeNeutralEnvironment = []string{
	"AWS_PROFILE",
	"AWS_CONFIG_FILE",
	"AWS_SHARED_CREDENTIALS_FILE",
	"NODE_AUTH_TOKEN",
	"BUN_AUTH_TOKEN",
	"BUN_SENTINEL_FUTURE",
	"SSH_AUTH_SOCK",
	"GIT_ASKPASS",
	"SSH_ASKPASS",
	"BASH_ENV",
	"ENV",
	"GIT_CONFIG_PARAMETERS",
	"PUTNAMI_HOME",
	"PUTNAMI_INSTALL_DIR",
	"PUTNAMI_WORKSPACE_ROOT",
	"PUTNAMI_EXTENSION_CACHE_DIR",
	"PUTNAMI_EXTENSION_CACHE_ROOT",
	"PUTNAMI_CACHE_ROOT",
	"PUTNAMI_GO_CACHE_DIR",
	"PUTNAMI_PROFILE",
	"PUTNAMI_UNSAFE_INSTALL",
	"PUTNAMI_DOWNLOAD_URL",
	"PUTNAMI_EXPECTED_SHA256",
	"PUTNAMI_VARIANT",
	"PUTNAMI_NO_AUTO_INSTALL",
	"PUTNAMI_OUTPUT",
	"PUTNAMI_SENTINEL_FUTURE",
	"NPM_CONFIG_REGISTRY",
	"NPM_CONFIG_SENTINEL_FUTURE",
}

var smokeExpectedEnvironment = map[string]string{
	"GIT_CONFIG_COUNT":           "0",
	"PUTNAMI_TELEMETRY":          "off",
	"PUTNAMI_TELEMETRY_ENDPOINT": "",
	"DO_NOT_TRACK":               "1",
}

// The release smoke is the only thing that runs the public golden path end to
// end against released artifacts. These tests point both public URLs at a local
// server through the documented overrides so a broken leg is caught before a
// release depends on it, not for the first time during one.
//
// The stub CLI answers --version and fails everything else, so each run stops at
// the init leg. Reaching the init leg is the assertion: it proves the channel,
// install, discovery, and stamp legs all passed against a real install.sh run.

func smokeScriptPath(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test file")
	}
	script := filepath.Join(filepath.Dir(thisFile), "..", "cli", "scripts", "smoke-check-release.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("smoke-check-release.sh not found: %v", err)
	}
	return script
}

// stubCLIVersionOnly answers --version and refuses everything else, so the smoke
// stops at its first real CLI command instead of waiting out the serve deadline.
func stubCLIVersionOnly() []byte {
	return []byte("#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then\n" +
		"  echo \"Putnami   " + stubVersion + "\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo \"stub cli: $* is not implemented\" >&2\n" +
		"exit 3\n")
}

func stubCLIWithNoisyInitFailure(version string) []byte {
	return []byte("#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then\n" +
		"  echo \"Putnami   " + stubVersion + "\"\n" +
		"  exit 0\n" +
		"fi\n" +
		"i=0\n" +
		"while [ \"$i\" -lt 250 ]; do echo \"diagnostic-$i\"; i=$((i + 1)); done\n" +
		"printf '%300000s\\n' x\n" +
		"exit 3\n")
}

func TestSmokeScriptPinsExactPublicCommands(t *testing.T) {
	script, err := os.ReadFile(smokeScriptPath(t))
	if err != nil {
		t.Fatal(err)
	}
	text := string(script)
	for _, command := range []string{
		"curl -fsSL https://putnami.dev/install.sh | bash",
		"putnami init --project webapp --extension ts --template typescript-web",
		"putnami serve webapp",
		`curl -fsSL "https://putnami.dev/install.sh?run=${run_command}" | bash`,
	} {
		if !strings.Contains(text, command) {
			t.Fatalf("release smoke does not execute exact public command %q", command)
		}
	}
	if strings.Contains(text, "workspace init --workspace release-smoke") || strings.Contains(text, "--extension go") {
		t.Fatal("release smoke still substitutes the old Go workspace path")
	}
}

// stubBunDir returns a directory whose `bun` reports the smoke gate's minimum
// version, keeping the leg tests hermetic w.r.t. the host machine's bun.
func stubBunDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bun"), []byte("#!/bin/sh\necho 1.4.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func runSmoke(t *testing.T, registryURL string) result {
	t.Helper()
	return runSmokeWithInstallerURL(t, registryURL, registryURL+"/install.sh", "")
}

func runSmokeWithInstallerURL(t *testing.T, registryURL, installerURL, diagnosticsDir string) result {
	t.Helper()
	return runSmokeFrom(t, registryURL, installerURL, diagnosticsDir, t.TempDir())
}

func runSmokeFrom(t *testing.T, registryURL, installerURL, diagnosticsDir, launchDir string, extra ...string) result {
	t.Helper()
	return runSmokeOnChannel(t, "latest", registryURL, installerURL, diagnosticsDir, launchDir, extra...)
}

// smokeChannelEnv tells the stub CLI which channel the smoke was started on,
// so the stub can require that the smoke handed it that channel. The smoke
// clears every PUTNAMI_ variable and keeps this one.
const smokeChannelEnv = "SMOKE_TEST_CHANNEL"

// runSmokeOnChannel runs the smoke against channel. The caller's
// PUTNAMI_CHANNEL reaches the smoke, which must replace it with channel.
func runSmokeOnChannel(t *testing.T, channel, registryURL, installerURL, diagnosticsDir, launchDir string, extra ...string) result {
	t.Helper()
	cmd := exec.Command("bash", smokeScriptPath(t), channel)
	cmd.Dir = launchDir
	smokePath := os.Getenv("SMOKE_TEST_PATH")
	if smokePath == "" {
		// The prerequisites leg gates on the workspace's Bun floor before any
		// other leg runs. These tests assert the legs that FOLLOW, so they must
		// not depend on the host machine's bun meeting the floor — a stub
		// reporting the floor version goes first on the PATH. The floor gate
		// itself is covered by the tests that set SMOKE_TEST_PATH.
		smokePath = stubBunDir(t) + string(os.PathListSeparator) + os.Getenv("PATH")
	}
	cmd.Env = []string{
		"PATH=" + smokePath,
		"HOME=" + launchDir,
		"SHELL=/bin/sh",
		"PUTNAMI_REGISTRY_URL=" + registryURL,
		"SMOKE_INSTALL_URL=" + installerURL,
		"SMOKE_DIAGNOSTICS_DIR=" + diagnosticsDir,
		"GO_WANT_SMOKE_CLI_HELPER=" + os.Getenv("GO_WANT_SMOKE_CLI_HELPER"),
		// One attempt: a local registry either answers or it does not, and the
		// default retry budget spends 50s proving it.
		"SMOKE_RETRIES=1",
		"SMOKE_STARTUP_TIMEOUT=5",
		smokeChannelEnv + "=" + channel,
		"PUTNAMI_CHANNEL=" + os.Getenv("PUTNAMI_CHANNEL"),
	}
	for _, name := range smokeNeutralEnvironment {
		cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
	}
	for name := range smokeExpectedEnvironment {
		cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
	}
	cmd.Env = append(cmd.Env, "SMOKE_TEST_HTTP_STATUS="+os.Getenv("SMOKE_TEST_HTTP_STATUS"))
	cmd.Env = append(cmd.Env, "SMOKE_TEST_NPM_AUTH="+os.Getenv("SMOKE_TEST_NPM_AUTH"))
	cmd.Env = append(cmd.Env, "SMOKE_TEST_MCP_JSON="+os.Getenv("SMOKE_TEST_MCP_JSON"))
	cmd.Env = append(cmd.Env, smokeServeStateEnv+"="+os.Getenv(smokeServeStateEnv))
	// extra comes last, so it wins over anything above (os/exec keeps the last
	// value of a duplicated key). It lets a test that runs in parallel set what
	// the others read from the process environment.
	cmd.Env = append(cmd.Env, extra...)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run smoke-check-release.sh: %v\n%s", err, out)
		}
	}
	return result{exitCode: code, output: string(out)}
}

func TestSmokeNamesMissingBunBeforeFetchingTheChannel(t *testing.T) {
	requireBash(t)
	bin := t.TempDir()
	for _, name := range []string{"head", "mkdir", "mktemp", "rm", "tr", "uname"} {
		target, err := exec.LookPath(name)
		if err != nil {
			t.Fatalf("locate prerequisite %s: %v", name, err)
		}
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatalf("link prerequisite %s: %v", name, err)
		}
	}
	t.Setenv("SMOKE_TEST_PATH", bin)

	res := runSmoke(t, "http://127.0.0.1:1")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed without Bun:\n%s", res.output)
	}
	if !res.contains("::error::prerequisites leg:") || !res.contains("Bun v1.4.0 or later") {
		t.Fatalf("smoke did not name the missing Bun prerequisite:\n%s", res.output)
	}
	if res.contains("smoke: GET") {
		t.Fatalf("smoke fetched the release channel before checking Bun:\n%s", res.output)
	}
}

func TestSmokeRejectsBunOlderThanTheWebGoldenPathMinimum(t *testing.T) {
	requireBash(t)
	bin := t.TempDir()
	for _, name := range []string{"head", "mkdir", "mktemp", "rm", "tr", "uname"} {
		target, err := exec.LookPath(name)
		if err != nil {
			t.Fatalf("locate prerequisite %s: %v", name, err)
		}
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatalf("link prerequisite %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "bun"), []byte("#!/bin/sh\necho 1.3.14\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMOKE_TEST_PATH", bin)

	res := runSmoke(t, "http://127.0.0.1:1")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed with Bun 1.3.14:\n%s", res.output)
	}
	if !res.contains("reports unsupported version '1.3.14'") || !res.contains("Bun v1.4.0 or later") {
		t.Fatalf("smoke did not enforce the TypeScript web Bun minimum:\n%s", res.output)
	}
	if res.contains("smoke: GET") {
		t.Fatalf("smoke fetched the release channel before validating Bun's version:\n%s", res.output)
	}
}

func serveInstaller(t *testing.T, script []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/install.sh" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(script)
	}))
	t.Cleanup(server.Close)
	return server
}

func fullGoldenPathStub(t *testing.T) []byte {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return []byte("#!/bin/sh\nexec " + shellQuote(executable) +
		" -test.run=^TestSmokeCLIHelperProcess$ -- \"$@\"\n")
}

// TestSmokeCLIHelperProcess is re-executed through the installed stub binary.
// It accepts only the argv the public contract requires, authors the minimum
// complete generated state the smoke asserts, and serves a real HTTP listener
// after printing the result document the CLI prints once its member is ready.
func TestSmokeCLIHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_SMOKE_CLI_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, arg := range args {
		if arg == "--" {
			args = args[i+1:]
			break
		}
	}
	joined := strings.Join(args, "\x00")
	for _, name := range smokeNeutralEnvironment {
		want := ""
		if name == "PUTNAMI_OUTPUT" && joined == "serve\x00webapp" {
			want = "jsonl"
		}
		if got := os.Getenv(name); got != want {
			t.Fatalf("credential or shell-hook environment %s reached golden-path helper: %q", name, got)
		}
	}
	for name, want := range smokeExpectedEnvironment {
		if got := os.Getenv(name); got != want {
			t.Fatalf("golden-path helper environment %s = %q, want %q", name, got, want)
		}
	}
	// The smoke hands every command the channel it was started on: init reads
	// it, and a value the caller exported never reaches the golden path.
	if got, want := os.Getenv("PUTNAMI_CHANNEL"), os.Getenv(smokeChannelEnv); got != want {
		t.Fatalf("golden-path helper received PUTNAMI_CHANNEL %q, want the smoke's channel %q", got, want)
	}
	if shell := filepath.Base(os.Getenv("SHELL")); shell != "bash" {
		t.Fatalf("golden-path helper received SHELL %q, want resolved Bash", os.Getenv("SHELL"))
	}
	switch joined {
	case "--version":
		_, _ = os.Stdout.WriteString("Putnami   " + stubVersion + "\n")
		return
	case "init\x00--project\x00webapp\x00--extension\x00ts\x00--template\x00typescript-web":
		writeGoldenPathFixture(t)
		_, _ = os.Stdout.WriteString("  ✓ Workspace ready: smoke\n")
		return
	case "workspace\x00describe\x00--output=jsonl":
		_, _ = os.Stdout.WriteString("{\"workspace\":{\"name\":\"smoke\"}}\n")
		return
	case "projects\x00describe\x00webapp\x00--output=jsonl":
		_, _ = os.Stdout.WriteString("{\"project\":{\"name\":\"webapp\",\"extensions\":[\"@putnami/typescript\"]}}\n")
		return
	case "extensions\x00list\x00--output=jsonl":
		_, _ = os.Stdout.WriteString("{\"name\":\"@putnami/typescript\",\"version\":\"1.2.3\"}\n")
		return
	case "build\x00--projects\x00webapp\x00--plan\x00--output=jsonl":
		_, _ = os.Stdout.WriteString("{\"plan\":{\"projects\":[\"webapp\"],\"command\":\"build\"}}\n")
		return
	case "serve\x00webapp":
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_, _ = os.Stdout.WriteString(smokeServeDocument("webapp", port) + "\n")
		httpStatus := http.StatusOK
		if configured := os.Getenv("SMOKE_TEST_HTTP_STATUS"); configured != "" {
			httpStatus, err = strconv.Atoi(configured)
			if err != nil {
				t.Fatalf("invalid helper HTTP status %q: %v", configured, err)
			}
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(httpStatus)
			_, _ = w.Write([]byte(firstUseStarterPage))
		})
		next, handOver := stopHandovers[os.Getenv(smokeStopHandoverEnv)]
		if !handOver {
			_ = http.Serve(listener, handler)
			return
		}
		// A starter that does not end with its stop: on TERM the socket passes
		// to a process of another group, which answers on the same port.
		go func() { _ = http.Serve(listener, handler) }()
		terminated := make(chan os.Signal, 1)
		signal.Notify(terminated, syscall.SIGTERM)
		<-terminated
		if err := handOverListener(listener, next); err != nil {
			t.Fatal(err)
		}
		return
	case "extensions\x00install\x00--user\x00@putnami/observe@" + os.Getenv(smokeChannelEnv):
		if os.Getenv("SMOKE_TEST_OBSERVE_INSTALL_EXIT") != "" {
			_, _ = os.Stdout.WriteString("the channel does not hold @putnami/observe\n")
			os.Exit(1)
		}
		return
	case "extensions\x00install\x00--user\x00@putnami/cloud@" + os.Getenv(smokeChannelEnv):
		return
	case "observe\x00--base\x00HEAD~1\x00--evidence\x00observe-evidence.json":
		if os.Getenv("SMOKE_TEST_OBSERVE_EXIT") != "" {
			_, _ = os.Stdout.WriteString("observe cannot read the repository\n")
			os.Exit(1)
		}
		writeSmokeObserveEvidence(t)
		return
	case "extensions\x00install\x00--user\x00--latest\x00" + smokeRunExtension:
		_, _ = os.Stdout.WriteString("  ✓ Pinned " + smokeRunExtension + " for this user\n")
		return
	case smokeRunCommand:
		// The run leg's caller is a fresh git directory, never the workspace.
		if info, err := os.Stat(".git"); err != nil || !info.IsDir() {
			t.Fatalf("putnami %s ran outside the run leg's git directory", smokeRunCommand)
		}
		if os.Getenv("SMOKE_TEST_RUN_DIRTY") == "1" {
			if err := os.WriteFile("stray-output.txt", []byte("written by the command\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_, _ = os.Stdout.WriteString("putnami " + smokeRunCommand + " ran\n")
		if configured := os.Getenv("SMOKE_TEST_RUN_EXIT"); configured != "" {
			code, err := strconv.Atoi(configured)
			if err != nil {
				t.Fatalf("invalid helper exit status %q: %v", configured, err)
			}
			os.Exit(code)
		}
		return
	default:
		t.Fatalf("unexpected golden-path argv: %q", args)
	}
}

// writeSmokeObserveEvidence writes what `putnami observe --evidence` writes for
// the head commit, or a document of another commit under
// SMOKE_TEST_OBSERVE_WRONG_HEAD.
func writeSmokeObserveEvidence(t *testing.T) {
	t.Helper()
	head, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.TrimSpace(string(head))
	if os.Getenv("SMOKE_TEST_OBSERVE_WRONG_HEAD") != "" {
		sha = strings.Repeat("0", len(sha))
	}
	document := fmt.Sprintf("{\n  \"subject\": {\n    \"sha\": %q\n  }\n}\n", sha)
	if err := os.WriteFile("observe-evidence.json", []byte(document), 0o644); err != nil {
		t.Fatal(err)
	}
}

// smokeStopHandoverEnv makes the stub starter hand its port to another process
// when it is stopped. Its value names a successor of stopHandovers: the orphan
// starter, an unrelated service, or a sibling stub of this package.
const smokeStopHandoverEnv = "SMOKE_TEST_STOP_HANDOVER"

// smokeServeStateEnv selects the first result document the stub prints for
// `putnami serve`: its member ready (default), its member down, a start that
// failed as a whole (failure), or its member ready behind an excluded project
// on another address (excluded).
const smokeServeStateEnv = "SMOKE_TEST_SERVE_STATE"

// smokeServeDocument is the first result document `putnami serve <project>`
// prints on stdout under PUTNAMI_OUTPUT=jsonl, once its member is ready or has
// failed (tooling/dev/doc/01-workload-qualification.md). Its shape is the line
// the published CLI printed in the release smoke on 2026-12-04, with the
// member's address on port.
func smokeServeDocument(project string, port int) string {
	member := fmt.Sprintf(`{"project":"/%[1]s","address":"http://127.0.0.1:%[2]d","urls":["http://%[1]s.localhost:3000/"],"backendPort":%[3]d,"state":"ready","selected":true,"watch":true,"databases":[],"configSections":[],"readyMs":136}`, project, port, port+1)
	excluded := `[]`
	switch os.Getenv(smokeServeStateEnv) {
	case "down":
		member = fmt.Sprintf(`{"project":"/%[1]s","address":"http://127.0.0.1:%[2]d","urls":["http://%[1]s.localhost:3000/"],"backendPort":0,"state":"down","selected":true,"watch":true,"databases":[],"configSections":[],"readyMs":0,"failure":{"code":"serve.prepare_failed","phase":"prepare","message":"the serve run's step /%[1]s:serve~generate failed before the serve step started (failed)"}}`, project, port)
	case "failure":
		return `{"protocolVersion":2,"command":"serve","status":"failure","exitCode":1,"data":{"code":"serve.nothing_to_serve","phase":"plan"},"error":{"code":"serve.nothing_to_serve","message":"no selected project is serveable"}}`
	case "excluded":
		excluded = fmt.Sprintf(`[{"project":"/upstream","address":"http://127.0.0.1:%d","urls":["http://upstream.localhost:3000/"],"command":"putnami serve upstream"}]`, port+2)
	}
	return fmt.Sprintf(`{"protocolVersion":2,"command":"serve","status":"success","exitCode":0,"data":{"id":"9d8e326ea9c54bd7","run":"primary","front":"http://localhost:3000/","selected":["/%s"],"skipped":[],"excluded":%s,"members":[%s],"isolation":"none"}}`, project, excluded, member)
}

func writeGoldenPathFixture(t *testing.T) {
	t.Helper()
	if err := writeFixture(goldenPathFixture()); err != nil {
		t.Fatal(err)
	}
}

// goldenPathFixture is the minimum complete state `putnami init --project
// webapp --extension ts` generates, by workspace-relative path.
func goldenPathFixture() map[string]string {
	npmrc := "@putnami:registry=https://npm.putnami.dev\n"
	if os.Getenv("SMOKE_TEST_NPM_AUTH") == "1" {
		npmrc += "//npm.putnami.dev/:_authToken=must-not-be-persisted\n"
	}
	// Putnami writes the guidance block into the entrypoints and registers no
	// MCP server (ADR putnami-serves-no-mcp-server).
	files := map[string]string{
		"putnami.workspace.json": `{"name":"smoke","extensions":["@putnami/typescript"],"templates":["typescript-web"],"includes":["webapp"]}`,
		"putnami.lock.json":      `{"version":4,"extensions":{"@putnami/typescript":{"version":"1.2.3"}},"templates":{"typescript-web":{"version":"1.2.3"}}}`,
		"package.json":           `{"name":"smoke","private":true,"workspaces":["webapp"]}`,
		"bun.lock":               "lockfileVersion = 1\n",
		".npmrc":                 npmrc,
		"CLAUDE.md":              "# CLAUDE.md\n\n@AGENTS.md\n",
		"AGENTS.md":              "# AGENTS.md\n\nThis is a Putnami workspace.\n",
		"webapp/putnami.json":    `{"name": "webapp","extensions":["@putnami/typescript"]}`,
		"webapp/package.json":    `{"name":"webapp"}`,
	}
	// SMOKE_TEST_MCP_JSON=1 makes the stub init write the registration an
	// earlier release wrote, which the smoke must reject.
	if os.Getenv("SMOKE_TEST_MCP_JSON") == "1" {
		files[".mcp.json"] = `{"mcpServers":{"putnami":{"command":"putnami","args":["mcp"]}}}`
	}
	return files
}

// writeFixture writes each file, with a final newline, relative to the
// working directory.
func writeFixture(files map[string]string) error {
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func TestSmokeRejectsGeneratedPackageRegistryCredentials(t *testing.T) {
	requireBash(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	t.Setenv("SMOKE_TEST_NPM_AUTH", "1")
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	res := runSmoke(t, server.URL)
	if res.exitCode == 0 {
		t.Fatalf("smoke accepted generated package-registry credentials:\n%s", res.output)
	}
	if !res.contains("::error::init leg:") || !res.contains("authentication directive _authToken") {
		t.Fatalf("smoke did not reject generated credentials without printing their value:\n%s", res.output)
	}
	if res.contains("must-not-be-persisted") {
		t.Fatalf("smoke printed the rejected credential value:\n%s", res.output)
	}
}

// The release smoke rejects an init that writes .mcp.json. The CLI tests prove
// that init writes none; a second project proving the same check would make
// its observation a duplicate, which the spec gate refuses.
func TestSmokeRejectsAnInitThatWritesAnMCPRegistration(t *testing.T) {
	requireBash(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	t.Setenv("SMOKE_TEST_MCP_JSON", "1")
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	res := runSmoke(t, server.URL)
	if res.exitCode == 0 {
		t.Fatalf("smoke accepted an init that wrote .mcp.json:\n%s", res.output)
	}
	if !res.contains("::error::init leg: init wrote .mcp.json") {
		t.Fatalf("smoke did not name the .mcp.json that init wrote:\n%s", res.output)
	}
}

func TestSmokeInstallsThroughTheInstallerAndDiscoversTheCommand(t *testing.T) {
	requireBash(t)
	body := stubCLIVersionOnly()
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	res := runSmoke(t, server.URL)

	for _, want := range []string{
		"resolved " + stubVersion + ", advertised sha256:" + sha256Hex(body) + ", bytes match",
		"installer verified the download against the advertised digest",
		"smoke: discovered ",
		"installed binary reports " + stubVersion,
	} {
		if !res.contains(want) {
			t.Fatalf("smoke did not report %q:\n%s", want, res.output)
		}
	}
	// The stub cannot initialize a workspace, so the run must stop there — and it
	// must say which leg failed rather than which command did.
	if !res.contains("::error::init leg:") {
		t.Fatalf("smoke did not fail at the init leg with an ::error:: line:\n%s", res.output)
	}
	if res.exitCode == 0 {
		t.Fatalf("smoke passed with a CLI that cannot initialize anything:\n%s", res.output)
	}
}

func TestSmokeRunsExactTypeScriptGoldenPathThroughHTTPAndCleanStop(t *testing.T) {
	requireBash(t)
	requireGit(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	hook := filepath.Join(t.TempDir(), "shell-hook")
	if err := os.WriteFile(hook, []byte(":\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range smokeNeutralEnvironment {
		value := "must-not-reach-golden-path"
		if name == "BASH_ENV" || name == "ENV" {
			value = hook
		}
		t.Setenv(name, value)
	}
	for name := range smokeExpectedEnvironment {
		t.Setenv(name, "must-not-reach-golden-path")
	}
	// A latest smoke hands init latest, whatever the caller exported.
	t.Setenv("PUTNAMI_CHANNEL", "must-not-reach-golden-path")
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	res := runSmoke(t, server.URL)
	if res.exitCode != 0 {
		t.Fatalf("full golden path failed (exit %d):\n%s", res.exitCode, res.output)
	}
	for _, want := range []string{
		"curl -fsSL " + server.URL + "/install.sh | bash",
		"putnami init --project webapp --extension ts --template typescript-web",
		"generated workspace, webapp, locks and extension verified, no .mcp.json written; build plan validates",
		"putnami serve webapp",
		"smoke: GET http://127.0.0.1:",
		"no process of the smoke runs after clean stop",
		"HTTP → clean stop",
	} {
		if !res.contains(want) {
			t.Fatalf("full golden path did not report %q:\n%s", want, res.output)
		}
	}
	// The run leg is opt-in through SMOKE_RUN_COMMAND.
	if res.contains("?run=") || res.contains("→ run ") {
		t.Fatalf("the run leg ran without SMOKE_RUN_COMMAND:\n%s", res.output)
	}
}

// The shutdown leg fails when a process of the smoke still runs after the stop,
// whatever the port serves, and passes when a listener outside the smoke took
// the freed port, even one that serves the starter's own page.
func TestSmokeShutdownLegTellsAnOrphanFromAnotherListenerOnTheFreedPort(t *testing.T) {
	requireBash(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	orphan := runSmokeFrom(t, server.URL, server.URL+"/install.sh", "", t.TempDir(), smokeStopHandoverEnv+"=go-stop-orphan")
	if orphan.exitCode == 0 || !orphan.contains("::error::shutdown leg: a process of the smoke still runs after the CLI exited; the starter may be orphaned") {
		t.Fatalf("the smoke accepted a starter that still runs after the stop (exit %d):\n%s", orphan.exitCode, orphan.output)
	}

	// The same orphan with a command line that names no path of the smoke, as a
	// host Bun running "./src/serve.ts" has: only its working directory, the
	// project directory, names the tree.
	if processDirectoryLookupAvailable() {
		byDirectory := runSmokeFrom(t, server.URL, server.URL+"/install.sh", "", t.TempDir(), smokeStopHandoverEnv+"=go-stop-orphan-cwd")
		if byDirectory.exitCode == 0 || !byDirectory.contains("::error::shutdown leg: a process of the smoke still runs after the CLI exited; the starter may be orphaned") || !byDirectory.contains(" cwd ") {
			t.Fatalf("the smoke accepted a starter that still runs in its tree after the stop (exit %d):\n%s", byDirectory.exitCode, byDirectory.output)
		}
	} else {
		t.Log("neither /proc nor lsof can read the working directory of a process here; the working-directory orphan is not checked")
	}

	for _, successor := range []string{"go-stop-port-reused", "go-stop-sibling-stub"} {
		other := runSmokeFrom(t, server.URL, server.URL+"/install.sh", "", t.TempDir(), smokeStopHandoverEnv+"="+successor)
		if other.exitCode != 0 || !other.contains("smoke: no process of the smoke runs after clean stop") || !other.contains("so another listener took it") {
			t.Fatalf("the smoke failed although only a listener outside the smoke answered after the stop (%s, exit %d):\n%s", successor, other.exitCode, other.output)
		}
	}
}

// smokeCandidateChannel is the immutable channel of a release candidate, as a
// tagged publish names it.
const smokeCandidateChannel = "tooling-v0.4.0"

// A candidate smoke hands its channel to init explicitly: the stub CLI, which
// accepts only the public argv, sees PUTNAMI_CHANNEL equal to the candidate
// channel on every command, in place of the value the caller exported. The
// init command line stays the public one, and the installer and the channel
// leg ask the registry for the same channel.
func TestSmokeHandsTheCandidateChannelToInit(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "release-smokes-hand-the-channel-to-init", "the-shell-smoke-hands-its-channel-to-init")
	requireBash(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	t.Setenv("PUTNAMI_CHANNEL", "must-not-reach-golden-path")
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	res := runSmokeOnChannel(t, smokeCandidateChannel, server.URL, server.URL+"/install.sh", "", t.TempDir())
	if res.exitCode != 0 {
		t.Fatalf("the golden path on %s failed (exit %d):\n%s", smokeCandidateChannel, res.exitCode, res.output)
	}
	for _, want := range []string{
		"smoke: putnami init --project webapp --extension ts --template typescript-web",
		"channel '" + smokeCandidateChannel + "'",
		"HTTP → clean stop",
	} {
		if !res.contains(want) {
			t.Fatalf("the golden path on %s did not report %q:\n%s", smokeCandidateChannel, want, res.output)
		}
	}
}

// The smoke exports the channel for init after it clears every PUTNAMI_
// variable and before the init leg, next to the variable that selects the
// channel for the installer, and the init command line carries no channel.
func TestSmokeScriptExportsTheChannelForInit(t *testing.T) {
	spectest.Proves(t, "cli/init-channel", "release-smokes-hand-the-channel-to-init", "the-shell-smoke-hands-its-channel-to-init")
	script, err := os.ReadFile(smokeScriptPath(t))
	if err != nil {
		t.Fatal(err)
	}
	text := string(script)
	cleared := strings.Index(text, `for putnami_env_name in "${!PUTNAMI_@}"; do`)
	installer := strings.Index(text, `export PUTNAMI_VERSION="$channel"`)
	exported := strings.Index(text, `export PUTNAMI_CHANNEL="$channel"`)
	initLeg := strings.Index(text, "putnami init --project webapp --extension ts --template typescript-web </dev/null")
	if cleared < 0 || installer < 0 || exported < 0 || initLeg < 0 {
		t.Fatalf("release smoke misses a pinned line: clear %d, PUTNAMI_VERSION %d, PUTNAMI_CHANNEL %d, init %d", cleared, installer, exported, initLeg)
	}
	if cleared >= exported || exported >= initLeg {
		t.Fatalf("release smoke exports PUTNAMI_CHANNEL at %d, want it after the PUTNAMI_ clear at %d and before the init leg at %d", exported, cleared, initLeg)
	}
	if strings.Count(text, "PUTNAMI_CHANNEL=") != 1 {
		t.Fatalf("release smoke sets PUTNAMI_CHANNEL %d times, want once", strings.Count(text, "PUTNAMI_CHANNEL="))
	}
	if strings.Contains(text, "putnami init --channel") || strings.Contains(text, "--extension ts --channel") {
		t.Fatal("release smoke passes the channel on the init command line; the public command takes it from PUTNAMI_CHANNEL")
	}
}

// The smoke reads the port of the member's address in serve's result
// document, not the first address of the line, which can be an excluded
// project's. A smoke that waits for another record times out here.
func TestSmokeReadsThePortOfTheMemberServeReportsReady(t *testing.T) {
	requireBash(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	for _, state := range []string{"", "excluded"} {
		t.Setenv(smokeServeStateEnv, state)
		body := fullGoldenPathStub(t)
		server := newRegistry(t, registryOptions{
			body:      body,
			integrity: "sha256:" + sha256Hex(body),
			resolved:  stubVersion,
		})

		res := runSmoke(t, server.URL)
		if res.exitCode != 0 || !res.contains("smoke: GET http://127.0.0.1:") {
			t.Fatalf("smoke did not read the member's port of document %q (exit %d):\n%s", state, res.exitCode, res.output)
		}
	}
}

// serve stays resident after a failed start, to retry on changes. The smoke
// fails on serve's first document, under the leg that broke, rather than
// wait out its deadline.
func TestSmokeFailsAtOnceWhenServeReportsTheStarterNotReady(t *testing.T) {
	requireBash(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	for state, want := range map[string]string{
		"down":    "::error::serve leg: serve reported webapp down before readiness",
		"failure": "::error::serve leg: serve reported webapp failed before readiness",
	} {
		t.Setenv(smokeServeStateEnv, state)
		body := fullGoldenPathStub(t)
		server := newRegistry(t, registryOptions{
			body:      body,
			integrity: "sha256:" + sha256Hex(body),
			resolved:  stubVersion,
		})

		res := runSmoke(t, server.URL)
		if res.exitCode == 0 || !res.contains(want) || res.contains("did not emit readiness") {
			t.Fatalf("smoke did not fail at once on document %q with %q (exit %d):\n%s", state, want, res.exitCode, res.output)
		}
	}
}

func TestSmokeRejectsRedirectAsSuccessfulHTTP(t *testing.T) {
	requireBash(t)
	t.Setenv("GO_WANT_SMOKE_CLI_HELPER", "1")
	t.Setenv("SMOKE_TEST_HTTP_STATUS", "302")
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	res := runSmoke(t, server.URL)
	if res.exitCode == 0 {
		t.Fatalf("smoke accepted a redirect as a successful HTTP response:\n%s", res.output)
	}
	if !res.contains("::error::http leg:") || !res.contains("HTTP 302") || !res.contains("expected an explicit 2xx response") {
		t.Fatalf("smoke did not reject the redirect at the HTTP leg:\n%s", res.output)
	}
}

func TestSmokeCapturesOnlyBoundedOptInFailureDiagnostics(t *testing.T) {
	requireBash(t)
	body := stubCLIWithNoisyInitFailure(stubVersion)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})
	diagnostics := t.TempDir()

	res := runSmokeWithInstallerURL(t, server.URL, server.URL+"/install.sh", diagnostics)
	if res.exitCode == 0 {
		t.Fatalf("version-only stub unexpectedly passed:\n%s", res.output)
	}
	target := filepath.Join(diagnostics, "latest-"+runtime.GOOS+"-"+runtime.GOARCH)
	data, err := os.ReadFile(filepath.Join(target, "init.log"))
	if err != nil {
		t.Fatalf("bounded init diagnostics were not persisted: %v\n%s", err, res.output)
	}
	if lines := strings.Count(string(data), "\n"); lines > 200 {
		t.Fatalf("persisted diagnostics contain %d lines, want at most 200", lines)
	}
	if len(data) > 256*1024 {
		t.Fatalf("persisted diagnostics contain %d bytes, want at most 256 KiB", len(data))
	}
	if !res.contains("bounded failure diagnostics written to") {
		t.Fatalf("smoke did not name the persisted diagnostic path:\n%s", res.output)
	}
}

func TestSmokeKeepsRelativeDiagnosticsOutsideTheRemovedWorkdir(t *testing.T) {
	requireBash(t)
	body := stubCLIVersionOnly()
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})
	launchDir := t.TempDir()

	res := runSmokeFrom(t, server.URL, server.URL+"/install.sh", "evidence", launchDir)
	if res.exitCode == 0 {
		t.Fatalf("version-only stub unexpectedly passed:\n%s", res.output)
	}
	path := filepath.Join(launchDir, "evidence", "latest-"+runtime.GOOS+"-"+runtime.GOARCH, "init.log")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("relative diagnostics did not survive temp-workdir cleanup at %s: %v\n%s", path, err, res.output)
	}
}

func TestSmokeFailsTheReleaseWhenNoDigestIsAdvertised(t *testing.T) {
	requireBash(t)
	body := stubCLIVersionOnly()
	server := newRegistry(t, registryOptions{body: body, resolved: stubVersion})

	res := runSmoke(t, server.URL)
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a release the installer would refuse:\n%s", res.output)
	}
	if !res.contains("::error::channel leg:") || !res.contains("advertised no SHA-256") {
		t.Fatalf("smoke did not name the missing digest at the channel leg:\n%s", res.output)
	}
}

func TestSmokeFailsTheReleaseWhenTheAdvertisedDigestDoesNotMatch(t *testing.T) {
	requireBash(t)
	body := stubCLIVersionOnly()
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + strings.Repeat("c", 64),
		resolved:  stubVersion,
	})

	res := runSmoke(t, server.URL)
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a release whose digest describes other bytes:\n%s", res.output)
	}
	if !res.contains("::error::channel leg:") || !res.contains("streamed bytes hashing to") {
		t.Fatalf("smoke did not name the digest disagreement:\n%s", res.output)
	}
}

// This check exists because of past releases that served a stale binary: the
// channel resolved a version, but the installed binary reported an older one.
func TestSmokeFailsTheReleaseOnAStaleStamp(t *testing.T) {
	requireBash(t)
	body := stubCLIVersionOnly()
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  "1.0.0-freshtag",
	})

	res := runSmoke(t, server.URL)
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a release serving a stale binary:\n%s", res.output)
	}
	// The installer refuses first, so the smoke reports the install leg and shows
	// the installer's own evidence.
	if !res.contains("::error::install leg:") {
		t.Fatalf("smoke did not fail at the install leg:\n%s", res.output)
	}
	if !res.contains("refusing to install a stale build") {
		t.Fatalf("smoke did not surface the installer's refusal:\n%s", res.output)
	}
}

// The smoke's privilege guard is only worth having if it fires. The real
// installer never escalates, so the guard is proved against a stand-in that
// does — otherwise a guard that stopped working would look identical to a
// release that behaved.
func TestSmokeFailsTheReleaseWhenTheInstallerEscalates(t *testing.T) {
	requireBash(t)
	body := stubCLIVersionOnly()
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	script := "#!/bin/bash\necho 'Integrity verified (sha256:deadbeef)'\nsudo ln -sf /bin/true \"$HOME/.local/bin/putnami\"\nexit 0\n"
	installer := serveInstaller(t, []byte(script))

	res := runSmokeWithInstallerURL(t, server.URL, installer.URL+"/install.sh", "")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed an installer that prompts for a password:\n%s", res.output)
	}
	if !res.contains("::error::install leg:") || !res.contains("escalated privileges") {
		t.Fatalf("smoke did not name the escalation:\n%s", res.output)
	}
	if !res.contains("sudo ln -sf") {
		t.Fatalf("smoke did not show what was attempted:\n%s", res.output)
	}
}

func TestSmokeFailsTheReleaseWhenTheChannelIs404(t *testing.T) {
	requireBash(t)
	// A server that answers nothing at the download path is what a past release
	// looked like: packaged every release, uploaded never.
	server := newRegistry(t, registryOptions{body: nil, statusCode: 404})

	res := runSmoke(t, server.URL)
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a channel that 404s:\n%s", res.output)
	}
	if !res.contains("::error::channel leg:") || !res.contains("was not published") {
		t.Fatalf("smoke did not name the unpublished channel:\n%s", res.output)
	}
}

// The stamp leg reads the installed binary's --version through a pipeline. Under
// `set -o pipefail` a binary that exits non-zero fails that pipeline and `set -e`
// kills the smoke immediately — no ::error:: line, and the ${reported:-<none>}
// fallback two lines down never runs, in exactly the case it was written for. A
// release that shipped an unrunnable binary would report an unexplained exit 1.
//
// Every other stub here exits 0 on --version, so the `|| true` that prevents this
// is invisible to them; removing it keeps them all green.
func TestSmokeNamesTheStampLegWhenTheBinaryCannotReportItsVersion(t *testing.T) {
	requireBash(t)
	body := []byte("#!/bin/sh\nexit 126\n")
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})

	res := runSmoke(t, server.URL)

	if res.exitCode == 0 {
		t.Fatalf("smoke passed a release whose binary cannot report its version:\n%s", res.output)
	}
	if !res.contains("::error::stamp leg:") {
		t.Fatalf("smoke failed without naming the stamp leg:\n%s", res.output)
	}
	if !res.contains("<none>") {
		t.Fatalf("smoke did not report the absent version as <none>:\n%s", res.output)
	}
}

// The optional run leg: SMOKE_RUN_COMMAND names a command the command map
// published next to the installer lists. The helper answers the pin for
// smokeRunExtension and the command itself.
const (
	smokeRunCommand   = "smoke-run"
	smokeRunExtension = "@putnami-test/smoke-run"
)

// runSmokeThroughObserveLeg runs the whole golden path, which ends with the
// observe leg. Each run takes seconds, so the observe tests run in parallel and
// pass their settings through extra.
func runSmokeThroughObserveLeg(t *testing.T, extra ...string) result {
	t.Helper()
	requireBash(t)
	requireGit(t)
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:      body,
		integrity: "sha256:" + sha256Hex(body),
		resolved:  stubVersion,
	})
	env := append([]string{"GO_WANT_SMOKE_CLI_HELPER=1"}, extra...)
	return runSmokeFrom(t, server.URL, server.URL+"/install.sh", "", t.TempDir(), env...)
}

func TestSmokeObservesAChangeInARepositoryWithoutAWorkspace(t *testing.T) {
	t.Parallel()
	res := runSmokeThroughObserveLeg(t)
	if res.exitCode != 0 {
		t.Fatalf("observe leg failed (exit %d):\n%s", res.exitCode, res.output)
	}
	for _, want := range []string{
		"smoke: putnami extensions install --user @putnami/observe@",
		"smoke: putnami extensions install --user @putnami/cloud@",
		"smoke: putnami observe --base HEAD~1 --evidence observe-evidence.json",
		"smoke: putnami observe wrote the evidence of ",
		"clean stop → observe on ",
	} {
		if !res.contains(want) {
			t.Fatalf("observe leg did not report %q:\n%s", want, res.output)
		}
	}
}

func TestSmokeFailsTheObserveLegWhenTheChannelLacksTheExtension(t *testing.T) {
	t.Parallel()
	res := runSmokeThroughObserveLeg(t, "SMOKE_TEST_OBSERVE_INSTALL_EXIT=1")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a channel without @putnami/observe:\n%s", res.output)
	}
	if !res.contains("::error::observe leg: the stable path cannot install @putnami/observe") {
		t.Fatalf("smoke did not name the missing extension at the observe leg:\n%s", res.output)
	}
}

func TestSmokeFailsTheObserveLegWhenObserveFails(t *testing.T) {
	t.Parallel()
	res := runSmokeThroughObserveLeg(t, "SMOKE_TEST_OBSERVE_EXIT=1")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a failing putnami observe:\n%s", res.output)
	}
	if !res.contains("::error::observe leg: putnami observe failed") {
		t.Fatalf("smoke did not name the failure at the observe leg:\n%s", res.output)
	}
}

func TestSmokeFailsTheObserveLegWhenTheEvidenceNamesAnotherCommit(t *testing.T) {
	t.Parallel()
	res := runSmokeThroughObserveLeg(t, "SMOKE_TEST_OBSERVE_WRONG_HEAD=1")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed the evidence of another commit:\n%s", res.output)
	}
	if !res.contains("::error::observe leg: the evidence document does not name the head commit") {
		t.Fatalf("smoke did not name the wrong evidence at the observe leg:\n%s", res.output)
	}
}

// runSmokeWithRunLeg runs the whole golden path plus the run leg for
// smokeRunCommand, against a registry whose command map lists it. Each run
// takes seconds, so the run-leg tests run in parallel and pass their settings
// through extra instead of the process environment.
func runSmokeWithRunLeg(t *testing.T, extra ...string) (result, *httptest.Server) {
	t.Helper()
	requireBash(t)
	requireGit(t)
	body := fullGoldenPathStub(t)
	server := newRegistry(t, registryOptions{
		body:       body,
		integrity:  "sha256:" + sha256Hex(body),
		resolved:   stubVersion,
		commandMap: commandMap(smokeRunCommand + " " + smokeRunExtension),
	})
	env := append([]string{"GO_WANT_SMOKE_CLI_HELPER=1", "SMOKE_RUN_COMMAND=" + smokeRunCommand}, extra...)
	return runSmokeFrom(t, server.URL, server.URL+"/install.sh", "", t.TempDir(), env...), server
}

func TestSmokeRunsTheOptionalRunScenarioInAnUntouchedDirectory(t *testing.T) {
	t.Parallel()
	res, server := runSmokeWithRunLeg(t)
	if res.exitCode != 0 {
		t.Fatalf("run leg failed (exit %d):\n%s", res.exitCode, res.output)
	}
	for _, want := range []string{
		"no process of the smoke runs after clean stop",
		`smoke: curl -fsSL "` + server.URL + `/install.sh?run=` + smokeRunCommand + `" | bash`,
		"putnami " + smokeRunCommand + " exited 0 and left ",
		"clean stop → observe → run " + smokeRunCommand + " on ",
	} {
		if !res.contains(want) {
			t.Fatalf("run leg did not report %q:\n%s", want, res.output)
		}
	}
}

func TestSmokeFailsTheRunScenarioWhenTheCommandWritesIntoTheCallerDirectory(t *testing.T) {
	t.Parallel()
	res, _ := runSmokeWithRunLeg(t, "SMOKE_TEST_RUN_DIRTY=1")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a command that wrote into its caller's directory:\n%s", res.output)
	}
	if !res.contains("::error::run leg:") || !res.contains("changed the directory it ran in") {
		t.Fatalf("smoke did not name the changed directory at the run leg:\n%s", res.output)
	}
	if !res.contains("stray-output.txt") {
		t.Fatalf("smoke did not show what changed:\n%s", res.output)
	}
}

func TestSmokeFailsTheRunScenarioWhenTheCommandFails(t *testing.T) {
	t.Parallel()
	res, _ := runSmokeWithRunLeg(t, "SMOKE_TEST_RUN_EXIT=4")
	if res.exitCode == 0 {
		t.Fatalf("smoke passed a command that exited 4:\n%s", res.output)
	}
	if !res.contains("::error::run leg: putnami "+smokeRunCommand+" through ") || !res.contains(" exited 4") {
		t.Fatalf("smoke did not name the command's exit status at the run leg:\n%s", res.output)
	}
}

func TestSmokeRejectsAnInvalidRunCommandBeforeFetchingTheChannel(t *testing.T) {
	t.Parallel()
	requireBash(t)
	res := runSmokeFrom(t, "http://127.0.0.1:1", "http://127.0.0.1:1/install.sh", "", t.TempDir(), "SMOKE_RUN_COMMAND=smoke;id")
	if res.exitCode == 0 {
		t.Fatalf("smoke accepted an invalid SMOKE_RUN_COMMAND:\n%s", res.output)
	}
	if !res.contains("::error::SMOKE_RUN_COMMAND must match") {
		t.Fatalf("smoke did not name the invalid SMOKE_RUN_COMMAND:\n%s", res.output)
	}
	if res.contains("smoke: GET") {
		t.Fatalf("smoke fetched the release channel before validating SMOKE_RUN_COMMAND:\n%s", res.output)
	}
}
