package repositorychecks

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestEveryFileAGoTestReadsIsATestInput fails for every file a Go project's
// tests read by a path its sources spell, when the test task that runs them
// does not key it.
//
// The Go extension keys a test task on the project's Go sources, the files
// they embed, its testdata trees, its modules and its configuration. A test
// that reads any other file, a cross-language corpus beside the package or a
// fixture of another project, keys it only through options.test.filePatterns.
// Without that declaration an edit of the file replays the verdict recorded on
// its former bytes: protocols/cli served 864/864 from the cache while its
// conformance manifest rejected a case its tests accept.
//
// The guard reads the first argument of a file read (os.ReadFile, os.Open,
// os.Stat, os.ReadDir, os.DirFS, filepath.Glob, filepath.WalkDir and the like)
// when the source spells it: a string literal, a constant of this repository or
// a local defined from one, a concatenation, a filepath.Join, path.Join,
// filepath.Dir or path.Dir of those, the source file runtime.Caller returns,
// the repository root a helper of the package finds, or each value of a loop
// over a []string literal. A join that ends in a computed name and a directory
// listing read below the directory their spelled part names; a join with a
// computed segment between spelled ones names its tail at any depth below its
// head, the files there for a file read, the entries or the tree of the
// directories there for a listing or a walk; a walk reads the files its
// callback keeps by a name or a suffix of the walked entry it spells, or every
// file when it keeps none, compares a name, a suffix or an extension of
// something else in a form the guard reads, or a nested function reads or
// branches, less those the guards opening the callback drop. A loop variable
// over a package-level or inline []string literal holds each value in the loop
// body, until a definition other than a copy shadows it for the rest of its
// block, statement or case or select clause. A path built any other way is not
// seen, nor is a read whose only spelled part is the repository root; a spelled
// path that names nothing in the checkout is a file the test makes, not one it
// reads.
//
// A file read is keyed when an input of the extension's test task, an embed
// or a declaration selects it, with the cache key's rules for "git:", nested
// projects and skipped directories. A read below a directory is keyed when
// every file it reads is, or when a declaration reaches into the directory
// and names what a walk keeps; below the repository root, only a "git:"
// pattern without a literal prefix reaches.
//
// A test that repotest.Require or repotest.RequireFramework marks runs only
// under @putnami/cli-repository or @putnami/cli-repository-framework, and so
// does a helper whose every caller in its package is marked: their reads are
// checked against the declarations of the project that runs them.
func TestEveryFileAGoTestReadsIsATestInput(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	inputs, err := goTestTaskInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := newGoReadGuard(root, inputs)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, project := range guard.projects {
		if !project.checked {
			continue
		}
		found, reads, err := guard.undeclaredReads(project)
		if err != nil {
			t.Fatalf("%s: %v", project.dir, err)
		}
		checked += reads
		for _, finding := range found {
			t.Errorf("%s, which the test task does not key: declare it in options.test.filePatterns of %s/putnami.json", finding.text, finding.declarer)
		}
	}
	if checked == 0 {
		t.Fatal("no Go test reads a file of the repository by a spelled path, so this guard proved nothing")
	}
}

