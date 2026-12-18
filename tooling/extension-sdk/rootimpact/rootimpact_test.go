package rootimpact

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	wsproto "go.putnami.dev/protocol/workspace"
)

func workspaceChange(base, tree string) Change {
	return Change{
		Path: "putnami.workspace.json", Base: []byte(base), BaseExists: true, Tree: []byte(tree), TreeExists: true,
		Projects: []string{"apps/api", "apps/web", "libs/ui"},
	}
}

func TestWorkspaceDocumentAttributesWhatItReads(t *testing.T) {
	compare := WorkspaceDocument("@putnami/typescript")
	base := `{"name":"w","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`
	cases := map[string]struct {
		tree         string
		reached      []string
		unattributed string
	}{
		"formatting only": {tree: "{\n  \"options\": {\"@putnami/go\": {\"x\": 1}, \"@putnami/typescript\": {\"compiler\": \"tsc\"}},\n" +
			"  \"includes\": [\"apps/web\", \"libs\"], \"name\": \"w\"\n}\n"},
		"an added project": {tree: `{"name":"w","includes":["apps/web","libs","apps/api"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			reached: []string{"apps/api"}},
		"a removed scope": {tree: `{"name":"w","includes":["apps/web"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			reached: []string{"apps/api", "apps/web", "libs/ui"}},
		"a project nested in another": {tree: `{"name":"w","includes":["apps/web","libs","apps/web/clients/ts"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			reached: []string{"apps/web"}},
		"its own options": {tree: `{"name":"w","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"bun"},"@putnami/go":{"x":1}}}`,
			reached: []string{"apps/api", "apps/web", "libs/ui"}},
		"the name": {tree: `{"name":"v","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			reached: []string{"apps/api", "apps/web", "libs/ui"}},
		"another extension's options": {tree: `{"name":"w","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":2}}}`,
			unattributed: `putnami.workspace.json: options["@putnami/go"] changed, and @putnami/typescript cannot tell which of its projects read it`},
		"an unknown member": {tree: `{"name":"w","includes":["apps/web","libs"],"extensions":["/x"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			unattributed: `putnami.workspace.json: "extensions" changed, and @putnami/typescript cannot tell which of its projects read it`},
		"a parse failure": {tree: `{"name":`, unattributed: "putnami.workspace.json does not parse: unexpected end of JSON input"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			answer := compare(workspaceChange(base, tc.tree))
			if answer.Unattributed != tc.unattributed || !reflect.DeepEqual(answer.Projects, tc.reached) {
				t.Fatalf("answer = %+v, want projects %v, unattributed %q", answer, tc.reached, tc.unattributed)
			}
		})
	}
	if answer := compare(Change{Path: "putnami.workspace.json", Tree: []byte("{}"), TreeExists: true, Projects: []string{"a"}}); len(answer.Projects) != 1 {
		t.Fatalf("a file new in the tree reached %v, want every project", answer.Projects)
	}
}

func TestUnattributedKeepsAWholeCharacter(t *testing.T) {
	answer := Unattributed(Change{Path: "a"}, "%s", strings.Repeat("é", 3000))
	if len(answer.Unattributed) > 4096 || !utf8.ValidString(answer.Unattributed) {
		t.Fatalf("reason is %d bytes, valid UTF-8 %t", len(answer.Unattributed), utf8.ValidString(answer.Unattributed))
	}
}

func TestServeReadsTheTreeAndAnswersInRequestOrder(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.json"), []byte(`{"name":"b"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var request bytes.Buffer
	if err := wsproto.EncodeRootImpactRequest(&request, wsproto.RootImpactRequest{Extension: "x", Files: []wsproto.RootImpactQuery{
		{Path: "a.json", Base: []byte(`{"name":"a"}`), Projects: []string{"p"}},
		{Path: "b.lock", BaseAbsent: true, Projects: []string{"p"}},
	}}); err != nil {
		t.Fatal(err)
	}
	var seen Change
	var stdout bytes.Buffer
	handled, err := Serve(wsproto.RootImpactControlArgs(), &request, &stdout, root, map[string]Comparer{
		"a.json": func(change Change) wsproto.RootImpactAnswer { seen = change; return None(change) },
	})
	if !handled || err != nil {
		t.Fatalf("Serve = (%v, %v)", handled, err)
	}
	if string(seen.Tree) != `{"name":"b"}` || !seen.TreeExists || string(seen.Base) != `{"name":"a"}` || !seen.BaseExists {
		t.Fatalf("the comparer saw %+v", seen)
	}
	result, diags := wsproto.ParseAndValidateRootImpactResult(stdout.Bytes())
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	if result.Files[0].Path != "a.json" || len(result.Files[0].Projects) != 0 ||
		!strings.Contains(result.Files[1].Unattributed, "does not compare b.lock") {
		t.Fatalf("result = %+v", result)
	}
	if handled, _ := Serve([]string{"build"}, &request, &stdout, root, nil); handled {
		t.Fatal("Serve claimed another call")
	}
}

func TestUnattributedShareKeepsAWholeCharacter(t *testing.T) {
	answer := UnattributedShare(Share{Path: "a"}, "%s", strings.Repeat("é", 3000))
	if len(answer.Unattributed) > 4096 || !utf8.ValidString(answer.Unattributed) || len(answer.Shares) != 0 {
		t.Fatalf("reason is %d bytes, valid UTF-8 %t, shares %v", len(answer.Unattributed), utf8.ValidString(answer.Unattributed), answer.Shares)
	}
	share := UnattributedProject("p", "%s", strings.Repeat("é", 3000))
	if share.Project != "p" || share.Digest != "" || len(share.Unattributed) > 4096 || !utf8.ValidString(share.Unattributed) {
		t.Fatalf("project share = %q with a %d-byte reason, valid UTF-8 %t", share.Project, len(share.Unattributed), utf8.ValidString(share.Unattributed))
	}
}

// ServeShares hands each sharer the bytes the request carries, never the
// tree, answers a file no sharer is named for unattributed, in request order,
// and carries a share a sharer answers unattributed for its project alone.
func TestServeSharesAnswersFromTheRequestInRequestOrder(t *testing.T) {
	t.Chdir(t.TempDir())
	var request bytes.Buffer
	if err := wsproto.EncodeRootShareRequest(&request, wsproto.RootShareRequest{Extension: "x", Files: []wsproto.RootShareQuery{
		{Path: "a.lock", Content: []byte("a"), Projects: []string{"p", "q"}},
		{Path: "b.lock", Content: []byte("b"), Projects: []string{"p"}},
	}}); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("0", 64)
	var seen Share
	var stdout bytes.Buffer
	handled, err := ServeShares(wsproto.RootShareControlArgs(), &request, &stdout, map[string]Sharer{
		"a.lock": func(share Share) wsproto.RootShareAnswer {
			seen = share
			answer := wsproto.RootShareAnswer{Path: share.Path}
			for _, project := range share.Projects {
				if project == "q" {
					answer.Shares = append(answer.Shares, UnattributedProject(project, "a.lock lists no %s", project))
					continue
				}
				answer.Shares = append(answer.Shares, wsproto.RootShare{Project: project, Digest: digest})
			}
			return answer
		},
	})
	if !handled || err != nil {
		t.Fatalf("ServeShares = (%v, %v)", handled, err)
	}
	if seen.Path != "a.lock" || string(seen.Content) != "a" || !reflect.DeepEqual(seen.Projects, []string{"p", "q"}) {
		t.Fatalf("the sharer saw %+v", seen)
	}
	result, diags := wsproto.ParseAndValidateRootShareResult(stdout.Bytes())
	if len(diags) != 0 {
		t.Fatal(diags)
	}
	if result.Extension != "x" || len(result.Files) != 2 || result.Files[0].Path != "a.lock" || len(result.Files[0].Shares) != 2 ||
		result.Files[1].Path != "b.lock" || !strings.Contains(result.Files[1].Unattributed, "does not share out b.lock") {
		t.Fatalf("result = %+v", result)
	}
	if got := result.Files[0].Shares; got[0] != (wsproto.RootShare{Project: "p", Digest: digest}) ||
		got[1] != (wsproto.RootShare{Project: "q", Unattributed: "a.lock lists no q"}) {
		t.Fatalf("a.lock shares = %+v, want p's digest and q unattributed", got)
	}
	if handled, _ := ServeShares(wsproto.RootImpactControlArgs(), &request, &stdout, nil); handled {
		t.Fatal("ServeShares claimed the root-impact call")
	}
}
