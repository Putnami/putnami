package sdd

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	featureproto "go.putnami.dev/protocol/features"
	wsproto "go.putnami.dev/protocol/workspace"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// externalSpecManifest declares demo/outcome with an OpenSpec spec under
// specs-external/outcome, outside every project's specs/ directory.
const externalSpecManifest = `{
  "protocolVersion": 1,
  "namespace": "demo",
  "features": [{"id":"demo/outcome","type":"feature","name":"Outcome","outcome":"A user gets an outcome","owner":"demo","target":"modeled",
    "spec":{"format":"openspec","path":"specs-external/outcome"}}]
}`

// TestFeatureCoverageKeyFollowsWhatItReads proves the key of the coverage
// step: an edit to a README or a source file keeps it, so the CLI replays the
// verdict, and every change that can move the verdict moves it.
func TestFeatureCoverageKeyFollowsWhatItReads(t *testing.T) {
	ws := coverageWorkspace(t, nil)
	root := ws.Root
	gitIn(t, root, "init", "-q")
	write := func(rel, contents string) func() {
		return func() { writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents) }
	}
	write("wire/main.go", "package wire\n")()
	members := func() []*workspace.Project { return ws.Projects }
	key := &decisionKey{t: t, root: root, project: ".", selector: SpecsWorkspaceSelector, resolve: ResolveSpecInputs, members: members}
	verdict := func() string {
		report, err := BuildFeatureCoverageResult(ws, coverageOptions())
		if err == nil {
			return "ok"
		}
		return strings.Join(coverageFindings(report), ",")
	}
	uncovered := ErrorCodeUncoveredProject + " wire/putnami.json#featureAuthority"
	assertKeyFollowsTheVerdict(t, key.compute, verdict, uncovered, []cutStep{
		{"a README is edited", write("wire/README.md", "# wire, edited\n"), false, uncovered},
		{"a source file is edited", write("wire/main.go", "package wire\n\nvar x = 1\n"), false, uncovered},
		{"the project hosts a spec", write("wire/specs/outcome.json", coverageSpec), true, "ok"},
		{"the spec is removed", func() { removeIn(t, root, "wire/specs") }, true, uncovered},
		{"the project declares a feature", write("wire/"+featureproto.ManifestFilename, coverageFeatureManifest), true, "ok"},
	})
}

// TestSpecsSelectorListsTheExternalSpecsTheManifestsName pins the answer: the
// manifests, native specs and baselines outside the excluded directories, and
// every file of an external spec a manifest names, whose edit then moves the
// key of both spec steps.
func TestSpecsSelectorListsTheExternalSpecsTheManifestsName(t *testing.T) {
	root := decisionsWorkspace(t)
	write := func(rel, contents string) {
		writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents)
	}
	write("app/"+featureproto.ManifestFilename, externalSpecManifest)
	write("app/specs/native.json", coverageSpec)
	write("app/"+featureproto.SpecsBaselineFilename, "{}")
	write("app/features/x.json", `{"id":"demo/x","spec":{"format":"gherkin","path":"app/x.feature"}}`)
	write("app/x.feature", "Feature: x\n")
	write("specs-external/outcome/spec.md", "# Outcome\n")
	write("specs-external/outcome/nested/more.md", "# More\n")
	write("app/README.md", "# App\n")
	write("node_modules/dep/"+featureproto.ManifestFilename, externalSpecManifest)
	answer := ResolveSpecInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: SpecsWorkspaceSelector})
	if answer.Error != "" {
		t.Fatalf("answer error: %s", answer.Error)
	}
	want := []string{
		"app/features/x.json", "app/putnami.features.json", "app/specs.baseline.json", "app/specs/native.json", "app/x.feature",
		"specs-external/outcome/nested/more.md", "specs-external/outcome/spec.md",
	}
	if !reflect.DeepEqual(answer.Files, want) {
		t.Errorf("files = %v, want %v", answer.Files, want)
	}
	result := wsproto.InputResolveResult{Version: wsproto.InputResolveProtocolVersion, Extension: SDDExtensionName,
		Inputs: []wsproto.InputResolveAnswer{answer}}
	if diags := wsproto.ValidateInputResolveResult(&result); len(diags) > 0 {
		t.Fatalf("the answer breaks the input-resolve contract: %v", diags)
	}
	before := basisDigestOf(t, root, answer.Basis)
	write("specs-external/outcome/added.md", "# Added\n")
	if basisDigestOf(t, root, answer.Basis) == before {
		t.Error("a file was added to an external spec and the basis kept its digest: the answer would go stale")
	}
	before = basisDigestOf(t, root, answer.Basis)
	write("app/README.md", "# App, edited\n")
	if basisDigestOf(t, root, answer.Basis) != before {
		t.Error("a README edit moved the basis: the answer would be asked again for nothing")
	}
	if answer := ResolveSpecInputs(root, wsproto.InputResolveQuery{Project: "app", Selector: SpecsWorkspaceSelector}); answer.Error == "" {
		t.Error("specs:workspace answered for a project directory, want an error")
	}
	if got := fmt.Sprint(externalSpecPaths(filepath.Join(root, "app", "features", "x.json"))); got != "[app/x.feature]" {
		t.Errorf("externalSpecPaths of a feature document = %s, want [app/x.feature]", got)
	}
}

