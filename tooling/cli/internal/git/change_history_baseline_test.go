package git

import (
	"strings"
	"testing"
)

// The change history reads the baseline the impacted selection diffs against
// (protocols/job ADR 0003 point 4): a local branch that shares no commit with
// HEAD gives way to its remote-tracking ref, and a refs/heads/ name with no
// local branch reads origin/<branch>, as diffBase does.
func TestTheChangeHistoryReadsTheBaselineTheSelectionReads(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, baseline string
		setup          func(t *testing.T, dir string)
	}{
		{"a local branch that shares no commit with HEAD", "main", func(t *testing.T, dir string) {
			gitDo(t, dir, "checkout", "-q", "--orphan", "unrelated")
			writeCommit(t, dir, "unrelated.txt", "chore: unrelated")
			gitDo(t, dir, "branch", "-f", "main", "unrelated")
			gitDo(t, dir, "checkout", "-q", "feature")
		}},
		{"a refs/heads/ name with no local branch", "refs/heads/trunk", func(t *testing.T, dir string) {
			gitDo(t, dir, "update-ref", "refs/remotes/origin/trunk", "refs/remotes/origin/main")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := initGitRepo(t)
			addOriginMainRef(t, dir)
			gitDo(t, dir, "checkout", "-q", "-b", "feature")
			writeCommit(t, dir, "feature.txt", "feat: feature")
			tc.setup(t, dir)

			want, err := diffBase(dir, tc.baseline)
			if err != nil {
				t.Fatalf("diffBase: %v", err)
			}
			history, err := ReadChangeHistory(dir, tc.baseline, "putnami.workspace.json")
			if err != nil {
				t.Fatalf("ReadChangeHistory: %v", err)
			}
			if history.MergeBase != want {
				t.Fatalf("merge base = %s, want the selection's %s", history.MergeBase, want)
			}
			if len(history.Commits) != 1 || history.Commits[0].Subject != "feat: feature" {
				t.Fatalf("commits = %+v, want the feature commit alone", history.Commits)
			}
			if history.Baseline != tc.baseline {
				t.Fatalf("baseline = %q, want %q as named", history.Baseline, tc.baseline)
			}
		})
	}
}

// A baseline no ref names fails the change history, as it fails the
// selection.
func TestTheChangeHistoryRefusesABaselineTheSelectionRefuses(t *testing.T) {
	t.Parallel()
	dir := initGitRepo(t)
	if _, err := diffBase(dir, "nowhere"); err == nil {
		t.Fatal("diffBase resolved a baseline no ref names")
	}
	if _, err := ReadChangeHistory(dir, "nowhere", "putnami.workspace.json"); err == nil || !strings.Contains(err.Error(), "nowhere") {
		t.Fatalf("ReadChangeHistory error = %v, want one naming the baseline", err)
	}
}
