package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/sdk/extension/jsonl"
)

// A pnpm install that succeeds and links a declared package to a folder that
// does not exist, as pnpm 12.3.4 does for one with peer dependencies, runs
// once more with a full resolution; when the link still leads nowhere the
// install fails and names the package, and a healthy install runs pnpm once.
func TestAPNPMInstallRepairsOrNamesDanglingPackages(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "workspace-install",
		"a-pnpm-install-repairs-or-names-dangling-packages")
	for _, tc := range []struct {
		name string
		// linked is what each run of pnpm leaves for zustand: "folder", a link
		// to one, "dangling", a link to none, or "" for no entry.
		linked []string
		// settings follows the packages of pnpm-workspace.yaml.
		settings string
		// state is what pnpm writes in node_modules/.modules.yaml.
		state   string
		wantErr string
	}{
		{"healthy", []string{"folder"}, "", "", ""},
		{"repaired", []string{"dangling", "folder"}, "", "", ""},
		{"still dangling", []string{"dangling", "dangling"}, "", "", "apps/chatbot declares zustand"},
		{"never installed", []string{"", ""}, "", "", "apps/chatbot declares zustand"},
		{"left out by an override", []string{""}, "overrides:\n  zustand: '-'\n", "", ""},
		{"left out by an override of a range", []string{""}, "overrides:\n  'zustand@^5.0.0': '-'\n", "", ""},
		{"removed under a parent only", []string{"", ""}, "overrides:\n  'other>zustand': '-'\n", "", "apps/chatbot declares zustand"},
		{"left out in production", []string{""}, "", "included:\n  dependencies: false\n", ""},
		{"plug and play", []string{""}, "", "{\n  \"nodeLinker\": \"pnp\"\n}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, dir := chatbotWorkspace(t, "packages:\n  - apps/*\n"+tc.settings, `{"name":"chatbot","dependencies":{"zustand":"5.0.9","local":"link:../gone"}}`)
			store := filepath.Join(dir, "node_modules", ".pnpm", "zustand@5.0.9")
			link := filepath.Join(dir, "apps", "chatbot", "node_modules", "zustand")
			var installs []string
			mockAllExec(t, func(_ string, args []string, _ ...exec.Option) (*exec.Result, error) {
				if len(args) == 0 || args[0] != "install" {
					return &exec.Result{Success: true}, nil
				}
				installs = append(installs, strings.Join(args, " "))
				writeProbeFile(t, filepath.Join(dir, "node_modules", ".modules.yaml"), "layoutVersion: 5\n"+tc.state)
				if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
					t.Fatal(err)
				}
				_ = os.Remove(link)
				state := tc.linked[min(len(installs), len(tc.linked))-1]
				if state == "folder" {
					writeProbeFile(t, filepath.Join(store, "package.json"), `{"name":"zustand"}`)
				}
				if state != "" {
					if err := os.Symlink(store, link); err != nil {
						t.Fatal(err)
					}
				}
				return &exec.Result{Success: true}, nil
			})
			status, _, err := runWorkspaceInstall(ctx, jsonl.New(), nil)
			if tc.wantErr == "" && (err != nil || status != "OK") {
				t.Fatalf("runWorkspaceInstall = %q, %v; want OK", status, err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("runWorkspaceInstall = %q, %v; want an error naming %q", status, err, tc.wantErr)
			}
			want := []string{"install", "install " + strings.Join(pnpmResolveAgain, " ")}[:len(tc.linked)]
			if strings.Join(installs, "\n") != strings.Join(want, "\n") {
				t.Fatalf("pnpm ran %q, want %q", installs, want)
			}
		})
	}
}
