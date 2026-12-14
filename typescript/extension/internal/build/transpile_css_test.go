package build

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// writeStyledLibrary lays out a component library whose two entries share a
// module that imports a CSS Module and a plain stylesheet, so a split build
// puts the shared code, and the class names, in a chunk.
func writeStyledLibrary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"package.json": `{
			"name": "styled-lib",
			"sideEffects": false,
			"exports": {".": {"default": "./src/index.ts"}, "./extra": {"default": "./src/extra.ts"}}
		}`,
		"src/button.module.css": ".root { color: red; }\n.primary { background: blue; }\n",
		"src/global.css":        "body { margin: 0; }\n",
		"src/button.ts":         "import styles from './button.module.css';\nimport './global.css';\nexport const buttonClass = () => `${styles.root} ${styles.primary}`;\n",
		"src/index.ts":          "export { buttonClass } from './button';\n",
		"src/extra.ts":          "export { buttonClass } from './button';\nexport const extra = 1;\n",
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// readTree returns every file under dir by its slash-separated relative path.
func readTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	tree := map[string][]byte{}
	if err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		tree[filepath.ToSlash(rel)] = data
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return tree
}

// TestRunTranspile_EntryImportsTheStylesheetItsGraphEmitted builds, with the
// real bun and the options of a library build (minified, split, external
// source maps), a library whose entries import a CSS Module and a plain
// stylesheet through a shared module. Bun emits one stylesheet for both, beside
// the first entry. Each entry must import it, the JavaScript must carry the
// class names it defines, and a second build must write the same bytes.
func TestRunTranspile_EntryImportsTheStylesheetItsGraphEmitted(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "a-transpiled-entry-imports-the-stylesheet-its-build-emitted")
	bunBin, err := toolchain.ResolveBun()
	if err != nil {
		t.Skip("bun is not installed")
	}

	dir := writeStyledLibrary(t)
	outDir := filepath.Join(dir, "lib")
	params := TranspileParams{Target: "bun", Minify: true, Splitting: true, Sourcemap: "external"}
	build := func() map[string][]byte {
		t.Helper()
		if _, errors, err := RunTranspile(bunBin, dir, outDir, params); err != nil || len(errors) != 0 {
			t.Fatalf("RunTranspile: err=%v errors=%v", err, errors)
		}
		return readTree(t, outDir)
	}
	first := build()

	var scripts strings.Builder
	for rel, data := range first {
		if strings.HasSuffix(rel, ".js") {
			scripts.Write(data)
		}
	}
	classOf := regexp.MustCompile(`\.(root_[A-Za-z0-9_-]+)`)
	importOf := regexp.MustCompile(`(?m)^import "(\.{1,2}/[^"]+\.css)";$`)
	for _, entry := range []string{"src/index", "src/extra"} {
		script := string(first[entry+".js"])
		match := importOf.FindStringSubmatch(script)
		if match == nil {
			t.Fatalf("%s.js imports no stylesheet:\n%s", entry, script)
		}
		target := path.Join(path.Dir(entry), match[1])
		stylesheet, ok := first[target]
		if !ok {
			t.Fatalf("%s.js imports %s, which the build did not write (files: %v)", entry, match[1], keysOf(first))
		}
		if !bytes.Contains(stylesheet, []byte("margin:0")) {
			t.Errorf("%s lacks the plain stylesheet:\n%s", target, stylesheet)
		}
		class := classOf.FindSubmatch(stylesheet)
		if class == nil {
			t.Fatalf("%s holds no class of the CSS Module:\n%s", target, stylesheet)
		}
		if !strings.Contains(scripts.String(), `"`+string(class[1])+`"`) {
			t.Errorf("the JavaScript does not carry the class name %s of %s:\n%s", class[1], target, scripts.String())
		}
		if !strings.HasPrefix(script, "// @bun\n") {
			t.Errorf("%s.js no longer starts with the bun pragma:\n%s", entry, script)
		}
		if strings.Index(script, match[0]) > strings.Index(script, "//# debugId=") {
			t.Errorf("%s.js imports its stylesheet after its trailing comments:\n%s", entry, script)
		}
		if !ImportsAStylesheet([]byte(script)) {
			t.Errorf("ImportsAStylesheet does not recognize the import of %s.js", entry)
		}
	}
	if _, ok := first["src/index.css"]; !ok {
		t.Errorf("bun emitted no src/index.css beside the first entry (files: %v)", keysOf(first))
	}

	second := build()
	if len(second) != len(first) {
		t.Fatalf("the second build wrote other files: %v, then %v", keysOf(first), keysOf(second))
	}
	for rel, data := range first {
		if !bytes.Equal(second[rel], data) {
			t.Errorf("the second build changed %s:\n%s\nthen:\n%s", rel, data, second[rel])
		}
	}
}

