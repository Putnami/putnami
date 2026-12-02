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
// rules the command reads.

const pullRequestTemplateRepoPath = ".github/PULL_REQUEST_TEMPLATE.md"

// publicationHeading is the heading pattern change finalize refuses
// (tooling/contributor/internal/finalize/policy.go).
var publicationHeading = regexp.MustCompile(`(?m)^#{1,6}\s`)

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
// pair: the check refuses the headed template this repository used to ship
// and a body over the limit.
func TestPullRequestTemplateCheckRefusesHeadingsAndOversize(t *testing.T) {
	t.Parallel()
	headed := "## Summary\n\nWhat this does.\n\n### Changes\n\n- one\n"
	if got := pullRequestTemplateProblems(headed, 0); len(got) != 2 {
		t.Fatalf("headed template: got %d problems, want 2: %v", len(got), got)
	}
	if got := pullRequestTemplateProblems(strings.Repeat("a", 11), 10); len(got) != 1 {
		t.Fatalf("oversize template: got %d problems, want 1: %v", len(got), got)
	}
	if got := pullRequestTemplateProblems("Why.\n\n#hashtag is not a heading.\n", 1500); len(got) != 0 {
		t.Fatalf("plain template: got problems %v, want none", got)
	}
}
