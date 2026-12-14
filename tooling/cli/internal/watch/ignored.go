package watch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"

	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/sdk/extension/procstat"
)

// maxIgnoredOutputBytes bounds what `git check-ignore` may answer.
const maxIgnoredOutputBytes = 32 << 20

// ignoredPaths asks Git which of the given workspace-relative paths it
// ignores in the repository's worktree, through `git check-ignore`. A tracked
// path is never reported, whatever the ignore rules say.
func ignoredPaths(ctx context.Context, repo string, paths []string) (map[string]bool, error) {
	ignored := make(map[string]bool, len(paths))
	if len(paths) == 0 {
		return ignored, nil
	}
	var stdin bytes.Buffer
	for _, name := range paths {
		stdin.WriteString(name)
		stdin.WriteByte(0)
	}
	cmd := exec.CommandContext(ctx, gitread.Executable(), "-C", repo, "-c", "core.fsmonitor=false", "check-ignore", "-z", "--stdin")
	cmd.Stdin = &stdin
	var output boundedOutput
	cmd.Stdout = &output
	if err := procstat.Run(cmd, procstat.Git); err != nil {
		var exitError *exec.ExitError
		// Exit 1 is Git's documented "none of the paths are ignored".
		if errors.As(err, &exitError) && exitError.ExitCode() == 1 {
			return ignored, nil
		}
		return nil, fmt.Errorf("git check-ignore: %w", err)
	}
	for _, name := range bytes.Split(output.buffer.Bytes(), []byte{0}) {
		if len(name) != 0 {
			ignored[string(name)] = true
		}
	}
	return ignored, nil
}

type boundedOutput struct{ buffer bytes.Buffer }

func (b *boundedOutput) Write(data []byte) (int, error) {
	if b.buffer.Len()+len(data) > maxIgnoredOutputBytes {
		return 0, errors.New("git check-ignore output exceeds its limit")
	}
	return b.buffer.Write(data)
}
