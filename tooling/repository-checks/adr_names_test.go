package repositorychecks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// An ADR of this repository is named by what it decides, never by a number:
// `<project>/doc/adr/<kebab-title>.md`, titled with the decision itself. A
// number orders nothing once a record is rewritten in place, leaves gaps when
// a record goes, and collides when two branches take the next one.

var (
	numberedRecordName  = regexp.MustCompile(`^[0-9]+[-_]`)
	numberedRecordTitle = regexp.MustCompile(`^#\s*ADR[ -]?[0-9]+`)
)

// numberedRecords returns the ADRs among paths whose file name or title
// carries a number. read returns a record's content, or fs.ErrNotExist for a
// tracked path the work tree deleted.
func numberedRecords(paths []string, read func(string) (string, error)) (records int, numbered []string, err error) {
	for _, path := range paths {
		if !isDesignRecord(path) {
			continue
		}
		content, readErr := read(path)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return records, numbered, readErr
		}
		records++
		title, _, _ := strings.Cut(content, "\n")
		switch {
		case numberedRecordName.MatchString(filepath.Base(path)):
			numbered = append(numbered, path+": the file name carries a number")
		case numberedRecordTitle.MatchString(title):
			numbered = append(numbered, path+": the title carries a number")
		}
	}
	return records, numbered, nil
}

// isDesignRecord reports whether a repository path is an ADR of a project, as
// opposed to a fixture that only looks like one.
func isDesignRecord(path string) bool {
	if !strings.HasSuffix(path, ".md") || !strings.Contains(path, "/doc/adr/") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "testdata" || part == "fixtures" {
			return false
		}
	}
	return filepath.Base(path) != "TEMPLATE.md"
}

func TestAnADRIsNamedByWhatItDecides(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	paths, err := candidatePaths(root)
	if err != nil {
		t.Fatal(err)
	}
	records, numbered, err := numberedRecords(paths, func(path string) (string, error) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		return string(data), err
	})
	if err != nil {
		t.Fatal(err)
	}
	if records == 0 {
		t.Fatal("no ADR under any <project>/doc/adr/: refusing a vacuous check")
	}
	for _, finding := range numbered {
		t.Errorf("%s; name it <project>/doc/adr/<kebab-title>.md and title it with the decision", finding)
	}
}

func TestANumberedADRIsRefused(t *testing.T) {
	t.Parallel()
	contents := map[string]string{
		"a/doc/adr/0007-a-numbered-name.md":            "# A numbered name\n",
		"b/doc/adr/a-numbered-title.md":                "# ADR 0003 — A numbered title\n",
		"c/doc/adr/a-named-record.md":                  "# A named record\n",
		"d/doc/adr/TEMPLATE.md":                        "# ADR NNNN — template\n",
		"e/testdata/doc/adr/0001-a-fixture.md":         "# ADR 0001\n",
		"f/doc/adr/0002-deleted-from-the-work-tree.md": "",
		"g/doc/guide.md":                               "# ADR 0004\n",
	}
	paths := make([]string, 0, len(contents))
	for path := range contents {
		paths = append(paths, path)
	}
	records, numbered, err := numberedRecords(paths, func(path string) (string, error) {
		if strings.Contains(path, "deleted-from-the-work-tree") {
			return "", fs.ErrNotExist
		}
		return contents[path], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if records != 3 {
		t.Errorf("counted %d records, want 3: %v", records, numbered)
	}
	want := map[string]bool{
		"a/doc/adr/0007-a-numbered-name.md: the file name carries a number": true,
		"b/doc/adr/a-numbered-title.md: the title carries a number":         true,
	}
	if len(numbered) != len(want) {
		t.Fatalf("numbered = %v, want %v", numbered, want)
	}
	for _, finding := range numbered {
		if !want[finding] {
			t.Errorf("unexpected finding %q", finding)
		}
	}
}
