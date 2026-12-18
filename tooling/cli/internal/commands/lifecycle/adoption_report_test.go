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
	return initWith(t, dir, []string{"--workspace", "adopted", "--extension", "ts"}, members...)
}

// initWith runs init with args in dir, every stage stubbed, and a sync that
// lists members as the adopted projects.
func initWith(t *testing.T, dir string, args []string, members ...string) string {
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
		return WorkspaceInit(context.Background(), "", args, LifecycleEnv{})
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

// A root tsconfig.json the repository held before init is the base the
// starter project init renders extends: init names it and the step that
// adopts the Putnami base. An adoption without a starter keeps the base its
// projects extend, and a rebuilt workspace may hold the file an earlier
// install wrote: neither is named.
func TestInitNamesARootTSConfigItDidNotWrite(t *testing.T) {
	spectest.Proves(t, "cli/adoption-report", "init-names-a-root-package", "init-names-a-root-tsconfig-it-did-not-write")
	starter := []string{"--workspace", "adopted", "--extension", "ts", "--project", "web", "--project-path", "apps/web"}
	dir := t.TempDir()
	writeAdoptionFile(t, filepath.Join(dir, "tsconfig.json"), `{"compilerOptions":{"jsx":"preserve","plugins":[{"name":"next"}]}}`+"\n")
	output := initWith(t, dir, starter)
	if !strings.Contains(output, "tsconfig.json at the root: it was there before init") || !strings.Contains(output, "putnami install") {
		t.Errorf("init does not name the root tsconfig.json:\n%s", output)
	}

	fresh := t.TempDir()
	if output := initWith(t, fresh, starter); strings.Contains(output, "tsconfig.json at the root") {
		t.Errorf("init named a root tsconfig.json the repository did not hold:\n%s", output)
	}

	monorepo := t.TempDir()
	writeAdoptionFile(t, filepath.Join(monorepo, "tsconfig.json"), `{"compilerOptions":{"strict":true}}`+"\n")
	writeAdoptionFile(t, filepath.Join(monorepo, "packages", "app", "package.json"), `{"name":"app"}`+"\n")
	if output := initAdopting(t, monorepo, "packages/app"); strings.Contains(output, "tsconfig.json at the root") {
		t.Errorf("an adoption without a starter named the base its projects extend:\n%s", output)
	}
	goStarter := t.TempDir()
	writeAdoptionFile(t, filepath.Join(goStarter, "tsconfig.json"), `{"compilerOptions":{"strict":true}}`+"\n")
	if output := initWith(t, goStarter, []string{"--workspace", "adopted", "--extension", "go,ts", "--project", "api"}); strings.Contains(output, "tsconfig.json at the root") {
		t.Errorf("a Go starter named the root tsconfig.json it does not extend:\n%s", output)
	}
	if line := rootTSConfigLine(dir, true, false); line != "" {
		t.Errorf("a rebuild without a starter named %q", line)
	}
}

func checkIgnored(t *testing.T, dir, file string) bool {
	t.Helper()
	cmd := exec.Command("git", "check-ignore", "-q", file)
	cmd.Dir = dir
	return cmd.Run() == nil
}

// The negation goes in the .gitignore that holds the rule, relative to its
// directory, and from a workspace below the work tree root; a rule on a
// parent directory is named as one to narrow. Each negation it gives commits
// the file once it is added after the rule.
func TestTheNegationIsWrittenWhereTheRuleIs(t *testing.T) {
	spectest.Proves(t, "cli/adoption-report", "ignored-configuration-is-named", "the-negation-is-written-where-the-rule-is")
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	gitIn(t, repo, "init", "-q")
	writeAdoptionFile(t, filepath.Join(repo, ".gitignore"), "node_modules\n")
	root := filepath.Join(repo, "ws")
	writeAdoptionFile(t, filepath.Join(root, "apps", "nested", ".gitignore"), ".env*\n")
	writeAdoptionFile(t, filepath.Join(root, "apps", "nested", "conf", ".env.yaml"), "app: {}\n")
	writeAdoptionFile(t, filepath.Join(root, "apps", "dir", ".gitignore"), "conf/\n")
	writeAdoptionFile(t, filepath.Join(root, "apps", "dir", "conf", ".env.yaml"), "app: {}\n")

	lines := ignoredConfigurationLines(context.Background(), root, []string{"apps/dir", "apps/nested"})
	want := []string{
		"apps/dir/conf/.env.yaml: Git ignores its directory (apps/dir/.gitignore:1 conf/), and Putnami reads it as committed configuration; narrow that rule in apps/dir/.gitignore, since Git commits no file under an ignored directory",
		"apps/nested/conf/.env.yaml: Git ignores it (apps/nested/.gitignore:1 .env*), and Putnami reads it as committed configuration; commit it by adding the line !/conf/.env.yaml to apps/nested/.gitignore, after that rule",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	writeAdoptionFile(t, filepath.Join(root, "apps", "nested", ".gitignore"), ".env*\n!/conf/.env.yaml\n")
	if checkIgnored(t, root, "apps/nested/conf/.env.yaml") {
		t.Fatal("the negation the report gives does not commit the file")
	}

	writeAdoptionFile(t, filepath.Join(repo, ".gitignore"), "node_modules\n.env.*\n")
	writeAdoptionFile(t, filepath.Join(root, "apps", "web", "conf", ".env.yaml"), "app: {}\n")
	lines = ignoredConfigurationLines(context.Background(), root, []string{"apps/web"})
	if len(lines) != 1 || !strings.Contains(lines[0], "Git ignores it (../.gitignore:2 .env.*)") || !strings.Contains(lines[0], "the line !/ws/apps/web/conf/.env.yaml to ../.gitignore") {
		t.Fatalf("lines from a workspace below the work tree root = %q", lines)
	}
	writeAdoptionFile(t, filepath.Join(repo, ".gitignore"), "node_modules\n.env.*\n!/ws/apps/web/conf/.env.yaml\n")
	if checkIgnored(t, root, "apps/web/conf/.env.yaml") {
		t.Fatal("the negation given below the work tree root does not commit the file")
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
	writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "conf", ".env.staging.yaml"), "app: {}\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "conf", ".env.local.yaml"), "password: x\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "conf", ".env.prod.yaml"), "password: x\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "web", "conf", ".secrets.prod.yaml"), "token: x\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "api", "conf", ".env.yaml"), "app: {}\n")
	gitIn(t, dir, "add", "-f", "apps/api/conf/.env.yaml")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "kept", "conf", ".env.yaml"), "app: {}\n")
	writeAdoptionFile(t, filepath.Join(dir, "apps", "kept", ".gitignore"), "!conf/.env.yaml\n")

	t.Run("named", func(t *testing.T) {
		spectest.Proves(t, "cli/adoption-report", "ignored-configuration-is-named", "a-git-ignored-configuration-is-named-with-its-rule")
		lines := ignoredConfigurationLines(context.Background(), dir, []string{"apps/web"})
		want := []string{
			"apps/web/conf/.env.staging.yaml: Git ignores it (.gitignore:2 .env.*), and Putnami reads it as committed configuration; commit it by adding the line !/apps/web/conf/.env.staging.yaml to .gitignore, after that rule",
			"apps/web/conf/.env.yaml: Git ignores it (.gitignore:2 .env.*), and Putnami reads it as committed configuration; commit it by adding the line !/apps/web/conf/.env.yaml to .gitignore, after that rule",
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
		for _, local := range []string{".secrets.prod.yaml", ".env.local.yaml", ".env.prod.yaml"} {
			if strings.Contains(output, local) {
				t.Errorf("init named the machine-local %s:\n%s", local, output)
			}
		}
	})
}
