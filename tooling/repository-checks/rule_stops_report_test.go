package repositorychecks

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// rule-stops-report.sh prints the counts that tell whether this repository's
// rules help: stopped pull requests the owner marked useful or in the way, the
// ones not marked yet, and merged revisions. It reads the Stopped-by: and
// Revises: lines the pull request template carries. This test drives it on
// pull requests read from a file, so the counting runs without GitHub.

const ruleStopsReportRepoPath = "tooling/repository-checks/rule-stops-report.sh"

const ruleStopsReportItems = `[
 {"number":1,"created_at":"2026-11-20T00:00:00Z","merged_at":"2026-12-01T00:00:00Z","body":"Why.\n\nStopped-by: decision:a - redirected\n","labels":[{"name":"rule/useful"}]},
 {"number":2,"created_at":"2026-11-20T00:00:00Z","merged_at":null,"body":"Stopped-by: spec:b - stopped","labels":[{"name":"rule/in-the-way"}]},
 {"number":3,"created_at":"2026-11-20T00:00:00Z","merged_at":null,"body":"Stopped-by: budget:c - stopped","labels":[]},
 {"number":4,"created_at":"2026-11-20T00:00:00Z","merged_at":"2026-12-02T00:00:00Z","body":"Revises: adr:d - the evidence","labels":[]},
 {"number":4,"created_at":"2026-11-20T00:00:00Z","merged_at":"2026-12-02T00:00:00Z","body":"Revises: adr:d - the evidence","labels":[]},
 {"number":5,"created_at":"2026-11-20T00:00:00Z","merged_at":"2026-12-02T00:00:00Z","body":"Stopped-by: decision:<id> - left\nRevises: spec:<id> - left\nNames ` + "`Stopped-by: decision:x - y`" + ` inline.","labels":[{"name":"rule/useful"}]},
 {"number":6,"created_at":"2026-11-20T00:00:00Z","merged_at":null,"body":"Revises: spec:f - not merged","labels":[]},
 {"number":8,"created_at":"2026-10-01T00:00:00Z","merged_at":null,"body":"Stopped-by: spec:h - opened before the period","labels":[{"name":"rule/useful"}]},
 {"number":9,"created_at":"2026-11-20T00:00:00Z","merged_at":null,"body":"Stopped-by: nonsense:i - not a kind of rule","labels":[{"name":"rule/useful"}]},
 {"number":7,"created_at":"2026-11-20T00:00:00Z","merged_at":"2026-10-01T00:00:00Z","body":"Revises: spec:g - merged before the period","labels":[]}
]`

func TestRuleStopsReportCountsTheRecordedLines(t *testing.T) {
	requireShell(t)
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available: %v", tool, err)
		}
	}
	items := filepath.Join(t.TempDir(), "items.json")
	if err := os.WriteFile(items, []byte(ruleStopsReportItems), 0o600); err != nil {
		t.Fatal(err)
	}
	root := repositoryRoot(t)
	cmd := exec.Command("bash", filepath.Join(root, filepath.FromSlash(ruleStopsReportRepoPath)), "--since", "2026-11-10", "--items", items)
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rule-stops-report.sh: %v\n%s", err, output)
	}
	want := "Since 2026-11-10:\n" +
		"  stopped, marked useful:     1\n" +
		"  stopped, marked in the way: 1\n" +
		"  stopped, not marked yet:    1\n" +
		"  merged revisions:           1\n"
	if string(output) != want {
		t.Fatalf("rule-stops-report.sh printed:\n%s\nwant:\n%s", output, want)
	}
}

func TestRuleStopsReportRefusesAMalformedSince(t *testing.T) {
	requireShell(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("bash not available: %v", err)
	}
	root := repositoryRoot(t)
	cmd := exec.Command("bash", filepath.Join(root, filepath.FromSlash(ruleStopsReportRepoPath)), "--since", "four weeks")
	cmd.Dir = root
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(output), "--since takes a date") {
		t.Fatalf("rule-stops-report.sh --since \"four weeks\": %v\n%s", err, output)
	}
}

// A failed GitHub call stops the report: zero counts would read as true ones.
func TestRuleStopsReportFailsWhenTheSearchFails(t *testing.T) {
	requireShell(t)
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available: %v", tool, err)
		}
	}
	bin := t.TempDir()
	stub := "#!/bin/sh\necho 'HTTP 401: Bad credentials' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	root := repositoryRoot(t)
	cmd := exec.Command("bash", filepath.Join(root, filepath.FromSlash(ruleStopsReportRepoPath)), "--since", "2026-11-10")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	output, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(output), "stopped, marked useful") {
		t.Fatalf("rule-stops-report.sh printed counts although gh failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "the GitHub search failed") {
		t.Fatalf("rule-stops-report.sh did not name the failed search:\n%s", output)
	}
}
