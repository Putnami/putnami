package store

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/fileindex"
)

// keyInputWitnesses names, for each field of CacheKey, how a run has it: "computed" by the run that uses it, with the
// reader that computes it, or "recorded" in the input record under a witness.
// A field this table does not name fails TestEveryKeyInputHasAWitness: a new
// key input lands with its row, so nobody records a value whose input no
// witness covers.
var keyInputWitnesses = map[string]string{
	"Extension":                     "computed: the extension's manifest",
	"ExtensionVersion":              "computed: the extension's manifest",
	"ExtensionImplementationDigest": "computed: the installed tree's digest kept per store entry, or the runtime sync's digest",
	"ToolchainVersion":              "computed: the CLI's Go version and each toolchain's lock identity and recorded probes",
	"RuntimeIdentity":               "computed: the host platform, the release baseline and the tree facts, read once per run",
	"OSClass":                       "computed: the host",
	"SourceState":                   "computed: whether the workspace is managed by Git, read once per run",
	"EmptiedOutputs":                "computed: the task's declared outputs",
	"Task":                          "computed: the plan",
	"TaskContractDigest":            "computed: the extension's manifest",
	"Project":                       "computed: the plan",
	"ProjectMetadataDigest":         "computed: the workspace snapshot, which the file index validates",
	"EmbeddedVersion":               "computed: the tree's version, before any key",
	"SelectedProjects":              "computed: the run's selection",
	"Params":                        "computed: the manifests, the configuration and the command line",
	"FilePatterns":                  "recorded: the project files' digest, under its witness",
	"ConfigScope":                   "recorded: part of the digest's memo key, which keys the record",
	"InputExpander":                 "recorded: its identity is part of the digest's memo key; selector digests are collected until their witness lands",
	"ProjectRoot":                   "recorded: part of the digest's memo key",
	"WorkspaceFilePatterns":         "recorded: the workspace files' digest, under its witness",
	"WorkspaceRoot":                 "recorded: part of the digest's memo key",
	"RootShares":                    "computed: each share through the run's resolver, which keeps an answer by the file's content digest; a digest that reads one is never recorded",
	"EnvVars":                       "computed: the run's environment",
	"EnvValues":                     "computed: the environment the task receives, from the run's environment",
	"ExtraFiles":                    "computed: collected every run, with no witness",
	"UpstreamHashes":                "computed: the dependencies' keys, composed by the run",
	"ContextOnly":                   "computed: the caller, which derives a key's context apart from the key",
}

