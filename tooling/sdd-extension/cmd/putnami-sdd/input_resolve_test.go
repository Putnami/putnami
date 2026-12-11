package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/cli"
)

// The reserved control call is answered through the entrypoint before the job
// dispatcher, and stdout carries one result that passes both of the protocol's
// checks against the request.
func TestRunEntrypointAnswersInputResolve(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"decisions.json": `{"protocolVersion":1,"decisions":[{"id":"D-1","statement":"s","settled":"2026-01-02","settledBy":"x",` +
			`"check":{"kind":"json-value","files":["putnami.ci.json"],"pointer":"/a","rule":"equals","value":1}}]}`,
		"putnami.ci.json": `{"a":1}`,
		"README.md":       "# w\n",
		"go/samples/recipes.json": `{"protocolVersion":1,"recipes":[{"intention":"i","sample":"go/samples/a","files":["main.go"],` +
			`"primitives":["p"],"antiPatterns":["x"],"since":"1"}]}`,
		"go/samples/a/main.go": "package main\n",
	}
	for rel, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	request := wsproto.InputResolveRequest{
		Version:   wsproto.InputResolveProtocolVersion,
		Extension: extensionName,
		Inputs: []wsproto.InputResolveQuery{
			{Project: ".", Selector: "decisions:workspace"},
			{Project: ".", Selector: "decisions:project"},
			{Project: ".", Selector: "recipes:workspace"},
		},
	}
	var encoded bytes.Buffer
	if err := wsproto.EncodeInputResolveRequest(&encoded, request); err != nil {
		t.Fatal(err)
	}
	stdin := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(stdin, encoded.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(stdin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	previous := os.Stdin
	os.Stdin = file
	t.Cleanup(func() { os.Stdin = previous })

	var stdout bytes.Buffer
	if _, err := runEntrypoint(wsproto.InputResolveControlArgs(), &stdout, io.Discard,
		func(map[string]cli.JobFunc) { t.Fatal("input-resolve must not enter the job dispatcher") }); err != nil {
		t.Fatalf("runEntrypoint(input-resolve): %v", err)
	}
	result, diags := wsproto.ParseAndValidateInputResolveResult(stdout.Bytes())
	if result == nil || diag.HasErrors(diags) {
		t.Fatalf("stdout does not carry a conformant result: %v\n%s", diags, stdout.String())
	}
	if diags := wsproto.ValidateInputResolveAnswer(&request, result); diag.HasErrors(diags) {
		t.Fatalf("the result does not answer the request: %v", diags)
	}
	if want := []string{"decisions.json", "putnami.ci.json"}; !reflect.DeepEqual(result.Inputs[0].Files, want) {
		t.Fatalf("decisions:workspace files = %v, want %v", result.Inputs[0].Files, want)
	}
	if len(result.Inputs[1].Files) != 0 {
		t.Fatalf("decisions:project at the root = %v, want nothing: the root registry is the workspace step's", result.Inputs[1].Files)
	}
	if want := []string{"go/samples/a/main.go", "go/samples/recipes.json"}; !reflect.DeepEqual(result.Inputs[2].Files, want) {
		t.Fatalf("recipes:workspace files = %v, want %v", result.Inputs[2].Files, want)
	}
}
