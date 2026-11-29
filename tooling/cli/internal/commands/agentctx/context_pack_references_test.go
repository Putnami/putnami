package agentctx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agentcontext "go.putnami.dev/protocol/agentcontext"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// writeReferenceFixture writes a workspace whose web project depends on a
// package the workspace publishes, one only installed under node_modules, one
// that ships no AI.md, and a package outside the @putnami scope.
func writeReferenceFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("putnami.workspace.json", `{"name":"fixture","includes":["apps/web","libs/app"]}`)
	write("apps/web/putnami.json", `{"name":"web"}`)
	write("apps/web/package.json", `{"name":"web","dependencies":{"@putnami/application":"*","@putnami/web":"*","@putnami/bare":"*","react":"*"},"devDependencies":{"@putnami/application":"*"}}`)
	write("libs/app/putnami.json", `{"name":"app"}`)
	write("libs/app/package.json", `{"name":"@putnami/application"}`)
	write("libs/app/AI.md", "12345678")
	write("node_modules/@putnami/web/AI.md", "123456789")
	write("node_modules/@putnami/application/AI.md", "an installed copy the workspace project shadows")
	write("node_modules/@putnami/bare/README.md", "no AI.md")
	write("node_modules/react/AI.md", "not a framework package")
	workspace.InvalidateLoadCache(root)
	return root
}

func TestContextPackListsTheAIMDOfEachPutnamiDependency(t *testing.T) {
	spectest.Proves(t, "cli/context-discovery", "dependency-framework-references", "context-pack-lists-the-ai-md-of-each-putnami-dependency")
	root := writeReferenceFixture(t)

	var envelope struct {
		Data ContextPackReport `json:"data"`
	}
	out := printContextPack(t, root, []string{"--project", "web"}, "json")
	if err := json.Unmarshal([]byte(out), &envelope); err != nil {
		t.Fatalf("decode the result envelope: %v\n%s", err, out)
	}
	want := []FrameworkReference{
		{Package: "@putnami/application", Path: "libs/app/AI.md"},
		{Package: "@putnami/web", Path: "node_modules/@putnami/web/AI.md"},
	}
	want[0].Tokens = tokenEstimate([]byte("12345678"))
	want[1].Tokens = tokenEstimate([]byte("123456789"))
	if len(envelope.Data.References) != 1 || envelope.Data.References[0].Project != "/apps/web" {
		t.Fatalf("references = %+v, want one entry for /apps/web", envelope.Data.References)
	}
	if got := envelope.Data.References[0].AIDocs; !slices.Equal(got, want) {
		t.Errorf("aiDocs = %+v, want %+v", got, want)
	}
	if want[1].Tokens.Estimated != 3 {
		t.Errorf("a 9-byte AI.md estimates %d tokens, want ceil(9/4) = 3", want[1].Tokens.Estimated)
	}

	// The text output is the project's agent-context document, then the list.
	text := printContextPack(t, root, []string{"--project", "web"}, "")
	decoder := json.NewDecoder(strings.NewReader(text))
	var document agentcontext.Document
	if err := decoder.Decode(&document); err != nil || document.Identity.ID != "/apps/web" {
		t.Fatalf("the text output does not start with the /apps/web document (%v):\n%s", err, text)
	}
	if rest := text[decoder.InputOffset():]; !strings.HasPrefix(rest, "\n\nAI.md of the @putnami dependencies of /apps/web") {
		t.Errorf("the list does not follow the document:\n%q", rest)
	}
	for _, line := range []string{
		"AI.md of the @putnami dependencies of /apps/web (bytes/4 token estimate):",
		"- @putnami/application: libs/app/AI.md (2 tokens)",
		"- @putnami/web: node_modules/@putnami/web/AI.md (3 tokens)",
	} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("text output does not list %q:\n%s", line, text)
		}
	}
	if strings.Contains(text, "@putnami/bare") || strings.Contains(text, "react") {
		t.Errorf("text output lists a package without an AI.md or outside the scope:\n%s", text)
	}

	var all struct {
		Data ContextPackReport `json:"data"`
	}
	if err := json.Unmarshal([]byte(printContextPack(t, root, []string{"--project", "app"}, "json")), &all); err != nil {
		t.Fatal(err)
	}
	if all.Data.References == nil || len(all.Data.References) != 0 {
		t.Errorf("a project without @putnami dependencies has references %#v, want an empty list", all.Data.References)
	}
}