// TestSpecsSelectorListsSpecsInDotDirectories keys what the verdict reads
// there: Kiro keeps its specs under .kiro/specs, and a member may live in a
// dot directory. The .git directory and the .putnami store stay out.
func TestSpecsSelectorListsSpecsInDotDirectories(t *testing.T) {
	root := decisionsWorkspace(t)
	write := func(rel, contents string) {
		writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents)
	}
	write("app/"+featureproto.ManifestFilename, `{"features":[{"id":"demo/k","spec":{"format":"kiro","path":".kiro/specs/k"}}]}`)
	write(".kiro/specs/k/requirements.md", "# K\n")
	write(".tools/member/specs/native.json", coverageSpec)
	write(".putnami/store/specs/x.json", coverageSpec)
	answer := ResolveSpecInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: SpecsWorkspaceSelector})
	want := []string{".kiro/specs/k/requirements.md", ".tools/member/specs/native.json", "app/putnami.features.json"}
	if !reflect.DeepEqual(answer.Files, want) {
		t.Errorf("files = %v, want %v", answer.Files, want)
	}
}

// TestSpecsSelectorFollowsALinkedSpecDirectory lists the files of an external
// spec directory behind a symbolic link, and its basis moves when a file is
// added there, although the basis walk follows no link.
func TestSpecsSelectorFollowsALinkedSpecDirectory(t *testing.T) {
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "app", featureproto.ManifestFilename),
		`{"features":[{"id":"demo/k","spec":{"format":"kiro","path":".kiro/specs/k"}}]}`)
	writeFixtureFile(t, filepath.Join(root, "shared", "k", "design.md"), "# K\n")
	symlinkIn(t, root, "../../shared/k", ".kiro/specs/k")
	query := wsproto.InputResolveQuery{Project: ".", Selector: SpecsWorkspaceSelector}
	answer := ResolveSpecInputs(root, query)
	if !slices.Contains(answer.Files, ".kiro/specs/k/design.md") {
		t.Fatalf("files = %v, want the spec file behind the link", answer.Files)
	}
	before := basisDigestOf(t, root, answer.Basis)
	writeFixtureFile(t, filepath.Join(root, "shared", "k", "requirements.md"), "# R\n")
	if basisDigestOf(t, root, answer.Basis) == before {
		t.Error("a file was added behind the linked spec directory and the basis kept its digest")
	}
}

