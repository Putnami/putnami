package lifecycle

import (
	"fmt"
	"os"
	"sort"
	"strings"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// ProjectsList lists all projects in the workspace with their paths and tags.
// The warnings workspace.Load recorded go to warnings (nil reports none), so a
// name resolved from authored config alone is reported as such.
func ProjectsList(wsRoot string, cfg *wsproto.Config, outputFormat string, warnings *workspace.WarningReport) error {
	ws, err := workspace.Load(wsRoot)
	if err != nil {
		return fmt.Errorf("load workspace: %w", err)
	}
	warnings.Report(ws)

	projects := sortedProjects(ws.Projects)

	if protocolcli.OutputMode(outputFormat).IsStructured() {
		return shared.WriteResult(outputFormat, "projects list", projectsListData(projects), warnings.Envelope())
	}

	iox.Fprintln(os.Stdout)
	iox.Fprintf(os.Stdout, "  %-40s %-35s %s\n", "PROJECT", "NAME", "TAGS")
	iox.Fprintf(os.Stdout, "  %-40s %-35s %s\n", "-------", "----", "----")

	for _, p := range projects {
		tags := "-"
		if len(p.Tags) > 0 {
			tags = joinTags(p.Tags)
		}
		iox.Fprintf(os.Stdout, "  %-40s %-35s %s\n", p.ID, p.Name, tags)
	}
	iox.Fprintf(os.Stdout, "\n  %d projects\n\n", len(projects))
	return nil
}

// ProjectsDescribe shows detailed information about a specific project. The
// warnings workspace.Load recorded go to warnings (nil reports none).
func ProjectsDescribe(wsRoot string, cfg *wsproto.Config, args []string, outputFormat string, warnings *workspace.WarningReport) error {
	if len(args) < 1 {
		return cmderr.Usagef("project name required: projects describe <name>")
	}
	projectName := args[0]

	ws, err := workspace.Load(wsRoot)
	if err != nil {
		return fmt.Errorf("load workspace: %w", err)
	}
	warnings.Report(ws)

	proj := ws.ProjectByID(projectName)
	if proj == nil {
		proj = ws.ProjectByName(projectName)
	}
	if proj == nil {
		return cmderr.Classify(fmt.Errorf("project not found: %s", projectName), cmderr.ErrNotFound)
	}

	if protocolcli.OutputMode(outputFormat).IsStructured() {
		return shared.WriteResult(outputFormat, "projects describe", projectDetailFor(ws, proj), warnings.Envelope())
	}

	iox.Fprintln(os.Stdout)
	iox.Fprintf(os.Stdout, "  Project:      %s\n", proj.ID)
	iox.Fprintf(os.Stdout, "  Name:         %s\n", proj.Name)
	iox.Fprintf(os.Stdout, "  Path:         %s\n", proj.Path)
	if proj.Version != "" {
		iox.Fprintf(os.Stdout, "  Version:      %s\n", proj.Version)
	}
	if len(proj.Tags) > 0 {
		iox.Fprintf(os.Stdout, "  Tags:         %s\n", joinTags(proj.Tags))
	}

	if len(proj.Dependencies) > 0 {
		iox.Fprintf(os.Stdout, "  Dependencies: %s\n", strings.Join(proj.Dependencies, ", "))
	}

	if len(proj.Extensions) > 0 {
		iox.Fprintf(os.Stdout, "  Extensions:   %s\n", strings.Join(proj.Extensions, ", "))
	}

	if len(proj.Publish) > 0 {
		iox.Fprintf(os.Stdout, "  Publish:      %s\n", strings.Join(proj.Publish, ", "))
	}

	// Show dependents
	dependents := ws.Graph.DependentsOf(proj.ID)
	if len(dependents) > 0 {
		iox.Fprintf(os.Stdout, "  Dependents:   %s\n", strings.Join(dependents, ", "))
	}

	// Declared `jobs` entries are listed, not described: the key is accepted by
	// the parser and then ignored, so printing a kind/command would advertise an
	// execution contract that no plan ever honors. Reported on presence, like the
	// loader warning — an empty block still declares the ignored surface, and
	// describe is where an operator looks to find out why their config does
	// nothing.
	if proj.Config != nil && proj.Config.Jobs != nil {
		jobNames := make([]string, 0, len(proj.Config.Jobs))
		for jobName := range proj.Config.Jobs {
			jobNames = append(jobNames, jobName)
		}
		sort.Strings(jobNames)
		if len(jobNames) == 0 {
			iox.Fprintln(os.Stdout, "  Jobs:         (declared but empty; ignored either way)")
		} else {
			iox.Fprintf(os.Stdout, "  Jobs:         %s (declared but ignored)\n", strings.Join(jobNames, ", "))
		}
	}

	iox.Fprintln(os.Stdout)
	return nil
}

// --- structured result data ---

// projectEntry is one project of the projects list result.
type projectEntry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version,omitempty"`
	Path         string   `json:"path"`
	Tags         []string `json:"tags,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
}

// projectsListData is the data of the projects list result: one entry per
// project, in the listing order.
func projectsListData(projects []*workspacemodel.Project) any {
	entries := make([]projectEntry, 0, len(projects))
	for _, p := range projects {
		entries = append(entries, projectEntry{
			ID:           p.ID,
			Name:         p.Name,
			Version:      p.Version,
			Path:         p.Path,
			Tags:         p.Tags,
			Dependencies: p.Dependencies,
		})
	}
	return shared.RecordsData(entries)
}

func sortedProjects(projects []*workspacemodel.Project) []*workspacemodel.Project {
	sorted := append([]*workspacemodel.Project(nil), projects...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Path < sorted[j].Path
	})
	return sorted
}

// projectDetail is the data of the projects describe result.
type projectDetail struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version,omitempty"`
	Path         string   `json:"path"`
	Tags         []string `json:"tags,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
	Dependents   []string `json:"dependents,omitempty"`
	Extensions   []string `json:"extensions,omitempty"`
	Publish      []string `json:"publish,omitempty"`
}

func projectDetailFor(ws *workspacemodel.Workspace, proj *workspacemodel.Project) projectDetail {
	return projectDetail{
		ID:           proj.ID,
		Name:         proj.Name,
		Version:      proj.Version,
		Path:         proj.Path,
		Tags:         proj.Tags,
		Dependencies: proj.Dependencies,
		Dependents:   ws.Graph.DependentsOf(proj.ID),
		Extensions:   proj.Extensions,
		Publish:      proj.Publish,
	}
}
