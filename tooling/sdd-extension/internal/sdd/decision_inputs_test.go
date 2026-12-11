package sdd

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	featureproto "go.putnami.dev/protocol/features"
	"go.putnami.dev/protocol/features/spectest"
	job "go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/gitcandidate"
	workspace "go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// servicesRegistry settles one decision whose glob names a file in every
// service directory, so an edit elsewhere is outside every glob.
const servicesRegistry = `{"protocolVersion":1,"decisions":[
	{"id":"D-1","statement":"services scale to zero","settled":"2026-09-03","settledBy":"fdumay",
	 "adr":"doc/adr/0001-scale.md",
	 "check":{"kind":"json-value","files":["services/*/infra/requirements.json"],"pointer":"/scaling/minInstances","rule":"equals","value":0}},
	{"id":"D-2","statement":"every pull request names what it deletes","settled":"2026-09-03","settledBy":"fdumay","reviewOnly":true}]}`

// apiRegistry is the same decision held by the services/api project itself.
const apiRegistry = `{"protocolVersion":1,"decisions":[
	{"id":"API-1","statement":"the api scales to zero","settled":"2026-09-03","settledBy":"fdumay",
	 "check":{"kind":"json-value","files":["infra/*.json"],"pointer":"/scaling/minInstances","rule":"equals","value":0}}]}`

const (
	scaledToZero = `{"scaling":{"minInstances":0}}`
	scaledToTwo  = `{"scaling":{"minInstances":2}}`
)

// decisionKey models the key the CLI gives a decision task: the files the
// task's selector lists, with their bytes, while the answer's basis digest
// holds (the CLI asks again only when it moves); and the listing of the
// candidate cut at or below the task's directory, each path with its mode
// (the candidateFiles port).
type decisionKey struct {
	t        *testing.T
	root     string
	project  string
	selector string
	answer   wsproto.InputResolveAnswer
	basis    string
	// members, when set, is the membership the CLI keys for a task whose
	// key holds a `git:` input: the project step's.
	members func() []*workspace.Project
	// resolve answers the selector; ResolveDecisionInputs when nil.
	resolve func(root string, query wsproto.InputResolveQuery) wsproto.InputResolveAnswer
}

