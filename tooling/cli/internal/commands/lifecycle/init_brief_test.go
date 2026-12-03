package lifecycle

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/repotest"
)

// initBriefMaxBytes bounds the brief init ends with.
const initBriefMaxBytes = 5 * 1024

// initBriefFile is one file a stubbed project create writes, from the
// workspace root.
type initBriefFile struct{ path, content string }

// runInitWithProject runs `putnami init webapp` with every install stubbed and
// a project create that writes files, and returns the head of the summary,
// from "Workspace ready" to its first blank line, and the brief that follows.
func runInitWithProject(t *testing.T, files []initBriefFile) (dir, summary, brief string) {
	t.Helper()
	dir = t.TempDir()
	stubWorkspaceInitStages(t, "", 0)
	t.Chdir(dir)
	createInitProject = func(_ context.Context, wsRoot string, _ *wsproto.Config, _ []string, _ LifecycleEnv) error {
		for _, file := range files {
			path := filepath.Join(wsRoot, filepath.FromSlash(file.path))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(file.content), 0o644); err != nil {
				return err
			}
		}
		return updateConfigMembership(wsRoot, nil, []string{"webapp"})
	}
	out, err := captureStdout(t, func() error {
		return WorkspaceInit(context.Background(), "", []string{"--workspace", "shop", "--project", "webapp", "--extension", "ts"}, LifecycleEnv{})
	})
	if err != nil {
		t.Fatalf("WorkspaceInit: %v\n%s", err, out)
	}
	_, rest, ok := strings.Cut(out, "Workspace ready")
	if !ok {
		t.Fatalf("init printed no summary:\n%s", out)
	}
	summary, brief, _ = strings.Cut(rest, "\n\n")
	return dir, summary, brief
}

// initBriefPaths returns every path the brief names: the entries of each
// layout line under its directory, the root files, and the path that ends
// each line of the index.
func initBriefPaths(brief string) []string {
	var paths []string
	section := ""
	for _, line := range strings.Split(brief, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			continue
		case !strings.HasPrefix(line, "    "):
			section = trimmed
			continue
		}
		switch {
		case strings.HasPrefix(section, "Layout"):
			fields := strings.Fields(trimmed)
			if strings.HasSuffix(fields[0], "/") {
				paths = append(paths, fields[0])
				for _, entry := range fields[1:] {
					if entry != "…" {
						paths = append(paths, fields[0]+entry)
					}
				}
				continue
			}
			paths = append(paths, fields...)
		case strings.HasPrefix(section, "Before you code"):
			if strings.Contains(trimmed, "putnami ") {
				continue
			}
			if i := strings.LastIndex(trimmed, ": "); i >= 0 {
				paths = append(paths, trimmed[i+2:])
			}
		}
	}
	return paths
}

// assertInitBrief checks the brief's bound, its sections and that every path
// it names exists from the workspace root dir.
func assertInitBrief(t *testing.T, dir, brief string, wants ...string) {
	t.Helper()
	if len(brief) > initBriefMaxBytes {
		t.Errorf("the brief is %d bytes, want at most %d:\n%s", len(brief), initBriefMaxBytes, brief)
	}
	for _, want := range append([]string{"Layout (paths from the workspace root):", "Next:", "putnami serve webapp", "Before you code, read:"}, wants...) {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief does not name %q:\n%s", want, brief)
		}
	}
	paths := initBriefPaths(brief)
	if len(paths) < 5 {
		t.Fatalf("the brief names %d paths, want the layout and the index:\n%s", len(paths), brief)
	}
	for _, path := range paths {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(path))); err != nil {
			t.Errorf("the brief names %s, which does not exist: %v", path, err)
		}
	}
}

// initBriefFixture is a project shaped like typescript-web: its sources, its
// test, its @putnami packages installed with their AI.md and the web-app
// task page, and two installed skills.
var initBriefFixture = []initBriefFile{
	{"webapp/package.json", `{"name":"webapp","dependencies":{"@putnami/application":"*","@putnami/web":"*","react":"*"}}`},
	{"webapp/putnami.json", `{"name":"webapp"}`},
	{"webapp/AGENTS.md", "# AGENTS.md\n"},
	{"webapp/src/main.ts", ""},
	{"webapp/src/app/page.tsx", ""},
	{"webapp/test/app.test.ts", ""},
	{"webapp/node_modules/@putnami/web/AI.md", "web"},
	{"webapp/node_modules/@putnami/web/doc/build-a-web-app.md", "# Build a web app\n"},
	{"webapp/node_modules/@putnami/application/AI.md", "application"},
	{".agents/skills/putnami-add-page/SKILL.md", "---\nname: putnami-add-page\ndescription: Add a server-rendered page to a Putnami web app\n---\n"},
	{".agents/skills/putnami-add-table/SKILL.md", "---\nname: putnami-add-table\ndescription: Add a Postgres table\n---\n"},
}

func TestInitEndsWithABriefOfTheLayoutTheCommandsAndTheIndex(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "init-ends-with-a-brief", "the-init-brief-names-the-layout-the-commands-and-the-index")
	spectest.Proves(t, "cli/first-use-path", "init-ends-with-a-brief", "every-path-the-init-brief-names-exists")
	dir, summary, brief := runInitWithProject(t, initBriefFixture)
	if want := "Agent skills: 2 under .agents/skills (listed below)"; !strings.Contains(summary, want) || strings.Contains(summary, "@putnami/contributor") {
		t.Errorf("the summary does not say %q, or names @putnami/contributor:\n%s", want, summary)
	}
	assertInitBrief(t, dir, brief,
		"webapp/src/ app/ main.ts",
		"Task web-app, first: putnami context pack --task web-app --project webapp",
		"Add a server-rendered page to a Putnami web app: .agents/skills/putnami-add-page/SKILL.md",
		"@putnami/web reference: webapp/node_modules/@putnami/web/AI.md",
	)
	_, index, _ := strings.Cut(brief, "Before you code, read:")
	if task, skill := strings.Index(index, "Task web-app"), strings.Index(index, ".agents/skills"); task < 0 || skill < task {
		t.Errorf("the index does not name the task pack first:\n%s", index)
	}
	if strings.Contains(brief, "node_modules/react") {
		t.Errorf("the brief names a package outside the @putnami scope:\n%s", brief)
	}
}

