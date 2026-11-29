package pkg

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/typescript/extension/internal/git"
)

func writeDocFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCopyDocFiles_LeavesDecisionRecordsAndContributorPagesOut(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-user-documentation", "contributor-records-stay-in-the-repository")
	projectRoot, outputPath := t.TempDir(), t.TempDir()
	writeDocFile(t, projectRoot, "doc/guide.md", "Guide.\n")
	writeDocFile(t, projectRoot, "doc/nested/page.md", "Page.\n")
	writeDocFile(t, projectRoot, "doc/adr/0001-a-decision.md", "Decision.\n")
	writeDocFile(t, projectRoot, "doc/contributing/parity.md", "Parity.\n")

	copyDocFiles(projectRoot, outputPath)

	got := stagedFiles(t, outputPath)
	want := []string{"doc/guide.md", "doc/nested/page.md"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("staged %v, want %v", got, want)
	}
}

func TestRepositoryDocLinks(t *testing.T) {
	project := "https://github.com/acme/lib/blob/HEAD/packages/web/x.md"
	cases := []struct {
		repository string
		inherited  bool
		ref, want  string
	}{
		// The project's own field: its directory, else the repository root.
		{`{"type":"git","url":"git+https://github.com/Putnami/putnami.git","directory":"typescript/framework/web"}`, false, "", "https://github.com/Putnami/putnami/blob/HEAD/typescript/framework/web/x.md"},
		{`{"url":"https://github.com/acme/lib"}`, false, "", "https://github.com/acme/lib/blob/HEAD/x.md"},
		// The workspace root's field: the project path below its directory.
		{`{"url":"git+https://github.com/acme/lib.git"}`, true, "", project},
		{`{"url":"https://github.com/acme/lib","directory":"js"}`, true, "", "https://github.com/acme/lib/blob/HEAD/js/packages/web/x.md"},
		{`"github:acme/lib"`, true, "", project},
		{`"acme/lib"`, true, "", project},
		{`{"url":"git@github.com:acme/lib.git"}`, true, "", project},
		{`{"url":"ssh://git@github.com/acme/lib.git"}`, true, "", project},
		{`{"url":"https://github.com/acme/lib"}`, true, "0123456789abcdef0123456789abcdef01234567", "https://github.com/acme/lib/blob/0123456789abcdef0123456789abcdef01234567/packages/web/x.md"},
		{`{"url":"https://gitlab.com/acme/group/lib"}`, true, "", "https://gitlab.com/acme/group/lib/-/blob/HEAD/packages/web/x.md"},
		{`{"url":"https://git.example.com/acme/lib"}`, true, "", ""},
		{`42`, true, "", ""},
	}
	for _, c := range cases {
		links := repositoryDocLinks(json.RawMessage(c.repository), c.inherited, "packages/web", c.ref)
		got := ""
		if links.root != "" {
			got = links.url("x.md")
		}
		if got != c.want {
			t.Errorf("repositoryDocLinks(%s, %v, %q).url(x.md) = %q, want %q", c.repository, c.inherited, c.ref, got, c.want)
		}
	}
	links := repositoryDocLinks(json.RawMessage(`{"url":"https://gitlab.com/acme/group/lib"}`), true, "packages/web", "")
	if got, want := links.url("../../../../README.md"), "https://gitlab.com/acme/group/lib/-/blob/HEAD/README.md"; got != want {
		t.Errorf("a path above the repository root = %q, want %q", got, want)
	}
}

