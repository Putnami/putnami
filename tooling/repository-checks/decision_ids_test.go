package repositorychecks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
)

// A settled decision is recorded in its own file, `decisions/<id>.json`, at
// the root or in the project it binds. Its id is a lowercase kebab slug that
// names what it settles, and the file states that same id: a number such as
// D-001 is refused. A decision binds through its check, so none is
// review-only and none lacks a check.

var decisionSlug = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// decisionFile is one decision as committed.
type decisionFile struct {
	path       string
	id         string
	reviewOnly bool
	check      json.RawMessage
}

// isDecisionPath reports whether a repository path is a decision of the root
// or of a project, as opposed to a fixture that only looks like one.
func isDecisionPath(repoPath string) bool {
	dir, name := path.Split(repoPath)
	inDecisions := dir == "decisions/" || strings.HasSuffix(dir, "/decisions/")
	return inDecisions && strings.HasSuffix(name, ".json") && !isFixturePath(repoPath)
}

// readDecisions decodes the decisions among paths. read returns a file's
// content, or fs.ErrNotExist for a path the work tree deleted.
func readDecisions(paths []string, read func(string) (string, error)) ([]decisionFile, error) {
	var decisions []decisionFile
	for _, repoPath := range paths {
		if !isDecisionPath(repoPath) {
			continue
		}
		content, err := read(repoPath)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var document struct {
			ID         string          `json:"id"`
			ReviewOnly bool            `json:"reviewOnly"`
			Check      json.RawMessage `json:"check"`
		}
		if err := json.Unmarshal([]byte(content), &document); err != nil {
			return nil, fmt.Errorf("%s: %w", repoPath, err)
		}
		decisions = append(decisions, decisionFile{repoPath, document.ID, document.ReviewOnly, document.Check})
	}
	return decisions, nil
}

// misnamedDecisions returns the decisions not named by a slug, or whose id is
// not their file name.
func misnamedDecisions(decisions []decisionFile) []string {
	var findings []string
	for _, decision := range decisions {
		name := strings.TrimSuffix(path.Base(decision.path), ".json")
		switch {
		case !decisionSlug.MatchString(name):
			findings = append(findings, decision.path+": the file name is not a lowercase kebab slug")
		case decision.id != name:
			findings = append(findings, fmt.Sprintf("%s: the id %q is not the file name", decision.path, decision.id))
		}
	}
	return findings
}

// reviewOnlyDecisions returns the decisions that bind through no check.
func reviewOnlyDecisions(decisions []decisionFile) []string {
	var findings []string
	for _, decision := range decisions {
		check := string(bytes.TrimSpace(decision.check))
		switch {
		case decision.reviewOnly:
			findings = append(findings, decision.path+": the decision is review-only")
		case check == "" || check == "null" || check == "{}":
			findings = append(findings, decision.path+": the decision has no check")
		}
	}
	return findings
}

func committedDecisions(t *testing.T) []decisionFile {
	t.Helper()
	root, paths := repositoryPaths(t)
	decisions, err := readDecisions(paths, repositoryFileReader(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) == 0 {
		t.Fatal("no decision under any decisions/: refusing a vacuous check")
	}
	return decisions
}

func TestADecisionIsNamedByASlug(t *testing.T) {
	t.Parallel()
	for _, finding := range misnamedDecisions(committedDecisions(t)) {
		t.Errorf("%s; name it decisions/<slug>.json and state the slug as its id", finding)
	}
}

func TestNoDecisionIsReviewOnly(t *testing.T) {
	t.Parallel()
	for _, finding := range reviewOnlyDecisions(committedDecisions(t)) {
		t.Errorf("%s; give it a check that holds it, or remove it", finding)
	}
}

// syntheticDecisions is a tree of decision files and look-alikes.
func syntheticDecisions(t *testing.T) []decisionFile {
	t.Helper()
	contents := map[string]string{
		"decisions/D-001.json":                        `{"id": "D-001", "check": {"kind": "json-value"}}`,
		"decisions/a-slug-with-another-id.json":       `{"id": "another-id", "check": {"kind": "json-value"}}`,
		"decisions/a-review-only-decision.json":       `{"id": "a-review-only-decision", "reviewOnly": true}`,
		"decisions/a-decision-without-check.json":     `{"id": "a-decision-without-check"}`,
		"decisions/a-checked-decision.json":           `{"id": "a-checked-decision", "check": {"kind": "json-value"}}`,
		"a/b/decisions/Project_Decision.json":         `{"id": "Project_Decision", "check": {"kind": "json-value"}}`,
		"a/decisions/deleted-from-the-work-tree.json": "",
		"a/testdata/decisions/D-002.json":             `{"id": "D-002", "reviewOnly": true}`,
		"a/decisions/README.md":                       "# D-003\n",
		"a/internal/decisions.json":                   `{"id": "D-004"}`,
	}
	paths := make([]string, 0, len(contents))
	for repoPath := range contents {
		paths = append(paths, repoPath)
	}
	decisions, err := readDecisions(paths, func(repoPath string) (string, error) {
		if strings.Contains(repoPath, "deleted-from-the-work-tree") {
			return "", fs.ErrNotExist
		}
		return contents[repoPath], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 6 {
		t.Fatalf("read %d decisions, want 6: %v", len(decisions), decisions)
	}
	return decisions
}

func TestANumberedDecisionIsRefused(t *testing.T) {
	t.Parallel()
	assertFindings(t, misnamedDecisions(syntheticDecisions(t)),
		"decisions/D-001.json: the file name is not a lowercase kebab slug",
		`decisions/a-slug-with-another-id.json: the id "another-id" is not the file name`,
		"a/b/decisions/Project_Decision.json: the file name is not a lowercase kebab slug",
	)
}

func TestAReviewOnlyDecisionIsRefused(t *testing.T) {
	t.Parallel()
	assertFindings(t, reviewOnlyDecisions(syntheticDecisions(t)),
		"decisions/a-review-only-decision.json: the decision is review-only",
		"decisions/a-decision-without-check.json: the decision has no check",
	)
}