// TestTheGoTestReadGuardFindsAnUndeclaredRead proves the guard on a synthetic
// repository: each read form it resolves is reported while nothing keys it,
// and none once the project that runs it declares it.
func TestTheGoTestReadGuardFindsAnUndeclaredRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"putnami.workspace.json":      "{}",
		"lib/go.mod":                  "module example.com/lib\n",
		"lib/names/names.go":          "package names\n\nconst Manifest = \"putnami.extension.json\"\n",
		"lib/repotest/repotest.go":    "package repotest\n\nfunc Require(any) {}\n",
		"p/putnami.json":              `{"name":"p","extensions":["@putnami/go"]}`,
		"p/putnami.extension.json":    "{}",
		"p/go.mod":                    "module example.com/p\n",
		"p/conformance/manifest.json": "{}",
		"p/fixtures/valid/a.json":     "{}",
		"p/fixtures/invalid/b.json":   "{}",
		"p/fixtures/notes.txt":        "",
		"p/fixtures/drafts/z.json":    "{}",
		"p/schemas/s.json":            "{}",
		"p/embedded/e.json":           "{}",
		"p/testdata/t.json":           "{}",
		"p/src/a.go":                  "package src\n",
		"p/src/testdata/b.json":       "{}",
		"p/README.md":                 "",
		"p/conf/env.prod.yaml":        "",
		"shared/corpus/c.json":        "{}",
		"shared/gated.json":           "{}",
		"runner/putnami.json":         `{"name":"runner","extensions":["/go/extension"]}`,
		"runner/go.mod":               "module example.com/runner\n",
		"p/nested/putnami.json":       `{"name":"nested","extensions":["/go/extension"]}`,
		"p/nested/go.mod":             "module example.com/nested\n",
		"p/nested/n.json":             "{}",
		"p/nested/m.json":             "{}",
		"p/nested/n_test.go":          "package nested\n\nimport \"os\"\n\nvar _, _ = os.ReadFile(\"n.json\")\n",
		"p/disabled/putnami.json":     `{"name":"d","extensions":["/go/extension"],"disable":{"jobs":["test"]}}`,
		"p/disabled/go.mod":           "module example.com/d\n",
		"p/disabled/x.json":           "{}",
		"p/disabled/x_test.go":        "package d\n\nimport \"os\"\n\nvar _, _ = os.ReadFile(\"x.json\")\n",
		"p/sub/sub_test.go":           "package sub\n\nimport \"os\"\n\nvar _, _ = os.ReadFile(\"../schemas/s.json\")\n",
		"p/sub/embed.go":              "package sub\n\nimport _ \"embed\"\n\n//go:embed all:assets\nvar assets string\n",
		"p/sub/assets/y.json":         "{}",
		"p/embed.go":                  "package p\n\nimport _ \"embed\"\n\n//go:embed embedded\nvar embedded string\n",
		"p/p_test.go": `package p

import (
	"io/fs"
	"os"
	fp "path/filepath"
	"runtime"
	"strings"

	"example.com/lib/names"
	"example.com/lib/repotest"
)

const manifest = "conformance/manifest.json"

var fixtures = fp.Join("fixtures", "valid")

func reads(name string) {
	os.ReadFile(manifest)
	os.ReadDir(fixtures)
	fp.Glob("fixtures/invalid/*.json")
	dir := "../shared"
	os.ReadFile(fp.Join(dir, "corpus", name))
	os.ReadFile("embedded/e.json")
	os.ReadFile("testdata/t.json")
	os.ReadFile("p_test.go")
	os.ReadFile("README" + ".md")
	os.ReadFile("written-by-the-test.json")
	os.ReadFile(name)
	os.ReadFile(fp.Join(".", names.Manifest))
	os.ReadDir(fp.Join("src", name))
	os.ReadFile("sub/assets/y.json")
	os.ReadFile("nested/n.json")
	os.ReadFile("nested/m.json")
	_, file, _, _ := runtime.Caller(0)
	os.ReadFile(fp.Join(fp.Dir(file), "conf", "env.prod.yaml"))
	os.ReadDir(".")
	fp.WalkDir("fixtures", func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() && d.Name() == "drafts" {
			return fs.SkipDir
		}
		if !strings.HasSuffix(p, ".json") {
			return nil
		}
		return nil
	})
}

func repositoryRoot() string {
	_, _ = os.Getwd()
	_, _ = os.Stat("putnami.workspace.json")
	return ""
}

func rootReads() {
	os.ReadFile(fp.Join(repositoryRoot(), "shared", "corpus", "c.json"))
}

func TestGated(t any) {
	repotest.Require(t)
	readGated()
}

func readGated() {
	os.ReadFile("../shared/gated.json")
}
`,
	})
	inputs := goTestInputs{project: [][]string{{"**/*.go"}, {"**/testdata/**"}, {"go.mod"}, {"putnami.json"}}}
	undeclared := func() []string {
		t.Helper()
		g, err := newGoReadGuard(root, inputs)
		if err != nil {
			t.Fatal(err)
		}
		g.runners = map[string]string{"Require": "runner"}
		var all []string
		for _, project := range g.projects {
			if !project.checked {
				continue
			}
			found, _, err := g.undeclaredReads(project)
			if err != nil {
				t.Fatal(err)
			}
			for _, finding := range found {
				all = append(all, finding.declarer+" | "+finding.text)
			}
		}
		sort.Strings(all)
		return all
	}
	want := []string{
		"p | p: p_test.go:19 reads conformance/manifest.json",
		"p | p: p_test.go:20 reads below fixtures/valid, such as p/fixtures/valid/a.json",
		"p | p: p_test.go:21 reads fixtures/invalid/*.json",
		"p | p: p_test.go:23 reads below ../shared/corpus, such as shared/corpus/c.json",
		"p | p: p_test.go:27 reads README.md",
		"p | p: p_test.go:30 reads putnami.extension.json",
		"p | p: p_test.go:33 reads nested/n.json",
		"p | p: p_test.go:34 reads nested/m.json",
		"p | p: p_test.go:36 reads conf/env.prod.yaml",
		"p | p: p_test.go:38 reads below fixtures, such as p/fixtures/invalid/b.json",
		"p | p: p_test.go:56 reads ../shared/corpus/c.json",
		"p | p: sub/sub_test.go:5 reads schemas/s.json",
		"p/nested | p/nested: n_test.go:5 reads n.json",
		"runner | p: p_test.go:65 reads ../shared/gated.json",
	}
	if got := undeclared(); !slices.Equal(got, want) {
		t.Fatalf("undeclared reads:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}

	writeTree(t, root, map[string]string{
		"p/putnami.json": `{"name":"p","extensions":["@putnami/go"],"options":{"test":{"filePatterns":` +
			`["conformance/**","fixtures/valid/*.json","git:fixtures/invalid/*.json","git:schemas/*.json","README.md",` +
			`"../shared/corpus/**","putnami.extension.json","nested/n.json","**/m.json","conf/env.prod.yaml"]}}}`,
		"runner/putnami.json": `{"name":"runner","extensions":["/go/extension"],"options":{"test":{"filePatterns":["../shared/gated.json"]}}}`,
	})
	// The set names the nested root, so each of its patterns reads below it,
	// as the cache key does; the walk keeps no text file and skips drafts.
	want = []string{"p/nested | p/nested: n_test.go:5 reads n.json"}
	if got := undeclared(); !slices.Equal(got, want) {
		t.Fatalf("after the declarations, undeclared reads: %q, want %q", got, want)
	}
}

// TestTheGoTestReadGuardResolvesWalksLoopsAndHelpers proves the read forms
// that name their files through a walk filter, a loop over a slice, a
// computed segment between spelled ones, the repository root alone, or a
// helper method a marked test calls.
func TestTheGoTestReadGuardResolvesWalksLoopsAndHelpers(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"putnami.workspace.json":   "{}",
		"lib/go.mod":               "module example.com/lib\n",
		"lib/repotest/repotest.go": "package repotest\n\nfunc Require(any) {}\n",
		"runner/putnami.json":      `{"name":"runner","extensions":["/go/extension"]}`,
		"runner/go.mod":            "module example.com/runner\n",
		"a/infra/runtime.json":     "{}",
		"b/infra/runtime.json":     "{}",
		"b/other/runtime.json":     "{}",
		"b/skipped.json":           "{}",
		"b/keep.json":              "{}",
		"c/one.json":               "{}",
		"c/two.json":               "{}",
		"d/x/manifest.json":        "{}",
		"e/data.json":              "{}",
		"f/a.golden.json":          "{}",
		"f/b.json":                 "{}",
		"g/x/sub/z.json":           "{}",
		"h/keep.json":              "{}",
		"h/drop.json":              "{}",
		"h/notes.txt":              "",
		"i/manifest.json":          "{}",
		"j/a.json":                 "{}",
		"k/one.json":               "{}",
		"k/two.json":               "{}",
		"l/a.json":                 "{}",
		"l/b.txt":                  "",
		"m/one.json":               "{}",
		"n/a.json":                 "{}",
		"o/a.json":                 "{}",
		"r/a.json":                 "{}",
		"s/a.json":                 "{}",
		"s/b.txt":                  "",
		"t/a.json":                 "{}",
		"t/b.txt":                  "",
		"u/a.json":                 "{}",
		"u/b.txt":                  "",
		"v/a.json":                 "{}",
		"v/b.txt":                  "",
		"w/one.json":               "{}",
		"w/two.json":               "{}",
		"x/a.json":                 "{}",
		"x/b.txt":                  "",
		"y/a.json":                 "{}",
		"y/b.txt":                  "",
		"aa/a.json":                "{}",
		"aa/b.txt":                 "",
		"z/one.json":               "{}",
		"q/putnami.json":           `{"name":"q","extensions":["/go/extension"]}`,
		"q/go.mod":                 "module example.com/q\n",
		"q/q_test.go": `package q

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"example.com/lib/repotest"
)

var listed = []string{"../c/one.json", "../c/two.json"}

func walks(name string) {
	filepath.WalkDir("../a", func(p string, d fs.DirEntry, err error) error {
		switch d.Name() {
		case "other":
			return filepath.SkipDir
		}
		if !strings.HasSuffix(p, "/"+"infra/runtime.json") {
			return nil
		}
		return nil
	})
	filepath.WalkDir("../b", func(p string, d fs.DirEntry, err error) error {
		if d.Name() == "skipped.json" {
			return nil
		}
		if !strings.HasSuffix(p, ".json") {
			return nil
		}
		return nil
	})
	for _, rel := range listed {
		os.ReadFile(rel)
	}
	os.ReadFile(filepath.Join("../d", name, "manifest.json"))
	os.ReadFile(filepath.Join("..", name))
}

type fixture struct{}

func (fixture) install() {
	os.ReadFile("../e/data.json")
}

func TestMarked(t any) {
	repotest.Require(t)
	fixture{}.install()
}

func more(name string) {
	filepath.WalkDir("../f", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".golden.json") {
			return err
		}
		return nil
	})
	for _, rel := range listed {
		_ = rel
	}
	os.ReadFile(rel)
	os.ReadDir(filepath.Join("../g", name, "sub"))
	filepath.WalkDir("../h", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || filepath.Base(p) == "drop.json" {
			return walkErr
		}
		if !strings.HasSuffix(p, ".json") {
			return nil
		}
		return nil
	})
	for _, rel := range []string{"../c/one.json"} {
		rel := "../h/drop.json"
		os.ReadFile(rel)
	}
}

func shapes(name string) {
	filepath.WalkDir("../i", func(p string, d fs.DirEntry, err error) error {
		if filepath.Base(p) == "manifest.json" {
			os.ReadFile(p)
		}
		if strings.HasSuffix(p, ".json") {
			return nil
		}
		return nil
	})
	filepath.WalkDir("../j", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(name, ".json") {
			return nil
		}
		return nil
	})
	for _, rel := range []string{"../k/one.json"} {
		if name != "" {
			rel := name
			_ = rel
		}
		os.ReadFile(rel)
	}
	for _, rel := range []string{"../k/two.json"} {
		rel := rel
		os.ReadFile(rel)
	}
}

func stops(name string) {
	filepath.WalkDir("../l", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".txt") {
			_ = p
		}
		func() {
			if strings.HasSuffix(p, ".json") {
				os.ReadFile(p)
			}
		}()
		return nil
	})
	for _, rel := range []string{"../m/one.json"} {
		if rel, ok := strings.CutPrefix(rel, "x"); ok {
			_ = rel
		}
		os.ReadFile(rel)
	}
	filepath.WalkDir("../n", func(p string, d fs.DirEntry, err error) error {
		data, err := load(p)
		if strings.HasSuffix(p, ".json") {
			return nil
		}
		_ = data
		return nil
	})
	filepath.WalkDir("../o", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".json") {
			return nil
		} else {
			os.ReadFile(p)
		}
		return nil
	})
	filepath.WalkDir("../r", func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() && d.Name() == "skip" {
			os.ReadFile(p)
			return filepath.SkipDir
		}
		if strings.HasSuffix(p, ".json") {
			return nil
		}
		return nil
	})
}

var other fs.FileInfo

func pins(name string) {
	filepath.WalkDir("../s", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".txt") {
			_ = p
		}
		n := filepath.Base(name)
		if n == "a.json" {
			os.ReadFile(p)
		}
		return nil
	})
	filepath.WalkDir("../t", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".txt") || other.Name() == "zzz.json" {
			_ = p
		}
		return nil
	})
	filepath.WalkDir("../u", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".txt") || filepath.Base(name) == "zzz.json" {
			_ = p
		}
		return nil
	})
	filepath.WalkDir("../v", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".txt") || strings.HasSuffix(name, ".json") {
			_ = p
		}
		return nil
	})
	for _, rel := range []string{"../w/one.json"} {
		switch name {
		case "x":
			rel := name
			_ = rel
		default:
			os.ReadFile(rel)
		}
	}
	for _, rel := range []string{"../w/two.json"} {
		for rel := 0; rel < 1; rel++ {
		}
		os.ReadFile(rel)
	}
}

func lasts(name string, ch chan int) {
	filepath.WalkDir("../x", func(p string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(p, ".txt") || filepath.Ext(name) == ".zzz" {
			_ = p
		}
		return nil
	})
	filepath.WalkDir("../y", func(p string, d fs.DirEntry, err error) error {
		if readable(p) || strings.HasSuffix(p, ".json") {
			return nil
		}
		return nil
	})
	for _, rel := range []string{"../z/one.json"} {
		select {
		case <-ch:
			rel := name
			_ = rel
		default:
			os.ReadFile(rel)
		}
	}
	filepath.WalkDir("../aa", func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel("..", p)
		rel = name
		if strings.HasSuffix(rel, ".txt") {
			_ = p
		}
		return nil
	})
}
`,
	})
	inputs := goTestInputs{project: [][]string{{"**/*.go"}, {"go.mod"}, {"putnami.json"}}}
	undeclared := func() []string {
		t.Helper()
		g, err := newGoReadGuard(root, inputs)
		if err != nil {
			t.Fatal(err)
		}
		g.runners = map[string]string{"Require": "runner"}
		project := g.byDir["q"]
		found, _, err := g.undeclaredReads(project)
		if err != nil {
			t.Fatal(err)
		}
		var all []string
		for _, finding := range found {
			all = append(all, finding.declarer+" | "+finding.text)
		}
		sort.Strings(all)
		return all
	}
	want := []string{
		// The walk keeps the files whose path ends in infra/runtime.json.
		"q | q: q_test.go:15 reads below ../a, such as a/infra/runtime.json",
		// A branch that returns nil for a name drops it; the second branch
		// keeps the other JSON files.
		"q | q: q_test.go:25 reads below ../b, such as b/infra/runtime.json",
		"q | q: q_test.go:35 reads ../c/one.json",
		"q | q: q_test.go:35 reads ../c/two.json",
		"q | q: q_test.go:37 reads ../d/**/manifest.json",
		"runner | q: q_test.go:44 reads ../e/data.json",
		// A branch that returns the walk's error first drops the entry.
		"q | q: q_test.go:53 reads below ../f, such as f/a.golden.json",
		// A directory read with a computed segment lists each directory
		// its tail names; the loop variable holds no value past its loop.
		"q | q: q_test.go:63 reads ../g/**/sub/*",
		// A mixed walk: walkErr drops drop.json, the negated suffix keeps
		// *.json, so keep.json is read and notes.txt is not.
		"q | q: q_test.go:64 reads below ../h, such as h/keep.json",
		// The inner definition shadows the loop variable.
		"q | q: q_test.go:75 reads ../h/drop.json",
		// A keeping branch before a broader drop: the drop does not open the
		// callback, so it drops nothing.
		"q | q: q_test.go:80 reads below ../i, such as i/manifest.json",
		// A suffix of a name that is not the walked entry drops nothing.
		"q | q: q_test.go:89 reads below ../j, such as j/a.json",
		// A shadow in an inner block ends with it; a copy keeps the value.
		"q | q: q_test.go:100 reads ../k/one.json",
		"q | q: q_test.go:104 reads ../k/two.json",
		// A nested function that reads may keep any entry.
		"q | q: q_test.go:109 reads below ../l, such as l/a.json",
		// A shadow in an if init ends with the if.
		"q | q: q_test.go:124 reads ../m/one.json",
		// A definition that calls a helper, an else, or a SkipDir guard that
		// reads ends the opening guards: the later drop drops nothing.
		"q | q: q_test.go:126 reads below ../n, such as n/a.json",
		"q | q: q_test.go:134 reads below ../o, such as o/a.json",
		"q | q: q_test.go:142 reads below ../r, such as r/a.json",
		// A keep that tests a name, a suffix or a local of something other
		// than the walked entry leaves what the walk keeps unknown: it keeps
		// every file, a.json first.
		"q | q: q_test.go:157 reads below ../s, such as s/a.json",
		"q | q: q_test.go:167 reads below ../t, such as t/a.json",
		"q | q: q_test.go:173 reads below ../u, such as u/a.json",
		"q | q: q_test.go:179 reads below ../v, such as v/a.json",
		// A definition in a case clause, or in a for init, ends with it.
		"q | q: q_test.go:191 reads ../w/one.json",
		"q | q: q_test.go:197 reads ../w/two.json",
		// An Ext of something else leaves the keep unknown.
		"q | q: q_test.go:202 reads below ../x, such as x/a.json",
		// A drop guard whose condition may read drops nothing.
		"q | q: q_test.go:208 reads below ../y, such as y/a.json",
		// A definition in a select clause ends with it.
		"q | q: q_test.go:220 reads ../z/one.json",
		// A reassigned filepath.Rel local is not the walked path.
		"q | q: q_test.go:223 reads below ../aa, such as aa/a.json",
	}
	sort.Strings(want)
	if got := undeclared(); !slices.Equal(got, want) {
		t.Fatalf("undeclared reads:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	writeTree(t, root, map[string]string{
		"q/putnami.json": `{"name":"q","extensions":["/go/extension"],"options":{"test":{"filePatterns":` +
			`["../a/**/infra/runtime.json","../b/infra/**","../b/other/**","../b/keep.json","../c/*.json","../d/**/manifest.json",` +
			`"../f/*.golden.json","../g/**","../h/keep.json","../h/drop.json","../i/manifest.json","../j/**","../k/*.json",` +
			`"../l/**","../m/one.json","../n/**","../o/**","../r/**","../s/**","../t/**","../u/**","../v/**","../w/*.json",` +
			`"../x/**","../y/**","../z/one.json","../aa/**"]}}}`,
		"runner/putnami.json": `{"name":"runner","extensions":["/go/extension"],"options":{"test":{"filePatterns":["../e/data.json"]}}}`,
	})
	if got := undeclared(); len(got) > 0 {
		t.Fatalf("after the declarations, undeclared reads: %q", got)
	}
}

