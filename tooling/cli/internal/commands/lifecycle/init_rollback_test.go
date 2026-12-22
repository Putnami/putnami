package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// chatbotRoot writes a repository shaped like a Next.js app at its root, as
// the Vercel AI chatbot is: a config, a package.json, a .gitignore, a README
// and an agent settings folder the team keeps.
func chatbotRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"next.config.ts":        "export default {};\n",
		"package.json":          `{"name":"chatbot","scripts":{"build":"next build"},"dependencies":{"next":"16.0.0"}}` + "\n",
		".gitignore":            "node_modules\n/test-results/\n",
		"README.md":             "# Chatbot\n",
		".claude/settings.json": "{}\n",
		"app/page.tsx":          "export default function Page() { return null; }\n",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// treeOf answers every path below dir with its bytes, folders as "/".
func treeOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			tree[filepath.ToSlash(rel)] = "/"
			return nil
		}
		data, err := os.ReadFile(p)
		tree[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func TestAFailedInitFromRestoresTheRepository(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "a-failed-adoption-leaves-nothing", "a-failed-init-from-restores-the-repository")
	for _, stage := range []string{"extension", "adopt"} {
		t.Run(stage, func(t *testing.T) {
			dir := chatbotRoot(t)
			before := treeOf(t, dir)
			stubWorkspaceInitStages(t, stage, 0)
			// The agent content lands under the folder the team keeps.
			installExtension = func(_ context.Context, root string, _ *wsproto.Config, _ []string, _ string) error {
				if err := os.MkdirAll(filepath.Join(root, ".claude/skills/migrate-from-next"), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(root, ".claude/skills/migrate-from-next/SKILL.md"), []byte("skill\n"), 0o644); err != nil {
					return err
				}
				if stage == "extension" {
					return errors.New("download @putnami/next at latest for linux/amd64: HTTP 404")
				}
				return nil
			}
			runInitAdoptJob = func(context.Context, string, *wsproto.Config, LifecycleEnv, string, bool) error {
				return errors.New("no loaded extension provides next-adopt-root")
			}
			t.Chdir(dir)
			args := []string{"--from", "next", "--channel", "canary"}
			_, err := captureStdout(t, func() error {
				return WorkspaceInit(context.Background(), "", args, LifecycleEnv{})
			})
			if err == nil {
				t.Fatal("WorkspaceInit succeeded, want the failure")
			}
			if got := protocolcli.SuggestedNext(err); got != "putnami init --from next --channel canary" {
				t.Errorf("next step = %q, want the same init again", got)
			}
			after := treeOf(t, dir)
			for path, content := range after {
				if before[path] != content {
					t.Errorf("%s is %q after the failed init, want %q", path, content, before[path])
				}
			}
			for path := range before {
				if _, ok := after[path]; !ok {
					t.Errorf("%s is gone after the failed init", path)
				}
			}
		})
	}
}

func TestAFailureAfterTheAdoptionKeepsWhatInitWrote(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "a-failed-adoption-leaves-nothing", "a-failed-init-from-restores-the-repository")
	dir := chatbotRoot(t)
	stubWorkspaceInitStages(t, "sync", 0)
	t.Chdir(dir)
	_, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "next"}, LifecycleEnv{})
	})
	if err == nil {
		t.Fatal("WorkspaceInit succeeded, want the sync failure")
	}
	if got := protocolcli.SuggestedNext(err); got != "putnami projects sync" {
		t.Errorf("next step = %q, want putnami projects sync", got)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Contains(names, wsproto.WorkspaceConfigFilename) {
		t.Errorf("root = %v, want the workspace config kept once the adoption ran", names)
	}
}

func TestAFailedInitFromKeepsWhatTheAdoptionMoved(t *testing.T) {
	spectest.Proves(t, initFromNextFeature, "a-failed-adoption-leaves-nothing", "a-failed-init-from-restores-the-repository")
	dir := chatbotRoot(t)
	stubWorkspaceInitStages(t, "", 0)
	// The job moves the app, then fails: nothing of the repository is removed.
	runInitAdoptJob = func(_ context.Context, root string, _ *wsproto.Config, _ LifecycleEnv, _ string, _ bool) error {
		if err := os.MkdirAll(filepath.Join(root, "apps/chatbot"), 0o755); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(root, "app"), filepath.Join(root, "apps/chatbot/app")); err != nil {
			return err
		}
		return errors.New("interrupted")
	}
	t.Chdir(dir)
	_, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--from", "next"}, LifecycleEnv{})
	})
	if err == nil {
		t.Fatal("WorkspaceInit succeeded, want the failure")
	}
	for _, rel := range []string{"apps/chatbot/app/page.tsx", wsproto.WorkspaceConfigFilename} {
		if _, statErr := os.Stat(filepath.Join(dir, rel)); statErr != nil {
			t.Errorf("%s is gone after a failure that followed a move: %v", rel, statErr)
		}
	}
}
