//go:build unix

package main

import (
	"os"
	stdexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/bunlock"
)

// With the bun on PATH, each foreign lockfile migrates, and the bun install
// that follows the seed, with a root devDependency the lock does not hold yet
// and no registry, keeps the member's versions, in a workspace that had a
// bun.lock and in one that had none.
func TestRealBunSeedsEachForeignLockfile(t *testing.T) {
	bun := requireManager(t, "bun")
	for _, format := range []string{"pnpm", "npm", "yarn"} {
		for _, withLock := range []bool{true, false} {
			name := format
			if !withLock {
				name += "-without-bun-lock"
			}
			t.Run(name, func(t *testing.T) {
				ctx, dir := lockSeedTree(t, format, withLock)
				// A root devDependency the lock does not hold yet, as the
				// install adds typescript, here from a path so no registry is read.
				writeProbeFile(t, filepath.Join(dir, "tool", "package.json"), `{"name":"tool","version":"1.0.0"}`)
				if withLock {
					writeProbeFile(t, filepath.Join(dir, "package.json"), `{"name":"acme","private":true,"workspaces":["api","web"],"devDependencies":{"tool":"file:./tool"}}`)
				}
				if !withLock {
					// A new workspace holds only the member that moved in.
					writeProbeFile(t, filepath.Join(dir, "package.json"), `{"name":"acme","private":true,"workspaces":["web"],"devDependencies":{"tool":"file:./tool"}}`)
					if err := os.RemoveAll(filepath.Join(dir, "api")); err != nil {
						t.Fatal(err)
					}
					ctx.WorkspaceProjects = ctx.WorkspaceProjects[2:]
				}
				if err := seedBunLockFromMembers(ctx, jsonl.New(), bun); err != nil {
					t.Fatal(err)
				}
				lock := readSeededLock(t, dir)
				key := "is-odd"
				if withLock {
					key = "web/is-odd"
				}
				if got := bunlock.Resolution(lock.Packages[key]); got != "is-odd@3.0.0" {
					t.Fatalf("packages[%q] = %q, want is-odd@3.0.0", key, got)
				}
				before, _ := os.ReadFile(filepath.Join(dir, bunlock.File))
				cmd := stdexec.Command(bun, "install", "--lockfile-only")
				cmd.Dir = dir
				// The registry is unreachable: a complete lock needs none.
				cmd.Env = append(os.Environ(), "BUN_CONFIG_REGISTRY=http://127.0.0.1:9/", "NPM_CONFIG_REGISTRY=http://127.0.0.1:9/")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("bun install: %v\n%s\n%s", err, out, before)
				}
				if strings.Contains(string(out), "Ignoring lockfile") {
					t.Fatalf("bun ignored the seeded lock:\n%s\n%s", out, before)
				}
				after, _ := os.ReadFile(filepath.Join(dir, bunlock.File))
				kept, err := bunlock.Parse(after)
				if err != nil {
					t.Fatal(err)
				}
				for _, want := range []string{"is-odd@3.0.0", "is-number@6.0.0"} {
					if versions, _, _ := kept.Resolved(); !versions[want] {
						t.Fatalf("bun install dropped %s:\n%s", want, after)
					}
				}
			})
		}
	}
}
