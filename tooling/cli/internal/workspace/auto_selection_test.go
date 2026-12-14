package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
)

func TestResolveAutoSelection_FeatureBranchUsesTrunk(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "safe-baseline", "a-feature-branch-compares-with-the-trunk")
	tmp := t.TempDir()
	gitInitWithBaseline(t, tmp)
	runGitForImpact(t, tmp, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGitForImpact(t, tmp, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	runGitForImpact(t, tmp, "checkout", "-b", "feature")

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"build"}, nil)
	if err != nil {
		t.Fatalf("ResolveAutoSelection: %v", err)
	}
	if got.Mode != workspacemodel.AutoSelectionImpacted {
		t.Errorf("Mode = %q, want impacted", got.Mode)
	}
	if got.Baseline != "origin/main" {
		t.Errorf("Baseline = %q, want origin/main", got.Baseline)
	}
	if got.Reason != workspacemodel.AutoSelectionReasonTrunk {
		t.Errorf("Reason = %q, want trunk", got.Reason)
	}
}

func TestResolveAutoSelection_MainFreshBuildUsesAll(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "safe-baseline", "trunk-builds-use-the-last-build-or-all")
	tmp := t.TempDir()
	gitInitWithBaseline(t, tmp)

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"build"}, func(branch string, commands []string) (string, error) {
		if branch != "main" {
			t.Errorf("branch = %q, want main", branch)
		}
		if len(commands) != 1 || commands[0] != "build" {
			t.Errorf("commands = %v, want [build]", commands)
		}
		return "", nil
	})
	if err != nil {
		t.Fatalf("ResolveAutoSelection: %v", err)
	}
	if got.Mode != workspacemodel.AutoSelectionAll {
		t.Errorf("Mode = %q, want all", got.Mode)
	}
	if got.Baseline != "" {
		t.Errorf("Baseline = %q, want empty", got.Baseline)
	}
	if got.Reason != workspacemodel.AutoSelectionReasonFirstBuild {
		t.Errorf("Reason = %q, want first-build", got.Reason)
	}
}

func TestResolveAutoSelection_UnbornMainUsesAll(t *testing.T) {
	tmp := t.TempDir()
	runGitForImpact(t, tmp, "init")
	runGitForImpact(t, tmp, "symbolic-ref", "HEAD", "refs/heads/main")

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"build"}, nil)
	if err != nil {
		t.Fatalf("ResolveAutoSelection: %v", err)
	}
	if got.Mode != workspacemodel.AutoSelectionAll {
		t.Errorf("Mode = %q, want all", got.Mode)
	}
	if got.Reason != workspacemodel.AutoSelectionReasonFirstBuild {
		t.Errorf("Reason = %q, want first-build", got.Reason)
	}
}

// A repository whose only branch is the work branch has no trunk to compare
// with, so a bare run covers every project and says why, instead of failing.
func TestResolveAutoSelection_BranchWithoutATrunkUsesAll(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "safe-baseline", "a-branch-without-a-trunk-selects-every-project")
	tmp := t.TempDir()
	gitInitWithBaseline(t, tmp)
	runGitForImpact(t, tmp, "branch", "-M", "work/x")

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"lint"}, nil)
	if err != nil {
		t.Fatalf("ResolveAutoSelection: %v", err)
	}
	want := workspacemodel.AutoSelection{Mode: workspacemodel.AutoSelectionAll, Branch: "work/x", Reason: workspacemodel.AutoSelectionReasonNoTrunk}
	if got != want {
		t.Errorf("ResolveAutoSelection = %+v, want %+v", got, want)
	}
}

// A branch whose trunk git cannot read because no git program runs names the
// missing git, not a missing trunk.
func TestResolveAutoSelection_BranchWithoutAGitProgramNamesGit(t *testing.T) {
	tmp := t.TempDir()
	gitInitWithBaseline(t, tmp)
	runGitForImpact(t, tmp, "update-ref", "refs/remotes/origin/main", "HEAD")
	runGitForImpact(t, tmp, "checkout", "-b", "work/x")
	t.Setenv("PATH", t.TempDir())

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"lint"}, nil)
	if err != nil {
		t.Fatalf("ResolveAutoSelection: %v", err)
	}
	if got.Mode != workspacemodel.AutoSelectionAll || got.Reason != workspacemodel.AutoSelectionReasonNoRepository {
		t.Errorf("ResolveAutoSelection = %+v, want all with reason no-repository", got)
	}
}

