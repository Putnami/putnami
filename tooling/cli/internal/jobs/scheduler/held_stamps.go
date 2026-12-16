package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/sdk/extension/gitread"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
)

// A run's first plan brings each planned project's build stamp to the run's
// identity before it keys anything (prepareRun). After a run that moved the
// tree, a lint fix or a tidy that rewrote a tracked file, the next run finds
// the stamps naming the tree that run started from, and rewrites them. A
// machine worker holds a run only when the run wrote nothing in the worktree,
// so the run that rewrote the stamps was not held, and the worker settled it
// again in the background, a whole run.
//
// Those writes are the run's own: every key and every record the run leaves
// was computed after them, on the stamps they left. The worker therefore
// weighs them apart (machineproc.RunMemory.SeededStamps): a run whose only
// writes in the worktree are the stamps its first plan wrote, still holding
// what it wrote, is held at the journal past them.

// HeldStamps is the optional half of HeldRuns a worker that weighs the build
// stamps a run wrote implements: SeededStamps hands it the stamps a plan's
// prepareRun wrote in the workspace at root, absolute, each with the SHA-256
// of the bytes it left, hex.
type HeldStamps interface {
	SeededStamps(root string, stamps map[string]string)
}

// existingStamps are the build stamps of the projects of planned that stand,
// in a machine worker, before prepareRun writes them; nil elsewhere.
func (s *Scheduler) existingStamps(planned []*jobmodel.ScheduledJob) map[string]bool {
	if s.servedEntries == nil || s.answerOnly != nil || s.ws == nil {
		return nil
	}
	existed := map[string]bool{}
	for _, job := range planned {
		if job == nil || job.Project == nil {
			continue
		}
		path := filepath.Join(s.ws.Root, job.Project.Path, filepath.FromSlash(versionStampRelPath))
		if _, err := os.Lstat(path); err == nil {
			existed[path] = true
		}
	}
	return existed
}

// reportSeededStamps hands the worker serving the run the stamps prepareRun
// wrote over a stamp that stood before, existed. It leaves out a stamp the
// write created: one Git does not ignore moves Git's status from clean to
// dirty, which the version snapshot a held run reuses reads. It leaves out a
// stamp the Git index tracks: Git's status and diff read it too. It reports
// nothing when the index cannot be read, and the worker then weighs every
// stamp write as a write in the worktree.
func (s *Scheduler) reportSeededStamps(paths []string, existed map[string]bool) {
	if len(paths) == 0 || s.ws == nil || s.answerOnly != nil {
		return
	}
	memory, ok := servedHeldRuns().(HeldStamps)
	if !ok {
		return
	}
	tracked, err := s.trackedIndexPaths(s.ws.Root)
	var unmanaged *gitread.UnmanagedError
	if errors.As(err, &unmanaged) {
		if _, inside := putnamigit.WorkTreeEntry(s.ws.Root); !inside || errors.Is(err, gitread.ErrNoProgram) {
			tracked, err = nil, nil
		}
	}
	if err != nil {
		return
	}
	isTracked := make(map[string]bool, len(tracked))
	for _, path := range tracked {
		isTracked[path] = true
	}
	stamps := make(map[string]string, len(paths))
	for _, path := range paths {
		rel, err := filepath.Rel(s.ws.Root, path)
		if err != nil || !existed[path] || isTracked[filepath.ToSlash(rel)] {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		stamps[path] = hex.EncodeToString(sum[:])
	}
	if len(stamps) > 0 {
		memory.SeededStamps(s.ws.Root, stamps)
	}
}
