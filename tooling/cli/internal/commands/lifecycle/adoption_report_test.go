package lifecycle

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// initAdopting runs init --extension ts in dir with every stage stubbed, and a
// sync that lists members as the adopted projects.
func initAdopting(t *testing.T, dir string, members ...string) string {
	t.Helper()
	stubWorkspaceInitStages(t, "", 0)
	syncInitProjects = func(_ context.Context, root string, _ *wsproto.Config, _ LifecycleEnv) error {
		if len(members) == 0 {
			return nil
		}
		return updateConfigMembership(root, nil, members)
	}
	t.Chdir(dir)
	output, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--workspace", "adopted", "--extension", "ts"}, LifecycleEnv{})
	})
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, output)
	}
	return output
}

func writeAdoptionFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A single-package repository adopts nothing: init names its root manifest
// and the move that adopts it.
func TestInitNamesARootPackageNoProjectAdopts(t *testing.T) {
	spectest.Proves(t, "cli/adoption-report", "init-names-a-root-package", "init-names-a-root-marker-no-project-adopts")
	dir := t.TempDir()
	writeAdoptionFile(t, filepath.Join(dir, "package.json"), `{"name":"site","dependencies":{"next":"15.0.0"}}`+"\n")
	output := initAdopting(t, dir)
	for _, want := range []string{"Not adopted:", "package.json at the root: the workspace root is not a project", "apps/<name>", "putnami projects sync"} {
		if !strings.Contains(output, want) {
			t.Errorf("init output does not say %q:\n%s", want, output)
		}
	}
}

// The root manifest of a monorepo whose members the sync adopted is the
// workspace manifest, not a package to move.
func TestInitNamesNoRootMarkerBesideAdoptedMembers(t *testing.T) {
	spectest.Proves(t, "cli/adoption-report", "init-names-a-root-package", "a-root-marker-beside-adopted-members-is-not-named")
	dir := t.TempDir()
	writeAdoptionFile(t, filepath.Join(dir, "package.json"), `{"name":"mono","private":true,"workspaces":["packages/*"]}`+"\n")
	writeAdoptionFile(t, filepath.Join(dir, "packages", "app", "package.json"), `{"name":"app"}`+"\n")
	output := initAdopting(t, dir, "packages/app")
	if strings.Contains(output, "Not adopted:") {
		t.Errorf("init named a root manifest beside adopted members:\n%s", output)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=test@example.com", "-c", "user.name=test"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// A committed configuration file Git ignores is named with its rule and the
// line that commits it; a secrets file, a tracked file and a file Git keeps
// are not.
func TestAdoptionNamesGitIgnoredConfiguration(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	writeAdoptionFile(t, filepath.Join(dir, ".gitignore"), "node_modules\n.env.*\n.secrets.*\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "conf", ".env.yaml"), "app: {}\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "conf", ".env.prod.yaml"), "app: {}\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "conf", ".secrets.prod.yaml"), "token: x\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "api", "conf", ".env.yaml"), "app: {}\n")
	gitIn(t, dir, "add", "-f", "apps/api/conf/.env.yaml")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "kept", "conf", ".env.yaml"), "app: {}\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "kept", ".gitignore"), "!conf/.env.yaml\n")

	t.Run("named", func(t *testing.T) {
		spectest.Proves(t, "cli/adoption-report", "ignored-configuration-is-named", "a-git-ignored-configuration-is-named-with-its-rule")
		lines := ignoredConfigurationLines(context.Background(), dir, []string{"apps/web"})
		want := []string{
			"apps/web/conf/.env.prod.yaml: Git ignores it (.gitignore:2 .env.*), and Putnami reads it as committed configuration; commit it by adding the line !/apps/web/conf/.env.prod.yaml to .gitignore",
			"apps/web/conf/.env.yaml: Git ignores it (.gitignore:2 .env.*), and Putnami reads it as committed configuration; commit it by adding the line !/apps/web/conf/.env.yaml to .gitignore",
		}
		if strings.Join(lines, "\n") != strings.Join(want, "\n") {
			t.Fatalf("lines =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
		}
	})
	t.Run("not named", func(t *testing.T) {
		spectest.Proves(t, "cli/adoption-report", "ignored-configuration-is-named", "committed-configuration-and-secrets-are-not-named")
		if lines := ignoredConfigurationLines(context.Background(), dir, []string{"apps/api", "apps/kept", "apps/none", ""}); len(lines) != 0 {
			t.Fatalf("named a tracked, kept or absent configuration:\n%s", strings.Join(lines, "\n"))
		}
		outside := t.TempDir()
		writeAdoptionFile(t, filepath.Join(outside, "web", "conf", ".env.yaml"), "app: {}\n")
		if lines := ignoredConfigurationLines(context.Background(), outside, []string{"web"}); len(lines) != 0 {
			t.Fatalf("named a file outside a Git work tree:\n%s", strings.Join(lines, "\n"))
		}
	})
	t.Run("init reports it", func(t *testing.T) {
		writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "package.json"), `{"name":"web"}`+"\n")
		output := initAdopting(t, dir, "apps/web")
		if !strings.Contains(output, "Not adopted:") || !strings.Contains(output, "apps/web/conf/.env.yaml: Git ignores it") {
			t.Errorf("init does not name the ignored configuration:\n%s", output)
		}
		if strings.Contains(output, ".secrets.prod.yaml") {
			t.Errorf("init named a secrets file:\n%s", output)
		}
	})
}