// A branch whose repository git cannot read keeps git's error: the selection
// does not widen to every project as if the trunk were missing.
func TestResolveAutoSelection_UnreadableRepositoryStaysAnError(t *testing.T) {
	tmp := t.TempDir()
	gitInitWithBaseline(t, tmp)
	runGitForImpact(t, tmp, "branch", "-M", "work/x")
	runGitForImpact(t, tmp, "config", "core.repositoryformatversion", "1")
	runGitForImpact(t, tmp, "config", "extensions.putnamiUnknown", "true")

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"lint"}, nil)
	if err == nil {
		t.Fatalf("ResolveAutoSelection = %+v, want git's error", got)
	}
	if !strings.Contains(err.Error(), "putnamiunknown") {
		t.Errorf("error = %v, want it to name the unknown extension", err)
	}
}

func TestResolveAutoSelection_MainPreviousBuildUsesLastSHA(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "safe-baseline", "trunk-builds-use-the-last-build-or-all")
	tmp := t.TempDir()
	gitInitWithBaseline(t, tmp)

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"build"}, func(branch string, commands []string) (string, error) {
		if branch != "main" {
			t.Errorf("branch = %q, want main", branch)
		}
		if len(commands) != 1 || commands[0] != "build" {
			t.Errorf("commands = %v, want [build]", commands)
		}
		return "abc123", nil
	})
	if err != nil {
		t.Fatalf("ResolveAutoSelection: %v", err)
	}
	if got.Mode != workspacemodel.AutoSelectionImpacted {
		t.Errorf("Mode = %q, want impacted", got.Mode)
	}
	if got.Baseline != "abc123" {
		t.Errorf("Baseline = %q, want abc123", got.Baseline)
	}
	if got.Reason != workspacemodel.AutoSelectionReasonLastBuild {
		t.Errorf("Reason = %q, want last-build", got.Reason)
	}
}

func TestResolveAutoSelection_OutsideARepositoryUsesAll(t *testing.T) {
	spectest.Proves(t, "cli/workspace-without-git", "bare-run-covers-every-project",
		"a-bare-run-outside-a-repository-selects-every-project")
	tmp := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(tmp))

	ws := &workspacemodel.Workspace{Root: tmp, Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"build"}, func(string, []string) (string, error) {
		t.Error("the last build was looked up for a root with no branch")
		return "", nil
	})
	if err != nil {
		t.Fatalf("ResolveAutoSelection: %v", err)
	}
	want := workspacemodel.AutoSelection{Mode: workspacemodel.AutoSelectionAll, Reason: workspacemodel.AutoSelectionReasonNoRepository}
	if got != want {
		t.Errorf("selection = %+v, want %+v", got, want)
	}

	// The same answer when no git program is on PATH.
	t.Setenv("PATH", t.TempDir())
	if got, err := ResolveAutoSelection(ws, []string{"build"}, nil); err != nil || got != want {
		t.Errorf("selection without a git program = %+v, %v, want %+v", got, err, want)
	}
}

// A git failure that is not a missing repository stays an error: the selection
// fails with git's own detail instead of widening to every project.
func TestResolveAutoSelection_AnotherGitFailureStaysAnError(t *testing.T) {
	spectest.Proves(t, "cli/workspace-without-git", "bare-run-covers-every-project",
		"another-git-failure-still-fails-the-selection")
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in git is a POSIX shell script")
	}
	bin := t.TempDir()
	script := "#!/bin/sh\necho \"fatal: detected dubious ownership in repository at '/work'\" >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")

	ws := &workspacemodel.Workspace{Root: t.TempDir(), Config: &wsproto.Config{}}
	got, err := ResolveAutoSelection(ws, []string{"build"}, nil)
	if err == nil {
		t.Fatalf("ResolveAutoSelection = %+v, want the git failure", got)
	}
	for _, want := range []string{"resolve current branch", "dubious ownership"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to keep %q", err, want)
		}
	}
}
