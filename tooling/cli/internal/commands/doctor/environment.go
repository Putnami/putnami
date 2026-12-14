package doctor

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	extensionproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// environmentReport is what `putnami doctor --environment` prints: for each
// selected project, each applied extension, with what its environment catalog
// makes of the inherited environment.
type environmentReport struct {
	Projects []environmentProject `json:"projects"`
}

// environmentProject is one project of an environmentReport.
type environmentProject struct {
	Project    string                 `json:"project"`
	Extensions []environmentExtension `json:"extensions"`
}

// environmentExtension is what one extension's catalog makes of this
// process's environment for one project.
type environmentExtension struct {
	Extension string `json:"extension"`
	// NoCatalog is true when the extension declares no environment catalog:
	// its closed tasks receive no variable of their own.
	NoCatalog bool `json:"noCatalog,omitempty"`
	// Error is why the project's configuration of the extension's settings
	// cannot be read; the variables are then left out.
	Error        string                `json:"error,omitempty"`
	Variables    []EnvironmentVariable `json:"variables,omitempty"`
	MachineFiles []string              `json:"machineFiles,omitempty"`
	Unlocked     []unlockedSource      `json:"unlocked,omitempty"`
}

// EnvironmentVariable is one inherited variable the catalog classes. Line is
// the line to write instead, set only for a setting that contradicts the
// configuration.
type EnvironmentVariable struct {
	Name    string `json:"name"`
	Class   string `json:"class"`
	Outcome string `json:"outcome"`
	Line    string `json:"line,omitempty"`
}

// unlockedSource is an ecosystem of the catalog whose packages no lockfile of
// the project verifies.
type unlockedSource struct {
	Ecosystem string `json:"ecosystem"`
	Reason    string `json:"reason"`
}

// redacted replaces a value doctor never prints.
const redacted = "[redacted]"

// secretNameMarkers name the variables whose values doctor never prints,
// whatever their class.
var secretNameMarkers = []string{"TOKEN", "SECRET", "CREDENTIAL", "CAPABILITY", "PASSWORD", "BEARER", "KEY", "AUTHORIZATION"}