func TestEveryKeyInputHasAWitness(t *testing.T) {
	fields := reflect.TypeOf(CacheKey{})
	named := map[string]bool{}
	for i := range fields.NumField() {
		field := fields.Field(i)
		if !field.IsExported() {
			continue
		}
		named[field.Name] = true
		if _, ok := keyInputWitnesses[field.Name]; !ok {
			t.Errorf("CacheKey.%s has no row in keyInputWitnesses: say how a run has it, computed or recorded under a witness", field.Name)
		}
	}
	var stale []string
	for name := range keyInputWitnesses {
		if !named[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	for _, name := range stale {
		t.Errorf("keyInputWitnesses names %s, which CacheKey no longer has", name)
	}
}

// TestEachWayToCollectFilesIsRecordedOrNot pins, for each way a key collects
// its files, whether the input record keeps its digest. A new way lands with
// its row: recorded under a witness this store takes, or collected every run.
func TestEachWayToCollectFilesIsRecordedOrNot(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "p")
	writeRecordTree(t, project, map[string]string{"src/a.go": "a", "README.md": "r", "x.json": "{}"})
	writeRecordTree(t, root, map[string]string{"shared/s.txt": "s"})
	must(t, os.MkdirAll(filepath.Join(project, "l"), 0o755))
	must(t, os.Symlink("../README.md", filepath.Join(project, "l", "link.md")))
	must(t, os.MkdirAll(filepath.Join(project, "d"), 0o755))
	must(t, os.Symlink("missing.md", filepath.Join(project, "d", "dangling.md")))
	runGit(t, project, "init", "-q")
	// The reader keeps the configuration a second after it was written, so
	// only the fallback case below leaves a Git digest without a witness.
	time.Sleep(1100 * time.Millisecond)
	cases := []struct {
		name     string
		patterns []string
		expander InputExpander
		recorded bool
		env      map[string]string
	}{
		{"a recursive walk", []string{"src/**/*.go"}, nil, true, nil},
		{"a glob in the last segment", []string{"*.json"}, nil, true, nil},
		{"a literal name", []string{"README.md"}, nil, true, nil},
		{"an exclusion", []string{"**/*.go", "*.md", "!README.md"}, nil, true, nil},
		{"a missing prefix", []string{"missing/**"}, nil, true, nil},
		{"the empty pattern set (the default walk)", nil, nil, false, nil},
		{"Git candidates the in-process reader lists", []string{"git:**"}, nil, true, nil},
		{"an input selector whose answers name their identity", []string{"go:sources"}, basisExpander{identity: "ext"}, true, nil},
		{"an input selector whose answers name none", []string{"go:sources"}, basisExpander{}, false, nil},
		{"a glob before the last segment (it may read through a link)", []string{"s*/a.go"}, nil, false, nil},
		{"a character class", []string{"[sx]*.json"}, nil, true, nil},
		{"a pattern above the directory", []string{"../shared/*.txt"}, nil, true, nil},
		{"a link to a file", []string{"l/link.md"}, nil, false, nil},
		{"a walk that meets a link", []string{"l/**"}, nil, false, nil},
		{"a dangling link", []string{"d/dangling.md"}, nil, false, nil},
		{"Git candidates Git lists (the reader's fallback: GIT_INDEX_FILE)", []string{"git:**"}, nil, false,
			map[string]string{"GIT_INDEX_FILE": filepath.Join(project, ".git", "index")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for name, value := range c.env {
				t.Setenv(name, value)
			}
			record := fileindex.OpenRecordAt(fileindex.RecordPath(t.TempDir()), "test", time.Now().Add(time.Hour).UnixNano())
			if !record.Recordable(statOf(t, project)) {
				t.Skip("this platform or filesystem keeps no input record")
			}
			recorded := false
			if key, ok := recordKey("k", c.patterns, c.expander); ok {
				hash, witness, err := witnessedHashFiles(nil, project, c.patterns, c.expander, ProjectConfigScope{})
				if err != nil {
					t.Fatal(err)
				}
				recordInputDigest(record, key, hash, witness)
				_, _, recorded = record.Answer(inputDigestTable, key, record.Hold)
			}
			if recorded != c.recorded {
				t.Fatalf("recorded = %v, want %v", recorded, c.recorded)
			}
		})
	}
}

func statOf(t *testing.T, path string) fileindex.Stat {
	t.Helper()
	st, ok := fileindex.LstatAny(path)
	if !ok {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal(err)
		}
		t.Skip("this platform's stat is not decoded")
	}
	return st
}

// basisExpander answers the selector go:sources with every .go file under
// src, read now, and the basis that says so; identity is the identity of its
// answers, "" for one that names none.
type basisExpander struct{ identity string }

func (e basisExpander) ExpandInput(dir, selector string) (InputExpansion, error) {
	if selector != "go:sources" {
		return InputExpansion{}, fmt.Errorf("%w: no answer for %q", ErrInputSelector, selector)
	}
	var files []string
	_ = filepath.WalkDir(filepath.Join(dir, "src"), func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.HasSuffix(path, ".go") {
			rel, _ := filepath.Rel(dir, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return InputExpansion{Files: files, Basis: wsproto.InputBasis{Listing: [][]string{{"src/**/*.go"}}}}, nil
}

func (e basisExpander) Identity() string { return "basis" }

func (e basisExpander) RecordIdentity() string {
	if e.identity == "" {
		return ""
	}
	return e.Identity() + "\x00" + e.identity
}