func (k *decisionKey) compute() string {
	k.t.Helper()
	dir := filepath.Join(k.root, filepath.FromSlash(k.project))
	digest := ""
	if k.answer.Selector != "" {
		var err error
		if digest, err = wsproto.InputBasisDigest(dir, k.answer.Basis); err != nil {
			k.t.Fatalf("basis digest: %v", err)
		}
	}
	if k.answer.Selector == "" || digest != k.basis {
		resolve := k.resolve
		if resolve == nil {
			resolve = ResolveDecisionInputs
		}
		k.answer = resolve(k.root, wsproto.InputResolveQuery{Project: k.project, Selector: k.selector})
		result := wsproto.InputResolveResult{Version: wsproto.InputResolveProtocolVersion, Extension: SDDExtensionName,
			Inputs: []wsproto.InputResolveAnswer{k.answer}}
		if diags := wsproto.ValidateInputResolveResult(&result); len(diags) > 0 {
			k.t.Fatalf("the answer breaks the input-resolve contract: %v", diags)
		}
		var err error
		if k.basis, err = wsproto.InputBasisDigest(dir, k.answer.Basis); err != nil {
			k.t.Fatalf("basis digest: %v", err)
		}
	}
	hash := sha256.New()
	for _, file := range k.answer.Files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(file)))
		if err != nil {
			k.t.Fatalf("a listed file is unreadable: %v", err)
		}
		fmt.Fprintf(hash, "selector %s %x\n", file, sha256.Sum256(data))
	}
	tree, err := gitcandidate.Open(k.root)
	if err != nil || tree == nil {
		k.t.Fatalf("open the candidate cut: %v, %v", tree, err)
	}
	for _, rel := range tree.Paths() {
		if k.project == "." || strings.HasPrefix(rel, k.project+"/") {
			mode, _ := tree.Lstat(rel)
			fmt.Fprintf(hash, "candidate %s %v\n", rel, mode)
		}
	}
	if k.members != nil {
		for _, member := range k.members() {
			fmt.Fprintf(hash, "member %s\n", member.Path)
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

// assertDecisionKeyFollowsTheVerdict applies each step and checks that the
// modeled key moves exactly when the step says so, and that the verdict
// never changes while the key stays put: what a replayed entry would get
// wrong.
func assertDecisionKeyFollowsTheVerdict(t *testing.T, key *decisionKey, verdict func() string, initial string, steps []cutStep) {
	t.Helper()
	last, got := key.compute(), verdict()
	if got != initial {
		t.Fatalf("initial verdict = %q, want %q", got, initial)
	}
	for _, step := range steps {
		step.apply()
		next, nextVerdict := key.compute(), verdict()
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

func decisionVerdict(report DecisionsReport, err error) string {
	if err == nil {
		return fmt.Sprintf("ok, %d checked", report.Summary.FilesChecked)
	}
	found := make([]string, 0, len(report.Findings)+len(report.Diagnostics))
	for _, finding := range report.Findings {
		found = append(found, finding.Decision+" "+finding.Path)
	}
	for _, finding := range report.Diagnostics {
		if finding.Severity == diag.Error {
			found = append(found, finding.Code)
		}
	}
	return strings.Join(found, ",")
}

// TestWorkspaceDecisionKeyFollowsItsGlobs proves the key of the workspace
// decision step: an edit outside every root glob keeps it, so the CLI replays
// the verdict, and every change that can move the verdict moves it.
func TestWorkspaceDecisionKeyFollowsItsGlobs(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "decisions-are-checked-per-project", "an-edit-outside-every-glob-replays-the-verdict")
	root := candidateWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, ".gitignore"), "services/local/\nservices/forced/\n")
	committedDecisions(t, root, servicesRegistry)
	writeFixtureFile(t, filepath.Join(root, "doc", "adr", "0001-scale.md"), "# ADR\n")
	writeFixtureFile(t, filepath.Join(root, "services", "api", "infra", "requirements.json"), scaledToZero)
	writeFixtureFile(t, filepath.Join(root, "services", "local", "infra", "requirements.json"), scaledToTwo)
	writeFixtureFile(t, filepath.Join(root, "services", "forced", "infra", "requirements.json"), scaledToTwo)
	writeFixtureFile(t, filepath.Join(root, "services", "excluded", "infra", "requirements.json"), scaledToTwo)
	writeFixtureFile(t, filepath.Join(root, ".git", "info", "exclude"), "services/excluded/\n")
	writeFixtureFile(t, filepath.Join(root, "README.md"), "# w\n")
	writeFixtureFile(t, filepath.Join(root, "services", "api", "main.go"), "package main\n")
	gitIn(t, root, "add", "-A")
	verdict := func() string { return decisionVerdict(BuildWorkspaceDecisionsResult(fixtureWorkspace("w", root))) }
	key := &decisionKey{t: t, root: root, project: ".", selector: DecisionsWorkspaceSelector}

	write := func(rel, contents string) func() {
		return func() { writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents) }
	}
	ok := "ok, 1 checked"
	assertDecisionKeyFollowsTheVerdict(t, key, verdict, ok, []cutStep{
		{"a tracked file no glob names is edited", write("README.md", "# w, edited\n"), false, ok},
		{"a source next to a matched file is edited", write("services/api/main.go", "package main\n\nfunc main() {}\n"), false, ok},
		{"an untracked file no glob names appears", write("notes.txt", "x"), true, ok},
		{"a matched file violates", write("services/api/infra/requirements.json", scaledToTwo), true, "D-1 services/api/infra/requirements.json"},
		{"the matched file is held again", write("services/api/infra/requirements.json", scaledToZero), true, ok},
		{"a new service's matched file violates", write("services/web/infra/requirements.json", scaledToTwo), true, "D-1 services/web/infra/requirements.json"},
		{"the new service is removed", func() { removeIn(t, root, "services/web") }, true, ok},
		{"an ignored matched file changes", write("services/local/infra/requirements.json", `{"scaling":{"minInstances":3}}`), true, ok},
		{"the ignore rule stops ignoring it", write(".gitignore", "services/forced/\n"), true, "D-1 services/local/infra/requirements.json"},
		{"it is held again", write("services/local/infra/requirements.json", scaledToZero), true, "ok, 2 checked"},
		{"an ignored matched file is force-added", func() { gitIn(t, root, "add", "-f", "services/forced/infra/requirements.json") }, true, "D-1 services/forced/infra/requirements.json"},
		{"the ADR the registry links is deleted", func() { removeIn(t, root, "doc") }, true, featureproto.ErrorCodeInvalidDecisionRegistry},
		{"the ADR is restored", write("doc/adr/0001-scale.md", "# ADR\n"), true, "D-1 services/forced/infra/requirements.json"},
		{"the registry is re-decided", write("decisions.json", strings.Replace(servicesRegistry, `"value":0`, `"value":2`, 1)),
			true, "D-1 services/api/infra/requirements.json,D-1 services/local/infra/requirements.json"},
		{"the local exclude stops excluding a violating file", write(".git/info/exclude", "\n"),
			true, "D-1 services/api/infra/requirements.json,D-1 services/local/infra/requirements.json"},
		{"that file is edited", write("services/excluded/infra/requirements.json", scaledToZero),
			true, "D-1 services/api/infra/requirements.json,D-1 services/excluded/infra/requirements.json,D-1 services/local/infra/requirements.json"},
	})
}

