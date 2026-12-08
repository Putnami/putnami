package nx

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	detect "go.putnami.dev/tooling/observe/detect/nx"
	"go.putnami.dev/tooling/stacks"
	"go.putnami.dev/tooling/stacks/stackstest"
)

const feature = "monorepo/nx-adoption"

// demoFile is the Nx demo of putnami observe: a Nx 21 workspace of npm
// packages where @demo/api depends on @demo/pricing, with the reports its CI
// wrote.
const demoFile = "../../tooling/observe/internal/observe/testdata/demos/nx.txtar"

// demo holds the demo's sections by prefix: base/ is the repository, head/
// the change on top of it, ci/ what the CI wrote.
type demo map[string]map[string]string

func readDemo(t *testing.T) demo {
	t.Helper()
	data, err := os.ReadFile(demoFile)
	if err != nil {
		t.Fatal(err)
	}
	out := demo{}
	var name string
	var body strings.Builder
	flush := func() {
		if name == "" {
			return
		}
		prefix, rel, _ := strings.Cut(name, "/")
		if out[prefix] == nil {
			out[prefix] = map[string]string{}
		}
		out[prefix][rel] = body.String()
	}
	for _, line := range strings.SplitAfter(string(data), "\n") {
		trimmed := strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(trimmed, "-- ") && strings.HasSuffix(trimmed, " --") {
			flush()
			name, body = strings.TrimSuffix(strings.TrimPrefix(trimmed, "-- "), " --"), strings.Builder{}
			continue
		}
		if name != "" {
			body.WriteString(line)
		}
	}
	flush()
	return out
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repository writes the demo's base files, and a workspace file that
// declares the extensions and records the mode, when mode is not empty.
func repository(t *testing.T, d demo, mode string, extensions ...string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range d["base"] {
		writeFile(t, root, rel, content)
	}
	if mode != "" || len(extensions) > 0 {
		doc := map[string]any{"name": "shop", "extensions": append([]string{ExtensionName}, extensions...)}
		if mode != "" {
			doc["options"] = map[string]any{ExtensionName: map[string]any{ModeOption: mode}}
		}
		data, _ := json.Marshal(doc)
		writeFile(t, root, wsproto.WorkspaceConfigFilename, string(data))
	}
	return root
}

// stubNx puts first on PATH an npx that answers npx --no -- nx --version with
// the demo's Nx version and, for npx --no nx run <project>:test, writes the
// demo's reports of that project; for nx run-many, it prints the file
// STUB_OUTPUT names. Like npm's npx, it answers
// npx --no nx --version with npm's version. It logs each call, with its working
// directory, to $STUB_LOG.
func stubNx(t *testing.T, d demo) {
	t.Helper()
	bin, reports := t.TempDir(), t.TempDir()
	for rel, content := range d["ci"] {
		writeFile(t, reports, rel, content)
	}
	script := `#!/bin/sh
set -e
echo "$(pwd) npx $*" >> "$STUB_LOG"
# npm's npx (7 and later) reads its own options until "--" or until a second
# argument that is no option: "--no nx --version" asks npm for its version.
own=yes
words=0
for arg do
  [ "$own" = yes ] || break
  case "$arg" in
    --) own=no;;
    --version) echo 10.9.9; exit 0;;
    -*) ;;
    *) words=$((words + 1)); [ "$words" -lt 2 ] || own=no;;
  esac
done
[ "$1" = "--no" ] && shift
[ "$1" = "--" ] && shift
[ "$1" = "nx" ] || { echo "unexpected npx $*" >&2; exit 2; }
shift
case "$1" in
  --version) printf 'Nx Version:\n- Local: v%s\n- Global: Not found\n' "${STUB_VERSION:-21.0.0}"; exit 0;;
  run)
    case "$2" in
      @demo/api:test) dir=apps/api;;
      @demo/pricing:test) dir=packages/pricing;;
      *) exit "${STUB_EXIT:-0}";;
    esac
    [ -n "$STUB_SKIP_REPORTS" ] && exit 0
    mkdir -p "$dir/reports/coverage"
    cp "` + reports + `/$dir/reports/junit.xml" "$dir/reports/junit.xml"
    cp "` + reports + `/$dir/reports/coverage/cobertura-coverage.xml" "$dir/reports/coverage/cobertura-coverage.xml"
    exit "${STUB_EXIT:-0}";;
  run-many)
    [ -z "$STUB_OUTPUT" ] || cat "$STUB_OUTPUT"
    exit "${STUB_EXIT:-0}";;
esac
`
	writeFile(t, bin, "npx", script)
	if err := os.Chmod(filepath.Join(bin, "npx"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("STUB_LOG", filepath.Join(t.TempDir(), "log"))
}

func stubLog(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("STUB_LOG"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func stack(t *testing.T) stacks.Stack {
	t.Helper()
	s, err := Stack()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func probe(t *testing.T, root string) wsproto.ProbeResult {
	t.Helper()
	s := stack(t)
	result, err := s.Probe(root, wsproto.ProbeRequest{Version: wsproto.ProbeProtocolVersion, Extension: s.Extension,
		Paths: []string{".", "apps/api", "packages/pricing"}})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func readProjectFile(t *testing.T, root, dir string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, dir, "putnami.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func sync(t *testing.T, root string, opts SyncOptions) SyncResult {
	t.Helper()
	result, err := Sync(context.Background(), root, opts)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestTheProjectsOfANxWorkspaceBecomeProjects(t *testing.T) {
	spectest.Proves(t, feature, "projects-become-projects", "the-projects-of-a-nx-workspace-become-projects-with-their-edges")
	result := probe(t, repository(t, readDemo(t), ""))
	if len(result.Diagnostics) != 0 {
		t.Errorf("diagnostics = %v", result.Diagnostics)
	}
	want := map[string]struct {
		name string
		deps []string
	}{
		"apps/api":         {"@demo/api", []string{"packages/pricing"}},
		"packages/pricing": {"@demo/pricing", nil},
	}
	if len(result.Projects) != len(want) {
		t.Fatalf("projects = %+v, want %v; the root package.json is no Nx project", result.Projects, want)
	}
	for _, p := range result.Projects {
		w := want[p.Path]
		if p.SourceName != w.name || p.SourceFile != p.Path+"/package.json" || !reflect.DeepEqual(p.Dependencies, w.deps) ||
			!reflect.DeepEqual(p.Extensions, []string{ExtensionName}) || !reflect.DeepEqual(p.Tags, []string{"nx"}) {
			t.Errorf("%s = %+v", p.Path, p)
		}
		var meta stacks.Metadata
		if err := json.Unmarshal(p.Metadata, &meta); err != nil ||
			!reflect.DeepEqual(meta, stacks.Metadata{Component: w.name, Root: ".", Toolchain: stacks.Expected{Version: "^21.0.0", Source: "package.json"}, Manifest: p.Path + "/package.json"}) {
			t.Errorf("%s metadata = %s (%v)", p.Path, p.Metadata, err)
		}
	}
}

func TestTheTypeScriptExtensionNamesANxProjectWithANamedPackage(t *testing.T) {
	spectest.Proves(t, feature, "projects-become-projects", "the-projects-of-a-nx-workspace-become-projects-with-their-edges")
	// project.json names pricing "pricing" and its package.json
	// "@demo/pricing". Once the workspace declares @putnami/typescript, whose
	// probe names it by its package.json, the Nx probe reports no name and nx
	// run still receives the Nx name. Without it, the Nx name stays.
	for _, tc := range []struct {
		extensions []string
		name       string
	}{
		{[]string{stacks.TypeScriptExtension}, ""},
		{nil, "pricing"},
	} {
		root := repository(t, readDemo(t), ModeImport, tc.extensions...)
		writeFile(t, root, "packages/pricing/project.json", `{"name": "pricing"}`)
		for _, p := range probe(t, root).Projects {
			if p.Path != "packages/pricing" {
				continue
			}
			var meta stacks.Metadata
			if err := json.Unmarshal(p.Metadata, &meta); err != nil || p.SourceName != tc.name || meta.Component != "pricing" {
				t.Errorf("extensions %v: source name %q, component %q (%v), want %q and pricing", tc.extensions, p.SourceName, meta.Component, err, tc.name)
			}
		}
	}
}

func TestTheSyncWritesEachProjectPutnamiJSONInBothModes(t *testing.T) {
	spectest.Proves(t, feature, "sync-writes-the-project-graph", "the-sync-writes-each-project-putnami-json-in-both-modes")
	d := readDemo(t)

	// A root with no nx.json is no Nx workspace.
	if result := sync(t, t.TempDir(), SyncOptions{}); result.Source != "" || len(result.Written) != 0 {
		t.Errorf("no Nx workspace: %+v", result)
	}

	// Delegate: each project gets the extension, its edges, lint disabled
	// since it has no lint target, and the reports its jest configuration
	// names.
	root := repository(t, d, ModeDelegate)
	writeFile(t, root, "apps/api/putnami.json", `{"name": "storefront", "dependencies": ["/gone", "@acme/design"], "disable": {"jobs": ["publish", "test"]}}`+"\n")
	result := sync(t, root, SyncOptions{})
	if want := []string{"apps/api/putnami.json", "packages/pricing/putnami.json"}; result.Mode != ModeDelegate || result.Source != "nx.json" || !reflect.DeepEqual(result.Written, want) {
		t.Errorf("result %+v, want %v written in delegate mode", result, want)
	}
	reports := func(dir string) map[string]any {
		return map[string]any{ExtensionName: map[string]any{"tasks": map[string]any{"test": map[string]any{"reports": map[string]any{
			"junit":    []any{"reports/junit.xml"},
			"coverage": []any{map[string]any{"format": "cobertura", "paths": []any{"reports/coverage/cobertura-coverage.xml"}}},
		}}}}}
	}
	pricing := readProjectFile(t, root, "packages/pricing")
	if want := map[string]any{"$schema": ProjectSchema, "extensions": []any{ExtensionName}, "disable": map[string]any{"jobs": []any{"lint"}}, "options": reports("packages/pricing")}; !reflect.DeepEqual(pricing, want) {
		t.Errorf("pricing = %v, want %v", pricing, want)
	}
	// An existing file keeps what the sync does not own; a dependency on a
	// directory that is gone goes, and a disabled test of a tested project
	// too.
	api := readProjectFile(t, root, "apps/api")
	if want := map[string]any{"name": "storefront", "extensions": []any{ExtensionName}, "dependencies": []any{"/packages/pricing", "@acme/design"}, "disable": map[string]any{"jobs": []any{"publish", "lint"}}, "options": reports("apps/api")}; !reflect.DeepEqual(api, want) {
		t.Errorf("api = %v, want %v", api, want)
	}

	// A second sync changes nothing.
	if again := sync(t, root, SyncOptions{}); len(again.Written) != 0 || again.Unchanged != 2 {
		t.Errorf("a second sync = %+v", again)
	}

	// A dry run in the other mode writes nothing and returns the diff.
	before, _ := os.ReadFile(filepath.Join(root, "apps/api/putnami.json"))
	writeFile(t, root, "putnami.workspace.json", `{"name": "shop", "extensions": ["@putnami/nx", "@putnami/typescript"], "options": {"@putnami/nx": {"mode": "delegate"}}}`)
	dry := sync(t, root, SyncOptions{Mode: ModeImport, DryRun: true})
	var changed []string
	for _, c := range dry.Changes {
		changed = append(changed, c.File)
	}
	// Each putnami.json, then the tsconfig.json the TypeScript conventions
	// give each TypeScript project that holds no tsconfig*.json.
	if dry.Mode != ModeImport || !reflect.DeepEqual(changed, []string{"apps/api/putnami.json", "packages/pricing/putnami.json", "apps/api/tsconfig.json", "packages/pricing/tsconfig.json"}) {
		t.Fatalf("dry run changes %v", changed)
	}
	if after, _ := os.ReadFile(filepath.Join(root, "apps/api/putnami.json")); string(after) != string(before) {
		t.Errorf("a dry run wrote %s", after)
	}
	if diff := Diff(dry.Changes[0].File, dry.Changes[0].Before, dry.Changes[0].After); !strings.Contains(diff, "+++ b/apps/api/putnami.json") || !addsLine(diff, `"@putnami/nx:build"`) {
		t.Errorf("diff = %s", diff)
	}

	// A former project loses the extension and what the sync owns.
	writeFile(t, root, "libs/old/putnami.json", `{"extensions": ["@putnami/nx", "/x"], "dependencies": ["/apps/api"], "disable": {"jobs": ["lint", "serve"]}}`)
	result = sync(t, root, SyncOptions{})
	if !reflect.DeepEqual(result.Retracted, []string{"libs/old/putnami.json"}) {
		t.Errorf("retracted = %v", result.Retracted)
	}
	if old := readProjectFile(t, root, "libs/old"); !reflect.DeepEqual(old, map[string]any{"extensions": []any{"/x"}, "disable": map[string]any{"jobs": []any{"serve"}}}) {
		t.Errorf("old = %v", old)
	}
}

func TestImportMapsEachTypeScriptTargetToTheTypeScriptTask(t *testing.T) {
	spectest.Proves(t, feature, "import-maps-typescript-targets", "import-maps-each-typescript-target-to-the-typescript-task")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// pricing's scripts already run what @putnami/typescript runs: they move
	// to it, and so does the api's jest test. The api keeps a webpack build and
	// a lint chained with prettier, which stay on Nx.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"build": "bun build src/index.ts --outdir dist", "test": "bun test", "lint": "biome check ."}}`)
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"build": {"executor": "@nx/webpack:webpack"}, "lint": {"executor": "nx:run-commands", "options": {"command": "eslint . && prettier --check ."}}}}`)
	result := sync(t, root, SyncOptions{})
	if result.Mode != ModeImport {
		t.Fatalf("mode = %s", result.Mode)
	}
	jobs := func(dir string) any { return readProjectFile(t, root, dir)["disable"].(map[string]any)["jobs"] }
	if got, want := jobs("packages/pricing"), []any{"@putnami/nx:build", "@putnami/nx:lint", "@putnami/nx:test"}; !reflect.DeepEqual(got, want) {
		t.Errorf("pricing jobs = %v, want %v", got, want)
	}
	if got, want := jobs("apps/api"), []any{"@putnami/nx:test", "@putnami/typescript:build", "@putnami/typescript:lint"}; !reflect.DeepEqual(got, want) {
		t.Errorf("api jobs = %v, want %v", got, want)
	}
	// A putnami.json that names extensions is claimed by those alone: each
	// TypeScript project names @putnami/typescript beside the extension.
	for _, dir := range []string{"packages/pricing", "apps/api"} {
		if got, want := readProjectFile(t, root, dir)["extensions"], []any{ExtensionName, TypeScriptExtension}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s extensions = %v, want %v", dir, got, want)
		}
	}
	// A test the TypeScript extension runs carries no Nx reports, and a bun
	// test no runner. The moved test runs no type check its script did not
	// run.
	if got, want := readProjectFile(t, root, "packages/pricing")["options"], map[string]any{
		TypeScriptExtension + ":test": map[string]any{"types": false},
		stacks.TypeScriptLintLayer:    map[string]any{"fix": false},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("pricing options = %v, want %v", got, want)
	}
	if !slices.Contains(result.Notes, stacks.LintDependentsNote) {
		t.Errorf("notes = %v, want the lint selection note", result.Notes)
	}
	// The api's start script runs node: it also declares the node runtime.
	if got, want := readProjectFile(t, root, "apps/api")["options"], map[string]any{TypeScriptExtension + ":test": map[string]any{"runner": "jest", "types": false}, TypeScriptExtension: map[string]any{"runtime": "node"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("api options = %v, want %v", got, want)
	}

	// Without @putnami/typescript in the workspace, import moves the same
	// targets, and the sync declares the extension that runs them.
	undeclared := repository(t, d, ModeImport)
	for _, rel := range []string{"packages/pricing/package.json", "apps/api/project.json"} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, undeclared, rel, string(data))
	}
	sync(t, undeclared, SyncOptions{})
	for _, dir := range []string{"packages/pricing", "apps/api"} {
		if got, want := readProjectFile(t, undeclared, dir), readProjectFile(t, root, dir); !reflect.DeepEqual(got, want) {
			t.Errorf("%s without the TypeScript extension = %v, want %v", dir, got, want)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(undeclared, wsproto.WorkspaceConfigFilename)); !strings.Contains(string(data), TypeScriptExtension) {
		t.Errorf("the sync declares no %s:\n%s", TypeScriptExtension, data)
	}
}

func TestImportMapsVitestAndJestTestTargetsToTheTypeScriptTest(t *testing.T) {
	spectest.Proves(t, feature, "import-maps-vitest-and-jest-tests", "import-maps-vitest-and-jest-test-targets-to-the-typescript-test")
	d := readDemo(t)
	cases := []struct {
		name, projectJSON, script, runner string
	}{
		{"vitest script", "", "vitest run", "vitest"},
		{"npx jest script", "", "npx jest --ci", "jest"},
		{"@nx/vite:test", `{"name": "@demo/api", "targets": {"test": {"executor": "@nx/vite:test"}}}`, "", "vitest"},
		{"@nx/jest:jest", `{"name": "@demo/api", "targets": {"test": {"executor": "@nx/jest:jest", "options": {"jestConfig": "apps/api/jest.config.js"}}}}`, "", "jest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := repository(t, d, ModeImport, TypeScriptExtension)
			if tc.script != "" {
				writeFile(t, root, "apps/api/package.json", `{"name": "@demo/api", "scripts": {"test": "`+tc.script+`"}}`)
			}
			if tc.projectJSON != "" {
				writeFile(t, root, "apps/api/project.json", tc.projectJSON)
			}
			result := sync(t, root, SyncOptions{})
			api := readProjectFile(t, root, "apps/api")
			jobs := api["disable"].(map[string]any)["jobs"].([]any)
			if !slices.Contains(jobs, any("@putnami/nx:test")) || slices.Contains(jobs, any("@putnami/typescript:test")) {
				t.Errorf("jobs = %v, want the test on @putnami/typescript", jobs)
			}
			want := map[string]any{TypeScriptExtension + ":test": map[string]any{"runner": tc.runner, "types": false}}
			if tc.script == "" {
				// The demo's package.json starts the api with node.
				want[TypeScriptExtension] = map[string]any{"runtime": "node"}
			}
			if got := api["options"]; !reflect.DeepEqual(got, want) {
				t.Errorf("options = %v, want %v", got, want)
			}
			if slices.ContainsFunc(result.Unmapped, func(u Unmapped) bool { return u.Project == "@demo/api" && u.Target == "test" }) {
				t.Errorf("unmapped = %+v, want the test mapped", result.Unmapped)
			}
		})
	}
}

func TestTheSyncOwnsTheTestRunnerOption(t *testing.T) {
	spectest.Proves(t, feature, "import-maps-vitest-and-jest-tests", "the-sync-owns-the-test-runner-option")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	writeFile(t, root, "apps/api/putnami.json", `{"options": {"@putnami/typescript:test": {"timeout": 9000}}}`)
	sync(t, root, SyncOptions{})
	if got, want := readProjectFile(t, root, "apps/api")["options"], map[string]any{TypeScriptExtension + ":test": map[string]any{"runner": "jest", "timeout": float64(9000), "types": false}, TypeScriptExtension: map[string]any{"runtime": "node"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %v, want the runner beside the kept member", got)
	}
	// The test no longer runs jest: the runner goes, the other member stays.
	writeFile(t, root, "apps/api/package.json", `{"name": "@demo/api", "scripts": {"test": "bun test"}}`)
	sync(t, root, SyncOptions{})
	// The node runtime the sync wrote stays: the sync never changes a
	// declared runtime.
	if got, want := readProjectFile(t, root, "apps/api")["options"], map[string]any{TypeScriptExtension + ":test": map[string]any{"timeout": float64(9000), "types": false}, TypeScriptExtension: map[string]any{"runtime": "node"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %v, want the runner removed", got)
	}
	// A former project loses the runner it was given.
	writeFile(t, root, "apps/api/package.json", `{"name": "@demo/api", "scripts": {"test": "jest"}}`)
	sync(t, root, SyncOptions{})
	if err := os.Rename(filepath.Join(root, "apps/api"), filepath.Join(root, "old-api")); err != nil {
		t.Fatal(err)
	}
	if result := sync(t, root, SyncOptions{}); !slices.Contains(result.Retracted, "old-api/putnami.json") {
		t.Fatalf("retracted = %v, want the former project", result.Retracted)
	}
	// It keeps its runtime, which the sync never changes once declared.
	if got := readProjectFile(t, root, "old-api")["options"]; !reflect.DeepEqual(got, map[string]any{TypeScriptExtension + ":test": map[string]any{"timeout": float64(9000)}, TypeScriptExtension: map[string]any{"runtime": "node"}}) {
		t.Fatalf("former project options = %v, want the runner retracted", got)
	}
}

func TestAnESLintLintTargetMapsToTheTypeScriptLint(t *testing.T) {
	spectest.Proves(t, feature, "import-keeps-eslint", "an-eslint-lint-target-maps-to-the-typescript-lint")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// pricing lints with an eslint script, the api with the ESLint executor:
	// both move to @putnami/typescript:lint, which lints them with ESLint.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "eslint ."}}`)
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"lint": {"executor": "@nx/eslint:lint"}}}`)
	sync(t, root, SyncOptions{})
	for _, dir := range []string{"packages/pricing", "apps/api"} {
		doc := readProjectFile(t, root, dir)
		jobs, _ := doc["disable"].(map[string]any)["jobs"].([]any)
		if !slices.Contains(jobs, any(ExtensionName+":lint")) || slices.Contains(jobs, any(TypeScriptExtension+":lint")) {
			t.Errorf("%s jobs = %v, want @putnami/nx:lint disabled and the TypeScript lint kept", dir, jobs)
		}
		options, _ := doc["options"].(map[string]any)
		layer, _ := options[TypeScriptExtension].(map[string]any)
		if got := layer["lint"]; !reflect.DeepEqual(got, map[string]any{"linter": "eslint"}) {
			t.Errorf("%s options[%q].lint = %v, want {linter: eslint}", dir, TypeScriptExtension, got)
		}
	}
}

func TestAChainedLintScriptStaysOnNx(t *testing.T) {
	spectest.Proves(t, feature, "import-keeps-eslint", "a-chained-lint-script-stays-on-nx")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "eslint . && prettier --check ."}}`)
	result := sync(t, root, SyncOptions{})
	doc := readProjectFile(t, root, "packages/pricing")
	jobs, _ := doc["disable"].(map[string]any)["jobs"].([]any)
	if !slices.Contains(jobs, any(TypeScriptExtension+":lint")) {
		t.Errorf("jobs = %v, want @putnami/typescript:lint disabled", jobs)
	}
	options, _ := doc["options"].(map[string]any)
	layer, _ := options[TypeScriptExtension].(map[string]any)
	if _, ok := layer["lint"]; ok {
		t.Errorf("options = %v, want no linter for a lint that stays on Nx", options)
	}
	if !slices.ContainsFunc(result.Unmapped, func(u Unmapped) bool { return u.Target == "lint" && strings.Contains(u.Reason, "prettier") }) {
		t.Errorf("unmapped = %+v, want the chained lint listed", result.Unmapped)
	}
}

func TestESLintWithOtherArgumentsStaysOnNx(t *testing.T) {
	spectest.Proves(t, feature, "import-keeps-eslint", "eslint-with-other-arguments-stays-on-nx")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// pricing passes --max-warnings, which the TypeScript lint would drop;
	// the api's executor sets maxWarnings. Both stay on Nx, and say why.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "eslint . --max-warnings 0"}}`)
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"lint": {"executor": "@nx/eslint:lint", "options": {"maxWarnings": 0}}}}`)
	result := sync(t, root, SyncOptions{})
	for _, dir := range []string{"packages/pricing", "apps/api"} {
		doc := readProjectFile(t, root, dir)
		jobs, _ := doc["disable"].(map[string]any)["jobs"].([]any)
		if !slices.Contains(jobs, any(TypeScriptExtension+":lint")) {
			t.Errorf("%s jobs = %v, want the TypeScript lint disabled", dir, jobs)
		}
		options, _ := doc["options"].(map[string]any)
		layer, _ := options[TypeScriptExtension].(map[string]any)
		if _, ok := layer["lint"]; ok {
			t.Errorf("%s options = %v, want no linter", dir, options)
		}
	}
	listed := 0
	for _, u := range result.Unmapped {
		if u.Target == "lint" && strings.Contains(u.Reason, "would drop") {
			listed++
		}
	}
	if listed != 2 {
		t.Errorf("unmapped = %+v, want both lint targets listed with the arguments they would lose", result.Unmapped)
	}

	// lintFilePatterns that name the project root carry over.
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"lint": {"executor": "@nx/eslint:lint", "options": {"lintFilePatterns": ["{projectRoot}"]}}}}`)
	sync(t, root, SyncOptions{})
	apiJobs := func() []any {
		jobs, _ := readProjectFile(t, root, "apps/api")["disable"].(map[string]any)["jobs"].([]any)
		return jobs
	}
	if jobs := apiJobs(); !slices.Contains(jobs, any(ExtensionName+":lint")) {
		t.Errorf("api jobs = %v, want the lint moved to the TypeScript lint", jobs)
	}

	// Options nx.json's targetDefaults set, by executor or by name, and a
	// target with configurations, keep the target on Nx.
	nxJSON, err := os.ReadFile(filepath.Join(root, "nx.json"))
	if err != nil {
		t.Fatal(err)
	}
	var nx map[string]any
	if err := json.Unmarshal(nxJSON, &nx); err != nil {
		t.Fatal(err)
	}
	for _, defaults := range []map[string]any{
		{"@nx/eslint:lint": map[string]any{"options": map[string]any{"maxWarnings": 0}}},
		{"lint": map[string]any{"options": map[string]any{"quiet": true}}},
	} {
		nx["targetDefaults"] = defaults
		data, _ := json.Marshal(nx)
		writeFile(t, root, "nx.json", string(data))
		sync(t, root, SyncOptions{})
		if jobs := apiJobs(); !slices.Contains(jobs, any(TypeScriptExtension+":lint")) {
			t.Errorf("targetDefaults %v: api jobs = %v, want the lint kept on Nx", defaults, jobs)
		}
	}
	writeFile(t, root, "nx.json", string(nxJSON))
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"lint": {"executor": "@nx/eslint:lint", "configurations": {"ci": {"maxWarnings": 0}}}}}`)
	sync(t, root, SyncOptions{})
	if jobs := apiJobs(); !slices.Contains(jobs, any(TypeScriptExtension+":lint")) {
		t.Errorf("a target with configurations: api jobs = %v, want the lint kept on Nx", jobs)
	}
}

// TestTheESLintReasonNamesTheOptionItDrops checks that a lint target kept on
// Nx names what the TypeScript lint would drop: the executor's options, not the
// executor, and a script's arguments, not the whole script.
func TestTheESLintReasonNamesTheOptionItDrops(t *testing.T) {
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "eslint . --max-warnings 0"}}`)
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"lint": {"executor": "@nx/eslint:lint", "options": {"lintFilePatterns": ["apps/api/*/**/*.ts"]}}}}`)
	result := sync(t, root, SyncOptions{})
	reasons := map[string]string{}
	for _, u := range result.Unmapped {
		if u.Target == "lint" {
			reasons[u.Project] = u.Reason
		}
	}
	want := map[string]string{
		"@demo/api": `its ESLint executor sets options (lintFilePatterns) that @putnami/typescript would drop: ` +
			`move them to the ESLint configuration; lint keeps running through nx run`,
		"@demo/pricing": `its ESLint takes arguments ("--max-warnings 0") that @putnami/typescript would drop: ` +
			`move them to the ESLint configuration; lint keeps running through nx run`,
	}
	if !reflect.DeepEqual(reasons, want) {
		t.Errorf("lint reasons = %v, want %v", reasons, want)
	}
}

func TestALinterTheProjectChoseIsKept(t *testing.T) {
	spectest.Proves(t, feature, "import-keeps-eslint", "a-linter-the-project-chose-is-kept")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "eslint ."}}`)
	writeFile(t, root, "packages/pricing/putnami.json", `{"options": {"@putnami/typescript": {"lint": {"linter": "biome"}}}}`)
	sync(t, root, SyncOptions{})
	layer, _ := readProjectFile(t, root, "packages/pricing")["options"].(map[string]any)[TypeScriptExtension].(map[string]any)
	if got := layer["lint"]; !reflect.DeepEqual(got, map[string]any{"linter": "biome"}) {
		t.Errorf("lint option = %v, want the project's biome kept", got)
	}
}