func TestRewriteDocLinks_PointsLinksThePackageDoesNotHoldAtTheRepository(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-user-documentation", "a-repository-only-link-points-at-the-repository")
	packageDir := t.TempDir()
	writeDocFile(t, packageDir, "doc/guide.md", "Guide.\n")
	writeDocFile(t, packageDir, "AI.md", strings.Join([]string{
		"See the [guide](doc/guide.md#setup), the [spec](specs/api.json), the",
		"[ADR](doc/adr/0001-a.md), the [support",
		"catalog](../../../putnami.support.json),",
		"[the site](https://putnami.dev) and [a heading](#maintained-contract).",
		"`[code](specs/api.json)` stays.",
		"```md",
		"[fenced](specs/api.json)",
		"```",
		"[release]: ../../../RELEASE.md",
		"",
	}, "\n"))
	writeDocFile(t, packageDir, "doc/page.md", "Back to [the reference](../AI.md) and [types](../src/types.ts \"Types\").\n")

	base := "https://github.com/acme/repo/blob/HEAD/typescript/framework/web/"
	links := docLinks{root: "https://github.com/acme/repo/blob/HEAD", dir: "typescript/framework/web"}
	if err := rewriteDocLinks(packageDir, "typescript/framework/web", links); err != nil {
		t.Fatal(err)
	}

	ai, _ := os.ReadFile(filepath.Join(packageDir, "AI.md"))
	want := strings.Join([]string{
		"See the [guide](doc/guide.md#setup), the [spec](" + base + "specs/api.json), the",
		"[ADR](" + base + "doc/adr/0001-a.md), the [support",
		"catalog](https://github.com/acme/repo/blob/HEAD/putnami.support.json),",
		"[the site](https://putnami.dev) and [a heading](#maintained-contract).",
		"`[code](specs/api.json)` stays.",
		"```md",
		"[fenced](specs/api.json)",
		"```",
		"[release]: https://github.com/acme/repo/blob/HEAD/RELEASE.md",
		"",
	}, "\n")
	if string(ai) != want {
		t.Errorf("AI.md =\n%s\nwant\n%s", ai, want)
	}
	page, _ := os.ReadFile(filepath.Join(packageDir, "doc/page.md"))
	if want := "Back to [the reference](../AI.md) and [types](" + base + "src/types.ts \"Types\").\n"; string(page) != want {
		t.Errorf("doc/page.md = %q, want %q", page, want)
	}
}

func TestRewriteDocLinks_ReducesALinkToItsTextWithoutARepository(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-user-documentation", "without-a-repository-the-link-keeps-its-text")
	packageDir := t.TempDir()
	writeDocFile(t, packageDir, "README.md", "The [spec](specs/api.json) and ![diagram](doc/a.png).\n[release]: ../RELEASE.md\nEnd.\n")

	if err := rewriteDocLinks(packageDir, "packages/web", docLinks{}); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(filepath.Join(packageDir, "README.md"))
	if want := "The spec and diagram.\nEnd.\n"; string(got) != want {
		t.Errorf("README.md = %q, want %q", got, want)
	}
}

