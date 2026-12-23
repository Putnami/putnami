package importcheck

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

const (
	feature     = "typescript/typescript-project-toolchain"
	requirement = "import-boundaries"
)

// workspace is a throwaway workspace of projects.
type workspace struct {
	t        *testing.T
	root     string
	projects []Project
}

func newWorkspace(t *testing.T) *workspace {
	t.Helper()
	return &workspace{t: t, root: t.TempDir()}
}

// project adds a project at dir with the given package.json, and the graph
// edges, by project id.
func (w *workspace) project(dir, manifest string, dependencies ...string) {
	w.t.Helper()
	full := filepath.Join(w.root, filepath.FromSlash(dir))
	if manifest != "" {
		w.write(dir+"/package.json", manifest)
	} else if err := os.MkdirAll(full, 0o755); err != nil {
		w.t.Fatal(err)
	}
	w.projects = append(w.projects, Project{ID: "/" + dir, Name: dir, Dir: full, Dependencies: dependencies})
}

func (w *workspace) write(rel, content string) {
	w.t.Helper()
	path := filepath.Join(w.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *workspace) check(dir string) []Violation {
	w.t.Helper()
	violations, _, err := Check(filepath.Join(w.root, filepath.FromSlash(dir)), w.projects, false)
	if err != nil {
		w.t.Fatal(err)
	}
	return violations
}

// lib is a library that exports its root, one subpath and a pattern, and
// hides one path under the pattern.
const lib = `{"name":"@acme/lib","exports":{".":"./src/index.ts","./testing":"./src/testing.ts",` +
	`"./features/*":"./src/features/*.ts","./features/internal/*":null}}`

func appManifest(deps string) string {
	return `{"name":"@acme/app","dependencies":{` + deps + `}}`
}

func expectCodes(t *testing.T, violations []Violation, codes ...string) {
	t.Helper()
	got := make([]string, 0, len(violations))
	for _, v := range violations {
		got = append(got, v.Code+" "+v.Specifier)
	}
	if len(violations) != len(codes) {
		t.Fatalf("got %d violations %v, want codes %v", len(violations), got, codes)
	}
	for i, code := range codes {
		if violations[i].Code != code {
			t.Fatalf("violation %d is %v, want %s", i, got, code)
		}
	}
}

func TestADeepImportOfANonExportedPathFailsNamingTheImport(t *testing.T) {
	spectest.Proves(t, feature, requirement, "a-deep-import-of-a-non-exported-path-fails-naming-the-import")
	w := newWorkspace(t)
	w.project("lib", lib)
	w.project("app", appManifest(`"@acme/lib":"workspace:*"`), "/lib")
	w.write("app/src/main.ts", "import { x } from '@acme/lib';\n"+
		"import { y } from '@acme/lib/src/internal/y';\n"+
		"export { z } from '@acme/lib/features/internal/z';\n")
	violations := w.check("app")
	expectCodes(t, violations, DeepCode, DeepCode)
	first := violations[0]
	if first.Line != 2 || first.Specifier != "@acme/lib/src/internal/y" ||
		!strings.HasSuffix(first.File, filepath.Join("app", "src", "main.ts")) {
		t.Fatalf("violation = %+v, want line 2 of app/src/main.ts naming the specifier", first)
	}
	for _, want := range []string{"@acme/lib/src/internal/y", "./src/internal/y", "./testing"} {
		if !strings.Contains(first.Message, want) {
			t.Fatalf("message %q does not name %q", first.Message, want)
		}
	}
	if violations[1].Line != 3 {
		t.Fatalf("a null pattern target must hide its subpath: %+v", violations[1])
	}
}

func TestAnExportedSubpathOrPatternPasses(t *testing.T) {
	spectest.Proves(t, feature, requirement, "an-exported-subpath-or-pattern-passes")
	w := newWorkspace(t)
	w.project("lib", lib)
	w.project("app", appManifest(`"@acme/lib":"workspace:*"`), "/lib")
	w.write("app/src/main.ts", "import { x } from '@acme/lib';\n"+
		"import type { T } from \"@acme/lib/testing\";\n"+
		"const f = await import('@acme/lib/features/billing');\n"+
		"import '@acme/lib/';\n"+
		"import { readFileSync } from 'node:fs';\n"+
		"import { z } from 'zod/v4';\n"+
		"import { own } from './own';\n")
	w.write("app/src/own.ts", "export const own = 1;\n")
	expectCodes(t, w.check("app"))
}

func TestAPackageWithoutExportsExposesOnlyItsRoot(t *testing.T) {
	spectest.Proves(t, feature, requirement, "a-package-without-exports-exposes-only-its-root")
	w := newWorkspace(t)
	w.project("plain", `{"name":"plain","main":"src/index.ts"}`)
	w.project("conditions", `{"name":"conditions","exports":{"import":"./src/index.ts","types":"./src/index.ts"}}`)
	w.project("app", appManifest(`"plain":"workspace:*","conditions":"workspace:*"`), "/plain", "/conditions")
	w.write("app/src/main.ts", "import { a } from 'plain';\n"+
		"import { b } from 'plain/src/b';\n"+
		"import { c } from 'conditions';\n"+
		"import { d } from 'conditions/src/d';\n")
	violations := w.check("app")
	expectCodes(t, violations, DeepCode, DeepCode)
	if !strings.Contains(violations[0].Message, "exports only its root") {
		t.Fatalf("message %q does not say the package exports only its root", violations[0].Message)
	}
}

func TestAnImportOfAProjectTheGraphDoesNotDeclareFails(t *testing.T) {
	spectest.Proves(t, feature, requirement, "an-import-of-a-project-the-graph-does-not-declare-fails")
	w := newWorkspace(t)
	w.project("lib", lib)
	w.project("other", `{"name":"@acme/other"}`)
	w.project("graph-only", `{"name":"@acme/graph-only"}`)
	w.project("registry-range", `{"name":"@acme/registry-range"}`)
	w.project("dev-linked", `{"name":"@acme/dev-linked"}`)
	w.project("app", `{"name":"@acme/app","dependencies":{"@acme/lib":"workspace:*","@acme/registry-range":"^1.0.0"},`+
		`"devDependencies":{"@acme/dev-linked":"workspace:^"}}`, "/lib", "/graph-only")
	w.write("app/test/main.test.ts", "import { x } from '@acme/lib';\n"+
		"import { o } from '@acme/other';\n"+
		"import { g } from '@acme/graph-only';\n"+
		"import { r } from '@acme/registry-range';\n"+
		"import { d } from '@acme/dev-linked';\n")
	violations := w.check("app")
	expectCodes(t, violations, UndeclaredCode, UndeclaredCode)
	if violations[1].Specifier != "@acme/registry-range" {
		t.Fatalf("a range that is not workspace: must not declare the workspace project: %+v", violations[1])
	}
	if violations[0].Line != 2 || !strings.Contains(violations[0].Message, "putnami deps add @acme/other --projects app") {
		t.Fatalf("violation = %+v, want line 2 naming the fix", violations[0])
	}
}

func TestARelativeImportIntoAnotherProjectFails(t *testing.T) {
	spectest.Proves(t, feature, requirement, "a-relative-import-into-another-project-fails")
	w := newWorkspace(t)
	w.project("libs/lib", lib)
	w.project("apps/app", appManifest(`"@acme/lib":"workspace:*"`), "/libs/lib")
	w.project("apps/app/clients/ts", `{"name":"@acme/client"}`)
	w.write("shared/constants.ts", "export const c = 1;\n")
	w.write("apps/app/src/main.ts", "import { x } from '../../../libs/lib/src/x';\n"+
		"import { c } from '../../../shared/constants';\n"+
		"import { k } from '../clients/ts/src/k';\n"+
		"import { own } from '../test/helpers';\n")
	// The nested project is its own project: the walk does not read it.
	w.write("apps/app/clients/ts/src/k.ts", "import { y } from '../../../../../libs/lib/src/y';\n")
	violations := w.check("apps/app")
	expectCodes(t, violations, RelativeCode, RelativeCode)
	if !strings.Contains(violations[0].Message, "libs/lib") || !strings.Contains(violations[1].Message, "apps/app/clients/ts") {
		t.Fatalf("messages do not name the projects reached: %+v", violations)
	}
	expectCodes(t, w.check("apps/app/clients/ts"), RelativeCode)
}

func TestAnImportInsideACommentOrAStringIsNotRead(t *testing.T) {
	spectest.Proves(t, feature, requirement, "an-import-inside-a-comment-or-a-string-is-not-read")
	source := strings.Join([]string{
		"// import { a } from '@acme/lib/a';",
		"/* export * from \"@acme/lib/b\"; */",
		"const doc = `import { c } from '@acme/lib/c'; ${name} from '@acme/lib/d'`;",
		"const s = \"import { e } from '@acme/lib/e'\";",
		"const r = /from '@acme\\/lib\\/f'/;",
		"const list = Array.from('@acme/lib/g');",
		"const t = `outer ${inner(`import '@acme/lib/h'`)} tail`;",
		"import { real } from '@acme/lib/real';",
		"const ratio = total / count; import('@acme/lib/dynamic');",
		"export type { T } from '@acme/lib/types';",
		"const req = require('@acme/lib/required');",
		"const stream = from('@acme/lib/rx');",
		"let n = x++ / 2; import '@acme/lib/after-postfix';",
	}, "\n")
	imports := Imports([]byte(source))
	var got []string
	for _, imp := range imports {
		got = append(got, imp.Specifier)
	}
	want := []string{"@acme/lib/real", "@acme/lib/dynamic", "@acme/lib/types", "@acme/lib/required", "@acme/lib/after-postfix"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Imports = %v, want %v", got, want)
	}
	if imports[0].Line != 8 {
		t.Fatalf("line = %d, want 8", imports[0].Line)
	}
}

func TestTheWalkSkipsWhatABuildWrites(t *testing.T) {
	w := newWorkspace(t)
	w.project("lib", lib)
	w.project("app", appManifest(`"@acme/lib":"workspace:*"`), "/lib")
	for _, dir := range []string{"node_modules/x", "dist", ".gen", "coverage", "vendored"} {
		w.write("app/"+dir+"/deep.ts", "import { y } from '@acme/lib/src/y';\n")
	}
	w.write("app/vendored/package.json", `{"name":"vendored"}`)
	w.write("app/src/.api.gen.ts", "import { y } from '@acme/lib/src/y';\n")
	w.write("app/fixtures/setup/putnami.json", `{"name":"setup"}`)
	w.write("app/fixtures/setup/src/main.ts", "import { y } from '@acme/other';\n")
	expectCodes(t, w.check("app"))
	// A directory named build below the root is source.
	w.write("app/src/build/plugin.ts", "import { y } from '@acme/lib/src/y';\n")
	expectCodes(t, w.check("app"), DeepCode)
}

func TestASelfReferenceIsNotABoundary(t *testing.T) {
	w := newWorkspace(t)
	w.project("lib", lib)
	w.write("lib/src/index.ts", "export { t } from '@acme/lib/testing';\nimport '@acme/lib/src/x';\n")
	expectCodes(t, w.check("lib"))
}

func TestExportedFollowsNodeResolution(t *testing.T) {
	cases := []struct {
		exports string
		subpath string
		want    bool
	}{
		{``, ".", true},
		{``, "./x", false},
		{`"./index.js"`, ".", true},
		{`"./index.js"`, "./x", false},
		{`{"./a":"./a.js"}`, ".", false},
		{`{"./a":"./a.js"}`, "./a", true},
		{`{"./*":"./src/*.js","./internal/*":null}`, "./x/y", true},
		{`{"./*":"./src/*.js","./internal/*":null}`, "./internal/y", false},
		{`{"./*.js":"./src/*.js"}`, "./a.js", true},
		{`{"./*.js":"./src/*.js"}`, "./a.ts", false},
		{`{"./legacy/":"./lib/"}`, "./legacy/a", false},
		{`{}`, ".", false},
		{"{ \n }", ".", false},
		{`{"./a*":"./a.js"}`, "./a", false},
		{`{"./a/*":"./a/*.js","./a/*.js":null}`, "./a/b.js", false},
		{`{"./a/*":"./a/*.js","./a/*.js":null}`, "./a/b", true},
		{`{"./*":"./src/*.js","./a/*":"./a/*.js","./a/b/*":null}`, "./a/b/c", false},
		{`{"./a":{"import":"./a.mjs","default":null}}`, "./a", true},
	}
	for _, c := range cases {
		if got := Exported(json.RawMessage(c.exports), c.subpath); got != c.want {
			t.Errorf("Exported(%s, %s) = %v, want %v", c.exports, c.subpath, got, c.want)
		}
	}
}

func TestSplitSpecifier(t *testing.T) {
	cases := map[string][2]string{
		"@acme/lib":       {"@acme/lib", "."},
		"@acme/lib/":      {"@acme/lib", "."},
		"@acme/lib/a/b":   {"@acme/lib", "./a/b"},
		"lib":             {"lib", "."},
		"lib/a":           {"lib", "./a"},
		"node:fs":         {"", ""},
		"/abs/path":       {"", ""},
		"@acme":           {"", ""},
		"https://x.dev/y": {"", ""},
	}
	for specifier, want := range cases {
		name, subpath := splitSpecifier(specifier)
		if name != want[0] || subpath != want[1] {
			t.Errorf("splitSpecifier(%q) = %q, %q; want %q, %q", specifier, name, subpath, want[0], want[1])
		}
	}
}

func TestAReviewedExceptionAllowsTheImportAndABareOneDoesNot(t *testing.T) {
	spectest.Proves(t, feature, requirement, "a-reviewed-exception-allows-the-import-and-a-bare-one-fails")
	w := newWorkspace(t)
	w.project("lib", lib)
	w.project("app", appManifest(`"@acme/lib":"workspace:*"`), "/lib")
	w.write("app/test/white-box.test.ts", strings.Join([]string{
		"// putnami:allow-import white-box test of the lib's context",
		"import {",
		"  inner,",
		"} from '@acme/lib/src/inner';",
		"import { same } from '../../lib/src/same'; // putnami:allow-import reads the source the mock replaces",
		"// putnami:allow-import",
		"import { bare } from '@acme/lib/src/bare';",
		"// putnami:allow-imports is another word",
		"import { other } from '@acme/lib/src/other';",
		"// an unrelated comment",
		"import { plain } from '@acme/lib/src/plain';",
	}, "\n"))
	violations := w.check("app")
	expectCodes(t, violations, DeepCode, RelativeCode, DeepCode, DeepCode, DeepCode)
	if violations[0].Allowed != "white-box test of the lib's context" || violations[0].Line != 4 {
		t.Fatalf("a directive above a multi-line statement must allow it: %+v", violations[0])
	}
	if violations[1].Allowed != "reads the source the mock replaces" {
		t.Fatalf("a directive on the import's line must allow it: %+v", violations[1])
	}
	if violations[2].Allowed != "" || !violations[2].MissingReason {
		t.Fatalf("a directive without a reason must not allow the import: %+v", violations[2])
	}
	for _, v := range violations[3:] {
		if v.Allowed != "" || v.MissingReason {
			t.Fatalf("no directive applies to %+v", v)
		}
	}
}

func TestExportedIsDeterministic(t *testing.T) {
	exports := json.RawMessage(`{"./a/*":"./a/*.js","./a/*.js":null,"./*":"./src/*.js"}`)
	for range 200 {
		if Exported(exports, "./a/b.js") {
			t.Fatal("the longer key of an equal prefix must win on every call")
		}
	}
}

func TestTheImportsFlagTurnsTheStepOff(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Commands map[string]struct {
			Flags map[string]struct {
				Type    string `json:"type"`
				Default any    `json:"default"`
			} `json:"flags"`
			Run []struct {
				ID   string `json:"id"`
				Task string `json:"task"`
				If   string `json:"if"`
			} `json:"run"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	validate := manifest.Commands["validate"]
	if flag := validate.Flags["imports"]; flag.Type != "boolean" || flag.Default != true {
		t.Fatalf("validate declares imports as %+v, want a boolean flag on by default", flag)
	}
	for _, step := range validate.Run {
		if step.Task == "validate-imports" {
			if step.If != "params.imports" {
				t.Fatalf("the imports step runs if %q, want params.imports", step.If)
			}
			return
		}
	}
	t.Fatal("validate runs no validate-imports step")
}

func TestAFailingImportIsReportedBeforeTheExceptions(t *testing.T) {
	violations := []Violation{
		{File: "a.ts", Line: 1, Allowed: "white-box"},
		{File: "a.ts", Line: 2, Allowed: "white-box"},
		{File: "b.ts", Line: 5},
		{File: "c.ts", Line: 1, MissingReason: true},
		{File: "c.ts", Line: 9, Allowed: "white-box"},
	}
	var got []string
	for _, v := range reportOrder(violations) {
		got = append(got, fmt.Sprintf("%s:%d", v.File, v.Line))
	}
	want := "b.ts:5,c.ts:1,a.ts:1,a.ts:2,c.ts:9"
	if strings.Join(got, ",") != want {
		t.Fatalf("report order = %v, want %s", got, want)
	}
}