func TestTheSyncRemovesTheESLintLinterItWrote(t *testing.T) {
	spectest.Proves(t, feature, "import-keeps-eslint", "the-sync-removes-the-eslint-linter-it-wrote")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "eslint ."}}`)
	sync(t, root, SyncOptions{})
	// The project moves to Biome: the eslint linter the sync wrote goes, and
	// an option of the project's own stays.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "biome check ."}}`)
	sync(t, root, SyncOptions{})
	if options, ok := readProjectFile(t, root, "packages/pricing")["options"].(map[string]any); ok {
		if _, ok := options[TypeScriptExtension]; ok {
			t.Errorf("options = %v, want the eslint linter removed", options)
		}
	}

	doc := readProjectFile(t, root, "packages/pricing")
	doc["options"] = map[string]any{TypeScriptExtension: map[string]any{"lint": map[string]any{"linter": "biome"}}}
	data, _ := json.Marshal(doc)
	writeFile(t, root, "packages/pricing/putnami.json", string(data))
	sync(t, root, SyncOptions{})
	layer, _ := readProjectFile(t, root, "packages/pricing")["options"].(map[string]any)[TypeScriptExtension].(map[string]any)
	if got := layer["lint"]; !reflect.DeepEqual(got, map[string]any{"linter": "biome"}) {
		t.Errorf("lint option = %v, want the project's own biome kept", got)
	}
}