// Before its packages are installed, the brief names the install command in
// place of the AI.md paths it cannot resolve.
func TestTheInitBriefNamesTheInstallWhenNoReferenceResolves(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "init-ends-with-a-brief", "every-path-the-init-brief-names-exists")
	dir, summary, brief := runInitWithProject(t, initBriefFixture[:6])
	if want := "Agent skills: none installed"; !strings.Contains(summary, want) {
		t.Errorf("the summary does not say %q:\n%s", want, summary)
	}
	if !strings.Contains(brief, "run putnami install, then putnami context pack --project webapp") {
		t.Errorf("the brief does not name the install:\n%s", brief)
	}
	if strings.Contains(brief, "node_modules") || strings.Contains(brief, "--task") {
		t.Errorf("the brief names a reference that is not installed:\n%s", brief)
	}
	for _, path := range initBriefPaths(brief) {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(path))); err != nil {
			t.Errorf("the brief names %s, which does not exist", path)
		}
	}
}

// The brief of a project rendered from typescript-web, with the app skills
// @putnami/typescript ships and its @putnami packages installed, stays under
// its bound and names only paths that exist.
func TestTheInitBriefOfTypescriptWebNamesOnlyPathsThatExist(t *testing.T) {
	repotest.Require(t)
	repo := initRepositoryRoot(t)
	var files []initBriefFile
	copyTree := func(from, to string, keep func(rel string) bool) {
		err := filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			rel, err := filepath.Rel(from, path)
			if err != nil || !keep(filepath.ToSlash(rel)) {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files = append(files, initBriefFile{to + "/" + strings.TrimSuffix(filepath.ToSlash(rel), ".template"), string(data)})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	template := filepath.Join(repo, "typescript", "templates", "typescript-web")
	copyTree(template, "webapp", func(rel string) bool {
		return rel != "putnami.json" && rel != "putnami.template.json" && rel != "putnami.features.json" && rel != "specs.baseline.json" && !strings.HasPrefix(rel, "specs/")
	})
	copyTree(filepath.Join(repo, "typescript", "extension", "agent-src", "skills"), ".agents/skills", func(rel string) bool {
		return strings.HasSuffix(rel, "/SKILL.md")
	})
	for _, name := range []string{"application", "runtime", "ui", "web"} {
		files = append(files, initBriefFile{"webapp/node_modules/@putnami/" + name + "/AI.md", "# @putnami/" + name + "\n"})
	}
	files = append(files, initBriefFile{"webapp/node_modules/@putnami/web/doc/build-a-web-app.md", "# Build a web app\n"})
	dir, _, brief := runInitWithProject(t, files)
	assertInitBrief(t, dir, brief,
		"webapp/src/",
		"Task web-app, first: putnami context pack --task web-app --project webapp",
		".agents/skills/putnami-add-page/SKILL.md",
		"@putnami/web reference: webapp/node_modules/@putnami/web/AI.md",
	)
}

// initBriefDatabaseFixture is a project shaped like typescript-web-database:
// its packages ship two task pages, web-app and postgres-api.
func initBriefDatabaseFixture(manifest string) []initBriefFile {
	files := append([]initBriefFile{}, initBriefFixture...)
	files[0] = initBriefFile{"webapp/package.json", `{"name":"webapp","dependencies":{"@putnami/application":"*","@putnami/database":"*","@putnami/web":"*"}}`}
	files = append(files,
		initBriefFile{"webapp/node_modules/@putnami/database/AI.md", "database"},
		initBriefFile{"webapp/node_modules/@putnami/database/doc/build-a-postgres-api.md", "# Build a Postgres API\n"},
	)
	if manifest != "" {
		files = append(files, initBriefFile{"typescript/templates/typescript-web/putnami.template.json", manifest})
	}
	return files
}

// A starter that declares its task gets that task alone in the brief, not
// every page its packages ship.
func TestTheInitBriefNamesTheTaskItsTemplateDeclares(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "init-ends-with-a-brief", "the-init-brief-names-the-layout-the-commands-and-the-index")
	dir, _, brief := runInitWithProject(t, initBriefDatabaseFixture(`{"name":"typescript-web","description":"web","task":"web-app"}`))
	assertInitBrief(t, dir, brief, "Task web-app, first: putnami context pack --task web-app --project webapp")
	if strings.Contains(brief, "postgres-api") {
		t.Errorf("the brief names a task the template does not declare:\n%s", brief)
	}
}

// A template that declares no task, or one its packages do not ship, gets
// every task they ship.
func TestTheInitBriefNamesEveryTaskWithoutADeclaredOne(t *testing.T) {
	spectest.Proves(t, "cli/first-use-path", "init-ends-with-a-brief", "the-init-brief-names-the-layout-the-commands-and-the-index")
	for _, manifest := range []string{"", `{"name":"typescript-web","description":"web","task":"no-such-task"}`} {
		dir, _, brief := runInitWithProject(t, initBriefDatabaseFixture(manifest))
		assertInitBrief(t, dir, brief,
			"Task web-app, first: putnami context pack --task web-app --project webapp",
			"Task postgres-api, first: putnami context pack --task postgres-api --project webapp",
		)
	}
}
