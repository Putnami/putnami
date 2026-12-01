package workspacewarnings

import (
	"context"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/cli"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// TestServeUpReadsItsBooleanFlagsAsTheCLIHandsThem holds the seam between
// putnami and serve-up, the supervisor of putnami serve: putnami hands a job
// flag's inline value as its own word, so `--reset-databases=false` reaches
// serve-up as `--reset-databases false`, which must read as false. On a
// provided database server a reset is refused, so the refusal shows which
// value serve-up read; without a serveable project the run that goes on stops
// at serve.nothing_to_serve.
func TestServeUpReadsItsBooleanFlagsAsTheCLIHandsThem(t *testing.T) {
	repotest.Require(t)
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("PUTNAMI_TEST_PG_URL", "postgres://user:secret@127.0.0.1:1/shared")
	for _, tc := range []struct {
		name    string
		args    []string
		code    int
		refused bool
	}{
		{"reset inline false", []string{"serve", "/app", "--reset-databases=false", "--output=json"}, protocolcli.ExitFailure, false},
		{"reset as its own word", []string{"serve", "/app", "--reset-databases", "false", "--output=json"}, protocolcli.ExitFailure, false},
		{"reset inline true", []string{"serve", "/app", "--reset-databases=true", "--output=json"}, protocolcli.ExitUsage, true},
		{"reset", []string{"serve", "/app", "--reset-databases", "--output=json"}, protocolcli.ExitUsage, true},
		{"reset inline 0", []string{"serve", "/app", "--reset-databases=0", "--output=json"}, protocolcli.ExitFailure, false},
		{"reset inline off", []string{"serve", "/app", "--reset-databases=off", "--output=json"}, protocolcli.ExitFailure, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stdout, stderr := run(t, devWorkspace(t, false), tc.args...)
			refused := strings.Contains(stdout, "--reset-databases is refused")
			if code != tc.code || refused != tc.refused {
				t.Fatalf("exit %d (want %d), refused %t (want %t)\nstdout:\n%s\nstderr:\n%s", code, tc.code, refused, tc.refused, stdout, stderr)
			}
			if !tc.refused && !strings.Contains(stdout, "serve.nothing_to_serve") {
				t.Errorf("the run went on but did not stop at serve.nothing_to_serve:\n%s", stdout)
			}
		})
	}
}

// TestServeUpRefusesAProjectAfterAFlag holds that putnami serve refuses a
// project written after a boolean flag before the supervisor starts:
// putnami promotes only a leading project to the selector, so the word would
// otherwise be the flag's value, and the whole workspace would be served, or
// reset. The refusal names the project first.
func TestServeUpRefusesAProjectAfterAFlag(t *testing.T) {
	repotest.Require(t)
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	t.Setenv("DO_NOT_TRACK", "1")
	for _, args := range [][]string{
		{"serve", "--reset-databases", "/app"},
		{"serve", "--reset-databases", "--reset-databases", "/app"},
	} {
		root := devWorkspace(t, false)
		var code int
		_, stderr := clitest.CaptureStreams(t, func() {
			app, err := cli.NewApp()
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			t.Chdir(root)
			code = app.Run(context.Background(), args)
		})
		if code != protocolcli.ExitUsage || !strings.Contains(stderr, "putnami serve /app <flags>") {
			t.Errorf("%v: exit %d, want %d naming the project first\nstderr:\n%s", args, code, protocolcli.ExitUsage, stderr)
		}
	}
}
