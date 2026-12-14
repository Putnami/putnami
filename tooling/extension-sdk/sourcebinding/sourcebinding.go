// Package sourcebinding reads one enumerated path of a project into the
// record a source-v1 binding hashes (go.putnami.dev/protocol/capabilities).
// The CLI and the extensions that compute a binding share it, because a
// binding one of them computes is compared with a binding the other recorded,
// possibly on another host: a record must not depend on which of them read it.
//
// Git enumerates the paths; the capabilities protocol owns exclusions,
// canonical ordering and hashing. This package decides only what one path
// contributes: its project-relative slash path, its source-v1 mode, and the
// digest of its working bytes, its symbolic link target, or its visible
// gitlink commit.
package sourcebinding

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	protocaps "go.putnami.dev/protocol/capabilities"
	"go.putnami.dev/sdk/extension/gitread"
)

// HostStatsExecBit reports whether the host file system stores the executable
// bit. Windows does not: every file stats without one there, so a tracked
// file takes its executable bit from the mode git records for it instead.
const HostStatsExecBit = runtime.GOOS != "windows"

// readFile and readlink read a path after Record stats it. They are variables
// so a test can remove the path between the stat and the read.
var (
	readFile = os.ReadFile
	readlink = os.Readlink
)

// RunGit runs git with args in dir and returns its standard output.
type RunGit func(dir string, args ...string) (string, error)

// Record reads repoPath, a path git enumerated under repoRoot, into the
// source-v1 record of the project at projectRoot. indexMode and objectID are
// the mode and object git's index records for a tracked path; an untracked
// path passes both empty. statsExecBit selects where a regular file's
// executable bit comes from (see FileMode); pass HostStatsExecBit. The second
// result is false for a path that contributes nothing: a directory, or a file
// that is deleted before Record reads it, even after Record stats it. runGit
// reads a gitlink's visible commit.
func Record(runGit RunGit, repoRoot, projectRoot, repoPath, indexMode, objectID string, statsExecBit bool) (protocaps.SourceBindingFile, bool, error) {
	return RecordThrough(nil, runGit, repoRoot, projectRoot, repoPath, indexMode, objectID, statsExecBit)
}

// DigestFile answers the raw SHA-256 of the regular file at absPath. read
// reads the file and returns that digest; an implementation either calls it
// or answers a digest it recorded for the same content, such as one a file
// index keeps by the file's stat. An error read returns is returned as is.
type DigestFile func(absPath string, read func() ([]byte, error)) ([]byte, error)

// RecordThrough is Record where a regular file's digest is answered by
// digest; a nil digest reads the file. The record is the same either way: a
// DigestFile answers the digest of the bytes read would read.
func RecordThrough(digest DigestFile, runGit RunGit, repoRoot, projectRoot, repoPath, indexMode, objectID string, statsExecBit bool) (protocaps.SourceBindingFile, bool, error) {
	absPath := filepath.Join(repoRoot, filepath.FromSlash(repoPath))
	projectRel, err := filepath.Rel(projectRoot, absPath)
	if err != nil || projectRel == ".." || strings.HasPrefix(projectRel, ".."+string(filepath.Separator)) {
		return protocaps.SourceBindingFile{}, false, fmt.Errorf("source path %q escapes project root", repoPath)
	}
	path := filepath.ToSlash(projectRel)
	info, err := os.Lstat(absPath)
	if os.IsNotExist(err) {
		return protocaps.SourceBindingFile{}, false, nil
	}
	if err != nil {
		return protocaps.SourceBindingFile{}, false, fmt.Errorf("inspect source path %q: %w", repoPath, err)
	}
	if indexMode == string(protocaps.SourceModeGitlink) {
		if !info.IsDir() {
			return protocaps.SourceBindingFile{}, false, fmt.Errorf("tracked gitlink %q is not a directory", repoPath)
		}
		visibleObjectID := strings.ToLower(objectID)
		top, topErr := runGit(absPath, "rev-parse", "--show-toplevel")
		if topErr == nil {
			resolvedTop, resolveErr := filepath.Abs(strings.TrimSpace(top))
			exactWorktree := resolveErr == nil && sameResolvedPath(resolvedTop, absPath)
			if !exactWorktree {
				entries, readErr := os.ReadDir(absPath)
				if readErr != nil || len(entries) != 0 {
					return protocaps.SourceBindingFile{}, false, fmt.Errorf("tracked gitlink %q does not contain its own exact Git worktree", repoPath)
				}
				return protocaps.SourceBindingFile{Path: path, Mode: protocaps.SourceModeGitlink, Digest: "git:" + visibleObjectID}, true, nil
			}
			head, headErr := runGit(absPath, "rev-parse", "HEAD")
			if headErr != nil || !gitread.ValidObjectID(strings.TrimSpace(head)) {
				return protocaps.SourceBindingFile{}, false, fmt.Errorf("resolve visible gitlink commit %q", repoPath)
			}
			visibleObjectID = strings.ToLower(strings.TrimSpace(head))
		} else {
			entries, readErr := os.ReadDir(absPath)
			if readErr != nil || len(entries) != 0 {
				return protocaps.SourceBindingFile{}, false, fmt.Errorf("tracked gitlink %q has no exact nested Git worktree", repoPath)
			}
		}
		return protocaps.SourceBindingFile{Path: path, Mode: protocaps.SourceModeGitlink, Digest: "git:" + visibleObjectID}, true, nil
	}

	if info.IsDir() {
		return protocaps.SourceBindingFile{}, false, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, readErr := readlink(absPath)
		if os.IsNotExist(readErr) {
			return protocaps.SourceBindingFile{}, false, nil
		}
		if readErr != nil {
			return protocaps.SourceBindingFile{}, false, fmt.Errorf("read source symlink %q: %w", repoPath, readErr)
		}
		return protocaps.SourceBindingFile{Path: path, Mode: protocaps.SourceModeSymlink, Digest: protocaps.SourceDigest([]byte(target))}, true, nil
	}
	if !info.Mode().IsRegular() {
		return protocaps.SourceBindingFile{}, false, fmt.Errorf("source path %q has unsupported mode %s", repoPath, info.Mode())
	}
	read := func() ([]byte, error) {
		data, err := readFile(absPath)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		return sum[:], nil
	}
	var sum []byte
	if digest == nil {
		sum, err = read()
	} else {
		sum, err = digest(absPath, read)
	}
	if os.IsNotExist(err) {
		return protocaps.SourceBindingFile{}, false, nil
	}
	if err != nil {
		return protocaps.SourceBindingFile{}, false, fmt.Errorf("read source path %q: %w", repoPath, err)
	}
	if len(sum) != sha256.Size {
		return protocaps.SourceBindingFile{}, false, fmt.Errorf("digest source path %q: %d bytes, want %d", repoPath, len(sum), sha256.Size)
	}
	mode := FileMode(info.Mode(), indexMode, statsExecBit)
	return protocaps.SourceBindingFile{Path: path, Mode: mode, Digest: "sha256:" + hex.EncodeToString(sum)}, true, nil
}