func TestRewriteDocLinks_ReadsFootnotesBadgesAndAngleDestinations(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-user-documentation", "a-repository-only-link-points-at-the-repository")
	source := strings.Join([]string{
		"A note[^1] and a [badge](<specs/a b.json>).",
		"[![Build](doc/badge.svg)](specs/ci.json) and [license](../../../LICENSE.md#terms).",
		"",
		"[^1]: See the guide.",
		"[spec]: <specs/api.json> \"The API\"",
		"[prose]: not a definition, only text",
		"",
	}, "\n")
	links := docLinks{root: "https://github.com/acme/repo/blob/HEAD", dir: "typescript/framework/web"}
	base := "https://github.com/acme/repo/blob/HEAD/typescript/framework/web/"
	cases := []struct {
		name  string
		links docLinks
		want  string
	}{
		{"with a repository", links, strings.Join([]string{
			"A note[^1] and a [badge](<" + base + "specs/a b.json>).",
			"[![Build](" + base + "doc/badge.svg)](" + base + "specs/ci.json) and [license](LICENSE.md#terms).",
			"",
			"[^1]: See the guide.",
			"[spec]: <" + base + "specs/api.json> \"The API\"",
			"[prose]: not a definition, only text",
			"",
		}, "\n")},
		{"without a repository", docLinks{}, strings.Join([]string{
			"A note[^1] and a badge.",
			"Build and [license](LICENSE.md#terms).",
			"",
			"[^1]: See the guide.",
			"[prose]: not a definition, only text",
			"",
		}, "\n")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			packageDir := t.TempDir()
			writeDocFile(t, packageDir, "LICENSE.md", "License.\n")
			writeDocFile(t, packageDir, "AI.md", source)
			if err := rewriteDocLinks(packageDir, "typescript/framework/web", c.links); err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(filepath.Join(packageDir, "AI.md"))
			if string(got) != c.want {
				t.Errorf("AI.md =\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

// npmDocsWorkspace lays out a workspace whose project at projectPath holds
// the given documentation and package.json, with a built lib, so PackageNpm
// packs it.
func npmDocsWorkspace(t *testing.T, projectPath, rootPackageJSON, packageJSON string) (string, string) {
	t.Helper()
	wsDir := t.TempDir()
	writeDocFile(t, wsDir, "package.json", rootPackageJSON)
	writeDocFile(t, wsDir, "putnami.workspace.json", `{"projects":[]}`)
	writeDocFile(t, wsDir, projectPath+"/package.json", packageJSON)
	writeDocFile(t, wsDir, ".putnami/out/"+projectPath+"/~package/lib/index.js", "export const x = 1;\n")
	return wsDir, filepath.Join(wsDir, filepath.FromSlash(projectPath))
}

func TestPackageNpm_ShipsUserDocumentationWithLinksThatResolve(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-user-documentation", "a-repository-only-link-points-at-the-repository")
	// The project names no repository: it inherits the workspace root's, which
	// has no directory, so the links locate the project at its project path.
	wsDir, projRoot := npmDocsWorkspace(t, "packages/web",
		`{"name":"workspace","repository":{"type":"git","url":"git+https://github.com/acme/repo.git"}}`,
		`{"name":"@acme/web","version":"1.0.0"}`)
	writeDocFile(t, projRoot, "AI.md", "[Guide](doc/guide.md), [spec](specs/web.json), [ADR](doc/adr/0001-a.md).\n")
	writeDocFile(t, projRoot, "doc/guide.md", "Guide.\n")
	writeDocFile(t, projRoot, "doc/adr/0001-a.md", "Decision.\n")
	writeDocFile(t, projRoot, "doc/contributing/parity.md", "Parity.\n")

	result, err := PackageNpm(wsDir, "packages/web", "@acme/web", false, &git.VersionInfo{SHA: "0123456789ab"}, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range stagedFiles(t, result.PackageDir) {
		if strings.HasPrefix(rel, "doc/adr/") || strings.HasPrefix(rel, "doc/contributing/") {
			t.Errorf("the package carries %s", rel)
		}
	}
	ai, err := os.ReadFile(filepath.Join(result.PackageDir, "AI.md"))
	if err != nil {
		t.Fatal(err)
	}
	base := "https://github.com/acme/repo/blob/0123456789ab/packages/web/"
	if want := "[Guide](doc/guide.md), [spec](" + base + "specs/web.json), [ADR](" + base + "doc/adr/0001-a.md).\n"; string(ai) != want {
		t.Errorf("AI.md = %q, want %q", ai, want)
	}
}

// TestFrameworkPackagesShipOnlyUserDocumentation packs the documentation of
// every npm package under typescript/framework with PackageNpm and reads the
// packed file list: no decision record, no contributor page, and no relative
// link the package does not resolve.
func TestFrameworkPackagesShipOnlyUserDocumentation(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-user-documentation", "framework-packages-ship-only-user-documentation")
	frameworkRoot := filepath.Join("..", "..", "..", "framework")
	entries, err := os.ReadDir(frameworkRoot)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, entry := range entries {
		source := filepath.Join(frameworkRoot, entry.Name())
		if !entry.IsDir() || !publishesNPM(t, source) {
			continue
		}
		checked++
		t.Run(entry.Name(), func(t *testing.T) {
			var manifest struct {
				Name       string          `json:"name"`
				Repository json.RawMessage `json:"repository"`
			}
			data, err := os.ReadFile(filepath.Join(source, "package.json"))
			if err != nil || json.Unmarshal(data, &manifest) != nil || len(manifest.Repository) == 0 {
				t.Fatalf("package.json names no repository the documentation links can point at (%v)", err)
			}
			// The packed package.json keeps only what the documentation needs:
			// the dependency rewrite needs the whole workspace.
			packageJSON, _ := json.Marshal(map[string]any{"name": manifest.Name, "version": "1.0.0", "repository": manifest.Repository})
			projectPath := "typescript/framework/" + entry.Name()
			wsDir, projRoot := npmDocsWorkspace(t, projectPath, `{"name":"workspace"}`, string(packageJSON))
			for _, name := range []string{"README.md", "AI.md"} {
				if content, err := os.ReadFile(filepath.Join(source, name)); err == nil {
					writeDocFile(t, projRoot, name, string(content))
				}
			}
			if err := copyTree(filepath.Join(source, "doc"), filepath.Join(projRoot, "doc")); err != nil {
				t.Fatal(err)
			}

			result, err := PackageNpm(wsDir, projectPath, manifest.Name, false, nil, "1.0.0")
			if err != nil {
				t.Fatal(err)
			}
			for _, rel := range stagedFiles(t, result.PackageDir) {
				if strings.HasPrefix(rel, "doc/adr/") || strings.HasPrefix(rel, "doc/contributing/") {
					t.Errorf("the package carries %s", rel)
				}
			}
			for _, rel := range packagedMarkdown(result.PackageDir) {
				data, err := os.ReadFile(filepath.Join(result.PackageDir, filepath.FromSlash(rel)))
				if err != nil {
					t.Fatal(err)
				}
				for _, target := range relativeLinkTargets(string(data)) {
					file, _, _ := strings.Cut(target, "#")
					joined := path.Join(path.Dir(rel), file)
					if _, err := os.Stat(filepath.Join(result.PackageDir, filepath.FromSlash(joined))); strings.HasPrefix(joined, "../") || err != nil {
						t.Errorf("%s links to %s, which the package does not hold", rel, target)
					}
				}
			}
		})
	}
	if checked == 0 {
		t.Fatal("no framework package publishes to npm")
	}
}

// anyLinkTarget finds every markdown link target, inline or reference, in a
// way independent of the rewriter's parser: code included, so a link the
// rewriter skipped as code only passes when it resolves anyway.
var anyLinkTarget = regexp.MustCompile(`\]\(<?([^()\s>]+)>?|^\s*\[[^\]]+\]:\s*<?(\S+?)>?(?:\s|$)|href="([^"]+)"`)

// relativeLinkTargets returns the relative link targets of a markdown file,
// fenced blocks left out.
func relativeLinkTargets(markdown string) []string {
	var targets []string
	inFence := false
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range anyLinkTarget.FindAllStringSubmatch(line, -1) {
			target := m[1] + m[2] + m[3]
			if isRelativeLink(target) && !strings.HasPrefix(strings.TrimSpace(target), "#") {
				if file, _, _ := strings.Cut(target, "#"); file != "" {
					targets = append(targets, target)
				}
			}
		}
	}
	return targets
}

func copyTree(source, dest string) error {
	return filepath.WalkDir(source, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && p == source {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(source, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

var npmPackageOption = regexp.MustCompile(`"package"\s*:\s*\{[^}]*"npm"\s*:\s*true`)

func publishesNPM(t *testing.T, projectRoot string) bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(projectRoot, "putnami.json"))
	if err != nil {
		return false
	}
	return npmPackageOption.Match(data)
}

func stagedFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	return files
}