// TestTheGoTestReadGuardMatchesPatternsAsTheCacheKeyDoes pins the matching
// rules the guard shares with the cache key.
func TestTheGoTestReadGuardMatchesPatternsAsTheCacheKeyDoes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		patterns []string
		rel      string
		want     bool
	}{
		{[]string{"fixtures/**"}, "fixtures/valid/a.json", true},
		{[]string{"fixtures/**", "!fixtures/skip/**"}, "fixtures/skip/a.json", false},
		{[]string{"git:schemas/*.json"}, "schemas/s.json", true},
		{[]string{"schemas/*.json"}, "schemas/nested/s.json", false},
		{[]string{"../../protocols/x/fixtures/**"}, "../../protocols/x/fixtures/a/b.json", true},
		// Only a git: include reaches outside the project with a wildcard.
		{[]string{"**/*.json"}, "../x/a.json", false},
		{[]string{"git:**/*.json"}, "../../x/a.json", true},
		{[]string{"*"}, "..", false},
		// The collector does not descend into these below a pattern's root.
		{[]string{"fixtures/**"}, "fixtures/out/a.json", false},
		{[]string{"fixtures/**"}, "fixtures/a/dist/b.json", false},
		{[]string{"**/testdata/**"}, "testdata/vendor/a.json", false},
		{[]string{"fixtures/out/**"}, "fixtures/out/a.json", true},
	} {
		if got := patternsSelect(tc.patterns, tc.rel); got != tc.want {
			t.Errorf("patternsSelect(%q, %q) = %v, want %v", tc.patterns, tc.rel, got, tc.want)
		}
	}
	for _, tc := range []struct {
		patterns []string
		dir      string
		repoWide bool
		want     bool
	}{
		{[]string{"fixtures/valid/*.json"}, "fixtures/valid", false, true},
		{[]string{"fixtures/valid/*.json"}, "fixtures", false, true},
		{[]string{"fixtures/other/*.json"}, "fixtures/valid", false, false},
		{[]string{"git:**/putnami.features.json"}, "../..", true, true},
		{[]string{"git:**/putnami.features.json"}, "../..", false, false},
		{[]string{"**/putnami.features.json"}, "../..", true, false},
		{[]string{"../../typescript/x.ts"}, "../..", true, false},
		{[]string{"!fixtures/**"}, "fixtures", false, false},
		// A read below the project root names what it keeps, or reads all.
		{[]string{"fixtures/**"}, ".", false, false},
	} {
		if got := reachesInto(tc.patterns, tc.dir, tc.repoWide); got != tc.want {
			t.Errorf("reachesInto(%q, %q, %v) = %v, want %v", tc.patterns, tc.dir, tc.repoWide, got, tc.want)
		}
	}
	for _, tc := range []struct {
		patterns []string
		filter   []string
		want     bool
	}{
		{[]string{"git:**/putnami.features.json"}, []string{"putnami.features.json"}, true},
		{[]string{"git:**/features/*.json"}, []string{"features"}, true},
		{[]string{"git:../**/*.go"}, []string{"*.go"}, true},
		{[]string{"git:**/features/*.json"}, []string{"putnami.extension.json"}, false},
		{[]string{"!**/*.go"}, []string{"*.go"}, false},
		{nil, nil, true},
	} {
		if got := namesKept(tc.patterns, tc.filter); got != tc.want {
			t.Errorf("namesKept(%q, %q) = %v, want %v", tc.patterns, tc.filter, got, tc.want)
		}
	}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// goTestInputs are the file patterns the Go extension's test task keys, other
// than the embed selector: project patterns are relative to the project,
// workspace patterns to the repository root. Each inner list is one input set.
type goTestInputs struct {
	project   [][]string
	workspace [][]string
}

// goTestTaskInputs reads the file inputs of the Go extension's test-exec task
// from its manifest, so the guard keys what the extension keys.
func goTestTaskInputs(root string) (goTestInputs, error) {
	data, err := os.ReadFile(filepath.Join(root, "go", "extension", "putnami.extension.json"))
	if err != nil {
		return goTestInputs{}, err
	}
	var manifest struct {
		Tasks map[string]struct {
			Inputs map[string]json.RawMessage `json:"inputs"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return goTestInputs{}, fmt.Errorf("parse the Go extension manifest: %w", err)
	}
	task, ok := manifest.Tasks["test-exec"]
	if !ok {
		return goTestInputs{}, errors.New("the Go extension manifest declares no test-exec task")
	}
	var inputs goTestInputs
	for _, raw := range task.Inputs {
		var input struct {
			From  string   `json:"from"`
			Files []string `json:"files"`
		}
		if json.Unmarshal(raw, &input) != nil || len(input.Files) == 0 {
			continue
		}
		var patterns []string
		for _, pattern := range input.Files {
			// The guard resolves the embed selector from the directives.
			if !strings.HasPrefix(pattern, "go-embed:") {
				patterns = append(patterns, pattern)
			}
		}
		switch input.From {
		case "project":
			inputs.project = append(inputs.project, patterns)
		case "workspace":
			inputs.workspace = append(inputs.workspace, patterns)
		}
	}
	if len(inputs.project) == 0 {
		return goTestInputs{}, errors.New("the Go extension's test-exec task declares no project file input")
	}
	return inputs, nil
}

// goExtensionReferences are the ways a project names the Go extension.
var goExtensionReferences = []string{"/go/extension", "@putnami/go"}

// goProject is a project of the repository, with what the guard needs of it.
type goProject struct {
	// dir is the project directory, relative to the repository root.
	dir string
	// checked says the project has the Go extension, a go.mod and a test job.
	checked bool
	// patterns are its options.test.filePatterns.
	patterns []string
}

// goReadGuard resolves the reads of every Go project of a repository.
type goReadGuard struct {
	root     string
	inputs   goTestInputs
	projects []goProject
	// byDir finds a project by its directory.
	byDir map[string]goProject
	// runners maps a repotest marker to the directory of the project that
	// runs the tests it marks.
	runners map[string]string
	// modules maps a module path to its directory, relative to the root.
	modules map[string]string
	// constants caches the exported string constants of a package directory.
	constants map[string]map[string]string
}

func newGoReadGuard(root string, inputs goTestInputs) (*goReadGuard, error) {
	guard := &goReadGuard{
		root:      root,
		inputs:    inputs,
		byDir:     map[string]goProject{},
		modules:   map[string]string{},
		constants: map[string]map[string]string{},
		runners: map[string]string{
			"Require":          "tooling/cli-repository",
			"RequireFramework": "tooling/cli-repository-framework",
		},
	}
	err := filepath.WalkDir(root, func(full string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if full != root && skippedGoTestDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		dir, err := filepath.Rel(root, filepath.Dir(full))
		if err != nil {
			return err
		}
		dir = filepath.ToSlash(dir)
		switch entry.Name() {
		case "go.mod":
			if module := modulePath(full); module != "" {
				guard.modules[module] = dir
			}
		case "putnami.json":
			if project, ok := readGoProject(full, dir); ok {
				guard.projects = append(guard.projects, project)
				guard.byDir[dir] = project
			}
		}
		return nil
	})
	return guard, err
}

// modulePath returns the path a go.mod declares, or "".
func modulePath(goMod string) string {
	file, err := os.Open(goMod)
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if module, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "module "); ok {
			return strings.Trim(strings.TrimSpace(module), `"`)
		}
	}
	return ""
}

// readGoProject reads one putnami.json; a file without a name is no project.
func readGoProject(manifestPath, dir string) (goProject, bool) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return goProject{}, false
	}
	var manifest struct {
		Name       string   `json:"name"`
		Extensions []string `json:"extensions"`
		Disable    struct {
			Jobs []string `json:"jobs"`
		} `json:"disable"`
		Options struct {
			Test struct {
				FilePatterns []string `json:"filePatterns"`
			} `json:"test"`
		} `json:"options"`
	}
	if json.Unmarshal(data, &manifest) != nil || manifest.Name == "" {
		return goProject{}, false
	}
	_, statErr := os.Stat(filepath.Join(filepath.Dir(manifestPath), "go.mod"))
	goExtension := slices.ContainsFunc(manifest.Extensions, func(extension string) bool {
		return slices.Contains(goExtensionReferences, extension)
	})
	return goProject{
		dir:      dir,
		checked:  statErr == nil && goExtension && !slices.Contains(manifest.Disable.Jobs, "test"),
		patterns: manifest.Options.Test.FilePatterns,
	}, true
}

