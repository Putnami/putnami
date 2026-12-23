package extensions

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/agentartifacts"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jsonutil"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// removeLeftovers drops what the workspace still holds of the extensions
// names once they are no longer declared: the agent content materialized for
// each, the includes that only their recorded answers described, those
// answers in the workspace index, and the includes of folders that are gone.
// Each step reports what it removed on out.
func removeLeftovers(wsRoot string, names []string, out io.Writer) error {
	for _, name := range names {
		if err := retireAgentContent(wsRoot, name, out); err != nil {
			return err
		}
	}
	if err := dropProviderAnswers(wsRoot, names, out); err != nil {
		return err
	}
	return dropMissingIncludes(wsRoot, out)
}

// dropMissingIncludes removes each include of the workspace file that names a
// folder which no longer exists: the index a command wrote after the folder
// was deleted, such as an app migrated away, no longer names it as the
// extension's.
func dropMissingIncludes(wsRoot string, out io.Writer) error {
	dropped, err := dropIncludes(wsRoot, func(dir string) bool {
		if strings.ContainsAny(dir, "*?[{!") {
			return false
		}
		_, err := os.Lstat(filepath.Join(wsRoot, filepath.FromSlash(dir)))
		return errors.Is(err, os.ErrNotExist)
	})
	if err != nil {
		return err
	}
	if len(dropped) > 0 {
		iox.Fprintf(out, "  ✓ Removed from includes in %s, as their folders no longer exist: %s\n", wsproto.WorkspaceConfigFilename, strings.Join(dropped, ", "))
	}
	return nil
}

// retireAgentContent deletes the agent content the workspace materialized for
// the extension name, unless the workspace still opts into it, and its
// ownership record. A file the user edited is kept and named.
func retireAgentContent(wsRoot, name string, out io.Writer) error {
	state, err := agentartifacts.LoadState(wsRoot, name)
	if err != nil {
		return fmt.Errorf("read the agent content record of %s: %w", name, err)
	}
	if state == nil || optsIntoAgentContent(wsRoot, name) {
		return nil
	}
	plan, err := agentartifacts.BuildRemovalPlan(wsRoot, state)
	if err != nil {
		return fmt.Errorf("plan the removal of the agent content of %s: %w", name, err)
	}
	released, err := agentartifacts.ApplyRemoval(wsRoot, plan)
	if err != nil {
		return fmt.Errorf("remove the agent content of %s: %w", name, err)
	}
	if err := agentartifacts.RemoveState(wsRoot, name); err != nil {
		return fmt.Errorf("remove the agent content record of %s: %w", name, err)
	}
	iox.Fprintf(out, "  ✓ Removed the agent content of %s: %d files\n", name, len(plan.Select(agentartifacts.ActionRemove)))
	if len(released) > 0 {
		iox.Fprintf(out, "    kept your edited files, no longer managed: %s\n", strings.Join(released, ", "))
	}
	return nil
}

// optsIntoAgentContent reports whether the workspace file still opts into
// the agent content of the extension name, such as when another key keeps
// it declared.
func optsIntoAgentContent(wsRoot, name string) bool {
	raw, err := jsonutil.ReadFile(wsproto.ResolveFile(wsRoot, wsproto.WorkspaceConfigFilename))
	if err != nil {
		// An unreadable config cannot say it no longer opts in: keep the files.
		return !errors.Is(err, os.ErrNotExist)
	}
	artifacts, _ := raw.Get("agentArtifacts")
	list, _ := artifacts.([]any)
	for _, entry := range list {
		text, _ := entry.(string)
		if rest, ok := strings.CutPrefix(strings.TrimSpace(text), extensionAgentContentPrefix); ok && strings.TrimSpace(rest) == name {
			return true
		}
	}
	return false
}

// dropProviderAnswers removes the answers the workspace index records for the
// extensions names, and each include of the workspace file that only those
// answers described and whose folder holds no putnami.json. The index is a
// record the next command writes again from the providers that remain, so it
// is deleted rather than edited: an edited record would no longer match its
// digests.
func dropProviderAnswers(wsRoot string, names []string, out io.Writer) error {
	snapshot, err := workspace.LoadSnapshot(wsRoot)
	if err != nil || snapshot == nil {
		// No record, or one the next command replaces anyway.
		return nil //nolint:nilerr // an unreadable index holds no answer to drop
	}
	var own, recorded []string
	others := map[string]bool{}
	for _, provider := range snapshot.Providers {
		removed := slices.Contains(names, provider.Extension)
		for _, project := range provider.Result.Projects {
			if removed {
				own = append(own, project.Path)
			} else {
				others[project.Path] = true
			}
		}
		if removed {
			recorded = append(recorded, provider.Extension)
		}
	}
	if len(recorded) == 0 {
		return nil
	}
	sort.Strings(recorded)
	name := strings.Join(recorded, ", ")
	var stale []string
	for _, dir := range own {
		if others[dir] || slices.Contains(stale, dir) {
			continue
		}
		if _, err := os.Stat(filepath.Join(wsRoot, filepath.FromSlash(dir), wsproto.ConfigFilename)); err == nil {
			continue
		}
		stale = append(stale, dir)
	}
	dropped, err := dropIncludes(wsRoot, func(dir string) bool { return slices.Contains(stale, dir) })
	if err != nil {
		return err
	}
	if err := os.Remove(workspace.SnapshotPath(wsRoot)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", workspace.WorkspaceIndexFilename, err)
	}
	iox.Fprintf(out, "  ✓ Dropped the answer of %s from %s\n", name, workspace.WorkspaceIndexFilename)
	if len(dropped) > 0 {
		iox.Fprintf(out, "  ✓ Removed from includes in %s, as only %s described them: %s\n", wsproto.WorkspaceConfigFilename, name, strings.Join(dropped, ", "))
	}
	return nil
}

// dropIncludes removes the entries of the workspace file's includes whose
// folder, spelled without ./, a leading or a trailing slash, drop reports, and
// answers those it removed, sorted.
func dropIncludes(wsRoot string, drop func(dir string) bool) ([]string, error) {
	file := wsproto.ResolveFile(wsRoot, wsproto.WorkspaceConfigFilename)
	raw, err := jsonutil.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", wsproto.WorkspaceConfigFilename, err)
	}
	current, _ := raw.Get("includes")
	list, ok := current.([]any)
	if !ok {
		return nil, nil
	}
	var dropped []string
	kept := slices.DeleteFunc(slices.Clone(list), func(entry any) bool {
		text, _ := entry.(string)
		clean := path.Clean(strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(text), "./"), "/"))
		if text != "" && drop(clean) {
			dropped = append(dropped, clean)
			return true
		}
		return false
	})
	if len(dropped) == 0 {
		return nil, nil
	}
	raw.Set("includes", kept)
	if err := jsonutil.WriteFile(file, raw); err != nil {
		return nil, fmt.Errorf("write %s: %w", wsproto.WorkspaceConfigFilename, err)
	}
	sort.Strings(dropped)
	return dropped, nil
}