func TestAnUnmappedTargetIsListedWithItsReason(t *testing.T) {
	spectest.Proves(t, feature, "unmapped-targets-are-listed", "an-unmapped-target-is-listed-with-its-reason")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"build": {"executor": "@nx/webpack:webpack"}}}`)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"build": "tsc -p tsconfig.json", "test": "mocha"}}`)
	result := sync(t, root, SyncOptions{})
	reasons := map[string]string{}
	for _, u := range result.Unmapped {
		reasons[u.Project+":"+u.Target] = u.Reason
	}
	for key, want := range map[string]string{
		"@demo/api:start":    "nx run @demo/api:start",
		"@demo/api:build":    "@nx/webpack:webpack",
		"@demo/pricing:test": `not "mocha"`,
	} {
		if !strings.Contains(reasons[key], want) {
			t.Errorf("%s reason = %q, want %q (all: %v)", key, reasons[key], want, reasons)
		}
	}
	if reason, ok := reasons["@demo/api:test"]; ok {
		t.Errorf("the api's jest test is listed as unmapped: %s", reason)
	}

	// pricing's tsc -p build script moves to @putnami/typescript.
	if reason, listed := reasons["@demo/pricing:build"]; listed {
		t.Errorf("@demo/pricing:build is listed: %s", reason)
	}

	// A delegated test whose configuration names no report is listed.
	root = repository(t, d, ModeDelegate)
	writeFile(t, root, "apps/api/jest.config.js", "module.exports = {};\n")
	result = sync(t, root, SyncOptions{})
	if !slices.ContainsFunc(result.Unmapped, func(u Unmapped) bool {
		return u.Project == "@demo/api" && u.Target == "test" && strings.Contains(u.Reason, "exit code alone")
	}) {
		t.Errorf("unmapped = %+v, want the api test without reports", result.Unmapped)
	}
	if _, ok := readProjectFile(t, root, "apps/api")["options"]; ok {
		t.Errorf("a test without reports carries no reports override")
	}
}

