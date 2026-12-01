package finalize

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	wire "go.putnami.dev/protocol/extension/hostrpc"
	"go.putnami.dev/sdk/extension/gitread"
)

// WorkspaceOwners answers, for each workspace-relative path, the projects
// that own it, in the order given. The host's workspace.owners is one.
type WorkspaceOwners func(ctx context.Context, paths []string) ([]wire.PathOwners, error)

// gitTimeout bounds each git command the ownership reads run, as the core
// bounds its own.
const gitTimeout = 30 * time.Second

// workspacePrefix returns dir's path below the repository top level, with a
// trailing slash, or "" at the top level. Diff paths carry this prefix.
func workspacePrefix(dir string) (string, error) {
	output, err := gitOutput(dir, "rev-parse", "--show-prefix")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(output), nil
}

// fileAt returns the bytes of file, relative to dir, at revision. found is
// false when revision has no such file or directory; for a directory, the
// bytes are git's listing of it.
func fileAt(dir, revision, file string) (content []byte, found bool, err error) {
	if !gitread.ValidRevisionArgument(revision) {
		return nil, false, fmt.Errorf("invalid revision %q", revision)
	}
	listed, err := gitOutput(dir, "ls-tree", "-z", "--name-only", revision, "--", file)
	if err != nil || listed == "" {
		return nil, false, err
	}
	output, err := gitOutput(dir, "show", revision+":./"+file)
	if err != nil {
		return nil, false, err
	}
	return []byte(output), true, nil
}

// gitOutput runs git in dir and returns its stdout.
func gitOutput(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnvironment(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = fmt.Errorf("timed out after %s", gitTimeout)
		}
		return "", fmt.Errorf("git %s (in %s): %w: %s", args[0], dir, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
