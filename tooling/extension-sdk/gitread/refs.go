package gitread

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// CurrentBranch returns the current git branch name, and "HEAD" on a detached
// HEAD. A branch with no commit yet is named too.
func CurrentBranch(repoRoot string) (string, error) {
	if output, err := Run(repoRoot, "symbolic-ref", "--short", "HEAD"); err == nil {
		return strings.TrimSpace(output), nil
	}
	output, err := Run(repoRoot, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(output), nil
}

// CurrentBranchName is CurrentBranch minus the error: a resolution tier that
// excludes "the branch itself" reads a detached HEAD, or a directory git cannot
// read, as no branch at all, "".
func CurrentBranchName(repoRoot string) string {
	branch, err := CurrentBranch(repoRoot)
	if err != nil || branch == "HEAD" {
		return ""
	}
	return branch
}

// TrunkRef finds the repository trunk: origin/HEAD; else the remote-tracking
// branch of the default branch the origin remote names (RemoteDefaultBranch),
// unless that is the current branch; else origin/main, origin/master, then a
// local main or master. A clone of one branch, as most CI checkouts are, has
// the remote-tracking branch and no origin/HEAD, and a repository whose
// default branch is develop or trunk is measured against it. It returns ""
// when none of them names a commit.
func TrunkRef(repoRoot string) string {
	if ref := OriginHeadRef(repoRoot); ref != "" {
		return ref
	}
	if branch := remoteTrunkBranch(repoRoot); branch != "" && RefExists(repoRoot, "origin/"+branch) {
		return "origin/" + branch
	}
	for _, ref := range []string{"origin/main", "origin/master", "main", "master"} {
		if RefExists(repoRoot, ref) {
			return ref
		}
	}
	return ""
}

// RemoteDefaultTimeout bounds the one call that asks the origin remote for its
// default branch: git is killed after it, and the call returns at most
// remoteWaitDelay later, whatever its transport does.
const RemoteDefaultTimeout = 5 * time.Second

// remoteWaitDelay is how long the remote call waits for a transport that still
// holds its output once git is gone.
const remoteWaitDelay = time.Second

// remoteDefaults holds, by repository root, the branch the origin remote named
// as its HEAD, so a command asks the remote once.
var remoteDefaults sync.Map

// remoteBranchName is the shape of a branch name this package takes from a
// remote: it lands in a command a person copies.
var remoteBranchName = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)

