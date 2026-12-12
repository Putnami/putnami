package sdd

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	wsproto "go.putnami.dev/protocol/workspace"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// docsPatternsConfig is a putnami.workspace.json whose one docs entry selects
// every README.md and doc/ tree outside node_modules and dot directories.
const docsPatternsConfig = `{"options":{"evidence":{"documents":[{"type":"docs","patterns":` +
	`["**/README.md","**/doc/**/*.md","!**/node_modules/**","!**/.*/**/*"]}]}}}`

// docsKey models the key of docs-links-validate: what the selector lists, the
// listing of the cut, the membership, and the workspace config the key holds.
func docsKey(t *testing.T, root string, members func() []*workspace.Project) func() string {
	key := &decisionKey{t: t, root: root, project: ".", selector: DocsWorkspaceSelector, resolve: ResolveDocsInputs, members: members}
	return func() string {
		config, _ := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename))
		return fmt.Sprintf("%s %x", key.compute(), sha256.Sum256(config))
	}
}

// docsVerdict runs the gate with the options the job context would carry.
func docsVerdict(t *testing.T, root string, members func() []*workspace.Project) func() string {
	return func() string {
		t.Helper()
		var config struct {
			Options map[string]map[string]any `json:"options"`
		}
		if data, err := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename)); err == nil {
			if err := json.Unmarshal(data, &config); err != nil {
				t.Fatal(err)
			}
		}
		report, _, err := BuildDocsLinksResult(fixtureWorkspace("w", root, members()...), config.Options)
		if err == nil {
			return fmt.Sprintf("ok, %d documents", report.Documents)
		}
		found := make([]string, 0, len(report.Findings))
		for _, finding := range report.Findings {
			found = append(found, finding.File+" "+finding.Target)
		}
		if len(found) == 0 {
			return "error: " + err.Error()
		}
		return strings.Join(found, ", ")
	}
}

// TestDocsKeyFollowsWhatTheLinksRead proves the key of the link step on a
// workspace with docs patterns: an edit to a source file, to a document the
// patterns leave out or to a link target no anchor names keeps it, so the CLI
// replays the verdict, and every change that can move the verdict moves it.
func TestDocsKeyFollowsWhatTheLinksRead(t *testing.T) {
	root := docsWorkspace(t)
	gitIn(t, root, "init", "-q")
	write := func(rel, contents string) func() {
		return func() { writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents) }
	}
	write(wsproto.WorkspaceConfigFilename, docsPatternsConfig)()
	write("tooling/lib/main.go", "package lib\n")()
	write("tooling/lib/CHANGELOG.md", "# Changelog\n")()
	write("tooling/lib/doc/plain.md", "# Plain\n\n[code](../main.go)\n")()
	members := func() []*workspace.Project { return []*workspace.Project{appProject("lib", "tooling/lib")} }
	ok := "ok, 4 documents"
	assertKeyFollowsTheVerdict(t, docsKey(t, root, members), docsVerdict(t, root, members), ok, []cutStep{
		{"a source file a link names is edited", write("tooling/lib/main.go", "package lib\n\nvar x = 1\n"), false, ok},
		{"a document the patterns leave out is edited", write("tooling/lib/CHANGELOG.md", "# Changelog, edited\n"), false, ok},
		{"a document is edited", write("tooling/lib/README.md", "# Lib\n\n## Usage\n\n[the guide](../doc/guide.md) again\n"), true, ok},
		{"a heading an anchor names is renamed", write("tooling/doc/guide.md", "# Guide\n\n## Setup\n\n[lib](../lib/README.md#usage)\n"),
			true, "README.md tooling/doc/guide.md#set-up"},
		{"it is named again", write("tooling/doc/guide.md", "# Guide\n\n## Set up\n\n[lib](../lib/README.md#usage)\n"), true, ok},
		{"a link target is deleted", func() { removeIn(t, root, "tooling/lib/main.go") }, true, "tooling/lib/doc/plain.md ../main.go"},
		{"it is restored", write("tooling/lib/main.go", "package lib\n"), true, ok},
		{"the patterns leave the doc trees out", write(wsproto.WorkspaceConfigFilename,
			`{"options":{"evidence":{"documents":[{"type":"docs","patterns":["**/README.md"]}]}}}`), true, "ok, 2 documents"},
	})
}

