package lint

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// fileState is what a write changes of a file: its size and modification
// time.
type fileState struct {
	size    int64
	modTime time.Time
}

// fileStates maps each regular file under a fixing pass's targets, in slash
// form relative to the directory the pass runs from, to its state.
type fileStates map[string]fileState

// unwatchedDirectories are the directories a fixing pass is never watched in:
// the dependencies, Git's own and Putnami's. Biome never formats a file under
// them, and walking node_modules would cost more than the lint.
var unwatchedDirectories = map[string]bool{
	"node_modules": true,
	".git":         true,
	".putnami":     true,
}

// statTargets records the state of every regular file the targets name or
// hold, relative to runDir, before or after a fixing Biome pass. Biome reports
// how many files it wrote, never which: the files whose size or modification
// time moved during the pass are the ones it wrote. It reads no file's bytes,
// enters no symbolic link and none of the unwatchedDirectories. A file it
// cannot stat is left out, so it is never named.
func statTargets(runDir string, targets []string) fileStates {
	states := fileStates{}
	var walk func(abs, rel string)
	walk = func(abs, rel string) {
		info, err := os.Lstat(abs)
		if err != nil {
			return
		}
		switch {
		case info.Mode().IsRegular():
			states[rel] = fileState{size: info.Size(), modTime: info.ModTime()}
		case info.IsDir():
			entries, err := os.ReadDir(abs)
			if err != nil {
				return
			}
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() && unwatchedDirectories[name] {
					continue
				}
				walk(filepath.Join(abs, name), path.Join(rel, name))
			}
		}
	}
	for _, target := range targets {
		if unwatchedDirectories[path.Base(target)] {
			continue
		}
		walk(filepath.Join(runDir, filepath.FromSlash(target)), path.Clean(target))
	}
	return states
}

// rewrittenFiles returns, sorted, the files of before whose state differs in
// after. A fixing pass rewrites files in place and creates none, so a file
// absent from either side is not named. A path is relative to workspaceRoot
// when it is set and the file lies under it, as a batch attributes its
// diagnostics, and relative to runDir otherwise.
func rewrittenFiles(runDir, workspaceRoot string, before, after fileStates) []string {
	var rewritten []string
	for file, state := range before {
		now, ok := after[file]
		if !ok || now.size == state.size && now.modTime.Equal(state.modTime) {
			continue
		}
		rewritten = append(rewritten, relativeToWorkspace(runDir, workspaceRoot, file))
	}
	sort.Strings(rewritten)
	return rewritten
}

func relativeToWorkspace(runDir, workspaceRoot, file string) string {
	if workspaceRoot == "" {
		return file
	}
	rel, err := filepath.Rel(filepath.Clean(workspaceRoot), filepath.Join(runDir, filepath.FromSlash(file)))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return file
	}
	return filepath.ToSlash(rel)
}