// FileMode is the source-v1 mode of a regular file. When the host stats the
// executable bit, perm decides. Otherwise a tracked file is executable exactly
// when indexMode, the mode git records for it, is executable, and an
// untracked file, which has no indexMode, is regular.
func FileMode(perm os.FileMode, indexMode string, statsExecBit bool) protocaps.SourceFileMode {
	executable := perm&0o111 != 0
	if !statsExecBit {
		executable = indexMode == string(protocaps.SourceModeExecutable)
	}
	if executable {
		return protocaps.SourceModeExecutable
	}
	return protocaps.SourceModeRegular
}

func sameResolvedPath(left, right string) bool {
	leftResolved, leftErr := filepath.EvalSymlinks(left)
	rightResolved, rightErr := filepath.EvalSymlinks(right)
	if leftErr == nil && rightErr == nil {
		return filepath.Clean(leftResolved) == filepath.Clean(rightResolved)
	}
	return filepath.Clean(left) == filepath.Clean(right)
}

// IndexEntry is one entry git ls-files --stage lists: its mode, object, stage
// and repository-relative slash path.
type IndexEntry struct {
	Mode, ObjectID, Stage, Path string
}

// Roots resolves repoRoot and projectRoot to absolute paths and returns the
// project root with its slash path relative to the repository. It refuses a
// project root outside the repository, or one that cannot be inspected.
func Roots(repoRoot, projectRoot string) (absProjectRoot, projectRel string, err error) {
	repoRoot, err = filepath.Abs(repoRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve repository root: %w", err)
	}
	projectRoot, err = filepath.Abs(projectRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve project root: %w", err)
	}
	rel, err := filepath.Rel(repoRoot, projectRoot)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("project root %q is outside repository root", projectRoot)
	}
	if _, err := os.Stat(projectRoot); err != nil {
		return "", "", fmt.Errorf("inspect project root: %w", err)
	}
	return projectRoot, filepath.ToSlash(rel), nil
}

// Project computes the source-v1 binding of the project at projectRoot in the
// current worktree of repoRoot, from what Git enumerated there: tracked, the
// index entries, and untracked, the non-ignored untracked paths. Entries
// outside the project are ignored, so a caller may pass the enumeration of
// the whole repository. Working bytes win over index bytes, deleted files are
// absent, a path both tracked and untracked counts once, and an unmerged
// index entry under the project is refused. digest and runGit are passed to
// RecordThrough for each path; pass HostStatsExecBit as statsExecBit.
//
// The CLI and the extensions compute a worktree binding through this one
// function, so that a binding one of them records is the binding the other
// computes.
func Project(digest DigestFile, runGit RunGit, repoRoot, projectRoot string, tracked []IndexEntry, untracked []string, statsExecBit bool) (string, error) {
	projectRoot, projectRel, err := Roots(repoRoot, projectRoot)
	if err != nil {
		return "", err
	}
	repoRoot, err = filepath.Abs(repoRoot)
	if err != nil {
		return "", fmt.Errorf("resolve repository root: %w", err)
	}
	contains := func(repoPath string) bool {
		return projectRel == "." || repoPath == projectRel || strings.HasPrefix(repoPath, projectRel+"/")
	}
	records := make([]protocaps.SourceBindingFile, 0)
	seen := make(map[string]bool)
	for _, entry := range tracked {
		if !contains(entry.Path) {
			continue
		}
		if entry.Stage != "0" {
			return "", fmt.Errorf("enumerate tracked project source: unmerged index stage %s for %q", entry.Stage, entry.Path)
		}
		record, exists, err := RecordThrough(digest, runGit, repoRoot, projectRoot, entry.Path, entry.Mode, entry.ObjectID, statsExecBit)
		if err != nil {
			return "", err
		}
		if exists {
			records = append(records, record)
			seen[record.Path] = true
		}
	}
	for _, repoPath := range untracked {
		if !contains(repoPath) {
			continue
		}
		record, exists, err := RecordThrough(digest, runGit, repoRoot, projectRoot, repoPath, "", "", statsExecBit)
		if err != nil {
			return "", err
		}
		if exists && !seen[record.Path] {
			records = append(records, record)
			seen[record.Path] = true
		}
	}
	binding, err := protocaps.ComputeSourceBinding(records)
	if err != nil {
		return "", fmt.Errorf("compute project source binding: %w", err)
	}
	return binding, nil
}