// TestDocsKeyFollowsTheDefaultDocuments proves the key of the link step on a
// workspace that lists no docs patterns: the documents of every project, less
// those of a project whose putnami.json turns the check off.
func TestDocsKeyFollowsTheDefaultDocuments(t *testing.T) {
	root := docsWorkspace(t)
	gitIn(t, root, "init", "-q")
	write := func(rel, contents string) func() {
		return func() { writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents) }
	}
	write("tooling/lib/main.go", "package lib\n")()
	members := func() []*workspace.Project { return []*workspace.Project{appProject("lib", "tooling/lib")} }
	ok := "ok, 3 documents"
	assertKeyFollowsTheVerdict(t, docsKey(t, root, members), docsVerdict(t, root, members), ok, []cutStep{
		{"a source file is edited", write("tooling/lib/main.go", "package lib\n\nvar x = 1\n"), false, ok},
		{"a broken link is written", write("tooling/lib/README.md", "# Lib\n\n## Usage\n\n[gone](missing.md)\n"), true, "tooling/lib/README.md missing.md"},
		{"the project turns the check off", write("tooling/lib/putnami.json", `{"options":{"lint":{"docs-links":false}}}`), true, "ok, 2 documents"},
		{"it turns it on again", write("tooling/lib/putnami.json", "{}"), true, "tooling/lib/README.md missing.md"},
	})
}

// TestDocsSelectorListsTheDocumentsAndTheirAnchoredTargets pins the answer:
// the documents the patterns select and the files an anchor names, with a
// basis that holds the config, the patterns and each target's existence.
func TestDocsSelectorListsTheDocumentsAndTheirAnchoredTargets(t *testing.T) {
	root := docsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), docsPatternsConfig)
	writeFixtureFile(t, filepath.Join(root, "tooling", "lib", "doc", "a.md"), "[changes](../CHANGELOG.md#v1)\n")
	writeFixtureFile(t, filepath.Join(root, "node_modules", "x", "README.md"), "# X\n")
	answer := ResolveDocsInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: DocsWorkspaceSelector})
	if answer.Error != "" {
		t.Fatalf("answer error: %s", answer.Error)
	}
	want := []string{"README.md", "tooling/doc/guide.md", "tooling/lib/README.md", "tooling/lib/doc/a.md"}
	if !reflect.DeepEqual(answer.Files, want) {
		t.Errorf("files = %v, want %v: a missing anchored target is not listed, node_modules is excluded", answer.Files, want)
	}
	result := wsproto.InputResolveResult{Version: wsproto.InputResolveProtocolVersion, Extension: SDDExtensionName,
		Inputs: []wsproto.InputResolveAnswer{answer}}
	if diags := wsproto.ValidateInputResolveResult(&result); len(diags) > 0 {
		t.Fatalf("the answer breaks the input-resolve contract: %v", diags)
	}
	before := basisDigestOf(t, root, answer.Basis)
	writeFixtureFile(t, filepath.Join(root, "tooling", "lib", "CHANGELOG.md"), "# Changelog\n\n## v1\n")
	if basisDigestOf(t, root, answer.Basis) == before {
		t.Error("the anchored target appeared and the basis kept its digest: the answer would go stale")
	}
	again := ResolveDocsInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: DocsWorkspaceSelector})
	if want := []string{"README.md", "tooling/doc/guide.md", "tooling/lib/CHANGELOG.md", "tooling/lib/README.md", "tooling/lib/doc/a.md"}; !reflect.DeepEqual(again.Files, want) {
		t.Errorf("after the anchored target appears, files = %v, want %v", again.Files, want)
	}
	if answer := ResolveDocsInputs(root, wsproto.InputResolveQuery{Project: "tooling/lib", Selector: DocsWorkspaceSelector}); answer.Error == "" {
		t.Error("docs:workspace answered for a project directory, want an error")
	}
}