// RemoteDefaultBranch returns the branch the origin remote names as its HEAD,
// read with `git ls-remote --symref origin HEAD` once per repository root for
// the process, or "" when the repository configures no origin URL, the remote
// cannot be reached within RemoteDefaultTimeout, or it names none. Git asks
// for no credential on the terminal, and ssh runs in batch mode unless the
// person configured their own ssh command (GIT_SSH_COMMAND, GIT_SSH or
// core.sshCommand).
func RemoteDefaultBranch(repoRoot string) string {
	if cached, ok := remoteDefaults.Load(repoRoot); ok {
		branch, _ := cached.(string)
		return branch
	}
	branch := ""
	if url, err := Run(repoRoot, "config", "--get", "remote.origin.url"); err == nil && strings.TrimSpace(url) != "" {
		// An environment of its own: the remote's answer is no function of the
		// files a held source witnesses, so it is never held.
		env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if os.Getenv("GIT_SSH_COMMAND") == "" && os.Getenv("GIT_SSH") == "" {
			if custom, err := Run(repoRoot, "config", "--get", "core.sshCommand"); err != nil || strings.TrimSpace(custom) == "" {
				env = append(env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=5")
			}
		}
		if output, _, err := runCaptureEnvTimeout(repoRoot, env, RemoteDefaultTimeout, remoteWaitDelay,
			[]string{"ls-remote", "--symref", "origin", "HEAD"}); err == nil {
			if name := symrefHead(output); remoteBranchName.MatchString(name) {
				branch = name
			}
		}
	}
	stored, _ := remoteDefaults.LoadOrStore(repoRoot, branch)
	branch, _ = stored.(string)
	return branch
}

// symrefHead reads the branch of the `ref: refs/heads/<branch>\tHEAD` line
// `git ls-remote --symref <remote> HEAD` prints.
func symrefHead(output string) string {
	for _, line := range strings.Split(output, "\n") {
		target, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || name != "HEAD" {
			continue
		}
		if branch, ok := strings.CutPrefix(target, "ref: refs/heads/"); ok && branch != "" {
			return branch
		}
	}
	return ""
}

// remoteTrunkBranch is RemoteDefaultBranch unless it names the current
// branch: the branch's own remote counterpart is never its trunk.
func remoteTrunkBranch(repoRoot string) string {
	branch := RemoteDefaultBranch(repoRoot)
	if branch == "" || branch == CurrentBranchName(repoRoot) {
		return ""
	}
	return branch
}

// TrunkFetchCommand returns the git command that adds the remote-tracking
// branch of the origin remote's default branch when the repository has none,
// such as `git fetch origin trunk:refs/remotes/origin/trunk`, or "" when that
// branch is unknown or already has its ref.
func TrunkFetchCommand(repoRoot string) string {
	branch := remoteTrunkBranch(repoRoot)
	if branch == "" || RefExists(repoRoot, "origin/"+branch) {
		return ""
	}
	return fmt.Sprintf("git fetch origin %s:refs/remotes/origin/%s", branch, branch)
}

// OriginHeadRef returns the remote-tracking branch origin/HEAD points at, such
// as "origin/main", or "" when origin/HEAD is unset.
func OriginHeadRef(repoRoot string) string {
	if ref := SymbolicAbbrevRef(repoRoot, "origin/HEAD"); ref != "" && ref != "origin/HEAD" {
		return ref
	}
	output, err := Run(repoRoot, "symbolic-ref", "refs/remotes/origin/HEAD")
	if err != nil {
		return ""
	}
	ref := strings.TrimPrefix(strings.TrimSpace(output), "refs/remotes/")
	if ref == "" || ref == "origin/HEAD" {
		return ""
	}
	return ref
}

// UpstreamRef returns the current branch's upstream tracking ref, such as
// "origin/feature", or "" when it has none.
func UpstreamRef(repoRoot string) string {
	return SymbolicAbbrevRef(repoRoot, "@{u}")
}

// SymbolicAbbrevRef returns the short name of the ref that ref resolves to, or
// "" when git cannot resolve it.
func SymbolicAbbrevRef(repoRoot, ref string) string {
	output, err := Run(repoRoot, "rev-parse", "--abbrev-ref", "--symbolic-full-name", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(output)
}

// RefExists reports whether ref names a commit.
func RefExists(repoRoot, ref string) bool {
	_, err := Run(repoRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

// RefNamesBranch reports whether a remote-tracking ref (e.g. "origin/feat")
// points at the given local branch name. Branch names may contain slashes, so
// only the remote segment is stripped before comparing. No ref names the
// branch "".
func RefNamesBranch(ref, branch string) bool {
	if branch == "" {
		return false
	}
	parts := strings.SplitN(ref, "/", 2)
	return len(parts) == 2 && parts[1] == branch
}

// IsAncestorOf reports whether ancestor is an ancestor of descendant.
func IsAncestorOf(repoRoot, ancestor, descendant string) bool {
	_, err := Run(repoRoot, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil
}

// UpstreamIsSelfCounterpart reports whether the upstream tracking ref is this
// branch's own published counterpart rather than a base branch it forked from.
// Any of three signals disqualifies it as a baseline:
//
//   - it names the branch (origin/<branch>);
//   - it is the branch's push destination (@{push}), which catches a local
//     branch renamed away from its remote name (alice/topic pushing to
//     origin/topic);
//   - it already contains HEAD, so the committed diff would be empty, which
//     catches counterparts no git config can see (explicit-refspec pushes).
//
// The ancestry signal also fires on a freshly forked branch with no work yet,
// where the caller's "set a baseline" error beats an empty answer that cannot
// be told apart from self-measurement.
func UpstreamIsSelfCounterpart(repoRoot, ref, currentBranch string) bool {
	if RefNamesBranch(ref, currentBranch) {
		return true
	}
	if push := SymbolicAbbrevRef(repoRoot, "@{push}"); push != "" && push == ref {
		return true
	}
	return IsAncestorOf(repoRoot, "HEAD", ref)
}