func TestTheReportsResolveRootDirAndTheNxJestWorkingDirectory(t *testing.T) {
	spectest.Proves(t, feature, "reports-from-project-options", "the-junit-and-coverage-files-the-project-names-become-the-summary")
	root := t.TempDir()
	config := func(text string) {
		writeFile(t, root, "libs/a/jest.config.ts", text)
	}
	reports := func(executor string) map[string]any {
		return testReports(root, "libs/a", detect.Target{Name: "test", Executor: executor})
	}
	config(`export default { reporters: ['default', ['jest-junit', { outputDirectory: '<rootDir>/reports' }]], coverageDirectory: '<rootDir>/coverage', coverageReporters: ['lcov'] };`)
	want := map[string]any{"junit": []any{"reports/junit.xml"}, "coverage": []any{map[string]any{"format": "lcov", "paths": []any{"coverage/lcov.info"}}}}
	if got := reports("@nx/jest:jest"); !reflect.DeepEqual(got, want) {
		t.Errorf("<rootDir> reports = %v, want %v", got, want)
	}
	// Under @nx/jest, jest-junit writes in the workspace root.
	config(`export default { reporters: [['jest-junit', { outputDirectory: 'reports/libs/a' }]] };`)
	if got, want := reports("@nx/jest:jest"), map[string]any{"junit": []any{"{root}/reports/libs/a/junit.xml"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("@nx/jest reports = %v, want %v", got, want)
	}
	if got, want := reports("nx:run-script"), map[string]any{"junit": []any{"reports/libs/a/junit.xml"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("run-script reports = %v, want %v", got, want)
	}
	// The demo's configuration names <rootDir> elsewhere: under @nx/jest its
	// jest-junit report still lands in the workspace root.
	config(readDemo(t)["base"]["packages/pricing/jest.config.js"])
	want = map[string]any{"junit": []any{"{root}/reports/junit.xml"}, "coverage": []any{map[string]any{"format": "cobertura", "paths": []any{"reports/coverage/cobertura-coverage.xml"}}}}
	if got := reports("@nx/jest:jest"); !reflect.DeepEqual(got, want) {
		t.Errorf("demo under @nx/jest = %v, want %v", got, want)
	}
	// An absolute outputDirectory names no report.
	config(`export default { reporters: [['jest-junit', { outputDirectory: '/tmp/reports' }]] };`)
	if got := reports("@nx/jest:jest"); got != nil {
		t.Errorf("an absolute outputDirectory = %v, want no report", got)
	}
}

func TestAStaleProjectGraphFailsValidate(t *testing.T) {
	spectest.Proves(t, feature, "validate-fails-on-a-stale-graph", "a-stale-project-graph-fails-validate")
	d := readDemo(t)
	root := repository(t, d, ModeDelegate)
	sync(t, root, SyncOptions{})
	run := func() (string, string) {
		var events strings.Builder
		emit := jsonl.New()
		emit.Observe(func(message string) { events.WriteString(message + "\n") })
		status, _, _ := RunCheck(&pctx.Context{WorkspaceRoot: root}, emit, nil)
		return status, events.String()
	}
	if status, events := run(); status != "OK" {
		t.Errorf("a current graph: %s %s", status, events)
	}
	// The api stops importing pricing: Nx's graph loses the edge.
	writeFile(t, root, "apps/api/package.json", `{"name": "@demo/api", "scripts": {"build": "tsc", "test": "jest"}}`)
	before, _ := os.ReadFile(filepath.Join(root, "apps/api/putnami.json"))
	status, events := run()
	if status != "FAILED" || !strings.Contains(events, "no longer matches the Nx project graph") || !strings.Contains(events, "apps/api/putnami.json") {
		t.Errorf("a stale graph: %s %s", status, events)
	}
	if after, _ := os.ReadFile(filepath.Join(root, "apps/api/putnami.json")); string(after) != string(before) {
		t.Errorf("the check wrote %s", after)
	}
}

// runJob runs a task job of the stack on one project of root, the way the
// CLI does, and returns its status, its data and what it emitted.
func runJob(t *testing.T, root, dir, task string) (string, map[string]any, string) {
	t.Helper()
	s := stack(t)
	result := probe(t, root)
	var meta json.RawMessage
	for _, p := range result.Projects {
		if p.Path == dir {
			meta = p.Metadata
		}
	}
	var events strings.Builder
	emit := jsonl.New()
	emit.Observe(func(message string) { events.WriteString(message + "\n") })
	ctx := &pctx.Context{WorkspaceRoot: root}
	ctx.Project.FullPath = filepath.Join(root, filepath.FromSlash(dir))
	ctx.Project.Metadata = map[string]json.RawMessage{ExtensionName: meta}
	status, data, err := s.Jobs()[task](ctx, emit, []string{"--report-dir", filepath.Join(root, ".putnami/out", dir)})
	if err != nil {
		events.WriteString(err.Error() + "\n")
	}
	return status, data, events.String()
}

func TestATaskRunsNxRunOnItsProjectAndRecordsTheDelegation(t *testing.T) {
	spectest.Proves(t, feature, "tasks-delegate-to-nx", "a-task-runs-nx-run-on-its-project-and-records-the-delegation")
	d := readDemo(t)
	stubNx(t, d)
	root := repository(t, d, ModeDelegate)
	rootReal, _ := filepath.EvalSymlinks(root)

	for task, want := range map[string]string{
		stacks.TaskLint:  "npx --no nx run @demo/pricing:lint --outputStyle=static",
		stacks.TaskBuild: "npx --no nx run @demo/pricing:build --outputStyle=static",
		stacks.TaskTest:  "npx --no nx run @demo/pricing:test --outputStyle=static",
	} {
		t.Setenv("STUB_LOG", filepath.Join(t.TempDir(), "log"))
		status, data, events := runJob(t, root, "packages/pricing", task)
		if status != "OK" || data["delegatedTo"] != "nx" {
			t.Errorf("%s: status %s, data %v, events %s", task, status, data, events)
		}
		log := stubLog(t)
		if len(log) != 2 || !strings.HasSuffix(log[0], " npx --no -- nx --version") || log[1] != rootReal+" "+want {
			t.Errorf("%s ran %q, want the version check then %q in %s", task, log, want, rootReal)
		}
	}

	t.Setenv("STUB_VERSION", "20.8.0")
	if status, _, events := runJob(t, root, "packages/pricing", stacks.TaskLint); status != "FAILED" || !strings.Contains(events, stacks.CodeToolchainMismatch) {
		t.Errorf("a Nx version outside package.json's range fails the task: %s %s", status, events)
	}
	t.Setenv("STUB_VERSION", "")
	t.Setenv("STUB_EXIT", "1")
	if status, _, events := runJob(t, root, "packages/pricing", stacks.TaskBuild); status != "FAILED" || !strings.Contains(events, stacks.CodeStepFailed) {
		t.Errorf("a failing nx run fails the task: %s %s", status, events)
	}
}

func TestTheReportsTheTestConfigurationNamesBecomeTheSummary(t *testing.T) {
	spectest.Proves(t, feature, "reports-from-project-options", "the-junit-and-coverage-files-the-project-names-become-the-summary")
	d := readDemo(t)
	stubNx(t, d)
	root := repository(t, d, ModeDelegate)
	sync(t, root, SyncOptions{})
	// A report an earlier run left is removed before the run: the api's
	// report in pricing's place is never read.
	writeFile(t, root, "packages/pricing/reports/junit.xml", d["ci"]["apps/api/reports/junit.xml"])
	t.Setenv("STUB_SKIP_REPORTS", "1")
	if status, _, events := runJob(t, root, "packages/pricing", stacks.TaskTest); status != "FAILED" || !strings.Contains(events, "wrote no") {
		t.Errorf("a run that writes no report fails, whatever an earlier run left: %s %s", status, events)
	}
	t.Setenv("STUB_SKIP_REPORTS", "")

	status, data, events := runJob(t, root, "packages/pricing", stacks.TaskTest)
	if status != "OK" {
		t.Fatalf("status %s: %s", status, events)
	}
	summary, _ := data["testSummary"].(map[string]any)
	coverage, _ := data["coverageSummary"].(map[string]any)
	if summary == nil || coverage == nil || summary["failed"] != 0 || summary["total"] == 0 {
		t.Errorf("summaries = %v %v", summary, coverage)
	}

	// Without reports, the result is the exit code alone.
	writeFile(t, root, "packages/pricing/putnami.json", `{"extensions": ["@putnami/nx"]}`)
	status, data, events = runJob(t, root, "packages/pricing", stacks.TaskTest)
	if _, ok := data["testSummary"]; status != "OK" || ok {
		t.Errorf("without reports: %s %v %s", status, data, events)
	}
}

func TestTheManifestConformsToTheStackCore(t *testing.T) {
	spectest.Proves(t, feature, "manifest-follows-the-profile", "the-manifest-conforms-to-the-stack-core")
	s := stack(t)
	if !s.Profile.Delegated {
		t.Fatal("the Nx profile is delegated")
	}
	stackstest.CheckManifest(t, "putnami.extension.json", s)
}

func TestTheSyncJobPreviewsAnotherModeAndWritesNothing(t *testing.T) {
	spectest.Proves(t, feature, "sync-writes-the-project-graph", "the-sync-writes-each-project-putnami-json-in-both-modes")
	root := repository(t, readDemo(t), ModeImport)
	var events strings.Builder
	emit := jsonl.New()
	emit.Observe(func(message string) { events.WriteString(message + "\n") })
	ctx := &pctx.Context{WorkspaceRoot: root, Params: pctx.Params{"dryRun": json.RawMessage(`true`), ModeOption: json.RawMessage(`"delegate"`)}}
	status, data, err := RunSync(ctx, emit, nil)
	if err != nil || status != "OK" || data["mode"] != ModeDelegate || data["dryRun"] != true {
		t.Fatalf("status %s, data %v, err %v", status, data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "apps/api/putnami.json")); !os.IsNotExist(err) {
		t.Errorf("a dry run writes no putnami.json: %v", err)
	}
	for _, want := range []string{"apps/api/putnami.json would change (delegate mode)", "+++ b/apps/api/putnami.json", "@demo/api:start no Putnami task runs it"} {
		if !strings.Contains(events.String(), want) {
			t.Errorf("the dry run's output lacks %q:\n%s", want, events.String())
		}
	}
	// An unknown mode fails the job.
	ctx.Params[ModeOption] = json.RawMessage(`"mirror"`)
	if status, _, _ := RunSync(ctx, emit, nil); status != "FAILED" {
		t.Errorf("an unknown mode: %s", status)
	}
}

func TestTheDryRunOfASwitchToImportPreviewsWhatTheApplyWrites(t *testing.T) {
	spectest.Proves(t, feature, "sync-writes-the-project-graph", "the-sync-writes-each-project-putnami-json-in-both-modes")
	d := readDemo(t)
	for name, adopted := range map[string]func(root string){
		// The workspace was adopted in delegate mode and synchronized.
		"delegate to import": func(root string) {
			writeFile(t, root, wsproto.WorkspaceConfigFilename, `{"name": "shop", "extensions": ["@putnami/nx"], "options": {"@putnami/nx": {"mode": "delegate"}}}`)
			sync(t, root, SyncOptions{})
		},
		// The workspace declares the extension alone, records no mode and
		// was never synchronized.
		"a first import": func(root string) {
			writeFile(t, root, wsproto.WorkspaceConfigFilename, `{"name": "shop", "extensions": ["@putnami/nx"]}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := repository(t, d, "")
			// pricing's scripts run what @putnami/typescript runs, so import
			// moves its targets; the api's stay on Nx.
			writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"build": "bun build src/index.ts --outdir dist", "test": "bun test", "lint": "biome check ."}}`)
			adopted(root)
			workspace, _ := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename))

			// The preview of putnami init --from nx --mode import: the mode,
			// and the extension the sync declares once a target moves.
			preview := sync(t, root, SyncOptions{Mode: ModeImport, DryRun: true})
			var events strings.Builder
			emit := jsonl.New()
			emit.Observe(func(message string) { events.WriteString(message + "\n") })
			ctx := &pctx.Context{WorkspaceRoot: root, Params: pctx.Params{
				"dryRun":   json.RawMessage(`true`),
				ModeOption: json.RawMessage(`"import"`),
			}}
			status, data, err := RunSync(ctx, emit, nil)
			if err != nil || status != "OK" || !reflect.DeepEqual(data["written"], preview.Written) {
				t.Fatalf("the job's dry run: status %s, data %v, err %v, want %v written\n%s", status, data, err, preview.Written, events.String())
			}
			if !addsLine(events.String(), `"@putnami/nx:build"`) || !addsLine(events.String(), `"@putnami/typescript"`) {
				t.Errorf("the preview moves pricing's build to @putnami/typescript and declares it:\n%s", events.String())
			}
			if after, _ := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename)); string(after) != string(workspace) {
				t.Errorf("a dry run wrote %s", after)
			}

			// --apply records the mode, then synchronizes in it: the sync
			// declares @putnami/typescript.
			writeFile(t, root, wsproto.WorkspaceConfigFilename, `{"name": "shop", "extensions": ["@putnami/nx"], "options": {"@putnami/nx": {"mode": "import"}}}`)
			applied := sync(t, root, SyncOptions{})
			if len(applied.Written) == 0 || !reflect.DeepEqual(preview.Written, applied.Written) || !reflect.DeepEqual(preview.Retracted, applied.Retracted) {
				t.Errorf("preview wrote %v and retracted %v, apply %v and %v", preview.Written, preview.Retracted, applied.Written, applied.Retracted)
			}
			// The workspace config differs by the mode --apply recorded.
			projects := func(r SyncResult) []string {
				return slices.DeleteFunc(changes(r), func(c string) bool { return strings.HasPrefix(c, wsproto.WorkspaceConfigFilename+"\n") })
			}
			if got, want := projects(preview), projects(applied); !reflect.DeepEqual(got, want) {
				t.Errorf("the preview's changes:\n%v\nthe apply's:\n%v", got, want)
			}
			if !reflect.DeepEqual(preview.Unmapped, applied.Unmapped) {
				t.Errorf("the preview lists %+v unmapped, the apply %+v", preview.Unmapped, applied.Unmapped)
			}
		})
	}

	// A declaredExtensions parameter that names no list fails the job.
	root := repository(t, d, ModeDelegate)
	ctx := &pctx.Context{WorkspaceRoot: root, Params: pctx.Params{"dryRun": json.RawMessage(`true`), DeclaredParam: json.RawMessage(`{"a": 1}`)}}
	if status, _, _ := RunSync(ctx, jsonl.New(), nil); status != "FAILED" {
		t.Errorf("a malformed %s: %s", DeclaredParam, status)
	}
	// A comma-separated one, as a flag gives it, reads as a list.
	if got, err := stringsParam(pctx.Params{DeclaredParam: json.RawMessage(`"@putnami/typescript, @putnami/go"`)}, DeclaredParam); err != nil || !reflect.DeepEqual(got, []string{TypeScriptExtension, "@putnami/go"}) {
		t.Errorf("a comma-separated %s = %v, %v", DeclaredParam, got, err)
	}
}

