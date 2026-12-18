package compose

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

func TestResolvePort(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "per-project-flags-reach-the-selected-members",
		"port-sets-the-port-of-the-one-selected-member")
	web := &Project{ID: "/apps/web", Config: &wsproto.ProjectConfig{Options: map[string]map[string]any{"serve": {"port": float64(3911)}}}}
	api := &Project{ID: "/apps/api", Config: &wsproto.ProjectConfig{}}
	ws := &Workspace{Config: &wsproto.Config{}, Projects: []*Project{web, api}}
	one := Selection{Serveable: []string{"/apps/api", "/apps/web"}, Selected: []string{"/apps/web"}}
	cases := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{raw: "0", want: 0},
		{raw: " 4100 ", want: 4100},
		{raw: "-1", wantErr: true},
		{raw: "70000", wantErr: true},
		{raw: "http", wantErr: true},
	}
	for _, tc := range cases {
		got, err := resolvePort(tc.raw, ws, one)
		if (err != nil) != tc.wantErr || (!tc.wantErr && (got == nil || *got != tc.want)) {
			t.Errorf("resolvePort(%q) = %v, %v", tc.raw, got, err)
		}
	}
	// Without --port the member takes its derived port: options.serve.port
	// places no member of a system.
	if got, err := resolvePort("", ws, one); err != nil || got != nil {
		t.Errorf("resolvePort without --port = %v, %v; want none", got, err)
	}
	// A selected project that is not serveable takes no port: the one
	// serveable project takes --port.
	withClient := Selection{Serveable: []string{"/apps/web"}, Selected: []string{"/apps/api", "/apps/web"}}
	if got, err := resolvePort("4100", ws, withClient); err != nil || got == nil || *got != 4100 {
		t.Errorf("resolvePort with a skipped selection = %v, %v", got, err)
	}
}

func TestResolvePort_SeveralSelectedProjectsTakeEphemeralPortsAndRefusePort(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "per-project-flags-reach-the-selected-members",
		"port-with-several-selected-projects-is-refused")
	ws := &Workspace{Config: &wsproto.Config{}, Projects: []*Project{
		{ID: "/apps/web", Config: &wsproto.ProjectConfig{}}, {ID: "/apps/api", Config: &wsproto.ProjectConfig{}},
	}}
	sel := Selection{Serveable: []string{"/apps/api", "/apps/web"}, Selected: []string{"/apps/api", "/apps/web"}}
	if got, err := resolvePort("", ws, sel); err != nil || got != nil {
		t.Errorf("resolvePort without --port = %v, %v; want none", got, err)
	}
	_, err := resolvePort("4100", ws, sel)
	if err == nil || protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
		t.Errorf("resolvePort --port with two selected projects = %v, want a usage error", err)
	}
}

func TestResolveReadyTimeout(t *testing.T) {
	if got, err := resolveReadyTimeout(""); err != nil || got != DefaultReadyTimeout {
		t.Errorf("default = %s, %v", got, err)
	}
	if got, err := resolveReadyTimeout("2m"); err != nil || got != 2*time.Minute {
		t.Errorf("2m = %s, %v", got, err)
	}
	for _, raw := range []string{"0s", "-1s", "soon"} {
		if _, err := resolveReadyTimeout(raw); err == nil {
			t.Errorf("resolveReadyTimeout(%q) accepted", raw)
		}
	}
}