func keysOf(tree map[string][]byte) []string {
	keys := make([]string, 0, len(tree))
	for key := range tree {
		keys = append(keys, key)
	}
	return keys
}

// TestWithStylesheetImport_MovesNoMappedLine pins where the import goes: after
// the last line of code and before the trailing comments, so the pragma or a
// "#!" line stays first and no line a source map maps moves.
func TestWithStylesheetImport_MovesNoMappedLine(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "the-stylesheet-import-moves-no-mapped-line")
	for _, tc := range []struct {
		name, code, want string
	}{
		{
			name: "external source map",
			code: "// @bun\nvar a=1;export{a};\n\n//# debugId=ABC\n",
			want: "// @bun\nvar a=1;export{a};\nimport \"./index.css\";\n\n//# debugId=ABC\n",
		},
		{
			name: "linked source map",
			code: "#!/usr/bin/env bun\n// @bun\nexport{};\n\n//# debugId=ABC\n//# sourceMappingURL=index.js.map\n",
			want: "#!/usr/bin/env bun\n// @bun\nexport{};\nimport \"./index.css\";\n\n//# debugId=ABC\n//# sourceMappingURL=index.js.map\n",
		},
		{
			name: "no source map",
			code: "export {\n  a\n};\n",
			want: "export {\n  a\n};\nimport \"./index.css\";\n",
		},
		{
			name: "no final newline",
			code: "export{a};",
			want: "export{a};\nimport \"./index.css\";\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(withStylesheetImport([]byte(tc.code), "./index.css")); got != tc.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

// mockTranspileOutputWithMetafile makes every bun build invocation write
// files into its --outdir and, when meta is not empty, meta as the JSON
// metafile it names.
func mockTranspileOutputWithMetafile(t *testing.T, files map[string]string, meta string) {
	t.Helper()
	withMockExec(t, func(name string, args []string, opts ...exec.Option) (*exec.Result, error) {
		outDir := args[indexOfArg(args, "--outdir")+1]
		for rel, content := range files {
			path := filepath.Join(outDir, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, arg := range args {
			if metafile, ok := strings.CutPrefix(arg, "--metafile="); ok && meta != "" {
				if err := os.WriteFile(metafile, []byte(meta), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		return &exec.Result{Success: true}, nil
	})
}

// TestRunTranspile_ImportsTheStylesheetBunsMetafileNames covers the names bun
// gives: entries whose CSS is identical share one stylesheet, possibly in
// another directory; a stylesheet entry and an entry without CSS import
// nothing; and a stylesheet the metafile assigns to no entry and lists as no
// entry of its own, a stylesheet without a metafile, or a metafile naming a
// stylesheet bun did not write, fails the transpile instead of shipping CSS
// nothing loads.
func TestRunTranspile_ImportsTheStylesheetBunsMetafileNames(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "build-output", "a-stylesheet-no-entry-script-imports-fails-the-transpile")
	dir := t.TempDir()
	for name, content := range map[string]string{
		"package.json": `{"name":"test","exports":{".":{"default":"./src/index.ts"}}}`,
		"src/index.ts": "export {};\n",
	} {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(content), 0o644)
	}
	outDir := filepath.Join(dir, "lib")
	output := map[string]string{
		"src/index.js":  "export{};\n",
		"src/extra.js":  "export{};\n",
		"bin/cli.js":    "#!/usr/bin/env bun\nexport{};\n",
		"src/plain.js":  "export{};\n",
		"src/index.css": ".a{}\n",
		"src/theme.css": "body{}\n",
	}
	meta := `{"outputs":{
		"src/index.js":{"entryPoint":"src/index.ts","cssBundle":"src/index.css"},
		"src/extra.js":{"entryPoint":"src/extra.ts","cssBundle":"src/index.css"},
		"bin/cli.js":{"entryPoint":"bin/cli.ts","cssBundle":"src/index.css"},
		"src/plain.js":{"entryPoint":"src/plain.ts"},
		"src/index.css":{"entryPoint":"src/index.ts"},
		"src/theme.css":{"entryPoint":"src/theme.css"}
	}}`
	mockTranspileOutputWithMetafile(t, output, meta)
	if _, errors, err := RunTranspile("bun", dir, outDir, TranspileParams{Target: "bun"}); err != nil || len(errors) != 0 {
		t.Fatalf("RunTranspile: err=%v errors=%v", err, errors)
	}
	for rel, want := range map[string]string{
		"src/index.js": "export{};\nimport \"./index.css\";\n",
		"src/extra.js": "export{};\nimport \"./index.css\";\n",
		"bin/cli.js":   "#!/usr/bin/env bun\nexport{};\nimport \"../src/index.css\";\n",
		"src/plain.js": "export{};\n",
	} {
		if got, _ := os.ReadFile(filepath.Join(outDir, rel)); string(got) != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}

	mockTranspileOutputWithMetafile(t, map[string]string{"src/index.js": "export{};\n", "src/index.css": ".a{}\n"}, "")
	_, errors, err := RunTranspile("bun", dir, outDir, TranspileParams{Target: "bun"})
	if err != nil {
		t.Fatalf("RunTranspile: %v", err)
	}
	if len(errors) != 1 || !strings.Contains(errors[0], "src/index.css") || !strings.Contains(errors[0], "metafile") {
		t.Fatalf("expected one error naming the stylesheet no metafile assigns, got %v", errors)
	}

	mockTranspileOutputWithMetafile(t, map[string]string{
		"src/index.js":   "export{};\n",
		"src/index.css":  ".a{}\n",
		"src/orphan.css": ".b{}\n",
	}, `{"outputs":{
		"src/index.js":{"entryPoint":"src/index.ts","cssBundle":"./src/index.css"},
		"src/index.css":{"entryPoint":"src/index.ts"},
		"src/orphan.css":{"entryPoint":"src/index.ts"}
	}}`)
	_, errors, err = RunTranspile("bun", dir, outDir, TranspileParams{Target: "bun"})
	if err != nil {
		t.Fatalf("RunTranspile: %v", err)
	}
	if len(errors) != 1 || !strings.Contains(errors[0], "src/orphan.css") || !strings.Contains(errors[0], "no entry imports") {
		t.Fatalf("expected one error naming the stylesheet no entry imports, got %v", errors)
	}
	if got, _ := os.ReadFile(filepath.Join(outDir, "src/index.js")); string(got) != "export{};\n" {
		t.Errorf("a failed transpile imported a stylesheet: src/index.js = %q", got)
	}

	mockTranspileOutputWithMetafile(t, map[string]string{"src/index.js": "export{};\n"}, `{"outputs":{"src/index.js":{"cssBundle":"src/index.css"}}}`)
	_, errors, err = RunTranspile("bun", dir, outDir, TranspileParams{Target: "bun"})
	if err != nil {
		t.Fatalf("RunTranspile: %v", err)
	}
	if len(errors) != 1 || !strings.Contains(errors[0], "src/index.css") {
		t.Fatalf("expected one error naming the stylesheet bun did not write, got %v", errors)
	}

	mockTranspileOutputWithMetafile(t, map[string]string{"src/index.js": "export{};\n"}, `{"outputs":{"src/index.js":{"cssBundle":"../outside.css"}}}`)
	_, errors, err = RunTranspile("bun", dir, outDir, TranspileParams{Target: "bun"})
	if err != nil {
		t.Fatalf("RunTranspile: %v", err)
	}
	if len(errors) != 1 || !strings.Contains(errors[0], "outside the output") {
		t.Fatalf("expected one error refusing a path outside the output, got %v", errors)
	}
}