func secretName(name string) bool {
	upper := strings.ToUpper(name)
	for _, marker := range secretNameMarkers {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

// EnvironmentCommand is `putnami doctor --environment`: it reports, for the
// selected projects, what the extensions' catalogs make of this process's
// environment, and changes nothing.
func EnvironmentCommand(wsRoot string, args []string, globalProjects, outputFormat string) error {
	ws, err := workspace.Load(wsRoot)
	if err != nil {
		return fmt.Errorf("load workspace: %w", err)
	}
	projects, err := selectDoctorProjects(ws, args, globalProjects)
	if err != nil {
		return err
	}
	extensions, err := extension.DiscoverExtensions(ws.Root, ws.Config, ws.ProjectPaths())
	if err != nil {
		return fmt.Errorf("discover extensions: %w", err)
	}
	report := environmentRun(ws, projects, extensions, os.Environ())
	if protocolcli.OutputMode(outputFormat).IsStructured() {
		return shared.WriteResult(outputFormat, "doctor", report, nil)
	}
	writeEnvironment(iox.Stdout(), report)
	return nil
}

// environmentRun builds the report of projects under inherited, the
// environment a task would inherit.
func environmentRun(ws *workspacemodel.Workspace, projects []*workspacemodel.Project, extensions []*extensionmodel.ExtensionDescription, inherited []string) environmentReport {
	sorted := append([]*workspacemodel.Project(nil), projects...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	environ := append([]string(nil), inherited...)
	sort.Strings(environ)
	report := environmentReport{Projects: []environmentProject{}}
	for _, project := range sorted {
		entry := environmentProject{Project: project.ID}
		for _, ext := range extensions {
			if ext == nil || !appliesTo(ext, project) {
				continue
			}
			if ext.Environment == nil {
				entry.Extensions = append(entry.Extensions, environmentExtension{Extension: ext.Name, NoCatalog: true})
				continue
			}
			entry.Extensions = append(entry.Extensions, environmentOf(ws, project, ext, environ))
		}
		if len(entry.Extensions) > 0 {
			sort.Slice(entry.Extensions, func(i, j int) bool { return entry.Extensions[i].Extension < entry.Extensions[j].Extension })
			report.Projects = append(report.Projects, entry)
		}
	}
	return report
}

// appliesTo reports whether project names ext among its extensions or
// dependencies, by name or by its workspace path.
func appliesTo(ext *extensionmodel.ExtensionDescription, project *workspacemodel.Project) bool {
	id := ""
	if ext.RelPath != "" {
		id = wsproto.ProjectIDFromPath(ext.RelPath)
	}
	for _, refs := range [][]string{project.Extensions, project.Dependencies} {
		for _, ref := range refs {
			if ref == ext.Name || (id != "" && ref == id) {
				return true
			}
		}
	}
	return false
}

func environmentOf(ws *workspacemodel.Workspace, project *workspacemodel.Project, ext *extensionmodel.ExtensionDescription, environ []string) environmentExtension {
	catalog := ext.Environment
	out := environmentExtension{Extension: ext.Name}
	job := &jobmodel.ScheduledJob{Extension: ext, Project: project}
	configured, err := cachekey.ConfiguredSettings(ws, job)
	if err != nil {
		out.Error = err.Error()
	} else {
		for _, kv := range environ {
			name, value, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			variable, cataloged := catalog.Class(name)
			if !cataloged {
				continue
			}
			out.Variables = append(out.Variables, classify(ext, name, value, variable.Class, configured))
		}
	}
	out.MachineFiles = cachekey.ExistingMachineFiles(catalog, environ, ws.Root)
	out.Unlocked = unlockedSources(catalog, filepath.Join(ws.Root, filepath.FromSlash(project.Path)))
	return out
}

func classify(ext *extensionmodel.ExtensionDescription, name, value, class string, configured map[string]string) EnvironmentVariable {
	v := EnvironmentVariable{Name: name, Class: class}
	switch class {
	case extensionproto.EnvironmentClassSetting:
		refusals := toolchain.EnvironmentRefusals(ext, []string{name + "=" + value}, configured, []string{name})
		switch {
		case len(refusals) > 0:
			line := refusals[0]
			if secretName(name) && value != "" {
				line = strings.ReplaceAll(line, value, redacted)
			}
			v.Outcome, v.Line = "refused", line
		case value == "":
			v.Outcome = "empty; no value"
		default:
			shown := configured[name]
			if secretName(name) {
				shown = redacted
			}
			v.Outcome = "configured value \"" + shown + "\"; inherited value passes"
		}
	case extensionproto.EnvironmentClassMachine:
		v.Outcome = "passed, in the key"
	case extensionproto.EnvironmentClassSource, extensionproto.EnvironmentClassCredential:
		v.Outcome = "passed only to tasks that declare the network effect"
	default:
		v.Outcome = "passed"
	}
	return v
}

// unlockedSources returns each ecosystem of catalog whose packages no lockfile
// in projectDir verifies: the catalog declares that its lockfiles verify no
// bytes, or none of them exists.
func unlockedSources(catalog *extensionproto.EnvironmentCatalog, projectDir string) []unlockedSource {
	ecosystems := make([]string, 0, len(catalog.Sources))
	for ecosystem := range catalog.Sources {
		ecosystems = append(ecosystems, ecosystem)
	}
	sort.Strings(ecosystems)
	var out []unlockedSource
	for _, ecosystem := range ecosystems {
		source := catalog.Sources[ecosystem]
		lockfiles := strings.Join(source.Lockfiles, ", ")
		if source.Verifies == extensionproto.SourceVerifiesNone {
			if lockfiles == "" {
				lockfiles = "its lockfile"
			}
			out = append(out, unlockedSource{Ecosystem: ecosystem, Reason: "the catalog declares that " + lockfiles + " verifies no bytes"})
			continue
		}
		if !anyExists(projectDir, source.Lockfiles) {
			reason := "the catalog names no lockfile"
			if lockfiles != "" {
				reason = "none of " + lockfiles + " exists in the project"
			}
			out = append(out, unlockedSource{Ecosystem: ecosystem, Reason: reason})
		}
	}
	return out
}

func anyExists(dir string, globs []string) bool {
	for _, glob := range globs {
		matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(glob)))
		if err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}

// noCatalogLine says what a closed task of an extension without a catalog
// receives.
const noCatalogLine = "declares no environment catalog; its closed tasks receive only the machine base, " +
	"their env inputs, the project's envInputs and capabilities, TZ and LANG"

// writeEnvironment prints report for a person.
func writeEnvironment(out io.Writer, report environmentReport) {
	if len(report.Projects) == 0 {
		iox.Fprintln(out, "No selected project applies an extension.")
		return
	}
	for i, project := range report.Projects {
		if i > 0 {
			iox.Fprintln(out, "")
		}
		iox.Fprintln(out, project.Project)
		for _, ext := range project.Extensions {
			if ext.NoCatalog {
				iox.Fprintln(out, "  "+ext.Extension+": "+noCatalogLine)
				continue
			}
			iox.Fprintln(out, "  "+ext.Extension)
			if ext.Error != "" {
				iox.Fprintln(out, "    error: "+ext.Error)
			}
			for _, v := range ext.Variables {
				if v.Line != "" {
					iox.Fprintln(out, "    "+v.Name+" ("+v.Class+"): "+v.Line)
					continue
				}
				iox.Fprintln(out, "    "+v.Name+" ("+v.Class+"): "+v.Outcome)
			}
			for _, file := range ext.MachineFiles {
				iox.Fprintln(out, "    machine file: "+file)
			}
			for _, source := range ext.Unlocked {
				iox.Fprintln(out, "    unlocked: "+source.Ecosystem+" ("+source.Reason+"); its registry configuration is in the key of the tasks that resolve")
			}
		}
	}
}
