//go:build !windows

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// fakeDatabaseModule stands for @putnami/database: provision() logs the
// database it makes and sets DATABASE_BINDINGS; cleanup() logs its drop, or
// fails when FAKE_DROP_FAILS is set.
const fakeDatabaseModule = `import { appendFileSync } from "node:fs";
export class TestProviderSkip extends Error {}
export async function provision(options = {}) {
  appendFileSync(process.env.FAKE_DB_LOG, "create " + options.datasources.join(",") + "\n");
  process.env.DATABASE_BINDINGS = JSON.stringify({ databases: { default: { engine: "postgres" } } });
  return {
    cleanup: async () => {
      if (process.env.FAKE_DROP_FAILS) throw new Error("server gone");
      appendFileSync(process.env.FAKE_DB_LOG, "drop\n");
    },
  };
}
`

func fakeProvisionProject(t *testing.T) (bun, project, log string) {
	t.Helper()
	bun, err := toolchain.ResolveBun()
	if err != nil {
		t.Fatal(err)
	}
	project = t.TempDir()
	for name, content := range map[string]string{
		"package.json": `{"name":"app","type":"module"}`,
		"node_modules/@putnami/database/package.json": `{"name":"@putnami/database","type":"module","exports":{".":"./index.js"}}`,
		"node_modules/@putnami/database/index.js":     fakeDatabaseModule,
	} {
		path := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	log = filepath.Join(t.TempDir(), "databases.log")
	t.Setenv("FAKE_DB_LOG", log)
	return bun, project, log
}

func waitForLog(t *testing.T, log, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, _ := os.ReadFile(log)
		if strings.Contains(string(data), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log = %q, want %q", data, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The provisioner runs in a process group of its own, so the runner's stop
// of the step's group never cuts its drop short, and its stdin is its
// lifeline: when the pipe closes, as when the step dies, it drops the
// database. A drop that fails is reported.
func TestTheProvisionerDropsTheDatabaseWhenItsLifelineCloses(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-end-to-end-suite", "each-run-owns-a-fresh-database", "the-database-is-dropped-when-the-suite-fails-or-is-interrupted")
	bun, project, log := fakeProvisionProject(t)
	database, err := ProvisionDatabase(bun, project, `{"server":"test"}`, []string{"default"}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(database.Bindings, `"default"`) {
		t.Fatalf("bindings = %q", database.Bindings)
	}
	group, err := syscall.Getpgid(database.Pid())
	if err != nil {
		t.Fatal(err)
	}
	if group == syscall.Getpgrp() {
		t.Fatal("the provisioner shares the step's process group")
	}
	_ = database.stdin.Close()
	waitForLog(t, log, "create default\ndrop\n")
	if err := database.Drop(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("FAKE_DROP_FAILS", "1")
	failing, err := ProvisionDatabase(bun, project, `{"server":"test"}`, []string{"default"}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if err := failing.Drop(); err == nil || !strings.Contains(err.Error(), "was not dropped") {
		t.Fatalf("a failed drop: %v", err)
	}
	if err := failing.Drop(); err == nil {
		t.Fatal("a second Drop forgot the failure")
	}
}