// changes renders the changes of a sync as file, content before and content
// after.
func changes(r SyncResult) []string {
	var out []string
	for _, c := range r.Changes {
		out = append(out, c.File+"\n"+string(c.Before)+"\n→\n"+string(c.After))
	}
	return out
}

// workspaceWithImport writes the workspace file of a delegated workspace
// that declares @putnami/typescript and lists the import entries.
func workspaceWithImport(t *testing.T, root string, entries ...string) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{
		"name":       "shop",
		"extensions": []string{ExtensionName, TypeScriptExtension},
		"options":    map[string]any{ExtensionName: map[string]any{ModeOption: ModeDelegate, "import": entries}},
	})
	writeFile(t, root, wsproto.WorkspaceConfigFilename, string(data))
}

func TestDelegateModeImportsTheProjectsTheImportListSelects(t *testing.T) {
	spectest.Proves(t, feature, "delegate-imports-listed-projects", "delegate-mode-imports-the-projects-the-import-list-selects")
	d := readDemo(t)
	root := repository(t, d, ModeDelegate)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"build": "bun build src/index.ts --outdir dist", "test": "bun test"}}`)
	workspaceWithImport(t, root, "/packages/pricing", "/tools/*")
	result := sync(t, root, SyncOptions{})
	if result.Mode != ModeDelegate || !slices.Equal(result.Imported, []string{"packages/pricing"}) {
		t.Fatalf("mode %s, imported %v", result.Mode, result.Imported)
	}
	if !slices.Equal(result.Unmatched, []string{"/tools/*"}) {
		t.Errorf("unmatched = %v, want the entry that selects no project", result.Unmatched)
	}
	jobs := func(dir string) any { return readProjectFile(t, root, dir)["disable"].(map[string]any)["jobs"] }
	// pricing is imported: @putnami/typescript runs its build and test.
	if got, want := jobs("packages/pricing"), []any{"@putnami/nx:build", "@putnami/nx:test", "lint"}; !reflect.DeepEqual(got, want) {
		t.Errorf("pricing jobs = %v, want %v", got, want)
	}
	if got, want := readProjectFile(t, root, "packages/pricing")["extensions"], []any{ExtensionName, TypeScriptExtension}; !reflect.DeepEqual(got, want) {
		t.Errorf("pricing extensions = %v, want %v", got, want)
	}
	if got, want := readProjectFile(t, root, "apps/api")["extensions"], []any{ExtensionName}; !reflect.DeepEqual(got, want) {
		t.Errorf("api extensions = %v, want %v", got, want)
	}
	// api stays delegated: every target runs through nx run, and the
	// TypeScript extension runs none.
	if got, want := jobs("apps/api"), []any{"@putnami/typescript:build", "@putnami/typescript:test", "lint"}; !reflect.DeepEqual(got, want) {
		t.Errorf("api jobs = %v, want %v", got, want)
	}
	// A delegated project's targets are not listed as staying on Nx: that is
	// what delegate mode does.
	for _, u := range result.Unmapped {
		if u.Project == "@demo/api" && u.Target != "start" {
			t.Errorf("a delegated target is listed: %+v", u)
		}
	}

	// The import parameter outranks the option: an empty list delegates
	// pricing again, and validate then reports pricing as stale.
	preview := sync(t, root, SyncOptions{DryRun: true, Import: []string{}, ImportGiven: true})
	if len(preview.Imported) != 0 || !slices.Contains(preview.Written, "packages/pricing/putnami.json") {
		t.Errorf("the empty import parameter: imported %v, written %v", preview.Imported, preview.Written)
	}
	// Import mode reads no list.
	if r := sync(t, root, SyncOptions{Mode: ModeImport, DryRun: true}); r.Imported != nil || r.Unmatched != nil {
		t.Errorf("import mode read the list: %v %v", r.Imported, r.Unmatched)
	}

	run := func() (string, string) {
		var events strings.Builder
		emit := jsonl.New()
		emit.Observe(func(message string) { events.WriteString(message + "\n") })
		status, _, _ := RunCheck(&pctx.Context{WorkspaceRoot: root}, emit, nil)
		return status, events.String()
	}
	status, events := run()
	if status != "OK" || !strings.Contains(events, `lists "/tools/*", which selects no Nx project`) {
		t.Errorf("a current list: %s %s", status, events)
	}
	// pricing leaves the list with no sync: validate fails until the sync
	// runs.
	workspaceWithImport(t, root, "apps/*")
	if status, events := run(); status != "FAILED" || !strings.Contains(events, "packages/pricing/putnami.json no longer matches") {
		t.Errorf("a list the putnami.json files do not match: %s %s", status, events)
	}
	sync(t, root, SyncOptions{})
	if status, events := run(); status != "OK" {
		t.Errorf("after the sync: %s %s", status, events)
	}
	// Delegated again, pricing no longer names @putnami/typescript.
	if got, want := readProjectFile(t, root, "packages/pricing")["extensions"], []any{ExtensionName}; !reflect.DeepEqual(got, want) {
		t.Errorf("delegated pricing extensions = %v, want %v", got, want)
	}

	// A malformed entry fails the sync and writes nothing.
	workspaceWithImport(t, root, "packages/[")
	if _, err := Sync(context.Background(), root, SyncOptions{}); err == nil || !strings.Contains(err.Error(), "packages/[") {
		t.Errorf("a malformed entry: %v", err)
	}
}

func TestTheSyncJobReadsTheImportParameter(t *testing.T) {
	spectest.Proves(t, feature, "delegate-imports-listed-projects", "delegate-mode-imports-the-projects-the-import-list-selects")
	root := repository(t, readDemo(t), ModeDelegate, TypeScriptExtension)
	var events strings.Builder
	emit := jsonl.New()
	emit.Observe(func(message string) { events.WriteString(message + "\n") })
	ctx := &pctx.Context{WorkspaceRoot: root, Params: pctx.Params{"dryRun": json.RawMessage(`true`), "import": json.RawMessage(`"/packages/pricing,/nowhere"`)}}
	status, data, err := RunSync(ctx, emit, nil)
	if err != nil || status != "OK" || !reflect.DeepEqual(data["imported"], []string{"packages/pricing"}) {
		t.Fatalf("status %s, data %v, err %v", status, data, err)
	}
	for _, want := range []string{"delegate mode with 1 imported (packages/pricing)", `lists "/nowhere", which selects no Nx project`} {
		if !strings.Contains(events.String(), want) {
			t.Errorf("the dry run's output lacks %q:\n%s", want, events.String())
		}
	}
	ctx.Params["import"] = json.RawMessage(`3`)
	if status, _, _ := RunSync(ctx, emit, nil); status != "FAILED" {
		t.Errorf("an import parameter that is no list: %s", status)
	}
}

func TestImportMapsATscBuildTarget(t *testing.T) {
	spectest.Proves(t, feature, "import-maps-a-tsc-build-target", "a-tsc-alone-build-script-target-is-imported")
	spectest.Proves(t, feature, "import-maps-a-tsc-build-target", "another-tsc-target-stays-on-nx")
	d := readDemo(t)
	cases := []struct {
		name, packageJSON, projectJSON string
		mapped                         bool
		reason                         string
	}{
		{"tsc -b script", `{"name": "@demo/pricing", "scripts": {"build": "tsc -b"}}`, "", true, ""},
		{"tsc --watch script", `{"name": "@demo/pricing", "scripts": {"build": "tsc --watch"}}`, "", false, `not "tsc --watch"`},
		{"run-commands tsc", `{"name": "@demo/pricing"}`,
			`{"name": "@demo/pricing", "targets": {"build": {"executor": "nx:run-commands", "options": {"command": "tsc -b"}}}}`, false, "nx:run-commands"},
	}
	for _, c := range cases {
		root := repository(t, d, ModeImport, TypeScriptExtension)
		writeFile(t, root, "packages/pricing/package.json", c.packageJSON)
		writeFile(t, root, "packages/pricing/tsconfig.lib.json", `{"compilerOptions": {"outDir": "dist"}}`)
		if c.projectJSON != "" {
			writeFile(t, root, "packages/pricing/project.json", c.projectJSON)
		}
		reason, jobs := buildMapping(t, root, sync(t, root, SyncOptions{}))
		if c.mapped {
			if reason != "" || !slices.Contains(jobs, any(ExtensionName+":build")) {
				t.Errorf("%s: reason %q, jobs %v; want build moved to %s", c.name, reason, jobs, TypeScriptExtension)
			}
			continue
		}
		if !strings.Contains(reason, c.reason) || !slices.Contains(jobs, any(TypeScriptExtension+":build")) {
			t.Errorf("%s: reason %q, jobs %v; want it on Nx with %q", c.name, reason, jobs, c.reason)
		}
	}
}

// buildMapping returns the reason the pricing build stays on Nx, empty when
// it moved, and the disabled jobs of pricing.
func buildMapping(t *testing.T, root string, result SyncResult) (string, []any) {
	t.Helper()
	reason := ""
	for _, u := range result.Unmapped {
		if u.Project == "@demo/pricing" && u.Target == "build" {
			reason = u.Reason
		}
	}
	jobs, _ := readProjectFile(t, root, "packages/pricing")["disable"].(map[string]any)["jobs"].([]any)
	return reason, jobs
}

// nxJsTscLibrary is the pricing library built by @nx/js:tsc with options
// that repeat its tsconfig.lib.json: it emits dist/index.js from src.
const (
	libraryConfig  = `{"compilerOptions": {"rootDir": "src", "outDir": "dist", "declaration": true}, "include": ["src"]}`
	libraryOptions = `"main": "{projectRoot}/src/index.ts", "tsConfig": "{projectRoot}/tsconfig.lib.json", "outputPath": "{projectRoot}/dist", "rootDir": "{projectRoot}/src", "generatePackageJson": false`
)

func nxJsTscProject(options string) string {
	return `{"name": "@demo/pricing", "targets": {"build": {"executor": "@nx/js:tsc", "options": {` + options + `}}}}`
}

func TestImportMapsAnNxJsTscTargetWhoseEmitTheTscBuildReproduces(t *testing.T) {
	spectest.Proves(t, feature, "import-maps-an-nx-js-tsc-build-target", "an-nx-js-tsc-target-whose-emit-matches-is-imported")
	spectest.Proves(t, feature, "import-maps-an-nx-js-tsc-build-target", "an-nx-js-tsc-target-whose-emit-differs-stays-on-nx")
	d := readDemo(t)
	cases := []struct {
		name     string
		nxJSON   string
		project  string
		config   string
		script   string
		reason   string
		compiler bool
	}{
		{name: "options that repeat the tsconfig", project: nxJsTscProject(libraryOptions), compiler: true},
		{name: "outputPath from targetDefaults",
			nxJSON:  `{"targetDefaults": {"@nx/js:tsc": {"options": {"outputPath": "{projectRoot}/dist", "generatePackageJson": false}}}}`,
			project: nxJsTscProject(`"main": "{projectRoot}/src/index.ts", "tsConfig": "{projectRoot}/tsconfig.lib.json", "rootDir": "{projectRoot}/src"`), compiler: true},
		{name: "a tsc-alone script on the same config", project: nxJsTscProject(libraryOptions), script: "tsc -p tsconfig.lib.json", compiler: true},
		{name: "the legacy outputPath at the workspace root",
			project: nxJsTscProject(`"main": "{projectRoot}/src/index.ts", "tsConfig": "{projectRoot}/tsconfig.lib.json", "outputPath": "dist/packages/pricing", "rootDir": "{projectRoot}/src", "generatePackageJson": false`),
			reason:  "writes into the outputPath dist/packages/pricing, and packages/pricing/tsconfig.lib.json names the outDir packages/pricing/dist"},
		{name: "rootDir at the project root",
			project: nxJsTscProject(`"main": "{projectRoot}/src/index.ts", "tsConfig": "{projectRoot}/tsconfig.lib.json", "outputPath": "{projectRoot}/dist", "generatePackageJson": false`),
			reason:  "compiles with the rootDir packages/pricing, and packages/pricing/tsconfig.lib.json declares the rootDir packages/pricing/src"},
		{name: "a config with no rootDir", project: nxJsTscProject(libraryOptions), config: `{"compilerOptions": {"outDir": "dist"}}`,
			reason: "declares none, so tsc computes it from the sources"},
		{name: "the package.json it writes",
			project: nxJsTscProject(`"main": "{projectRoot}/src/index.ts", "tsConfig": "{projectRoot}/tsconfig.lib.json", "outputPath": "{projectRoot}/dist", "rootDir": "{projectRoot}/src"`),
			reason:  "writes a package.json into its outputPath unless generatePackageJson is false"},
		{name: "assets", project: nxJsTscProject(libraryOptions + `, "assets": ["{projectRoot}/README.md"]`), reason: "sets assets"},
		{name: "dependencies it inlines", project: nxJsTscProject(libraryOptions + `, "external": "none"`), reason: "sets external"},
		{name: "an option it does not reproduce", project: nxJsTscProject(libraryOptions + `, "outputFileExtensionForCjs": ".cjs"`), reason: "sets outputFileExtensionForCjs"},
		{name: "assets of the default configuration",
			project: `{"name": "@demo/pricing", "targets": {"build": {"executor": "@nx/js:tsc", "defaultConfiguration": "production", "options": {` + libraryOptions + `}, "configurations": {"production": {"assets": ["{projectRoot}/README.md"]}}}}}`,
			reason:  "sets assets"},
		{name: "another config", project: nxJsTscProject(strings.Replace(libraryOptions, "tsconfig.lib.json", "tsconfig.build.json", 1)),
			reason: "compiles packages/pricing/tsconfig.build.json, and @putnami/typescript compiles packages/pricing/tsconfig.lib.json"},
		{name: "a script that runs more than tsc", project: nxJsTscProject(libraryOptions), script: "tsc && cp a b", reason: "does not run tsc alone"},
		{name: "an incremental config with no tsBuildInfoFile", project: nxJsTscProject(libraryOptions),
			config: `{"compilerOptions": {"rootDir": "src", "outDir": "dist", "incremental": true}}`, reason: "sets no tsBuildInfoFile"},
		{name: "an incremental config that names its tsBuildInfoFile", project: nxJsTscProject(libraryOptions),
			config: `{"compilerOptions": {"rootDir": "src", "outDir": "dist", "incremental": true, "tsBuildInfoFile": "dist/.tsbuildinfo"}}`, compiler: true},
	}
	for _, c := range cases {
		root := repository(t, d, ModeImport, TypeScriptExtension)
		if c.nxJSON != "" {
			writeFile(t, root, "nx.json", c.nxJSON)
		}
		pkg := `{"name": "@demo/pricing"}`
		if c.script != "" {
			pkg = `{"name": "@demo/pricing", "scripts": {"build": "` + c.script + `"}}`
		}
		writeFile(t, root, "packages/pricing/package.json", pkg)
		config := c.config
		if config == "" {
			config = libraryConfig
		}
		writeFile(t, root, "packages/pricing/tsconfig.lib.json", config)
		writeFile(t, root, "packages/pricing/project.json", c.project)
		reason, jobs := buildMapping(t, root, sync(t, root, SyncOptions{}))
		options, _ := readProjectFile(t, root, "packages/pricing")["options"].(map[string]any)
		ts, _ := options[TypeScriptExtension].(map[string]any)
		if c.reason == "" {
			if reason != "" || !slices.Contains(jobs, any(ExtensionName+":build")) {
				t.Errorf("%s: reason %q, jobs %v; want build moved to %s", c.name, reason, jobs, TypeScriptExtension)
			}
			if c.compiler && ts["compiler"] != "tsc" {
				t.Errorf("%s: options %v, want the tsc compiler", c.name, options)
			}
			continue
		}
		if !strings.Contains(reason, c.reason) || !strings.HasPrefix(reason, "@nx/js:tsc ") || !slices.Contains(jobs, any(TypeScriptExtension+":build")) {
			t.Errorf("%s: reason %q, jobs %v; want it on Nx with %q", c.name, reason, jobs, c.reason)
		}
		if ts["compiler"] != nil {
			t.Errorf("%s: the sync wrote a compiler for a target on Nx: %v", c.name, options)
		}
	}
}

func TestTheSyncOwnsTheTscCompilerItWrites(t *testing.T) {
	spectest.Proves(t, feature, "import-maps-an-nx-js-tsc-build-target", "the-sync-owns-the-tsc-compiler-option")
	root := repository(t, readDemo(t), ModeImport, TypeScriptExtension)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing"}`)
	writeFile(t, root, "packages/pricing/tsconfig.lib.json", libraryConfig)
	writeFile(t, root, "packages/pricing/project.json", nxJsTscProject(libraryOptions))
	options := func() map[string]any {
		o, _ := readProjectFile(t, root, "packages/pricing")["options"].(map[string]any)
		return o
	}

	sync(t, root, SyncOptions{})
	if got, want := options(), map[string]any{
		TypeScriptExtension: map[string]any{"compiler": "tsc"},
		ExtensionName:       map[string]any{"typescriptCompiler": "tsc"},
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %v, want %v", got, want)
	}
	// The target stops mapping: the sync removes what it wrote.
	writeFile(t, root, "packages/pricing/project.json", nxJsTscProject(libraryOptions+`, "assets": ["{projectRoot}/README.md"]`))
	sync(t, root, SyncOptions{})
	if got := options(); got != nil {
		t.Fatalf("options = %v once the target stays on Nx, want none", got)
	}
	// A compiler the project sets is the project's: the sync neither records
	// nor removes it.
	file := filepath.Join(root, "packages/pricing/putnami.json")
	doc := readProjectFile(t, root, "packages/pricing")
	doc["options"] = map[string]any{TypeScriptExtension: map[string]any{"compiler": "tsc"}}
	data, _ := json.Marshal(doc)
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "packages/pricing/project.json", nxJsTscProject(libraryOptions))
	sync(t, root, SyncOptions{})
	writeFile(t, root, "packages/pricing/project.json", nxJsTscProject(libraryOptions+`, "assets": ["{projectRoot}/README.md"]`))
	sync(t, root, SyncOptions{})
	if got, want := options(), map[string]any{TypeScriptExtension: map[string]any{"compiler": "tsc"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %v, want the project's own compiler kept", got)
	}
	// A project that sets another compiler keeps its build on Nx: the tsc
	// build would not run.
	doc = readProjectFile(t, root, "packages/pricing")
	doc["options"] = map[string]any{TypeScriptExtension: map[string]any{"compiler": "bun"}}
	data, _ = json.Marshal(doc)
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "packages/pricing/project.json", nxJsTscProject(libraryOptions))
	reason, jobs := buildMapping(t, root, sync(t, root, SyncOptions{}))
	if !strings.Contains(reason, "sets the compiler bun") || !slices.Contains(jobs, any(TypeScriptExtension+":build")) {
		t.Fatalf("a project on bun: reason %q, jobs %v; want its build on Nx", reason, jobs)
	}
}