func TestParseServeArgs_KeepsTheVerbFlagsForTheMembers(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "per-project-flags-reach-the-selected-members",
		"the-selected-members-receive-the-verb-flags-and-the-profile")
	parsed, err := parseServeArgs([]string{"--race", "--port", "4100", "--args", "-v --fast", "--no-watch",
		"--ready-timeout=2m", "--entrypoint", "./cmd/api", "--reset-databases", "--inspect=9230"})
	if err != nil {
		t.Fatalf("parseServeArgs: %v", err)
	}
	if parsed.port != "4100" || parsed.readyTimeout != "2m" || parsed.watch || !parsed.resetDatabases {
		t.Errorf("own flags = %+v", parsed)
	}
	if want := []string{"--race", "--args", "-v --fast", "--entrypoint", "./cmd/api", "--inspect=9230"}; !reflect.DeepEqual(parsed.memberArgs, want) {
		t.Errorf("member args = %q, want %q", parsed.memberArgs, want)
	}
	// putnami hands a job flag's inline value as its own word, and binds the
	// word after a flag as its value: a boolean's value reads with the job
	// context's vocabulary, and no member receives it.
	for _, tc := range []struct {
		args         []string
		watch, reset bool
		forwarded    []string
	}{
		{[]string{"--reset-databases", "false", "--race"}, true, false, []string{"--race"}},
		{[]string{"--reset-databases", "true"}, true, true, nil},
		{[]string{"--reset-databases", "0"}, true, false, nil},
		{[]string{"--reset-databases", "no"}, true, false, nil},
		{[]string{"--reset-databases", "off", "--race"}, true, false, []string{"--race"}},
		{[]string{"--reset-databases", "1"}, true, true, nil},
		{[]string{"--reset-databases=off"}, true, false, nil},
		{[]string{"--no-watch", "true", "--race"}, false, false, []string{"--race"}},
		// putnami reads any --no-watch as watch off.
		{[]string{"--no-watch", "0"}, false, false, nil},
		// Every word after "--" is the members' own.
		{[]string{"--race", "--", "foo", "/apps/api", "--reset-databases"}, true, false, []string{"--race", "--", "foo", "/apps/api", "--reset-databases"}},
		{[]string{"--watch", "false", "--inspect"}, false, false, []string{"--inspect"}},
		{[]string{"--reset-databases", "--race"}, true, true, []string{"--race"}},
		{[]string{"--entrypoint", "./cmd/api", "--race", "false"}, true, false, []string{"--entrypoint", "./cmd/api", "--race", "false"}},
	} {
		parsed, err := parseServeArgs(tc.args)
		if err != nil || parsed.watch != tc.watch || parsed.resetDatabases != tc.reset || !reflect.DeepEqual(parsed.memberArgs, tc.forwarded) {
			t.Errorf("parseServeArgs(%q) = watch %t, reset %t, members %q, %v; want %t, %t, %q",
				tc.args, parsed.watch, parsed.resetDatabases, parsed.memberArgs, err, tc.watch, tc.reset, tc.forwarded)
		}
	}
	// A word that is no boolean after a boolean flag, or that no flag takes,
	// can only be a project written after a flag: refused before anything
	// starts, naming the fix.
	for _, args := range [][]string{
		{"--reset-databases", "/apps/api"},
		{"--reset-databases", "maybe"},
		{"--no-watch", "/apps/api"},
		{"/apps/api"},
		{"--reset-databases=maybe"},
	} {
		_, err := parseServeArgs(args)
		if err == nil || protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
			t.Errorf("parseServeArgs(%q) = %v, want a usage error", args, err)
		}
	}
	if _, err := parseServeArgs([]string{"--no-watch", "/apps/api"}); err == nil || !strings.Contains(err.Error(), "putnami serve /apps/api <flags>") {
		t.Errorf("a stray project word: %v, want the fix named", err)
	}
	for _, args := range [][]string{{"--reset-databases=FALSE"}, {"--reset-databases", "maybe"}} {
		if _, err := parseServeArgs(args); err == nil || !strings.Contains(err.Error(), "is not a boolean for --reset-databases") {
			t.Errorf("parseServeArgs(%q) = %v, want the value called no boolean", args, err)
		}
	}
	for _, args := range [][]string{{"--watch=false"}, {"--no-watch"}} {
		if parsed, err := parseServeArgs(args); err != nil || parsed.watch {
			t.Errorf("parseServeArgs(%q) = %+v, %v; want watch off", args, parsed, err)
		}
	}
	if parsed, err := parseServeArgs(nil); err != nil || !parsed.watch || parsed.resetDatabases || parsed.port != "" {
		t.Errorf("parseServeArgs() = %+v, %v; want the defaults", parsed, err)
	}
	for _, args := range [][]string{{"--port"}, {"--watch=maybe"}, {"--ready-timeout"}} {
		if _, err := parseServeArgs(args); err == nil {
			t.Errorf("parseServeArgs(%q) accepted", args)
		}
	}
}