// skippedGoTestDir reports a directory or file name the Go tool never reads
// as a source, or a tree the cache never collects.
func skippedGoTestDir(name string) bool {
	switch name {
	case "testdata", "vendor", "node_modules", "out", "dist":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// collectorSkips are the directories the cache's file collector does not
// descend into below a pattern's literal root.
var collectorSkips = []string{".git", ".putnami", "node_modules", "out", "dist", "vendor"}

// projectScope is one project with what bounds its keys.
type projectScope struct {
	goProject
	// nested are the roots of the projects below it, relative to the
	// repository root.
	nested []string
	// embedded are the project-relative paths of every file its sources
	// embed: go-embed:test keys them for the whole project.
	embedded map[string]bool
}

func (g *goReadGuard) scope(project goProject) projectScope {
	scope := projectScope{goProject: project, embedded: map[string]bool{}}
	for _, other := range g.projects {
		if other.dir != project.dir && (project.dir == "." || strings.HasPrefix(other.dir, project.dir+"/")) {
			scope.nested = append(scope.nested, other.dir)
		}
	}
	return scope
}

// inside reports whether a root-relative path lies in the project directory.
func (s projectScope) inside(fromRoot string) bool {
	return s.dir == "." || fromRoot == s.dir || strings.HasPrefix(fromRoot, s.dir+"/")
}

// nestedRoot returns the project-relative root of the nested project that
// holds a root-relative path, or "".
func (s projectScope) nestedRoot(fromRoot string) string {
	for _, dir := range s.nested {
		if fromRoot == dir || strings.HasPrefix(fromRoot, dir+"/") {
			if s.dir == "." {
				return dir
			}
			return strings.TrimPrefix(dir, s.dir+"/")
		}
	}
	return ""
}

// finding is one read nothing keys, and the project whose declaration would.
type finding struct {
	declarer string
	text     string
}

// undeclaredReads returns the reads of the project's Go sources that the test
// task running them does not key, and how many reads of repository files it
// checked.
func (g *goReadGuard) undeclaredReads(project goProject) ([]finding, int, error) {
	scope := g.scope(project)
	projectFull := filepath.Join(g.root, filepath.FromSlash(project.dir))
	type packageReads struct {
		dir   string
		reads []goRead
	}
	var packages []packageReads
	err := filepath.WalkDir(projectFull, func(full string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			return nil
		}
		fromRoot, err := g.rel(full)
		if err != nil {
			return err
		}
		if full != projectFull && (skippedGoTestDir(entry.Name()) || scope.nestedRoot(fromRoot) != "") {
			return filepath.SkipDir
		}
		pkg, err := g.parsePackage(full)
		if err != nil || pkg == nil {
			return err
		}
		for _, pattern := range pkg.embeds {
			if err := g.addEmbedded(scope, full, pattern); err != nil {
				return err
			}
		}
		packages = append(packages, packageReads{dir: full, reads: pkg.reads})
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	var findings []finding
	checked := 0
	for _, pkg := range packages {
		for _, read := range pkg.reads {
			target := filepath.Join(pkg.dir, filepath.FromSlash(read.path))
			fromRoot, err := g.rel(target)
			if err != nil || fromRoot == ".." || strings.HasPrefix(fromRoot, "../") {
				continue
			}
			existing := target
			if read.below || strings.ContainsAny(read.path, globMetacharacters) {
				existing = filepath.Join(pkg.dir, filepath.FromSlash(literalDir(read.path)))
			}
			if _, err := os.Stat(existing); err != nil {
				continue
			}
			checked++
			keyer := scope
			if read.gate != "" {
				runner, ok := g.byDir[g.runners[read.gate]]
				if !ok {
					return nil, 0, fmt.Errorf("no project runs the tests repotest.%s marks", read.gate)
				}
				keyer = g.scope(runner)
			}
			unkeyed, err := g.keys(keyer, fromRoot, read)
			if err != nil {
				return nil, 0, err
			}
			if unkeyed == "" {
				continue
			}
			source, err := filepath.Rel(projectFull, filepath.Join(pkg.dir, read.file))
			if err != nil {
				return nil, 0, err
			}
			spelled, err := filepath.Rel(projectFull, target)
			if err != nil {
				return nil, 0, err
			}
			spelled = filepath.ToSlash(spelled)
			if read.below {
				spelled = "below " + spelled
				if unkeyed != fromRoot {
					spelled += ", such as " + unkeyed
				}
			}
			findings = append(findings, finding{
				declarer: keyer.dir,
				text:     fmt.Sprintf("%s: %s:%d reads %s", project.dir, filepath.ToSlash(source), read.line, spelled),
			})
		}
	}
	sort.Slice(findings, func(i, j int) bool { return findings[i].text < findings[j].text })
	return findings, checked, nil
}

// rel returns the root-relative slash path of a path under the root.
func (g *goReadGuard) rel(full string) (string, error) {
	rel, err := filepath.Rel(g.root, full)
	return filepath.ToSlash(rel), err
}

// fromProject returns a root-relative path relative to a project.
func fromProject(scope projectScope, fromRoot string) string {
	rel, err := filepath.Rel(filepath.FromSlash(scope.dir), filepath.FromSlash(fromRoot))
	if err != nil {
		return fromRoot
	}
	return filepath.ToSlash(rel)
}

// addEmbedded adds to the scope every file one //go:embed pattern of the
// package in dir selects: the files it matches and those below a directory
// it matches, without hidden or underscored names unless it says all:.
func (g *goReadGuard) addEmbedded(scope projectScope, dir, pattern string) error {
	all := strings.HasPrefix(pattern, "all:")
	matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(pattern, "all:"))))
	if err != nil {
		return nil
	}
	projectFull := filepath.Join(g.root, filepath.FromSlash(scope.dir))
	for _, match := range matches {
		err := filepath.WalkDir(match, func(full string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if full != match && !all && (strings.HasPrefix(entry.Name(), ".") || strings.HasPrefix(entry.Name(), "_")) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.IsDir() {
				rel, err := filepath.Rel(projectFull, full)
				if err != nil {
					return err
				}
				scope.embedded[filepath.ToSlash(rel)] = true
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// keys returns a root-relative file a read names that the test task of a
// project does not key, or "" when it keys what the read names:
// the file; every file a glob matches; for a listing or a read below a
// directory, every file there or a declaration reaching into it; for a walk,
// every file it keeps.
func (g *goReadGuard) keys(scope projectScope, fromRoot string, read goRead) (string, error) {
	rel := fromProject(scope, fromRoot)
	glob := strings.ContainsAny(rel, globMetacharacters)
	if !read.below && !glob {
		if g.keysFile(scope, fromRoot, rel) {
			return "", nil
		}
		return fromRoot, nil
	}
	dirFromRoot := literalDir(fromRoot)
	if read.below && reachesInto(scope.patterns, literalDir(rel), dirFromRoot == ".") && namesKept(scope.patterns, read.filter) {
		return "", nil
	}
	unkeyed := ""
	full := filepath.Join(g.root, filepath.FromSlash(dirFromRoot))
	err := filepath.WalkDir(full, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch {
			case file == full:
				return nil
			case read.shallow, strings.HasPrefix(entry.Name(), "."), slices.Contains(collectorSkips, entry.Name()), slices.Contains(read.skips, entry.Name()):
				return filepath.SkipDir
			}
			return nil
		}
		fileFromRoot, err := g.rel(file)
		if err != nil {
			return err
		}
		fileFromProject := fromProject(scope, fileFromRoot)
		if glob && !globSelects(rel, fileFromProject, true) {
			// A glob reads the files its pattern matches.
			return nil
		}
		fromWalk, err := filepath.Rel(full, file)
		if err != nil {
			return err
		}
		if !read.keeps(filepath.ToSlash(fromWalk)) {
			return nil
		}
		if !g.keysFile(scope, fileFromRoot, fileFromProject) {
			unkeyed = fileFromRoot
			return filepath.SkipAll
		}
		return nil
	})
	return unkeyed, err
}

// keysFile reports whether the test task of a project keys one file. Each
// input set stops at the root of a project nested in the project unless one
// of its includes names that root, as the cache key does.
func (g *goReadGuard) keysFile(scope projectScope, fromRoot, rel string) bool {
	nested := scope.nestedRoot(fromRoot)
	if scope.inside(fromRoot) {
		if nested == "" && scope.embedded[rel] {
			return true
		}
		for _, set := range g.inputs.project {
			if (nested == "" || namesRoot(set, nested)) && patternsSelect(set, rel) {
				return true
			}
		}
	}
	for _, set := range g.inputs.workspace {
		if patternsSelect(set, fromRoot) {
			return true
		}
	}
	if nested != "" && !namesRoot(scope.patterns, nested) {
		return false
	}
	return patternsSelect(scope.patterns, rel)
}

// namesRoot reports whether an include of patterns names a path at or below
// root by its literal leading segments.
func namesRoot(patterns []string, root string) bool {
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		literal := literalDir(path.Clean(strings.TrimPrefix(pattern, "git:")))
		if literal == root || strings.HasPrefix(literal, root+"/") {
			return true
		}
	}
	return false
}

// reachesInto reports whether an include pattern names a path below a
// directory other than the project root: its literal leading segments lie at
// or below it. repoWide says the directory is the repository root, which a
// "git:" pattern without a literal prefix reaches.
func reachesInto(patterns []string, dir string, repoWide bool) bool {
	if dir == "." {
		return false
	}
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		trimmed, git := strings.CutPrefix(pattern, "git:")
		literal := literalDir(path.Clean(trimmed))
		if repoWide {
			// Below the repository root, only a pattern that reaches the
			// whole repository says what a read there picks.
			if git && literal == "." {
				return true
			}
			continue
		}
		if literal == dir || strings.HasPrefix(literal, dir+"/") {
			return true
		}
	}
	return false
}

// namesKept reports whether an include names what a walk keeps: a segment
// equal to a name it keeps, or a last segment ending in a suffix it keeps. A
// read that keeps every name needs no such include.
func namesKept(patterns, filter []string) bool {
	if len(filter) == 0 {
		return true
	}
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		segments := strings.Split(path.Clean(strings.TrimPrefix(pattern, "git:")), "/")
		for _, name := range filter {
			if suffix, ok := strings.CutPrefix(name, "*"); ok {
				if strings.HasSuffix(segments[len(segments)-1], suffix) ||
					(strings.Contains(suffix, "/") && strings.HasSuffix("/"+strings.Join(segments, "/"), suffix)) {
					return true
				}
			} else if slices.Contains(segments, name) {
				return true
			}
		}
	}
	return false
}