// TestProjectDecisionKeyFollowsItsGlobs proves the key of a project's decision
// step: it lists the project's registry and the files its globs name inside
// the project, so an edit anywhere else, the project's own sources included,
// replays the verdict.
func TestProjectDecisionKeyFollowsItsGlobs(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "decisions-are-checked-per-project", "an-edit-outside-every-glob-replays-the-verdict")
	root := candidateWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, ".gitignore"), "*.log\n")
	writeFixtureFile(t, filepath.Join(root, "services", "api", featureproto.DecisionsDirname, "API-1.json"), apiDecisionFile)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "infra", "requirements.json"), scaledToZero)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "main.go"), "package main\n")
	writeFixtureFile(t, filepath.Join(root, "services", "web", "infra", "requirements.json"), scaledToZero)
	gitIn(t, root, "add", "-A")
	ws := fixtureWorkspace("w", root, sddProject("api", "services/api"), sddProject("web", "services/web"))
	verdict := func() string { return decisionVerdict(BuildProjectDecisionsResult(ws, "/services/api")) }
	key := &decisionKey{t: t, root: root, project: "services/api", selector: DecisionsProjectSelector}

	write := func(rel, contents string) func() {
		return func() { writeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), contents) }
	}
	ok := "ok, 1 checked"
	assertDecisionKeyFollowsTheVerdict(t, key, verdict, ok, []cutStep{
		{"the project's own source is edited", write("services/api/main.go", "package main\n\nfunc main() {}\n"), false, ok},
		{"a sibling project's file of the same name violates", write("services/web/infra/requirements.json", scaledToTwo), false, ok},
		{"a file at the root is edited", write("README.md", "# w\n"), false, ok},
		{"a matched file violates", write("services/api/infra/requirements.json", scaledToTwo), true, "API-1 services/api/infra/requirements.json"},
		{"a second matched file appears", write("services/api/infra/limits.json", scaledToZero), true, "API-1 services/api/infra/requirements.json"},
		{"an ignored file appears in the project", write("services/api/debug.log", "x"), false, "API-1 services/api/infra/requirements.json"},
		{"the decision is retired", func() { removeIn(t, root, "services/api/decisions") }, true, "ok, 0 checked"},
	})
}