func TestWriteStatus_StructuredAndHuman(t *testing.T) {
	status := Status{
		ID:       "0123456789abcdef",
		Selected: []string{"/apps/web"},
		Skipped:  []string{},
		Members: []memberStatus{{
			Project: "/apps/web", Address: "http://127.0.0.1:3000", BackendPort: 51234, State: StateReady, Selected: true,
			Databases: []string{"default"}, ConfigSections: []string{"clients", "database"}, ReadyMs: 412,
		}},
		Isolation: IsolationDatabase,
	}
	var structured bytes.Buffer
	if err := writeStatus(&structured, protocolcli.OutputJSONL, status, nil); err != nil {
		t.Fatalf("writeStatus jsonl: %v", err)
	}
	var envelope struct {
		Command           string                         `json:"command"`
		Status            string                         `json:"status"`
		Data              Status                         `json:"data"`
		WorkspaceWarnings []protocolcli.WorkspaceWarning `json:"workspaceWarnings"`
	}
	if err := json.Unmarshal(structured.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, structured.String())
	}
	if envelope.Command != CommandPath || envelope.Status != "success" || envelope.Data.Members[0].Address != "http://127.0.0.1:3000" {
		t.Errorf("envelope = %+v", envelope)
	}
	if strings.Count(structured.String(), "\n") != 1 {
		t.Errorf("a jsonl document spans more than one line: %q", structured.String())
	}
	if envelope.WorkspaceWarnings != nil || strings.Contains(structured.String(), "workspaceWarnings") {
		t.Errorf("an envelope without warnings carries the member: %q", structured.String())
	}

	// A status written with warnings carries them in the envelope, and the
	// human output does not change.
	warnings := []protocolcli.WorkspaceWarning{{Code: "workspace.jobs_ignored", Message: "project /apps/web declares jobs"}}
	var warned bytes.Buffer
	if err := writeStatus(&warned, protocolcli.OutputJSON, status, warnings); err != nil {
		t.Fatalf("writeStatus json with warnings: %v", err)
	}
	var warnedEnvelope struct {
		WorkspaceWarnings []protocolcli.WorkspaceWarning `json:"workspaceWarnings"`
	}
	if err := json.Unmarshal(warned.Bytes(), &warnedEnvelope); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, warned.String())
	}
	if !reflect.DeepEqual(warnedEnvelope.WorkspaceWarnings, warnings) {
		t.Errorf("workspaceWarnings = %+v, want %+v", warnedEnvelope.WorkspaceWarnings, warnings)
	}
	var plain, withWarnings bytes.Buffer
	_ = writeStatus(&plain, "", status, nil)
	_ = writeStatus(&withWarnings, "", status, warnings)
	if plain.String() != withWarnings.String() {
		t.Errorf("warnings changed the human output: %q vs %q", withWarnings.String(), plain.String())
	}

	var human bytes.Buffer
	if err := writeStatus(&human, "", status, nil); err != nil {
		t.Fatalf("writeStatus text: %v", err)
	}
	if !strings.Contains(human.String(), "/apps/web  http://127.0.0.1:3000  ready in 412ms  (clients, database)") {
		t.Errorf("human start output = %q", human.String())
	}
	status.Cleanup = &CleanupReport{State: CleanupPartial, Leftovers: []string{"database compose_x"}}
	human.Reset()
	if err := writeStatus(&human, "", status, nil); err != nil {
		t.Fatalf("writeStatus text exit: %v", err)
	}
	if !strings.Contains(human.String(), "cleanup partial") || !strings.Contains(human.String(), "left behind: database compose_x") {
		t.Errorf("human exit output = %q", human.String())
	}
}

func TestFailure_NamesTheCompositionAndItsCleanupButNoMemberOutput(t *testing.T) {
	composeErr := &Error{
		Code: CodeReadyTimeout, ID: "0123456789abcdef", Member: "/apps/web", Phase: PhaseReadiness,
		Message: "no typed ready event within 1s",
		Detail:  []string{"connect postgres://web:s3cret@127.0.0.1/web: refused"},
		Cleanup: &CleanupReport{State: CleanupPartial, Leftovers: []string{"database compose_0123456789abcdef_web_default"}},
	}
	var err error = composeErr
	data, ok := failureData(err).(failureDocument)
	if !ok {
		t.Fatalf("failure data = %#v", failureData(err))
	}
	if data.ID != composeErr.ID || data.Cleanup == nil || data.Cleanup.State != CleanupPartial || len(data.Cleanup.Leftovers) != 1 {
		t.Errorf("failure data = %+v, want the composition id and its teardown report", data)
	}
	encoded, _ := json.Marshal(data)
	for _, document := range []string{string(encoded), err.Error()} {
		if strings.Contains(document, "s3cret") {
			t.Errorf("a failure document carries member output: %s", document)
		}
	}

	var stderr bytes.Buffer
	writeDetail(&stderr, err, true)
	if stderr.Len() != 0 {
		t.Errorf("structured output printed member output: %q", stderr.String())
	}
	writeDetail(&stderr, err, false)
	if !strings.Contains(stderr.String(), "last output of /apps/web:\n  | connect postgres://web:s3cret@127.0.0.1/web: refused") {
		t.Errorf("text output stderr = %q, want the member output", stderr.String())
	}
}