// TestSpecsSelectorBasisFollowsAParentDirectoryLink moves the basis when a
// file appears under a spec directory reached through a link on a parent
// directory, which a walk of the basis does not follow.
func TestSpecsSelectorBasisFollowsAParentDirectoryLink(t *testing.T) {
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "app", featureproto.ManifestFilename),
		`{"features":[{"id":"demo/k","spec":{"format":"kiro","path":".kiro/specs/k"}}]}`)
	writeFixtureFile(t, filepath.Join(root, "shared", "kiro", "specs", "k", "design.md"), "# K\n")
	symlinkIn(t, root, "shared/kiro", ".kiro")
	answer := ResolveSpecInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: SpecsWorkspaceSelector})
	if !slices.Contains(answer.Files, ".kiro/specs/k/design.md") {
		t.Fatalf("files = %v, want the spec file behind the parent link", answer.Files)
	}
	before := basisDigestOf(t, root, answer.Basis)
	writeFixtureFile(t, filepath.Join(root, "shared", "kiro", "specs", "k", "requirements.md"), "# R\n")
	if basisDigestOf(t, root, answer.Basis) == before {
		t.Error("a file was added behind the parent directory link and the basis kept its digest")
	}
}

// TestOwnersSelectorListsWhatALinkedPutnamiJSONNames keys the file a linked
// putnami.json resolves to, which codeowners-sync reads through the link.
func TestOwnersSelectorListsWhatALinkedPutnamiJSONNames(t *testing.T) {
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "app", "putnami.json"), "{}")
	writeFixtureFile(t, filepath.Join(root, "shared", "svc-owners.json"), `{"options":{"sdd":{"owners":["@a"]}}}`)
	symlinkIn(t, root, "../shared/svc-owners.json", "svc/putnami.json")
	query := wsproto.InputResolveQuery{Project: ".", Selector: OwnersWorkspaceSelector}
	answer := ResolveOwnerInputs(root, query)
	if want := []string{"shared/svc-owners.json"}; !reflect.DeepEqual(answer.Files, want) {
		t.Errorf("files = %v, want %v", answer.Files, want)
	}
	result := wsproto.InputResolveResult{Version: wsproto.InputResolveProtocolVersion, Extension: SDDExtensionName,
		Inputs: []wsproto.InputResolveAnswer{answer}}
	if diags := wsproto.ValidateInputResolveResult(&result); len(diags) > 0 {
		t.Fatalf("the answer breaks the input-resolve contract: %v", diags)
	}
	before := basisDigestOf(t, root, answer.Basis)
	removeIn(t, root, "svc/putnami.json")
	symlinkIn(t, root, "../app/putnami.json", "svc/putnami.json")
	if basisDigestOf(t, root, answer.Basis) == before {
		t.Error("the link was retargeted and the basis kept its digest")
	}
}

// TestOwnersSelectorFollowsADanglingLink states that a linked putnami.json
// names nothing yet, so the answer is asked again once the file appears.
func TestOwnersSelectorFollowsADanglingLink(t *testing.T) {
	root := decisionsWorkspace(t)
	symlinkIn(t, root, "../shared/svc-owners.json", "svc/putnami.json")
	query := wsproto.InputResolveQuery{Project: ".", Selector: OwnersWorkspaceSelector}
	answer := ResolveOwnerInputs(root, query)
	if len(answer.Files) != 0 {
		t.Fatalf("files = %v, want none: the link names no file yet", answer.Files)
	}
	before := basisDigestOf(t, root, answer.Basis)
	writeFixtureFile(t, filepath.Join(root, "shared", "svc-owners.json"), `{"options":{"sdd":{"owners":["@a"]}}}`)
	if basisDigestOf(t, root, answer.Basis) == before {
		t.Fatal("the linked file appeared and the basis kept its digest: the empty answer would be replayed")
	}
	if again := ResolveOwnerInputs(root, query); !reflect.DeepEqual(again.Files, []string{"shared/svc-owners.json"}) {
		t.Errorf("files = %v, want the linked file", again.Files)
	}
}