func TestImportMarksTheNodeRuntime(t *testing.T) {
	spectest.Proves(t, feature, "import-marks-the-node-runtime", "a-node-start-script-or-the-node-executor-marks-the-node-runtime")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// pricing starts with node, and its test moves; the api serves through
	// the Nx node executor and already declares a runtime, which the sync
	// keeps.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"start": "NODE_ENV=production node dist/main.js", "test": "jest"}}`)
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"serve": {"executor": "@nx/js:node"}}}`)
	sync(t, root, SyncOptions{})
	runtime := func(dir string) any {
		options, _ := readProjectFile(t, root, dir)["options"].(map[string]any)
		layer, _ := options[TypeScriptExtension].(map[string]any)
		return layer["runtime"]
	}
	if got := runtime("packages/pricing"); got != "node" {
		t.Errorf("a node start script: runtime = %v, want node", got)
	}
	if got := runtime("apps/api"); got != "node" {
		t.Errorf("the @nx/js:node serve executor: runtime = %v, want node", got)
	}

	doc := readProjectFile(t, root, "apps/api")
	doc["options"].(map[string]any)[TypeScriptExtension].(map[string]any)["runtime"] = "bun"
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "apps/api/putnami.json", string(data))
	sync(t, root, SyncOptions{})
	if got := runtime("apps/api"); got != "bun" {
		t.Errorf("a declared runtime = %v, want it kept as bun", got)
	}

	root = repository(t, d, ModeImport, TypeScriptExtension)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"start": "bun src/main.ts"}}`)
	sync(t, root, SyncOptions{})
	if got := runtime("packages/pricing"); got != nil {
		t.Errorf("a bun start script: runtime = %v, want none", got)
	}
}

