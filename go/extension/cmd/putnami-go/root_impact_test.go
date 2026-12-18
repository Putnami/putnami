package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/rootimpact"
)

const baseGoWork = "go 1.26\n\nuse (\n\t./app\n\t./core\n)\n"

// goWorkTree writes core, app (which requires core), tool (which requires
// nothing), lib (which requires tool), pinned (which requires a version of an
// outside module) and forked (which replaces one) under a temporary root.
func goWorkTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for dir, content := range map[string]string{
		"core":   "module example.com/core\n\ngo 1.26\n",
		"app":    "module example.com/app\n\ngo 1.26\n\nrequire example.com/core v0.0.0\n",
		"tool":   "module example.com/tool\n\ngo 1.26\n",
		"lib":    "module example.com/lib\n\ngo 1.26\n\nrequire example.com/tool v1.0.0\n",
		"pinned": "module example.com/pinned\n\ngo 1.26\n\nrequire example.com/x v1.1.0\n",
		"forked": "module example.com/forked\n\ngo 1.26\n\nreplace example.com/x => ../xfork\n",
	} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "go.mod"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestCompareGoWork_ReachesTheModulesAUseMoves(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-go-extension-answers-root-impact")
	root := goWorkTree(t)
	projects := []string{"app", "core", "lib", "tool"}
	cases := map[string]struct {
		tree         string
		reached      []string
		unattributed string
	}{
		"layout only":                    {tree: "// The workspace.\ngo 1.26\n\nuse ./app\nuse ./core\n"},
		"a module added":                 {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t./tool\n)\n", reached: []string{"lib", "tool"}},
		"a module removed":               {tree: "go 1.26\n\nuse ./app\n", reached: projects},
		"a module that selects versions": {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t./pinned\n)\n", reached: projects},
		"a module that replaces":         {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t./forked\n)\n", reached: projects},
		"the go version":                 {tree: "go 1.27\n\nuse (\n\t./app\n\t./core\n)\n", reached: projects},
		"a replace":                      {tree: baseGoWork + "\nreplace example.com/x => ./x\n", reached: projects},
		"a missing module":               {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t./gone\n)\n", unattributed: "go.work: gone is used, and its go.mod cannot be read"},
		"a parse failure":                {tree: "go 1.26\nuse (\n", unattributed: "go.work does not parse"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			answer := compareGoWork(root, rootimpact.Change{
				Path: goWorkFile, Base: []byte(baseGoWork), BaseExists: true, Tree: []byte(tc.tree), TreeExists: true, Projects: projects,
			})
			if !strings.HasPrefix(answer.Unattributed, tc.unattributed) || (tc.unattributed == "") != (answer.Unattributed == "") ||
				!reflect.DeepEqual(answer.Projects, tc.reached) {
				t.Fatalf("answer = %+v, want projects %v, unattributed %q", answer, tc.reached, tc.unattributed)
			}
		})
	}
}

func TestHandleRootImpact_AnswersTheReservedCall(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-go-extension-answers-root-impact")
	manifest := loadExtensionManifest(t)
	if got, want := manifest.Workspace.RootImpact, slices.Sorted(maps.Keys(goRootComparers(""))); !slices.Equal(got, want) {
		t.Fatalf("workspace.rootImpact = %v, want the compared files %v", got, want)
	}
	root := goWorkTree(t)
	if err := os.WriteFile(filepath.Join(root, goWorkFile), []byte("go 1.26\n\nuse (\n\t./app\n\t./core\n\t./tool\n)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	var request bytes.Buffer
	if err := wsproto.EncodeRootImpactRequest(&request, wsproto.RootImpactRequest{Extension: goExtensionName, Files: []wsproto.RootImpactQuery{
		{Path: goWorkFile, Base: []byte(baseGoWork), Projects: []string{"app", "core", "tool"}},
	}}); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	handled, err := handleRootImpact(wsproto.RootImpactControlArgs(), &request, &stdout)
	if !handled || err != nil {
		t.Fatalf("handleRootImpact = (%v, %v)", handled, err)
	}
	result, diags := wsproto.ParseAndValidateRootImpactResult(stdout.Bytes())
	if len(diags) != 0 || !reflect.DeepEqual(result.Files[0].Projects, []string{"tool"}) {
		t.Fatalf("result = %+v %v, want tool alone", result, diags)
	}
	if handled, err := handleRootImpact(wsproto.InputResolveControlArgs(), strings.NewReader(""), &stdout); handled || err != nil {
		t.Fatalf("handleRootImpact claimed the input-resolve call: (%v, %v)", handled, err)
	}
}