// assertKeyFollowsTheVerdict applies each step and checks that the modeled
// key moves exactly when the step says so, and that the verdict never changes
// while the key stays put.
func assertKeyFollowsTheVerdict(t *testing.T, key func() string, verdict func() string, initial string, steps []cutStep) {
	t.Helper()
	last, got := key(), verdict()
	if got != initial {
		t.Fatalf("initial verdict = %q, want %q", got, initial)
	}
	for _, step := range steps {
		step.apply()
		next, nextVerdict := key(), verdict()
		if moved := next != last; moved != step.moves {
			t.Errorf("%s: key moved = %v, want %v", step.name, moved, step.moves)
		}
		if next == last && nextVerdict != got {
			t.Errorf("%s: verdict moved from %q to %q while the key stayed put", step.name, got, nextVerdict)
		}
		if nextVerdict != step.verdict {
			t.Errorf("%s: verdict = %q, want %q", step.name, nextVerdict, step.verdict)
		}
		last, got = next, nextVerdict
	}
}

// basisDigestOf is the digest of basis at root.
func basisDigestOf(t *testing.T, root string, basis wsproto.InputBasis) string {
	t.Helper()
	digest, err := wsproto.InputBasisDigest(root, basis)
	if err != nil {
		t.Fatal(err)
	}
	return digest
}

// TestDocsSelectorFollowsLinksAndDotDirectoryProjects lists an anchored
// target behind a symbolic link, whose headings the verdict reads through it,
// and, without docs patterns, the documents of a project in a dot directory,
// which the verdict reads on its own.
func TestDocsSelectorFollowsLinksAndDotDirectoryProjects(t *testing.T) {
	root := docsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "shared", "real.md"), "# Real\n")
	symlinkIn(t, root, "../../../shared/real.md", "tooling/lib/doc/alias.md")
	writeFixtureFile(t, filepath.Join(root, "tooling", "lib", "doc", "a.md"), "[alias](alias.md#real)\n")
	writeFixtureFile(t, filepath.Join(root, ".tools", "member", "README.md"), "# Member\n")
	answer := ResolveDocsInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: DocsWorkspaceSelector})
	for _, want := range []string{"tooling/lib/doc/alias.md", ".tools/member/README.md"} {
		if !slices.Contains(answer.Files, want) {
			t.Errorf("files = %v, want %s among them", answer.Files, want)
		}
	}
}

// TestDocsSelectorBasisFollowsLinkHops moves the basis when what a link names
// appears or changes, although the basis walk follows no link: a dangling
// anchored target that a later commit creates is listed again.
func TestDocsSelectorBasisFollowsLinkHops(t *testing.T) {
	root := docsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, wsproto.WorkspaceConfigFilename), docsPatternsConfig)
	symlinkIn(t, root, "../../../shared/real.md", "tooling/lib/doc/alias.md")
	writeFixtureFile(t, filepath.Join(root, "tooling", "lib", "doc", "a.md"), "[alias](alias.md#real)\n")
	query := wsproto.InputResolveQuery{Project: ".", Selector: DocsWorkspaceSelector}
	answer := ResolveDocsInputs(root, query)
	if slices.Contains(answer.Files, "tooling/lib/doc/alias.md") {
		t.Fatalf("files = %v: a dangling link is listed", answer.Files)
	}
	before := basisDigestOf(t, root, answer.Basis)
	writeFixtureFile(t, filepath.Join(root, "shared", "real.md"), "# Real\n")
	if basisDigestOf(t, root, answer.Basis) == before {
		t.Fatal("the link's target appeared and the basis kept its digest: the answer would go stale")
	}
	if again := ResolveDocsInputs(root, query); !slices.Contains(again.Files, "tooling/lib/doc/alias.md") {
		t.Errorf("files = %v, want the anchored target behind the link", again.Files)
	}
}