func TestAnImportAddsSourceExportsAndATSConfig(t *testing.T) {
	spectest.Proves(t, feature, "import-adopts-typescript-conventions", "an-import-adds-source-exports-and-a-tsconfig")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// pricing builds with Bun, so its main names an output nothing writes in
	// the project; api builds with webpack, which writes it, and holds its
	// own tsconfig.app.json.
	pricing := "{\n  \"name\": \"@demo/pricing\",\n  \"private\": true,\n  \"main\": \"dist/index.js\",\n  \"scripts\": {\"build\": \"bun build src/index.ts --outdir dist\"}\n}\n"
	writeFile(t, root, "packages/pricing/package.json", pricing)
	writeFile(t, root, "packages/pricing/src/index.ts", "export {}\n")
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {"build": {"executor": "@nx/webpack:webpack"}}}`)
	writeFile(t, root, "apps/api/tsconfig.app.json", "{}\n")

	dry := sync(t, root, SyncOptions{DryRun: true})
	if data, _ := os.ReadFile(filepath.Join(root, "packages/pricing/package.json")); string(data) != pricing {
		t.Errorf("a dry sync wrote pricing's package.json")
	}
	result := sync(t, root, SyncOptions{})
	if !reflect.DeepEqual(changeFiles(dry), changeFiles(result)) {
		t.Errorf("the preview changes %v, the sync %v", changeFiles(dry), changeFiles(result))
	}
	data, _ := os.ReadFile(filepath.Join(root, "packages/pricing/package.json"))
	if !strings.Contains(string(data), "\"exports\": {\n    \".\": \"./src/index.ts\"\n  },") {
		t.Errorf("pricing package.json = %s", data)
	}
	if _, err := os.Stat(filepath.Join(root, "packages/pricing/tsconfig.json")); err != nil {
		t.Errorf("pricing gets no tsconfig.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "apps/api/tsconfig.json")); !os.IsNotExist(err) {
		t.Errorf("api, which holds a tsconfig.app.json, got a tsconfig.json: %v", err)
	}
	if !slices.ContainsFunc(result.Conventions, func(n string) bool { return strings.HasPrefix(n, "packages/pricing/package.json: exports") }) {
		t.Errorf("conventions = %v", result.Conventions)
	}
	if again := sync(t, root, SyncOptions{DryRun: true}); len(again.Changes) != 0 {
		t.Errorf("a second sync changes %v", changeFiles(again))
	}
}

func changeFiles(r SyncResult) []string {
	var out []string
	for _, c := range r.Changes {
		out = append(out, c.File)
	}
	return out
}

// TestTheProbeAttributesEachEdgeToNx checks that every edge the probe answers
// is Nx's own (build-graph): the declared-edge check then judges the edges Nx
// states instead of naming each project as unattributed.
func TestTheProbeAttributesEachEdgeToNx(t *testing.T) {
	d := readDemo(t)
	root := repository(t, d, ModeDelegate)
	s := stack(t)
	result, err := s.Probe(root, wsproto.ProbeRequest{Version: wsproto.ProbeProtocolVersion, Extension: s.Extension,
		DependencySources: true, Paths: []string{".", "apps/api", "packages/pricing"}})
	if err != nil {
		t.Fatal(err)
	}
	edges := 0
	for _, p := range result.Projects {
		if p.DependencySources == nil {
			t.Errorf("%s answers no provenance", p.Path)
		}
		for _, dep := range p.Dependencies {
			edges++
			if p.DependencySources[dep] != wsproto.DependencySourceBuildGraph {
				t.Errorf("%s edge %s source = %q, want %q", p.Path, dep, p.DependencySources[dep], wsproto.DependencySourceBuildGraph)
			}
		}
	}
	if edges == 0 {
		t.Fatalf("projects = %+v, want the api's edge to pricing", result.Projects)
	}
}

func TestAnImportedTargetDoesWhatItsTargetDid(t *testing.T) {
	spectest.Proves(t, feature, "a-moved-task-does-what-its-script-did", "an-imported-target-does-what-its-target-did")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// pricing is published and its main names a build output, which
	// Putnami's Bun build would not write; its lint writes its fixes.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "main": "dist/index.js", "scripts": {"build": "bun build src/index.ts --outdir dist", "lint": "biome check --write ."}}`)
	result := sync(t, root, SyncOptions{})
	pricing := readProjectFile(t, root, "packages/pricing")
	if got, want := pricing["disable"].(map[string]any)["jobs"], []any{"@putnami/nx:lint", "@putnami/typescript:build", "test"}; !reflect.DeepEqual(got, want) {
		t.Errorf("pricing jobs = %v, want %v", got, want)
	}
	if !slices.ContainsFunc(result.Unmapped, func(u Unmapped) bool {
		return u.Project == "@demo/pricing" && u.Target == "build" && strings.Contains(u.Reason, `names "dist/index.js", which the Bun build`) && strings.HasSuffix(u.Reason, "build keeps running through nx run")
	}) {
		t.Errorf("unmapped = %+v, want the build kept for its entry", result.Unmapped)
	}
	if got := pricing["options"]; got != nil {
		t.Errorf("pricing options = %v, want none for a lint that writes", got)
	}
}