const apiDecisionFile = `{"protocolVersion":1,"id":"API-1","statement":"the api scales to zero","settled":"2026-09-03","settledBy":"fdumay",
	"check":{"kind":"json-value","files":["infra/*.json"],"pointer":"/scaling/minInstances","rule":"equals","value":0}}`

// TestAProjectRegistryIsCheckedByItsProject pins the split: the workspace
// step reads a project registry for what belongs to no project and judges
// none of its files, and the project's own step judges them.
func TestAProjectRegistryIsCheckedByItsProject(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "decisions-are-checked-per-project", "a-project-registry-is-checked-by-its-project")
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "services", "api", featureproto.DecisionsFilename), apiRegistry)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "infra", "requirements.json"), scaledToTwo)
	ws := fixtureWorkspace("w", root, sddProject("api", "services/api"), sddProject("web", "services/web"))

	workspaceReport, err := BuildWorkspaceDecisionsResult(ws)
	if err != nil || workspaceReport.Summary.FilesChecked != 0 || len(workspaceReport.Findings) != 0 {
		t.Fatalf("the workspace step judged a project's files: %+v, %v", workspaceReport, err)
	}
	if !reflect.DeepEqual(workspaceReport.Registries, []string{"services/api/decisions.json"}) {
		t.Fatalf("the workspace step read registries %v, want the project's", workspaceReport.Registries)
	}
	if got := decisionVerdict(BuildProjectDecisionsResult(ws, "/services/api")); got != "API-1 services/api/infra/requirements.json" {
		t.Fatalf("project verdict = %q, want the violation", got)
	}
	if got := decisionVerdict(BuildProjectDecisionsResult(ws, "/services/web")); got != "ok, 0 checked" {
		t.Fatalf("a project without a registry = %q, want adoption", got)
	}
	if _, err := BuildProjectDecisionsResult(ws, "/missing"); err == nil {
		t.Fatal("a project the workspace does not hold was validated")
	}

	// The root registry belongs to the workspace step, even when the root is
	// itself a project.
	committedDecisions(t, root, strings.Replace(apiRegistry, `"infra/*.json"`, `"services/*/infra/*.json"`, 1))
	rooted := fixtureWorkspace("w", root, sddProject("root", ""), sddProject("api", "services/api"))
	if got := decisionVerdict(BuildProjectDecisionsResult(rooted, rooted.Projects[0].ID)); got != "ok, 0 checked" {
		t.Fatalf("the root project's step = %q, want nothing proved", got)
	}
	answer := ResolveDecisionInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: DecisionsProjectSelector})
	if len(answer.Files) != 0 || answer.Error != "" {
		t.Fatalf("decisions:project at the root = %+v, want nothing listed", answer)
	}
}

// TestARegistryOutsideValidateIsRefused closes the gap a per-project step
// opens: a project registry whose project does not run @putnami/sdd would be
// proved by no task, so the workspace step refuses it, naming the remedy.
func TestARegistryOutsideValidateIsRefused(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "decisions-are-checked-per-project", "a-registry-outside-validate-is-refused")
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "bench", featureproto.DecisionsFilename), apiRegistry)
	writeFixtureFile(t, filepath.Join(root, "sdd", "putnami.extension.json"), `{"name":"@putnami/sdd"}`)

	bench := appProject("bench", "bench")
	bench.Extensions = []string{"/typescript/extension"}
	report, err := BuildWorkspaceDecisionsResult(fixtureWorkspace("w", root, bench))
	if err == nil || len(report.Diagnostics) != 1 || report.Diagnostics[0].Field != "bench/decisions.json" ||
		!strings.Contains(report.Diagnostics[0].Message, "add @putnami/sdd to the project's extensions") {
		t.Fatalf("a registry no validate proves = %+v, %v; want one refusal naming the remedy", report.Diagnostics, err)
	}

	// A path reference is named by the manifest it points at.
	bench.Extensions = []string{"/typescript/extension", "/sdd"}
	if _, err := BuildWorkspaceDecisionsResult(fixtureWorkspace("w", root, bench)); err != nil {
		t.Fatalf("a project that runs @putnami/sdd through a path reference was refused: %v", err)
	}
}