// globMetacharacters are the bytes filepath.Glob reads as a pattern.
const globMetacharacters = `*?[\`

// literalDir returns the leading segments of a path that hold no glob
// metacharacter, without the last one when that one holds one: the directory
// a glob lists.
func literalDir(spelled string) string {
	segments := strings.Split(spelled, "/")
	for i, segment := range segments {
		if strings.ContainsAny(segment, globMetacharacters) {
			if i == 0 {
				return "."
			}
			return strings.Join(segments[:i], "/")
		}
	}
	return spelled
}

// patternsSelect matches a project- or root-relative path against file
// patterns: a leading "!" excludes, "**" matches any number of segments. A
// wildcard of an include matches a ".." segment only under "git:", which
// selects across the repository, and an include does not descend into a
// directory the collector skips below its literal root; an exclusion matches
// any path.
func patternsSelect(patterns []string, rel string) bool {
	selected := false
	for _, pattern := range patterns {
		if excluded, ok := strings.CutPrefix(pattern, "!"); ok {
			if globSelects(strings.TrimPrefix(excluded, "git:"), rel, true) {
				return false
			}
			continue
		}
		if !selected {
			trimmed, git := strings.CutPrefix(pattern, "git:")
			selected = globSelects(trimmed, rel, git) && !collectorSkipsBelow(trimmed, rel)
		}
	}
	return selected
}

// collectorSkipsBelow reports whether a directory of rel below the pattern's
// literal root is one the collector does not descend into.
func collectorSkipsBelow(pattern, rel string) bool {
	literal := literalDir(path.Clean(pattern))
	depth := 0
	if literal != "." {
		depth = len(strings.Split(literal, "/"))
	}
	segments := strings.Split(path.Clean(rel), "/")
	for i := depth; i < len(segments)-1; i++ {
		if slices.Contains(collectorSkips, segments[i]) {
			return true
		}
	}
	return false
}

// globSelects matches one pattern, segment by segment; parents says a
// wildcard matches a ".." segment.
func globSelects(pattern, rel string, parents bool) bool {
	return matchSegments(strings.Split(path.Clean(pattern), "/"), strings.Split(path.Clean(rel), "/"), parents)
}

func matchSegments(pattern, rel []string, parents bool) bool {
	if len(pattern) == 0 {
		return len(rel) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(rel); i++ {
			if matchSegments(pattern[1:], rel[i:], parents) {
				return true
			}
			if i < len(rel) && rel[i] == ".." && !parents {
				return false
			}
		}
		return false
	}
	if len(rel) == 0 {
		return false
	}
	if rel[0] == ".." && pattern[0] != ".." && !parents {
		return false
	}
	if ok, _ := path.Match(pattern[0], rel[0]); !ok {
		return false
	}
	return matchSegments(pattern[1:], rel[1:], parents)
}

// goRead is one file read a Go source spells.
type goRead struct {
	file string
	line int
	// path is the package-relative slash path the read names.
	path string
	// below says the read lists or opens what lies under path.
	below bool
	// shallow says the read lists only the directory's own entries.
	shallow bool
	// filter holds the names a walk keeps: an exact name matches a file
	// or a directory on its path, "*.ext" a file's suffix. Empty keeps all.
	filter []string
	// drops holds the names the guards opening a walk callback drop before
	// anything else runs, matched on the file name: such a file is not read
	// whatever filter keeps.
	drops []string
	// skips are the directory names a walk skips.
	skips []string
	// gate is the repotest marker of the test that makes the read, or "".
	gate string
}

// keeps reports whether a walk keeps the file at rel, relative to its root:
// a name it compares is the file's or a directory's on the way.
func (r goRead) keeps(rel string) bool {
	if matchesNames(r.drops, rel, true) {
		return false
	}
	return len(r.filter) == 0 || matchesNames(r.filter, rel, false)
}

// matchesNames reports whether a walk-relative path matches a name list: an
// exact name is the file's, or with fileOnly false a directory's on its path;
// "*suffix" ends the file's name, or the path when the suffix holds a
// separator. Returning nil for a directory does not skip its files, so a
// dropped name is matched on the file only.
func matchesNames(names []string, rel string, fileOnly bool) bool {
	segments := strings.Split(rel, "/")
	base := segments[len(segments)-1]
	for _, name := range names {
		if suffix, ok := strings.CutPrefix(name, "*"); ok {
			// A suffix that holds a separator is matched on the path.
			if strings.HasSuffix(base, suffix) || (strings.Contains(suffix, "/") && strings.HasSuffix("/"+rel, suffix)) {
				return true
			}
		} else if base == name || (!fileOnly && slices.Contains(segments, name)) {
			return true
		}
	}
	return false
}

// goPackage is what the guard reads of the Go sources of one directory.
type goPackage struct {
	reads  []goRead
	embeds []string
}

// readKind says what a call reads of the path its first argument names.
type readKind int

const (
	// readsPath reads the file the path names, or the files a glob matches.
	readsPath readKind = iota
	// readsEntries lists the entries of the directory the path names.
	readsEntries
	// readsTree reads anything below the directory the path names.
	readsTree
)

// fileReads are the functions whose first argument names a file or a
// directory the call reads, by import path.
var fileReads = map[string]map[string]readKind{
	"os": {
		"ReadFile": readsPath, "Open": readsPath, "OpenFile": readsPath, "Stat": readsPath, "Lstat": readsPath,
		"ReadDir": readsEntries, "DirFS": readsTree,
	},
	"path/filepath": {"Glob": readsPath, "WalkDir": readsTree, "Walk": readsTree},
}

// rootMarkers are the files a helper that finds the repository root looks
// for.
var rootMarkers = []string{"putnami.workspace.json", "go.work"}

// sourceFile stands for the path runtime.Caller returns: the source file,
// whose directory is the package directory.
const sourceFile = "\x00source"

// goFile is one parsed source with the imports it names.
type goFile struct {
	name    string
	ast     *ast.File
	imports map[string]string
}

// parseDir parses the Go sources of one directory, tests included unless
// sourcesOnly.
func parseDir(fset *token.FileSet, dir string, sourcesOnly bool) ([]goFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []goFile
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || skippedGoTestDir(name) || (sourcesOnly && strings.HasSuffix(name, "_test.go")) {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ParseComments)
		if err != nil {
			// A source the Go tool cannot parse fails its own test task.
			continue
		}
		files = append(files, goFile{name: name, ast: file, imports: importPaths(file)})
	}
	return files, nil
}

// importPaths maps the name a file may refer to an import by to its path:
// the explicit name, or the last element of the path.
func importPaths(file *ast.File) map[string]string {
	names := map[string]string{}
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(importPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		names[name] = importPath
	}
	return names
}

// spellContext is what an expression is evaluated against.
type spellContext struct {
	scope   map[string]string
	locals  map[string]string
	imports map[string]string
	// rootHelpers are the functions of the package that return the
	// repository root, and root is that root relative to the package.
	rootHelpers map[string]bool
	root        string
	// slices are the package-level string slices the package spells, and
	// ranges the loop variables that range over one, by name.
	slices map[string][]string
	ranges map[string][]string
}

// packageConstants resolves the package-level string constants and
// variables the files of one package spell. Constants may name each other in
// any order, so it resolves until nothing changes.
func (g *goReadGuard) packageConstants(files []goFile) map[string]string {
	values := map[string]string{}
	for changed := true; changed; {
		changed = false
		for _, file := range files {
			ctx := spellContext{scope: values, imports: file.imports}
			for _, decl := range file.ast.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
					continue
				}
				for _, spec := range gen.Specs {
					value, ok := spec.(*ast.ValueSpec)
					if !ok || len(value.Names) != len(value.Values) {
						continue
					}
					for i, name := range value.Names {
						if _, known := values[name.Name]; known {
							continue
						}
						if resolved, ok := g.spelledPath(value.Values[i], ctx); ok && !resolved.below {
							values[name.Name] = resolved.path
							changed = true
						}
					}
				}
			}
		}
	}
	return values
}

// importedConstants returns the exported string constants of the package an
// import path names, when a module of this repository holds it.
func (g *goReadGuard) importedConstants(importPath string) map[string]string {
	module, dir := "", ""
	for candidate, candidateDir := range g.modules {
		if (importPath == candidate || strings.HasPrefix(importPath, candidate+"/")) && len(candidate) > len(module) {
			module, dir = candidate, candidateDir
		}
	}
	if module == "" {
		return nil
	}
	full := filepath.Join(g.root, filepath.FromSlash(dir), filepath.FromSlash(strings.TrimPrefix(strings.TrimPrefix(importPath, module), "/")))
	if values, ok := g.constants[full]; ok {
		return values
	}
	g.constants[full] = nil
	files, err := parseDir(token.NewFileSet(), full, true)
	if err != nil {
		return nil
	}
	values := g.packageConstants(files)
	g.constants[full] = values
	return values
}

// rootHelpers returns the functions of the files that find the repository
// root: a function whose body names a root marker and starts from the working
// directory or the source file.
func rootHelpers(files []goFile) map[string]bool {
	helpers := map[string]bool{}
	for _, file := range files {
		for _, decl := range file.ast.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil {
				continue
			}
			marker, origin := false, false
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				switch n := node.(type) {
				case *ast.BasicLit:
					if value, err := strconv.Unquote(n.Value); err == nil && slices.Contains(rootMarkers, value) {
						marker = true
					}
				case *ast.SelectorExpr:
					if pkg, ok := n.X.(*ast.Ident); ok {
						switch file.imports[pkg.Name] + "." + n.Sel.Name {
						case "os.Getwd", "runtime.Caller":
							origin = true
						}
					}
				}
				return true
			})
			if marker && origin {
				helpers[fn.Name.Name] = true
			}
		}
	}
	return helpers
}

// gatesOf returns the repotest marker that gates each function of a package:
// the one its body calls, or the one every caller in the package has.
func (g *goReadGuard) gatesOf(files []goFile) map[string]string {
	gates := map[string]string{}
	callers := map[string][]string{}
	for _, file := range files {
		for _, decl := range file.ast.Decls {
			caller := ""
			if fn, ok := decl.(*ast.FuncDecl); ok {
				caller = funcKey(fn)
			}
			ast.Inspect(decl, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					callers[fun.Name] = append(callers[fun.Name], caller)
				case *ast.SelectorExpr:
					pkg, isIdent := fun.X.(*ast.Ident)
					if _, imported := file.imports[identName(pkg)]; isIdent && imported {
						if path.Base(file.imports[pkg.Name]) == "repotest" && caller != "" {
							if _, runs := g.runners[fun.Sel.Name]; runs {
								gates[caller] = fun.Sel.Name
							}
						}
						return true
					}
					// A method call: methods are told apart by name only.
					callers["."+fun.Sel.Name] = append(callers["."+fun.Sel.Name], caller)
				}
				return true
			})
		}
	}
	for changed := true; changed; {
		changed = false
		for callee, from := range callers {
			if _, gated := gates[callee]; gated || slices.Contains(from, callee) {
				continue
			}
			gate := gates[from[0]]
			for _, caller := range from[1:] {
				if gates[caller] != gate {
					gate = ""
				}
			}
			if gate != "" {
				gates[callee] = gate
				changed = true
			}
		}
	}
	return gates
}

// stmtNodes returns statements as nodes.
func stmtNodes(stmts []ast.Stmt) []ast.Node {
	nodes := make([]ast.Node, 0, len(stmts))
	for _, stmt := range stmts {
		nodes = append(nodes, stmt)
	}
	return nodes
}

// funcKey names a function for gatesOf: its name, or "." and its name for a
// method.
func funcKey(fn *ast.FuncDecl) string {
	if fn.Recv != nil {
		return "." + fn.Name.Name
	}
	return fn.Name.Name
}

// identName is the name of an identifier, or "" for nil.
func identName(ident *ast.Ident) string {
	if ident == nil {
		return ""
	}
	return ident.Name
}

// parsePackage parses the Go sources of one directory, tests included, and
// returns the reads they spell and their //go:embed patterns.
func (g *goReadGuard) parsePackage(dir string) (*goPackage, error) {
	fset := token.NewFileSet()
	files, err := parseDir(fset, dir, false)
	if err != nil || len(files) == 0 {
		return nil, err
	}
	root, err := filepath.Rel(dir, g.root)
	if err != nil {
		return nil, err
	}
	pkg := &goPackage{}
	// A test package and its package under test share the directory.
	byPackage := map[string][]goFile{}
	for _, file := range files {
		byPackage[file.ast.Name.Name] = append(byPackage[file.ast.Name.Name], file)
		for _, group := range file.ast.Comments {
			for _, comment := range group.List {
				if directive, ok := strings.CutPrefix(comment.Text, "//go:embed "); ok {
					pkg.embeds = append(pkg.embeds, embedPatterns(directive)...)
				}
			}
		}
	}
	constants := map[string]map[string]string{}
	helpers := map[string]map[string]bool{}
	gates := map[string]map[string]string{}
	stringSlices := map[string]map[string][]string{}
	for name, members := range byPackage {
		constants[name] = g.packageConstants(members)
		stringSlices[name] = g.packageSlices(members, constants[name])
		helpers[name] = rootHelpers(members)
		gates[name] = g.gatesOf(members)
	}
	for _, file := range files {
		name := file.ast.Name.Name
		for _, decl := range file.ast.Decls {
			gate := ""
			if fn, ok := decl.(*ast.FuncDecl); ok {
				gate = gates[name][funcKey(fn)]
			}
			ctx := spellContext{
				scope:       constants[name],
				locals:      map[string]string{},
				imports:     file.imports,
				rootHelpers: helpers[name],
				root:        filepath.ToSlash(root),
				slices:      stringSlices[name],
				ranges:      map[string][]string{},
			}
			// scoped visits a node with the loop bindings of its scope:
			// what it binds or shadows is restored when it ends.
			var visit func(node ast.Node) bool
			scoped := func(node ast.Node, shadowed []string, bind string, values []string) {
				saved := maps.Clone(ctx.ranges)
				for _, name := range shadowed {
					delete(ctx.ranges, name)
				}
				if bind != "" && len(values) > 0 {
					ctx.ranges[bind] = values
				}
				ast.Inspect(node, visit)
				clear(ctx.ranges)
				maps.Copy(ctx.ranges, saved)
			}
			// within visits nodes in one scope: the loop bindings they
			// shadow are restored when it ends.
			within := func(nodes ...ast.Node) {
				saved := maps.Clone(ctx.ranges)
				for _, node := range nodes {
					if node != nil {
						ast.Inspect(node, visit)
					}
				}
				clear(ctx.ranges)
				maps.Copy(ctx.ranges, saved)
			}
			visit = func(node ast.Node) bool {
				switch n := node.(type) {
				case *ast.AssignStmt:
					g.defineLocals(n, ctx)
				case *ast.BlockStmt:
					// A definition in a block shadows a loop variable for
					// the rest of that block only.
					within(stmtNodes(n.List)...)
					return false
				case *ast.IfStmt:
					// So does a definition in a statement's init, or in a
					// case clause.
					within(n.Init, n.Cond, n.Body, n.Else)
					return false
				case *ast.SwitchStmt:
					within(n.Init, n.Tag, n.Body)
					return false
				case *ast.TypeSwitchStmt:
					within(n.Init, n.Assign, n.Body)
					return false
				case *ast.ForStmt:
					within(n.Init, n.Cond, n.Post, n.Body)
					return false
				case *ast.CommClause:
					within(append([]ast.Node{n.Comm}, stmtNodes(n.Body)...)...)
					return false
				case *ast.CaseClause:
					nodes := make([]ast.Node, 0, len(n.List)+len(n.Body))
					for _, expr := range n.List {
						nodes = append(nodes, expr)
					}
					within(append(nodes, stmtNodes(n.Body)...)...)
					return false
				case *ast.FuncLit:
					var params []string
					for _, field := range n.Type.Params.List {
						for _, name := range field.Names {
							params = append(params, name.Name)
						}
					}
					scoped(n.Body, params, "", nil)
					return false
				case *ast.RangeStmt:
					// The loop's variables shadow an outer one's, and hold
					// the values of a []string literal in the body only.
					var bound []string
					for _, expr := range []ast.Expr{n.Key, n.Value} {
						if ident, ok := expr.(*ast.Ident); ok {
							bound = append(bound, ident.Name)
						}
					}
					ast.Inspect(n.X, visit)
					value, _ := n.Value.(*ast.Ident)
					var values []string
					switch over := n.X.(type) {
					case *ast.Ident:
						values = ctx.slices[over.Name]
					case *ast.CompositeLit:
						values = g.stringElements(over, ctx)
					}
					scoped(n.Body, bound, identName(value), values)
					return false
				case *ast.CallExpr:
					for _, read := range g.readsOf(n, ctx) {
						read.file = file.name
						read.line = fset.Position(n.Pos()).Line
						read.gate = gate
						pkg.reads = append(pkg.reads, read)
					}
				}
				return true
			}
			ast.Inspect(decl, visit)
		}
	}
	return pkg, nil
}

// defineLocals records the locals an assignment defines from a spelled path,
// and the source file runtime.Caller returns. A later assignment is not
// followed.
func (g *goReadGuard) defineLocals(assign *ast.AssignStmt, ctx spellContext) {
	if assign.Tok != token.DEFINE {
		return
	}
	for i, lhs := range assign.Lhs {
		// A definition shadows a loop variable of the same name, unless it
		// copies it (rel := rel).
		ident, ok := lhs.(*ast.Ident)
		if !ok {
			continue
		}
		if len(assign.Lhs) == len(assign.Rhs) {
			if rhs, ok := assign.Rhs[i].(*ast.Ident); ok && rhs.Name == ident.Name {
				continue
			}
		}
		delete(ctx.ranges, ident.Name)
	}
	if len(assign.Rhs) == 1 && len(assign.Lhs) >= 2 {
		if call, ok := assign.Rhs[0].(*ast.CallExpr); ok && isCall(call, ctx.imports, "runtime", "Caller") {
			if ident, ok := assign.Lhs[1].(*ast.Ident); ok && ident.Name != "_" {
				ctx.locals[ident.Name] = sourceFile
			}
		}
		return
	}
	if len(assign.Lhs) != len(assign.Rhs) {
		return
	}
	for i, lhs := range assign.Lhs {
		ident, ok := lhs.(*ast.Ident)
		if !ok {
			continue
		}
		if _, seen := ctx.locals[ident.Name]; seen {
			continue
		}
		if resolved, ok := g.spelledPath(assign.Rhs[i], ctx); ok && !resolved.below {
			ctx.locals[ident.Name] = resolved.path
		}
	}
}

// readsOf returns the reads a call makes of paths its source spells: one per
// value of a loop variable over a package-level slice the path names.
func (g *goReadGuard) readsOf(call *ast.CallExpr, ctx spellContext) []goRead {
	if _, ok := fileReadCall(call, ctx.imports); !ok || len(call.Args) == 0 {
		return nil
	}
	ranged := ""
	ast.Inspect(call.Args[0], func(node ast.Node) bool {
		if ident, ok := node.(*ast.Ident); ok && ctx.ranges[ident.Name] != nil {
			ranged = ident.Name
		}
		return true
	})
	if ranged == "" {
		read, ok := g.readOf(call, ctx)
		if !ok {
			return nil
		}
		return []goRead{read}
	}
	var reads []goRead
	saved, had := ctx.locals[ranged]
	for _, value := range ctx.ranges[ranged] {
		ctx.locals[ranged] = value
		if read, ok := g.readOf(call, ctx); ok {
			reads = append(reads, read)
		}
	}
	if had {
		ctx.locals[ranged] = saved
	} else {
		delete(ctx.locals, ranged)
	}
	return reads
}

// packageSlices resolves the package-level string slices whose every element
// the package spells.
func (g *goReadGuard) packageSlices(files []goFile, constants map[string]string) map[string][]string {
	values := map[string][]string{}
	for _, file := range files {
		ctx := spellContext{scope: constants, imports: file.imports}
		for _, decl := range file.ast.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok || len(value.Names) != len(value.Values) {
					continue
				}
				for i, name := range value.Names {
					if literal, ok := value.Values[i].(*ast.CompositeLit); ok {
						if elements := g.stringElements(literal, ctx); len(elements) > 0 {
							values[name.Name] = elements
						}
					}
				}
			}
		}
	}
	return values
}

// stringElements returns the elements of a []string literal, when the
// package spells every one.
func (g *goReadGuard) stringElements(literal *ast.CompositeLit, ctx spellContext) []string {
	if array, ok := literal.Type.(*ast.ArrayType); !ok || !isIdentNamed(array.Elt, "string") {
		return nil
	}
	var elements []string
	for _, element := range literal.Elts {
		resolved, ok := g.spelledPath(element, ctx)
		if !ok || resolved.below {
			return nil
		}
		elements = append(elements, resolved.path)
	}
	return elements
}

// isIdentNamed reports whether expr is the identifier name.
func isIdentNamed(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}

// readOf returns the read a call makes, when it reads a path its source
// spells. A read below the repository root whose name is computed spells no
// part of the repository: it is not seen.
func (g *goReadGuard) readOf(call *ast.CallExpr, ctx spellContext) (goRead, bool) {
	kind, ok := fileReadCall(call, ctx.imports)
	if !ok || len(call.Args) == 0 {
		return goRead{}, false
	}
	resolved, ok := g.spelledPath(call.Args[0], ctx)
	if !ok || path.IsAbs(resolved.path) || resolved.path == "" || strings.Contains(resolved.path, sourceFile) {
		return goRead{}, false
	}
	// A directory read of a join with a computed segment between spelled
	// ones reads the entries, or the tree, of each directory the glob names.
	globbedDir := kind != readsPath && strings.Contains(resolved.path, "/**/")
	if globbedDir {
		if kind == readsEntries {
			resolved.path += "/*"
		} else {
			resolved.path += "/**"
		}
	}
	if resolved.below && ctx.root != "" && path.Clean(resolved.path) == path.Clean(ctx.root) {
		return goRead{}, false
	}
	read := goRead{
		path:    path.Clean(resolved.path),
		below:   !globbedDir && (kind != readsPath || resolved.below),
		shallow: !globbedDir && kind == readsEntries && !resolved.below,
	}
	if read.shallow && read.path == "." {
		// A test that lists its own package reads the Go sources there,
		// which the task keys.
		return goRead{}, false
	}
	if kind == readsTree && len(call.Args) > 1 {
		if callback, ok := call.Args[1].(*ast.FuncLit); ok {
			read.filter, read.drops, read.skips = g.walkFilter(callback, ctx)
		}
	}
	return read, true
}

// walkFilter returns the names and suffixes a walk callback keeps, those it
// drops, and the directory names it skips, of the walked entry only: its path
// parameter, its entry's Name(), or a Base of the path. A branch that returns
// SkipDir, as an if or a switch case, names skipped directories; a branch that
// first returns nil or the callback's error rejects the entries its condition
// holds, so a name it compares with != or a suffix it negates is one the walk
// keeps; any other branch keeps the names its condition holds. Only the guards
// that open the callback drop: an if with no init, no else and a condition that
// may not read, preceded by nothing that may read. A keep that compares, with
// == in a keeping branch, a Name(), a Base, an Ext or a local defined from one
// that is not the walked entry's, or a positive strings.HasSuffix of something
// else, keeps every entry, and so does a nested function that reads or
// branches. Other conditions on other values (a negation, HasPrefix, Contains,
// a wrapping call) are not read: the walk keeps what the conditions the guard
// reads name. The walked path is the callback's path parameter, or a local its
// own statements define once from filepath.Rel of it.
func (g *goReadGuard) walkFilter(callback *ast.FuncLit, ctx spellContext) (keep, drop, skip []string) {
	pathParam, entryParam := callbackParam(callback, 0), callbackParam(callback, 1)
	// A local defined from filepath.Rel of the walked path is that path,
	// relative to a root.
	// Only a definition among the callback's own statements counts, and a
	// later assignment or definition of the name undoes it.
	relPaths := map[string]bool{}
	for _, stmt := range callback.Body.List {
		assign, ok := stmt.(*ast.AssignStmt)
		if !ok || assign.Tok != token.DEFINE || len(assign.Rhs) != 1 || len(assign.Lhs) == 0 {
			continue
		}
		call, ok := assign.Rhs[0].(*ast.CallExpr)
		if !ok || !isCall(call, ctx.imports, "path/filepath", "Rel") || len(call.Args) != 2 {
			continue
		}
		walked, ok := call.Args[1].(*ast.Ident)
		if ident, isIdent := assign.Lhs[0].(*ast.Ident); isIdent && ok && pathParam != "" && walked.Name == pathParam {
			relPaths[ident.Name] = true
		}
	}
	assigned := map[string]int{}
	ast.Inspect(callback.Body, func(node ast.Node) bool {
		if assign, ok := node.(*ast.AssignStmt); ok {
			for _, lhs := range assign.Lhs {
				if ident, ok := lhs.(*ast.Ident); ok && relPaths[ident.Name] {
					assigned[ident.Name]++
				}
			}
		}
		return true
	})
	for name, count := range assigned {
		if count > 1 {
			delete(relPaths, name)
		}
	}
	isPath := func(expr ast.Expr) bool {
		ident, ok := expr.(*ast.Ident)
		return ok && pathParam != "" && (ident.Name == pathParam || relPaths[ident.Name])
	}
	// entryNameCall reports a call that returns the walked entry's name:
	// Name() of the entry the walk hands the callback, or a Base of its path.
	entryNameCall := func(call *ast.CallExpr) bool {
		if selector, ok := call.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Name" && len(call.Args) == 0 {
			receiver, ok := selector.X.(*ast.Ident)
			return ok && entryParam != "" && receiver.Name == entryParam
		}
		return (isCall(call, ctx.imports, "path/filepath", "Base") || isCall(call, ctx.imports, "path", "Base")) &&
			len(call.Args) == 1 && isPath(call.Args[0])
	}
	// A local defined from the entry's name stands for it in a comparison;
	// one defined from another name says what the walk keeps is not known.
	names, otherNames := map[string]bool{}, map[string]bool{}
	record := func(ident *ast.Ident, value ast.Expr) {
		call, isCall := value.(*ast.CallExpr)
		switch {
		case ident == nil || !isCall:
		case entryNameCall(call):
			names[ident.Name] = true
		case looksLikeName(call, ctx):
			otherNames[ident.Name] = true
		}
	}
	ast.Inspect(callback.Body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE && len(n.Lhs) == len(n.Rhs) {
				for i, lhs := range n.Lhs {
					ident, _ := lhs.(*ast.Ident)
					record(ident, n.Rhs[i])
				}
			}
		case *ast.ValueSpec:
			if len(n.Names) == len(n.Values) {
				for i, name := range n.Names {
					record(name, n.Values[i])
				}
			}
		}
		return true
	})
	isEntryName := func(expr ast.Expr) bool {
		if ident, ok := expr.(*ast.Ident); ok {
			return names[ident.Name]
		}
		call, ok := expr.(*ast.CallExpr)
		return ok && entryNameCall(call)
	}
	// isSubject reports whether an expression is the walked entry: the path
	// the walk hands the callback, an entry's name, or either through
	// filepath.ToSlash.
	var isSubject func(expr ast.Expr) bool
	isSubject = func(expr ast.Expr) bool {
		if isPath(expr) {
			return true
		}
		if isEntryName(expr) {
			return true
		}
		call, ok := expr.(*ast.CallExpr)
		return ok && len(call.Args) == 1 && isCall(call, ctx.imports, "path/filepath", "ToSlash") && isSubject(call.Args[0])
	}
	// unknownKeep says a keeping condition compares a name, a suffix or an
	// extension of something other than the walked entry in a form collect
	// reads: the walk then keeps every entry.
	unknownKeep := false
	// collect adds to into the names a condition holds when it is true
	// (positive) or false (!positive).
	var collect func(expr ast.Expr, positive bool, into *[]string)
	collect = func(expr ast.Expr, positive bool, into *[]string) {
		switch n := expr.(type) {
		case *ast.ParenExpr:
			collect(n.X, positive, into)
		case *ast.UnaryExpr:
			if n.Op == token.NOT {
				collect(n.X, !positive, into)
			}
		case *ast.BinaryExpr:
			switch n.Op {
			case token.LOR, token.LAND:
				collect(n.X, positive, into)
				collect(n.Y, positive, into)
			case token.EQL, token.NEQ:
				if (n.Op == token.EQL) != positive {
					return
				}
				for _, pair := range [][2]ast.Expr{{n.X, n.Y}, {n.Y, n.X}} {
					name, ok := g.spelledPath(pair[1], ctx)
					if !ok || name.below {
						continue
					}
					call, isCallExpr := pair[0].(*ast.CallExpr)
					ident, isIdent := pair[0].(*ast.Ident)
					ext := isCallExpr && (isCall(call, ctx.imports, "path/filepath", "Ext") || isCall(call, ctx.imports, "path", "Ext"))
					switch {
					case isEntryName(pair[0]):
						*into = append(*into, name.path)
					case ext && len(call.Args) == 1 && isSubject(call.Args[0]):
						*into = append(*into, "*"+name.path)
					case ext, isCallExpr && looksLikeName(call, ctx), isIdent && otherNames[ident.Name]:
						// A name of something other than the walked entry:
						// what the walk keeps is not known.
						unknownKeep = true
					}
				}
			}
		case *ast.CallExpr:
			if positive && isCall(n, ctx.imports, "strings", "HasSuffix") && len(n.Args) == 2 {
				if !isSubject(n.Args[0]) {
					unknownKeep = true
				} else if suffix, ok := g.spelledPath(n.Args[1], ctx); ok && !suffix.below {
					*into = append(*into, "*"+suffix.path)
				}
			}
		}
	}
	// dropped adds the names each disjunct of a dropping condition holds of
	// the walked entry: a conjunction drops only what all its terms hold, so
	// it adds none.
	var dropped func(expr ast.Expr, into *[]string)
	dropped = func(expr ast.Expr, into *[]string) {
		switch n := expr.(type) {
		case *ast.ParenExpr:
			dropped(n.X, into)
		case *ast.BinaryExpr:
			switch n.Op {
			case token.LOR:
				dropped(n.X, into)
				dropped(n.Y, into)
			case token.EQL:
				for _, side := range []ast.Expr{n.X, n.Y} {
					if call, ok := side.(*ast.CallExpr); isEntryName(side) || (ok && len(call.Args) == 1 && isSubject(call.Args[0])) {
						collect(n, true, into)
						return
					}
				}
			}
		case *ast.CallExpr:
			if len(n.Args) == 2 && isSubject(n.Args[0]) {
				collect(n, true, into)
			}
		}
	}
	// Only the guards that open the callback drop entries: an if with no
	// init and no else that returns nil or the walk's error, preceded only by
	// such guards, by guards that return SkipDir and make no call that may
	// read, and by assignments that make no such call.
	errParam := errorParam(callback)
	for _, stmt := range callback.Body.List {
		guard, isIf := stmt.(*ast.IfStmt)
		if !isIf {
			if assign, ok := stmt.(*ast.AssignStmt); ok && g.callsOnlyPure(assign, ctx, entryParam) {
				continue
			}
			break
		}
		if guard.Init != nil || guard.Else != nil {
			break
		}
		if returnsSkipDir(guard.Body) {
			if !g.callsOnlyPure(guard, ctx, entryParam) {
				break
			}
			continue
		}
		if !dropsEntry(guard.Body, errParam) || !g.callsOnlyPure(guard.Cond, ctx, entryParam) {
			// A condition that may read ends the opening guards too.
			break
		}
		dropped(guard.Cond, &drop)
	}
	ast.Inspect(callback.Body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncLit:
			// A nested function's returns are not the callback's.
			return false
		case *ast.IfStmt:
			switch {
			case returnsSkipDir(n.Body):
				collect(n.Cond, true, &skip)
			case dropsEntry(n.Body, errParam):
				collect(n.Cond, false, &keep)
			default:
				collect(n.Cond, true, &keep)
			}
		case *ast.SwitchStmt:
			if n.Tag == nil || !isEntryName(n.Tag) {
				return true
			}
			for _, stmt := range n.Body.List {
				clause, ok := stmt.(*ast.CaseClause)
				if !ok || !returnsSkipDir(&ast.BlockStmt{List: clause.Body}) {
					continue
				}
				for _, value := range clause.List {
					if name, ok := g.spelledPath(value, ctx); ok && !name.below {
						skip = append(skip, name.path)
					}
				}
			}
		}
		return true
	})
	// A nested function that reads or branches may keep any entry: the
	// walk then keeps every file but the opening guards' drops.
	nestedKeeps := false
	ast.Inspect(callback.Body, func(node ast.Node) bool {
		lit, ok := node.(*ast.FuncLit)
		if !ok {
			return true
		}
		ast.Inspect(lit.Body, func(inner ast.Node) bool {
			switch n := inner.(type) {
			case *ast.IfStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt:
				nestedKeeps = true
			case *ast.CallExpr:
				if _, reads := fileReadCall(n, ctx.imports); reads {
					nestedKeeps = true
				}
			}
			return !nestedKeeps
		})
		return false
	})
	if nestedKeeps || unknownKeep {
		keep = nil
	}
	return keep, drop, skip
}

// dropsEntry reports whether a block starts by returning nil or the error the
// walk handed the callback: the branch drops the entry.
func dropsEntry(block *ast.BlockStmt, errParam string) bool {
	if len(block.List) == 0 {
		return false
	}
	ret, ok := block.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	ident, ok := ret.Results[0].(*ast.Ident)
	return ok && (ident.Name == "nil" || (errParam != "" && ident.Name == errParam))
}

// looksLikeName reports a call that returns some name: a Name() method or a
// Base.
func looksLikeName(call *ast.CallExpr, ctx spellContext) bool {
	if selector, ok := call.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Name" && len(call.Args) == 0 {
		return true
	}
	return isCall(call, ctx.imports, "path/filepath", "Base") || isCall(call, ctx.imports, "path", "Base")
}

// callbackParam returns the name of a walk callback's parameter at index:
// the walked path (0) and its entry (1).
func callbackParam(callback *ast.FuncLit, index int) string {
	var names []string
	for _, field := range callback.Type.Params.List {
		for _, name := range field.Names {
			names = append(names, name.Name)
		}
	}
	if index >= len(names) {
		return ""
	}
	return names[index]
}

// pureImports are the packages whose functions read no file.
var pureImports = []string{"path/filepath", "path", "strings"}

// callsOnlyPure reports whether every call of a node reads no file: a
// function of a pureImports package other than a walk or a glob, or a method
// of the walked entry.
func (g *goReadGuard) callsOnlyPure(node ast.Node, ctx spellContext, entryParam string) bool {
	pure := true
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if _, reads := fileReadCall(call, ctx.imports); reads {
			pure = false
			return false
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			pure = false
			return false
		}
		receiver, ok := selector.X.(*ast.Ident)
		if !ok || !(slices.Contains(pureImports, ctx.imports[receiver.Name]) || (entryParam != "" && receiver.Name == entryParam)) {
			pure = false
			return false
		}
		return true
	})
	return pure
}

// errorParam returns the name of a walk callback's error parameter, its
// last one.
func errorParam(callback *ast.FuncLit) string {
	params := callback.Type.Params.List
	if len(params) == 0 || len(params[len(params)-1].Names) == 0 {
		return ""
	}
	names := params[len(params)-1].Names
	return names[len(names)-1].Name
}

// returnsSkipDir reports whether a block returns filepath.SkipDir or
// fs.SkipDir.
func returnsSkipDir(block *ast.BlockStmt) bool {
	skips := false
	ast.Inspect(block, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "SkipDir" {
			skips = true
		}
		return true
	})
	return skips
}

// isCall reports whether call calls the function name of the package that
// importPath names.
func isCall(call *ast.CallExpr, imports map[string]string, importPath, name string) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && imports[pkg.Name] == importPath
}

// embedPatterns splits the patterns of one //go:embed directive.
func embedPatterns(directive string) []string {
	var patterns []string
	for rest := strings.TrimSpace(directive); rest != ""; rest = strings.TrimSpace(rest) {
		if rest[0] == '"' || rest[0] == '`' {
			end := strings.IndexByte(rest[1:], rest[0])
			if end < 0 {
				break
			}
			patterns = append(patterns, rest[1:end+1])
			rest = rest[end+2:]
			continue
		}
		field, tail, _ := strings.Cut(rest, " ")
		patterns = append(patterns, field)
		rest = tail
	}
	return patterns
}

