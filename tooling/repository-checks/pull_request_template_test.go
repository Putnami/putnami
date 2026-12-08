package repositorychecks

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// The pull request template is the body a contributor starts from, and
// `putnami change finalize` publishes a body under the repository policy: no
// Markdown heading, and at most options["@putnami/contributor"].publication
// .bodyMaxBytes bytes. A template that asks for headed sections, or that does
// not fit the limit as written, leaves a contributor who follows it with a
// body the command refuses. This check holds the template to the same two
// rules the command reads. It also holds the two lines that record what the
// rules did to a change, which rule-stops-report.sh counts.

const pullRequestTemplateRepoPath = ".github/PULL_REQUEST_TEMPLATE.md"

// publicationHeading is the heading pattern change finalize refuses
// (tooling/contributor/internal/finalize/policy.go).
var publicationHeading = regexp.MustCompile(`(?m)^#{1,6}\s`)

// ruleRecordPrefixes start the body lines that record a rule stop and a
// revision; rule-stops-report.sh searches pull request bodies for them.
var ruleRecordPrefixes = []string{"Stopped-by:", "Revises:"}

// pullRequestTemplateProblems reports why change finalize would refuse the
// template as a body under a policy whose body limit is maxBytes, where 0
// means no limit. It is a pure function so the non-vacuity test can drive it.
func pullRequestTemplateProblems(template string, maxBytes int) []string {
	var problems []string
	if strings.TrimSpace(template) == "" {
		problems = append(problems, "the template is empty")
	}
	for i, line := range strings.Split(template, "\n") {
		if publicationHeading.MatchString(line) {
			problems = append(problems, fmt.Sprintf("line %d is a Markdown heading, which change finalize refuses: %q", i+1, line))
		}
	}
	for _, prefix := range ruleRecordPrefixes {
		// change finalize joins a line to the one above it, so a record line
		// counts only after a blank line.
		if !regexp.MustCompile(`(?m)(\A|\n\n)` + regexp.QuoteMeta(prefix) + ` [a-z]+:\S+ - `).MatchString(template) {
			problems = append(problems, fmt.Sprintf("the template has no %q line after a blank line, so a rule stop or revision goes unrecorded", prefix+" <kind>:<id> - ..."))
		}
	}
	if maxBytes > 0 && len(template) > maxBytes {
		problems = append(problems, fmt.Sprintf("the template is %d bytes; publication.bodyMaxBytes allows %d", len(template), maxBytes))
	}
	return problems
}

// policyBodyMaxBytes reads publication.bodyMaxBytes from the workspace's
// contributor policy, 0 when unset.
func policyBodyMaxBytes(t *testing.T) int {
	t.Helper()
	var workspace struct {
		Options struct {
			Contributor struct {
				Publication struct {
					BodyMaxBytes int `json:"bodyMaxBytes"`
				} `json:"publication"`
			} `json:"@putnami/contributor"`
		} `json:"options"`
	}
	if err := json.Unmarshal([]byte(readRepositoryFile(t, workspaceManifest)), &workspace); err != nil {
		t.Fatalf("parse %s: %v", workspaceManifest, err)
	}
	return workspace.Options.Contributor.Publication.BodyMaxBytes
}

// TestPullRequestTemplatePublishesThroughChangeFinalize holds the template to
// the body rules of change finalize.
func TestPullRequestTemplatePublishesThroughChangeFinalize(t *testing.T) {
	t.Parallel()
	template := readRepositoryFile(t, pullRequestTemplateRepoPath)
	for _, problem := range pullRequestTemplateProblems(template, policyBodyMaxBytes(t)) {
		t.Errorf("%s: %s", pullRequestTemplateRepoPath, problem)
	}
}

// TestPullRequestTemplateCheckRefusesHeadingsAndOversize is the non-vacuity
// test: the check refuses the headed template this repository used to ship, a
// body over the limit, and a body without the rule record lines.
func TestPullRequestTemplateCheckRefusesHeadingsAndOversize(t *testing.T) {
	t.Parallel()
	records := "\n\nStopped-by: decision:some-id - what it changed\n\nRevises: spec:some-id - the evidence\n"
	headed := "## Summary\n\nWhat this does.\n\n### Changes\n\n- one\n" + records
	if got := pullRequestTemplateProblems(headed, 0); len(got) != 2 {
		t.Fatalf("headed template: got %d problems, want 2: %v", len(got), got)
	}
	if got := pullRequestTemplateProblems(records+strings.Repeat("a", 11), 10); len(got) != 1 {
		t.Fatalf("oversize template: got %d problems, want 1: %v", len(got), got)
	}
	if got := pullRequestTemplateProblems("Why.\n\nRevises: spec:some-id - the evidence\n", 0); len(got) != 1 {
		t.Fatalf("template without Stopped-by: got %d problems, want 1: %v", len(got), got)
	}
	if got := pullRequestTemplateProblems("Why.\n\nStopped-by: decision:a - x\nRevises: spec:b - y\n", 0); len(got) != 1 {
		t.Fatalf("template with a record line joined to the one above: got %d problems, want 1: %v", len(got), got)
	}
	if got := pullRequestTemplateProblems("Why.\n\nStopped-by: decision:a - x\n", 0); len(got) != 1 {
		t.Fatalf("template without Revises: got %d problems, want 1: %v", len(got), got)
	}
	if got := pullRequestTemplateProblems("Why.\n\n#hashtag is not a heading.\n"+records, 1500); len(got) != 0 {
		t.Fatalf("plain template: got problems %v, want none", got)
	}
}