// TestDecisionSelectorsListWhatTheVerdictReads pins the answers: what each
// selector lists, and that a file no glob names is never listed.
func TestDecisionSelectorsListWhatTheVerdictReads(t *testing.T) {
	root := decisionsWorkspace(t)
	committedDecisions(t, root, servicesRegistry)
	writeFixtureFile(t, filepath.Join(root, "doc", "adr", "0001-scale.md"), "# ADR\n")
	writeFixtureFile(t, filepath.Join(root, "services", "api", "infra", "requirements.json"), scaledToZero)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "node_modules", "infra", "requirements.json"), scaledToTwo)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "putnami.json"), `{"extensions":["/sdd","@putnami/go"]}`)
	writeFixtureFile(t, filepath.Join(root, "services", "api", featureproto.DecisionsDirname, "API-1.json"), apiDecisionFile)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "infra", "limits.json"), scaledToZero)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "main.go"), "package main\n")
	writeFixtureFile(t, filepath.Join(root, "putnami.workspace.json"), `{}`)

	workspaceAnswer := ResolveDecisionInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: DecisionsWorkspaceSelector})
	if want := []string{
		"decisions.json",
		"doc/adr/0001-scale.md",
		"services/api/decisions/API-1.json",
		"services/api/infra/requirements.json",
		"services/api/putnami.json",
	}; !reflect.DeepEqual(workspaceAnswer.Files, want) {
		t.Errorf("decisions:workspace files = %v, want %v", workspaceAnswer.Files, want)
	}
	projectAnswer := ResolveDecisionInputs(root, wsproto.InputResolveQuery{Project: "services/api", Selector: DecisionsProjectSelector})
	if want := []string{"decisions/API-1.json", "infra/limits.json", "infra/requirements.json"}; !reflect.DeepEqual(projectAnswer.Files, want) {
		t.Errorf("decisions:project files = %v, want %v", projectAnswer.Files, want)
	}
	for _, answer := range []wsproto.InputResolveAnswer{workspaceAnswer, projectAnswer} {
		result := wsproto.InputResolveResult{Version: wsproto.InputResolveProtocolVersion, Extension: SDDExtensionName,
			Inputs: []wsproto.InputResolveAnswer{answer}}
		if diags := wsproto.ValidateInputResolveResult(&result); len(diags) > 0 {
			t.Errorf("%s breaks the input-resolve contract: %v", answer.Selector, diags)
		}
	}

	// A root check that names the workspace config reads every byte of it,
	// extension pins included, so the answer lists it.
	committedDecisions(t, root, `{"protocolVersion":1,"decisions":[
	{"id":"D-3","statement":"the workspace pins its extensions","settled":"2026-12-11","settledBy":"owner",
	 "check":{"kind":"json-value","files":["putnami.workspace.json"],"pointer":"/name","rule":"equals","value":"w"}}]}`)
	if answer := ResolveDecisionInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: DecisionsWorkspaceSelector}); !slices.Contains(answer.Files, "putnami.workspace.json") {
		t.Errorf("decisions:workspace files = %v, want the workspace config a root check names", answer.Files)
	}

	for _, query := range []wsproto.InputResolveQuery{
		{Project: "services/api", Selector: DecisionsWorkspaceSelector},
		{Project: ".", Selector: "decisions:other"},
	} {
		if answer := ResolveDecisionInputs(root, query); answer.Error == "" || len(answer.Files) != 0 {
			t.Errorf("%+v = %+v, want an error answer", query, answer)
		}
	}
}

