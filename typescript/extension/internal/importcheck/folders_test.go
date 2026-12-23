package importcheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// folderFixture is an application with folders by subject: items and orders
// have an index, orders/rates has one of its own, and lib and app have none.
func folderFixture(t *testing.T) *workspace {
	t.Helper()
	w := newWorkspace(t)
	w.project("app", `{"name":"@acme/app"}`)
	for path, content := range map[string]string{
		"items/index.ts":            "export { list } from './items.service';\n",
		"items/items.service.ts":    "export { row } from './items.table';\nexport const list = 1;\n",
		"items/items.table.ts":      "export const row = 1;\n",
		"items/parts/part.ts":       "export { row } from '../items.table';\n",
		"items/theme.css":           "a {}\n",
		"orders/index.ts":           "export { list } from '../items';\n",
		"orders/rates/index.ts":     "export * from './rate';\n",
		"orders/rates/rate.ts":      "export const rate = 1;\n",
		"lib/format.ts":             "export const format = 1;\n",
		"app/tags/action.ts":        "export const act = 1;\n",
		"app/tags/[id]/page.tsx":    "import { act } from '../action';\nimport { list } from '../../../items';\nimport { format } from '../../../lib/format';\n",
		"app/page.tsx":              "import { act } from './tags/action';\nimport '../items/theme.css';\nimport { list } from '../items/index';\nimport { list as same } from '../items/index.js';\n",
		"main.ts":                   "import { list } from './items';\nimport manifest from '../package.json';\n",
		"items/items.test.ts":       "import { rate } from '../orders/rates/rate';\n",
		"orders/__tests__/rates.ts": "import { row } from '../../items/items.table';\n",
	} {
		w.write("app/src/"+path, content)
	}
	w.write("app/test/items.ts", "import { row } from '../src/items/items.table';\n")
	return w
}

func (w *workspace) checkFolders(dir string) []Violation {
	w.t.Helper()
	violations, _, err := Check(filepath.Join(w.root, filepath.FromSlash(dir)), w.projects, true)
	if err != nil {
		w.t.Fatal(err)
	}
	return violations
}

func TestAFolderWithAnIndexIsImportedThroughIt(t *testing.T) {
	spectest.Proves(t, feature, requirement, "an-opted-in-folder-is-imported-through-its-index")
	w := folderFixture(t)
	// Imports of the folder, inside it, of an open folder, of an asset, between
	// routes and from tests.
	expectCodes(t, w.checkFolders("app"))

	for file, imports := range map[string][2]string{
		"main.ts":                {"./items/items.service", "./items"},
		"app/tags/[id]/page.tsx": {"../../../items/items.table", "../../../items"},
		"items/items.service.ts": {"../orders/rates/rate", "../orders"},
		"orders/total.ts":        {"./rates/rate", "./rates"},
		"lib/format.ts":          {"../items/parts/part", "../items"},
		"lib/dates.ts":           {"../items/items.table.js", "../items"},
	} {
		w := folderFixture(t)
		w.write("app/src/"+file, "export * from '"+imports[0]+"';\n")
		violations := w.checkFolders("app")
		expectCodes(t, violations, FolderCode)
		for _, want := range []string{`"` + imports[0] + `"`, `import "` + imports[1] + `"`, `remove "imports-through-index" from putnami.json`} {
			if !strings.Contains(violations[0].Message, want) {
				t.Errorf("%s: message %q does not say %s", file, violations[0].Message, want)
			}
		}
	}

	// A folder added later is held once it has an index, and open until then.
	w.write("app/src/billing/bill.ts", "export const bill = 1;\n")
	w.write("app/src/main.ts", "import { bill } from './billing/bill';\n")
	expectCodes(t, w.checkFolders("app"))
	w.write("app/src/billing/index.ts", "export * from './bill';\n")
	expectCodes(t, w.checkFolders("app"), FolderCode)

	// The reviewed exception is the one of the other boundaries.
	w.write("app/src/main.ts", "// putnami:allow-import reads the raw bill\nimport { bill } from './billing/bill';\n")
	if violations := w.checkFolders("app"); len(violations) != 1 || violations[0].Allowed != "reads the raw bill" {
		t.Fatalf("violations = %+v, want the import allowed with its reason", violations)
	}
}

// The option a project writes reaches the task as its parameter.
func TestTheOptionTurnsTheFolderCheckOnInTheTask(t *testing.T) {
	w := folderFixture(t)
	w.write("app/src/main.ts", "export * from './items/items.service';\n")
	for value, want := range map[string]string{`{"imports-through-index":true}`: "FAILED", `{"imports-through-index":false}`: "OK", `{}`: "OK"} {
		var params pctx.Params
		if err := json.Unmarshal([]byte(value), &params); err != nil {
			t.Fatal(err)
		}
		ctx := &pctx.Context{WorkspaceRoot: w.root, Params: params, WorkspaceProjects: []pctx.ProjectRef{{ID: "/app", Name: "app", Path: "app", FullPath: "app"}}}
		ctx.Project.Name, ctx.Project.Path, ctx.Project.FullPath = "app", "app", "app"
		if status, _, err := Run(ctx, jsonl.New(), nil); status != want {
			t.Errorf("Run with %s = %s (%v), want %s", value, status, err, want)
		}
	}
}

func TestTheFolderCheckIsOffByDefault(t *testing.T) {
	spectest.Proves(t, feature, requirement, "the-folder-check-is-off-by-default")
	w := folderFixture(t)
	w.write("app/src/main.ts", "export * from './items/items.service';\n")
	expectCodes(t, w.check("app"))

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
		} `json:"commands"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"lint", "validate"} {
		if flag := manifest.Commands[command].Flags[FoldersOption]; flag.Type != "boolean" || flag.Default != false {
			t.Errorf("%s declares %s as %+v, want a boolean off by default", command, FoldersOption, flag)
		}
	}
}