// fileReadCall reports whether call reads the file or directory its first
// argument names, and what it reads of it.
func fileReadCall(call *ast.CallExpr, imports map[string]string) (readKind, bool) {
	selector, isSelector := call.Fun.(*ast.SelectorExpr)
	if !isSelector {
		return readsPath, false
	}
	pkg, isIdent := selector.X.(*ast.Ident)
	if !isIdent {
		return readsPath, false
	}
	kind, ok := fileReads[imports[pkg.Name]][selector.Sel.Name]
	return kind, ok
}

// spelled is a path an expression spells; below says only its leading
// directory is spelled and the read names something under it.
type spelled struct {
	path  string
	below bool
}

// spelledTail returns the paths a list of join arguments spells, when every
// one spells a path.
func (g *goReadGuard) spelledTail(args []ast.Expr, ctx spellContext) ([]string, bool) {
	var tail []string
	for _, arg := range args {
		part, ok := g.spelledPath(arg, ctx)
		if !ok || part.below {
			return nil, false
		}
		tail = append(tail, part.path)
	}
	return tail, true
}

// dirOf is the parent directory of a package-relative path: the package
// directory for the source file runtime.Caller returns.
func dirOf(spelledPath string) string {
	if spelledPath == sourceFile {
		return "."
	}
	if cleaned := path.Clean(spelledPath); cleaned == "." || path.Base(cleaned) == ".." {
		return path.Join(cleaned, "..")
	}
	return path.Dir(path.Clean(spelledPath))
}

