package rootshare

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	wsproto "go.putnami.dev/protocol/workspace"
)

// workspaceShares answers the shares of a putnami.workspace.json for three
// projects, by project, "" for an unattributed share.
func workspaceShares(t *testing.T, content string) (map[string]string, string) {
	t.Helper()
	answer := WorkspaceDocument("@putnami/typescript")(Share{
		Path: "putnami.workspace.json", Content: []byte(content), Projects: []string{"apps/api", "apps/web", "libs/ui"},
	})
	shares := map[string]string{}
	for _, share := range answer.Shares {
		shares[share.Project] = share.Digest
	}
	return shares, answer.Unattributed
}

// A project's share of putnami.workspace.json moves with what it reads: the
// includes that name or hold it, and every other member but $schema.
func TestWorkspaceDocumentSharesWhatEachProjectReads(t *testing.T) {
	base := `{"name":"w","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`
	cases := map[string]struct {
		tree  string
		moved []string
	}{
		"formatting only": {tree: "{\n  \"options\": {\"@putnami/go\": {\"x\": 1}, \"@putnami/typescript\": {\"compiler\": \"tsc\"}},\n" +
			"  \"includes\": [\"libs\", \"apps/web\"], \"name\": \"w\", \"$schema\": \"x\"\n}\n"},
		"an added project": {tree: `{"name":"w","includes":["apps/web","libs","apps/api"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			moved: []string{"apps/api"}},
		"a removed scope": {tree: `{"name":"w","includes":["apps/web"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			moved: []string{"libs/ui"}},
		"a project nested in another": {tree: `{"name":"w","includes":["apps/web","libs","apps/web/clients/ts"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			moved: []string{"apps/web"}},
		"its own options": {tree: `{"name":"w","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"bun"},"@putnami/go":{"x":1}}}`,
			moved: []string{"apps/api", "apps/web", "libs/ui"}},
		"the name": {tree: `{"name":"v","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			moved: []string{"apps/api", "apps/web", "libs/ui"}},
		"another extension's options": {tree: `{"name":"w","includes":["apps/web","libs"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":2}}}`,
			moved: []string{"apps/api", "apps/web", "libs/ui"}},
		"an unknown member": {tree: `{"name":"w","includes":["apps/web","libs"],"extensions":["/x"],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			moved: []string{"apps/api", "apps/web", "libs/ui"}},
		"includes that are not a list of strings": {tree: `{"name":"w","includes":["apps/web",1],"options":{"@putnami/typescript":{"compiler":"tsc"},"@putnami/go":{"x":1}}}`,
			moved: []string{"apps/api", "apps/web", "libs/ui"}},
	}
	before, unattributed := workspaceShares(t, base)
	if unattributed != "" || len(before) != 3 {
		t.Fatalf("base shares = %v, %q", before, unattributed)
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			after, unattributed := workspaceShares(t, tc.tree)
			if unattributed != "" {
				t.Fatalf("unattributed: %s", unattributed)
			}
			var moved []string
			for _, project := range []string{"apps/api", "apps/web", "libs/ui"} {
				if len(after[project]) != 64 {
					t.Fatalf("%s share = %q, want a digest", project, after[project])
				}
				if after[project] != before[project] {
					moved = append(moved, project)
				}
			}
			if !reflect.DeepEqual(moved, tc.moved) {
				t.Fatalf("moved %v, want %v", moved, tc.moved)
			}
		})
	}
	if _, unattributed := workspaceShares(t, `{"name":`); unattributed != "putnami.workspace.json does not parse: unexpected end of JSON input" {
		t.Fatalf("a parse failure answered %q", unattributed)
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

// Serve hands each sharer the bytes the request carries, never the
// tree, answers a file no sharer is named for unattributed, in request order,
// and carries a share a sharer answers unattributed for its project alone.
func TestServeAnswersFromTheRequestInRequestOrder(t *testing.T) {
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
	handled, err := Serve(wsproto.RootShareControlArgs(), &request, &stdout, map[string]Sharer{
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
		t.Fatalf("Serve = (%v, %v)", handled, err)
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
	if handled, _ := Serve(wsproto.ProbeControlArgs(), &request, &stdout, nil); handled {
		t.Fatal("Serve claimed the probe call")
	}
}