// TestDecisionGlobBaseSelectsEveryMatch keeps the basis a superset of what a
// glob can match, whatever the matcher.
func TestDecisionGlobBaseSelectsEveryMatch(t *testing.T) {
	for glob, want := range map[string]string{
		"putnami.workspace.json":          "putnami.workspace.json",
		"./putnami.ci.json":               "putnami.ci.json",
		"sites/*/putnami.json":            "sites/**",
		"baselines/main-agent*.json":      "baselines/**",
		"**/infra/requirements.json":      "**",
		"a//b.json":                       "a/**",
		"!notes.json":                     "**",
		"fixtures/conventions/[ab].json":  "fixtures/conventions/**",
		"fixtures/conventions/case?.json": "fixtures/conventions/**",
	} {
		if got := decisionGlobBase(glob); got != want {
			t.Errorf("decisionGlobBase(%q) = %q, want %q", glob, got, want)
		}
	}
}

// TestAnUnusableDecisionNeverHidesTheOthersFiles keeps every parsable
// decision's files keyed when another decision file of the scope does not
// parse: an ignored draft the verdict never reads must not drop them.
func TestAnUnusableDecisionNeverHidesTheOthersFiles(t *testing.T) {
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, featureproto.DecisionsDirname, "staging.json"), `{"protocolVersion":1,"id":"staging",
		"statement":"s","settled":"2026-01-02","settledBy":"x",
		"check":{"kind":"json-value","files":["putnami.ci.json"],"pointer":"/a","rule":"equals","value":1}}`)
	writeFixtureFile(t, filepath.Join(root, featureproto.DecisionsDirname, "zz-draft.json"), `{"protocolVersion":1,`)
	writeFixtureFile(t, filepath.Join(root, "putnami.ci.json"), `{"a":1}`)
	answer := ResolveDecisionInputs(root, wsproto.InputResolveQuery{Project: ".", Selector: DecisionsWorkspaceSelector})
	if !slices.Contains(answer.Files, "putnami.ci.json") {
		t.Fatalf("decisions:workspace files = %v: an unusable draft hid the files of a usable decision", answer.Files)
	}
}

// TestADecisionReachingANestedProjectIsRefused: a changed file selects the
// project that owns it, so a project decision whose glob reaches a nested
// project's file would never run on its edit. The step refuses it, whether
// the nested project has a putnami.json or only a marker, and its key holds
// the membership the rule reads: an `includes` edit moves it.
func TestADecisionReachingANestedProjectIsRefused(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "decisions-are-checked-per-project", "a-registry-outside-validate-is-refused")
	root := candidateWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "svc", featureproto.DecisionsFilename),
		strings.Replace(apiRegistry, `"infra/*.json"`, `"**/infra/requirements.json"`, 1))
	writeFixtureFile(t, filepath.Join(root, "svc", "infra", "requirements.json"), scaledToZero)
	writeFixtureFile(t, filepath.Join(root, "svc", "api", "infra", "requirements.json"), scaledToZero)
	writeFixtureFile(t, filepath.Join(root, "svc", "web", "package.json"), `{"name":"web"}`)
	writeFixtureFile(t, filepath.Join(root, "svc", "web", "infra", "requirements.json"), scaledToZero)
	gitIn(t, root, "add", "-A")
	members := []*workspace.Project{sddProject("svc", "svc")}
	verdict := func() string {
		return decisionVerdict(BuildProjectDecisionsResult(fixtureWorkspace("w", root, members...), "/svc"))
	}
	key := &decisionKey{t: t, root: root, project: "svc", selector: DecisionsProjectSelector,
		members: func() []*workspace.Project { return members }}
	refused := featureproto.ErrorCodeInvalidDecisionRegistry
	assertDecisionKeyFollowsTheVerdict(t, key, verdict, "ok, 3 checked", []cutStep{
		{"an includes edit makes svc/web, with only a package.json, a member", func() {
			members = append(members, sddProject("web", "svc/web"))
		}, true, refused},
		{"the membership drops it again", func() { members = members[:1] }, true, "ok, 3 checked"},
		{"svc/api gets a putnami.json no includes reaches", func() {
			writeFixtureFile(t, filepath.Join(root, "svc", "api", "putnami.json"), `{"name":"api"}`)
		}, true, "ok, 3 checked"},
		{"an includes edit makes svc/api a member", func() { members = append(members, sddProject("api", "svc/api")) }, true, refused},
	})

	report, err := BuildProjectDecisionsResult(fixtureWorkspace("w", root, members...), "/svc")
	if err == nil || len(report.Diagnostics) != 1 || report.Diagnostics[0].Field != "svc/decisions.json" ||
		!strings.Contains(report.Diagnostics[0].Message, "svc/api/infra/requirements.json, which project /svc/api nested in /svc owns") {
		t.Fatalf("a glob reaching a nested project = %+v, %v; want one refusal naming the file and its owner", report.Diagnostics, err)
	}
}