// A reset drops data, so only the command line asks for one: a
// reset-databases a workspace option layer puts in the params is ignored.
func TestRun_AResetComesFromTheCommandLineOnly(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "databases-are-kept-per-worktree",
		"reset-databases-is-refused-on-a-provided-server")
	t.Setenv(providedDatabaseEnv, "postgres://127.0.0.1:1/shared")
	on := true
	ws := &Workspace{Config: &wsproto.Config{}}
	var stdout, stderr strings.Builder
	// The params say reset; the command line does not: no reset is read, so
	// no refusal, and the run stops at an empty selection.
	code := Run(Request{Workspace: ws, Flags: &ServeFlags{ResetDatabases: &on}, Stdout: &stdout, Stderr: &stderr})
	if strings.Contains(stderr.String(), "--reset-databases is refused") || code != protocolcli.ExitFailure {
		t.Errorf("an option-layer reset was read: exit %d, stderr %q", code, stderr.String())
	}
	stderr.Reset()
	code = Run(Request{Workspace: ws, Args: []string{"--reset-databases"}, Flags: &ServeFlags{ResetDatabases: &on}, Stdout: &stdout, Stderr: &stderr})
	if code != protocolcli.ExitUsage || !strings.Contains(stderr.String(), "--reset-databases is refused") {
		t.Errorf("a command-line reset: exit %d, stderr %q", code, stderr.String())
	}
}

// The human start output ends with the addresses a person or a program opens:
// the stable address on 127.0.0.1 of each selected member that is ready, then
// its shortest front URL, and a line that says the front's URL is an index, not
// an app; a secondary run names the stable address alone. The port a member's
// process listens on is never named. A member started only because a selected
// one needs it, and a member that is down, get no line.
func TestWriteStatus_EndsWithTheAddressToOpen(t *testing.T) {
	spectest.Proves(t, "tooling/local-system", "the-start-document-names-addresses-and-urls",
		"the-human-start-output-ends-with-the-address-to-open")
	web := memberStatus{
		Project: "/apps/web", Address: "http://127.0.0.1:25796", BackendPort: 34063, State: StateReady, Selected: true,
		URLs: []string{"http://web.apps.localhost:3000/", "http://web.localhost:3000/"},
	}
	provider := memberStatus{
		Project: "/apps/api", Address: "http://127.0.0.1:20473", State: StateReady,
		URLs: []string{"http://api.localhost:3000/"},
	}
	down := memberStatus{Project: "/apps/admin", Address: "http://127.0.0.1:28685", State: StateDown, Selected: true,
		URLs: []string{"http://admin.localhost:3000/"}}
	secondary := memberStatus{Project: "/apps/web", Address: "http://127.0.0.1:41000", State: StateReady, Selected: true}
	docs := memberStatus{Project: "/apps/docs", Address: "http://127.0.0.1:28700", State: StateReady, Selected: true,
		URLs: []string{"http://docs.localhost:3000/"}}
	for _, test := range []struct {
		name    string
		front   string
		members []memberStatus
		want    []string
	}{
		{"one member", "http://localhost:3000/", []memberStatus{provider, web}, []string{"  open http://127.0.0.1:25796  or  http://web.localhost:3000/", "  http://localhost:3000/ is an index of the members, not an app"}},
		{"a member that is down", "http://localhost:3000/", []memberStatus{web, down},
			[]string{"  open http://127.0.0.1:25796  or  http://web.localhost:3000/", "  http://localhost:3000/ is an index of the members, not an app"}},
		{"several members", "http://localhost:3000/", []memberStatus{web, docs},
			[]string{"  open http://127.0.0.1:25796  or  http://web.localhost:3000/  (/apps/web)",
				"  open http://127.0.0.1:28700  or  http://docs.localhost:3000/  (/apps/docs)", "  http://localhost:3000/ is an index of the members, not an app"}},
		{"a secondary run", "", []memberStatus{secondary}, []string{"  open http://127.0.0.1:41000"}},
		{"nothing ready", "http://localhost:3000/", []memberStatus{down}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var human bytes.Buffer
			status := Status{ID: "0123456789abcdef", Run: RunPrimary, Front: test.front, Members: test.members, Isolation: IsolationNone}
			if err := writeStatus(&human, "", status, nil); err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimRight(human.String(), "\n"), "\n")
			var opens []string
			for i, line := range lines {
				if strings.HasPrefix(line, "  open ") {
					opens = lines[i:]
					if lines[i-1] != "" {
						t.Errorf("no blank line before the address to open:\n%s", human.String())
					}
					break
				}
			}
			if !reflect.DeepEqual(opens, test.want) {
				t.Errorf("open lines = %q, want %q\n%s", opens, test.want, human.String())
			}
			if strings.Contains(strings.Join(opens, "\n"), "34063") {
				t.Errorf("the address to open names the backend port:\n%s", human.String())
			}
		})
	}
	var exit bytes.Buffer
	_ = writeStatus(&exit, "", Status{ID: "0123456789abcdef", Members: []memberStatus{web}, Cleanup: &CleanupReport{State: CleanupClean}}, nil)
	if strings.Contains(exit.String(), "open ") {
		t.Errorf("the exit output names an address to open: %q", exit.String())
	}
}