// spelledPath evaluates an expression that spells a path: a string literal,
// a constant of the package, of an imported package of this repository or a
// local defined from one, a concatenation, a filepath.Join, path.Join,
// filepath.Dir or path.Dir of those, or a call to a helper that finds the
// repository root. A join whose leading arguments spell a path and whose next
// one does not spells the directory below which it reads.
func (g *goReadGuard) spelledPath(expr ast.Expr, ctx spellContext) (spelled, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return spelled{}, false
		}
		value, err := strconv.Unquote(e.Value)
		return spelled{path: value}, err == nil
	case *ast.Ident:
		if value, ok := ctx.locals[e.Name]; ok {
			return spelled{path: value}, true
		}
		value, ok := ctx.scope[e.Name]
		return spelled{path: value}, ok
	case *ast.SelectorExpr:
		pkg, isIdent := e.X.(*ast.Ident)
		if !isIdent {
			return spelled{}, false
		}
		importPath, imported := ctx.imports[pkg.Name]
		if !imported {
			return spelled{}, false
		}
		value, ok := g.importedConstants(importPath)[e.Sel.Name]
		return spelled{path: value}, ok
	case *ast.ParenExpr:
		return g.spelledPath(e.X, ctx)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return spelled{}, false
		}
		left, ok := g.spelledPath(e.X, ctx)
		if !ok || left.below || left.path == sourceFile {
			return spelled{}, false
		}
		right, ok := g.spelledPath(e.Y, ctx)
		if !ok || right.below {
			return spelled{}, false
		}
		return spelled{path: left.path + right.path}, true
	case *ast.CallExpr:
		if helper, ok := e.Fun.(*ast.Ident); ok && ctx.rootHelpers[helper.Name] {
			return spelled{path: ctx.root}, true
		}
		if (isCall(e, ctx.imports, "path/filepath", "Dir") || isCall(e, ctx.imports, "path", "Dir")) && len(e.Args) == 1 {
			inner, ok := g.spelledPath(e.Args[0], ctx)
			if !ok || inner.below {
				return spelled{}, false
			}
			return spelled{path: dirOf(inner.path)}, true
		}
		if !(isCall(e, ctx.imports, "path/filepath", "Join") || isCall(e, ctx.imports, "path", "Join")) || e.Ellipsis.IsValid() {
			return spelled{}, false
		}
		var parts []string
		for i, arg := range e.Args {
			part, ok := g.spelledPath(arg, ctx)
			if !ok {
				if len(parts) == 0 {
					return spelled{}, false
				}
				// A computed name followed by spelled names reads a
				// file their tail names at any depth below the head.
				if tail, ok := g.spelledTail(e.Args[i+1:], ctx); ok && len(tail) > 0 {
					return spelled{path: path.Join(append(append(parts, "**"), tail...)...)}, true
				}
				return spelled{path: path.Join(parts...), below: true}, true
			}
			parts = append(parts, part.path)
			if part.below {
				return spelled{path: path.Join(parts...), below: true}, true
			}
		}
		if len(parts) == 0 {
			return spelled{}, false
		}
		return spelled{path: path.Join(parts...)}, true
	}
	return spelled{}, false
}