// TestARegistryWhoseValidateIsDisabledIsRefused: a project that disables
// validate never runs its decisions step, so the workspace step refuses its
// registry, whichever file disables it.
func TestARegistryWhoseValidateIsDisabledIsRefused(t *testing.T) {
	spectest.Proves(t, "tooling/specification-driven-development", "decisions-are-checked-per-project", "a-registry-outside-validate-is-refused")
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "api", featureproto.DecisionsFilename), apiRegistry)
	api := sddProject("api", "api")
	api.Config = &wsproto.ProjectConfig{Name: "api", Disable: &wsproto.ProjectDisableConfig{Jobs: []string{"validate"}}}
	report, err := BuildWorkspaceDecisionsResult(fixtureWorkspace("w", root, api))
	if err == nil || len(report.Diagnostics) != 1 || !strings.Contains(report.Diagnostics[0].Message, "whose validate its putnami.json disables") {
		t.Fatalf("a registry whose validate is disabled = %+v, %v; want one refusal", report.Diagnostics, err)
	}
	api.Config = nil
	if _, err := BuildWorkspaceDecisionsResult(fixtureWorkspace("w", root, api)); err != nil {
		t.Fatalf("a registry whose validate runs was refused: %v", err)
	}
	// The job context carries no workspace configuration: the step reads the
	// file the decisions:workspace answer keys.
	writeFixtureFile(t, filepath.Join(root, "putnami.workspace.json"), `{"disable":{"jobs":["@putnami/sdd:validate"]}}`)
	if _, err := BuildWorkspaceDecisionsResult(fixtureWorkspace("w", root, api)); err == nil {
		t.Fatal("a registry whose validate the workspace disables passed")
	}
}

// TestAProjectStepReadsTheCutItsContextCarries keeps the project step on the
// candidate cut its candidateFiles port keys, which covers the project
// directory alone: a file the cut does not list is never read, whatever Git
// would answer. Outside a Git work tree, a fallback to Git would read the disk.
func TestAProjectStepReadsTheCutItsContextCarries(t *testing.T) {
	root := decisionsWorkspace(t)
	writeFixtureFile(t, filepath.Join(root, "services", "api", featureproto.DecisionsFilename), apiRegistry)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "infra", "requirements.json"), scaledToZero)
	writeFixtureFile(t, filepath.Join(root, "services", "api", "infra", "unlisted.json"), scaledToTwo)
	ws := fixtureWorkspace("w", root, sddProject("api", "services/api"))
	ws.Tree = &job.Tree{
		CandidateDirectories: []string{"services/api"},
		CandidateFiles: []job.CandidateFile{
			{Path: "services/api/decisions.json", Mode: "100644"},
			{Path: "services/api/infra/requirements.json", Mode: "100644"},
		},
	}
	if got := decisionVerdict(BuildProjectDecisionsResult(ws, "/services/api")); got != "ok, 1 checked" {
		t.Fatalf("project verdict = %q, want the one file the context's cut lists", got)
	}
}