func TestAnImportThatMovesNoTargetDeclaresNothing(t *testing.T) {
	spectest.Proves(t, feature, "an-import-declares-only-what-moves", "an-import-that-moves-no-target-declares-nothing")
	d := readDemo(t)
	root := repository(t, d, ModeImport)
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "private": true, "main": "dist/index.js", "scripts": {"build": "webpack", "test": "mocha"}}`)
	writeFile(t, root, "apps/api/package.json", `{"name": "@demo/api", "private": true, "main": "dist/server.js", "scripts": {"build": "webpack", "test": "mocha"}, "dependencies": {"@demo/pricing": "1.0.0"}}`)
	before := stackstest.Snapshot(t, root)
	result := sync(t, root, SyncOptions{})
	// Each project runs on Nx alone, and only the putnami.json files change:
	// the workspace config, the manifests and the lockfile keep their bytes.
	for _, dir := range []string{"packages/pricing", "apps/api"} {
		if got, want := readProjectFile(t, root, dir)["extensions"], []any{ExtensionName}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s extensions = %v, want %v", dir, got, want)
		}
	}
	for _, rel := range stackstest.Changed(t, root, before) {
		if filepath.Base(rel) != wsproto.ConfigFilename {
			t.Errorf("the sync changed %s", rel)
		}
	}
	if slices.Contains(result.Written, wsproto.WorkspaceConfigFilename) || len(result.Imported) != 0 {
		t.Errorf("written = %v, imported = %v, want no workspace config and no import", result.Written, result.Imported)
	}

	// Once a test moves, the sync declares the extension that runs it.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "private": true, "main": "dist/index.js", "scripts": {"build": "webpack", "test": "jest"}}`)
	sync(t, root, SyncOptions{})
	data, err := os.ReadFile(filepath.Join(root, wsproto.WorkspaceConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	var workspace struct{ Extensions []string }
	if err := json.Unmarshal(data, &workspace); err != nil {
		t.Fatal(err)
	}
	if got, want := workspace.Extensions, []string{ExtensionName, TypeScriptExtension}; !slices.Equal(got, want) {
		t.Errorf("declared extensions = %v, want %v", got, want)
	}
	if got, want := readProjectFile(t, root, "packages/pricing")["extensions"], []any{ExtensionName, TypeScriptExtension}; !reflect.DeepEqual(got, want) {
		t.Errorf("pricing extensions = %v, want %v", got, want)
	}
}

func TestAMovedLintWithNoWriteFlagOnlyChecks(t *testing.T) {
	spectest.Proves(t, feature, "a-moved-lint-only-checks", "a-moved-lint-with-no-write-flag-only-checks")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// pricing's Biome lint only checks; api's writes its fixes.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"lint": "biome check ."}}`)
	writeFile(t, root, "apps/api/package.json", `{"name": "@demo/api", "private": true, "scripts": {"lint": "biome check --write ."}, "dependencies": {"@demo/pricing": "1.0.0"}}`)
	result := sync(t, root, SyncOptions{})
	lintOptions := func(dir string) any {
		options, _ := readProjectFile(t, root, dir)["options"].(map[string]any)
		return options[stacks.TypeScriptLintLayer]
	}
	if got := lintOptions("packages/pricing"); !reflect.DeepEqual(got, map[string]any{"fix": false}) {
		t.Errorf("pricing lint options = %v, want fix false", got)
	}
	if got := lintOptions("apps/api"); got != nil {
		t.Errorf("api lint options = %v, want none for a lint that writes", got)
	}
	// The repository holds no Biome configuration: the lint keeps Biome's
	// defaults, and the sync lists the file it writes for that.
	if data, err := os.ReadFile(filepath.Join(root, "biome.json")); err != nil || string(data) != "{}\n" {
		t.Errorf("root biome.json = %q, %v; want one that sets nothing", data, err)
	}
	if !slices.ContainsFunc(result.Conventions, func(n string) bool { return strings.HasPrefix(n, "biome.json: written with no setting") }) {
		t.Errorf("conventions = %v, want the biome.json listed", result.Conventions)
	}
	if again := sync(t, root, SyncOptions{DryRun: true}); len(again.Changes) != 0 {
		t.Errorf("a second import changes %v", again.Changes)
	}
}

// In import mode a target that moves to @putnami/typescript keeps the
// dependsOn Nx resolves for it, its own over the targetDefaults of nx.json
// with "..." standing for theirs; an entry no Putnami command maps is noted
// and not written; a target that stays on Nx writes none, and a later sync in
// delegate mode removes what the import wrote.
func TestAMovedTestWaitsForTheBuildsNxResolves(t *testing.T) {
	spectest.Proves(t, feature, "a-moved-task-keeps-its-depends-on", "a-moved-test-waits-for-the-builds-nx-resolves")
	d := readDemo(t)
	root := repository(t, d, ModeImport, TypeScriptExtension)
	// nx.json gives build and test dependsOn ["^build"]. pricing's targets
	// move; the api's jest test moves and its webpack build stays on Nx.
	writeFile(t, root, "packages/pricing/package.json", `{"name": "@demo/pricing", "scripts": {"build": "bun build src/index.ts --outdir dist", "test": "bun test", "lint": "biome check ."}}`)
	writeFile(t, root, "apps/api/project.json", `{"name": "@demo/api", "targets": {
		"build": {"executor": "@nx/webpack:webpack"},
		"test": {"dependsOn": ["...", "build", "codegen", {"target": "build", "projects": ["@demo/pricing"]}]}
	}}`)
	result := sync(t, root, SyncOptions{})
	commands := func(dir string) any { return readProjectFile(t, root, dir)["commands"] }
	if got, want := commands("packages/pricing"), map[string]any{
		"build": map[string]any{"dependsOn": []any{"^build"}},
		"test":  map[string]any{"dependsOn": []any{"^build"}},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("pricing commands = %v, want %v: its lint has no dependsOn", got, want)
	}
	if got, want := commands("apps/api"), map[string]any{
		"test": map[string]any{"dependsOn": []any{"^build", "build"}},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("api commands = %v, want %v: its build stays on Nx", got, want)
	}
	notes := strings.Join(result.Notes, "\n")
	for _, entry := range []string{"codegen", `{"target":"build","projects":["@demo/pricing"]}`} {
		if !strings.Contains(notes, "@demo/api:test depends on "+entry+" in Nx") {
			t.Errorf("notes do not list %s:\n%s", entry, notes)
		}
	}
	if stale, err := Stale(context.Background(), root); err != nil || len(stale.Written) != 0 {
		t.Errorf("a rerun would change %v (%v)", stale.Written, err)
	}

	sync(t, root, SyncOptions{Mode: ModeDelegate})
	for _, dir := range []string{"apps/api", "packages/pricing"} {
		if got := commands(dir); got != nil {
			t.Errorf("%s keeps commands %v in delegate mode, where nx run follows dependsOn itself", dir, got)
		}
	}
}

// addsLine reports whether a unified diff adds a line that holds text,
// whatever the layout of the file it changes.
func addsLine(diff, text string) bool {
	for line := range strings.Lines(diff) {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") && strings.Contains(line, text) {
			return true
		}
	}
	return false
}
