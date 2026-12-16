package cachekey

import (
	"fmt"
	"path/filepath"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
)

// releaseBaselineIdentity resolves the releaseBaseline runtime input of a task
// that declared it into its `name=value` cache-key pair, and answers "" for a
// task that did not.
//
// The value is the project's release baseline under its version line's tag
// pattern (putnamigit.ReadReleaseBaseline): the repository state, the pattern,
// the tag of the line's last release, the object that tag holds at the project
// directory, and whether a commit since the tag that touches the project
// declares a breaking change. It names no commit HEAD reaches, no ref and no
// path, so a branch and its squash merge share the key when the squash message
// declares the same break, and every input of a verdict that compares the
// working tree with the last release moves it: a squash title that adds or
// drops the breaking marker moves it too.
//
// A git failure is the key's error, so the task fails before it runs instead
// of keying a verdict to a baseline nobody read; where Git manages no root,
// the task runs without the cache (unmanagedGitRead). One run reads each project's
// baseline once.
func releaseBaselineIdentity(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, cache *store.CacheManager) (string, error) {
	if !DeclaresRuntimeInput(job, extproto.RuntimeInputReleaseBaseline) {
		return "", nil
	}
	if job.Project == nil {
		return "", fmt.Errorf("the %s input needs a project", extproto.RuntimeInputReleaseBaseline)
	}
	dir := filepath.Join(ws.Root, job.Project.Path)
	pattern := LineTagPattern(ws, job.Project.Line)
	// The run's tree facts read it, so the job context carries the baseline
	// this key holds.
	baseline, err := RunTreeFacts(cache, ws.Root).ReleaseBaseline(dir, pattern)
	if err != nil {
		return "", unmanagedGitRead(ws, cache, fmt.Errorf("read the release baseline of %s: %w", job.Project.Name, err))
	}
	return extproto.RuntimeInputReleaseBaseline + "=" + baseline.Value(), nil
}

// LineTagPattern is the tag pattern of a version line: the one the line's scope
// declares, or the default for its scope path. "" is the root line.
func LineTagPattern(ws *workspacemodel.Workspace, line string) string {
	if pattern, ok := ws.Lines[line]; ok {
		return pattern
	}
	return wsproto.LineTagPattern(line, nil)
}
