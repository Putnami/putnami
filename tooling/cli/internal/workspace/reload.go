package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
)

// ReloadProjects is the workspace a load of held's root computes after the
// project configuration files changed, absolute paths, changed, read again
// alone. Every other project is a copy of held's, which is never mutated: a
// held plan's jobs point at its projects. The rest is computed in memory as a
// load computes it: the contract bindings, the checks, the recorded provider
// view, the warnings and the registries; it reads the workspace index, as a
// load does, and keeps held's configuration and scope index, which no changed
// file moves. A later Load of the root returns it, as it returns what a load
// computed.
//
// It returns an error, and the caller loads the workspace, when a changed
// path is not the configuration of one project only: a file that is not a
// project's putnami.json, the configuration of an activated scope or of a
// directory above another project (a scope its projects inherit), one that
// now declares includes (an autonomous scope), and one that makes a project a
// client of a contract when held read none.
func ReloadProjects(held *workspacemodel.Workspace, changed []string) (*workspacemodel.Workspace, error) {
	if held == nil {
		return nil, fmt.Errorf("no workspace is held")
	}
	root := held.Root
	byPath := make(map[string]int, len(held.Projects))
	for i, project := range held.Projects {
		byPath[filepath.Clean(filepath.Join(root, filepath.FromSlash(project.Path)))] = i
	}
	reloaded := make(map[int]*workspacemodel.Project, len(changed))
	for _, path := range changed {
		path = filepath.Clean(path)
		if filepath.Base(path) != wsproto.ConfigFilename {
			return nil, fmt.Errorf("%s is not a project configuration", path)
		}
		dir := filepath.Dir(path)
		i, ok := byPath[dir]
		if !ok {
			return nil, fmt.Errorf("%s configures no project", path)
		}
		project, err := reloadProject(held, held.Projects[i], dir)
		if err != nil {
			return nil, err
		}
		reloaded[i] = project
	}
	projects := make([]*workspacemodel.Project, len(held.Projects))
	for i, project := range held.Projects {
		if fresh, ok := reloaded[i]; ok {
			projects[i] = fresh
			continue
		}
		copied := *project
		projects[i] = &copied
	}
	if err := rebindContracts(held, projects); err != nil {
		return nil, err
	}
	projectsReloaded.Add(int64(len(reloaded)))
	index := snapshotIdentity(root)
	ws, err := assembleLoaded(root, held.Config, projects, func() (*wsproto.ScopeIndex, error) {
		return held.ScopeIndex, nil
	})
	if err != nil {
		return nil, err
	}
	// A later Load of the run takes it, as it takes what a load computed.
	if index.same(snapshotIdentity(root)) {
		loadCache.Store(loadKey(root), loadCacheEntry{workspace: ws, index: index})
	}
	return ws, nil
}

// projectsReloaded counts the project configurations ReloadProjects read.
var projectsReloaded atomic.Int64

// ProjectsReloaded is the number of project configurations ReloadProjects
// read since the process started. A test reads it around a run.
func ProjectsReloaded() int64 { return projectsReloaded.Load() }

// reloadProject reads again the configuration of held's project at dir, or
// says why its change is not the project's alone.
func reloadProject(held *workspacemodel.Workspace, project *workspacemodel.Project, dir string) (*workspacemodel.Project, error) {
	if project.ActivatedScope || len(project.ScopeIncludes) > 0 {
		return nil, fmt.Errorf("%s configures a scope", dir)
	}
	prefix := project.Path + "/"
	for _, other := range held.Projects {
		if strings.HasPrefix(other.Path, prefix) || project.Path == "." && other != project {
			return nil, fmt.Errorf("%s configures a scope of %s", dir, other.Path)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, wsproto.ConfigFilename))
	if err != nil {
		return nil, err
	}
	var scope struct {
		Includes []string `json:"includes"`
	}
	if json.Unmarshal(data, &scope) == nil && len(scope.Includes) > 0 {
		return nil, fmt.Errorf("%s now declares includes", dir)
	}
	fresh := &workspacemodel.Project{
		ID:   project.ID,
		Path: project.Path,
		// The scope chain above the project and its line are read from the
		// configuration of the directories above it, which did not change.
		Scope: project.Scope,
		Line:  project.Line,
		// A committed contract is read at the project's path, which did not
		// change (rebindContracts).
		ContractServiceID: project.ContractServiceID,
		ContractPath:      project.ContractPath,
		ContractSHA256:    project.ContractSHA256,
	}
	fresh.Config, fresh.ConfigDiagnostics = wsproto.LoadProjectConfigWithDiagnostics(dir)
	workspacemodel.ResolveProjectIdentity(fresh, nil)
	return fresh, nil
}

// rebindContracts binds each generated client of projects as a load does
// (resolveContractBindings), from the committed contracts held read: a
// contract lies at its project's path, and a changed contract document plans
// the whole run. A load of a workspace with no client reads no contract, so
// a client held did not have is refused.
func rebindContracts(held *workspacemodel.Workspace, projects []*workspacemodel.Project) error {
	clients, heldClients := false, false
	for _, project := range held.Projects {
		heldClients = heldClients || generatedFromOf(project) != nil
	}
	for _, project := range projects {
		project.GeneratedClient = nil
		clients = clients || generatedFromOf(project) != nil
	}
	switch {
	case clients && !heldClients:
		return fmt.Errorf("a project became a client of a contract the held workspace did not read")
	case !clients:
		for _, project := range projects {
			project.ContractServiceID, project.ContractPath, project.ContractSHA256 = "", "", ""
		}
		return nil
	}
	providers := map[string][]*workspacemodel.Project{}
	for _, project := range projects {
		if project.ContractServiceID != "" {
			providers[project.ContractServiceID] = append(providers[project.ContractServiceID], project)
		}
	}
	for _, project := range projects {
		if from := generatedFromOf(project); from != nil {
			project.GeneratedClient = bindGeneratedClient(from, providers[from.Service])
		}
	}
	return nil
}
