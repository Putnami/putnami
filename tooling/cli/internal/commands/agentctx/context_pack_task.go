package agentctx

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// A task of a project is a learning page one of its @putnami packages ships:
// the task <name> is the page doc/build-a-<name>.md of the package, found
// where the package's AI.md is (frameworkReferenceResolver). `context pack
// --task <name>` prints that page and the references beside it, in one
// bounded output.

const (
	taskPageDir    = "doc"
	taskPagePrefix = "build-a-"
	taskPageSuffix = ".md"
	// TaskPackMaxBytes bounds the text a task pack prints. The footer is cut
	// to stay under it; a page that alone exceeds it is printed whole,
	// without the footer, with a warning.
	TaskPackMaxBytes = 15 * 1024
	// installedSkillsDir is where installed agent skills live, each in
	// <name>/SKILL.md, from the workspace root.
	installedSkillsDir = ".agents/skills"
	skillFile          = "SKILL.md"
)

// TaskPage is the learning page of one task a project's packages ship.
type TaskPage struct {
	// Task is the task name, such as web-app.
	Task string `json:"task"`
	// Package is the @putnami package that ships the page.
	Package string `json:"package"`
	// Path is the workspace-relative path of the page.
	Path string `json:"path"`
}

// InstalledSkill is one skill installed under .agents/skills.
type InstalledSkill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Path is the workspace-relative path of its SKILL.md.
	Path string `json:"path"`
}

// ProjectGuide is what a project offers an agent to read: the tasks its
// @putnami packages ship, the skills installed in the workspace, and the
// AI.md of each @putnami package it depends on.
type ProjectGuide struct {
	// Project is the workspace project id.
	Project string
	// Dependencies are the @putnami packages the project depends on.
	Dependencies []string
	Tasks        []TaskPage
	Skills       []InstalledSkill
	AIDocs       []frameworkReference
	// DocDirs maps a package to the workspace-relative doc/ directory of the
	// copy its AI.md resolves to, for the packages that ship one.
	DocDirs map[string]string
}

// taskPackSource is one file a task pack prints.
type taskPackSource struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}

// taskPackReport is the machine-readable result of `context pack --task`.
type taskPackReport struct {
	Task    string           `json:"task"`
	Project string           `json:"project"`
	Sources []taskPackSource `json:"sources"`
	// Content is the text the command prints without --output: the page,
	// then the footer of references.
	Content string `json:"content"`
	// Warnings names what the output leaves out, such as the references
	// of a page that alone exceeds TaskPackMaxBytes.
	Warnings []string `json:"warnings,omitempty"`
}

// packageDir returns the absolute directory of a package for the project at
// projDir, in the order resolve reads its AI.md, or "" when none exists.
func (r *frameworkReferenceResolver) packageDir(projDir, name string) string {
	for _, dir := range r.candidates(projDir, name) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

// tasks returns the task pages the @putnami packages of the project at
// projDir ship, sorted by task. When two packages ship the same task, the
// first package by name wins.
func (r *frameworkReferenceResolver) tasks(projDir string) []TaskPage {
	seen := map[string]bool{}
	var pages []TaskPage
	for _, name := range frameworkDependencies(readPackageManifest(projDir)) {
		dir := r.packageDir(projDir, name)
		if dir == "" {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(dir, taskPageDir, taskPagePrefix+"*"+taskPageSuffix))
		sort.Strings(matches)
		for _, abs := range matches {
			task := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(abs), taskPagePrefix), taskPageSuffix)
			if task == "" || seen[task] {
				continue
			}
			rel, err := filepath.Rel(r.root, abs)
			if err != nil {
				continue
			}
			seen[task] = true
			pages = append(pages, TaskPage{Task: task, Package: name, Path: filepath.ToSlash(rel)})
		}
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].Task < pages[j].Task })
	return pages
}

// InstalledSkills returns the skills installed under .agents/skills of the
// workspace at root, sorted by name.
func InstalledSkills(root string) []InstalledSkill {
	return installedSkills(root)
}

// installedSkills returns the skills installed under .agents/skills of the
// workspace at root, sorted by name, with the description their SKILL.md
// front matter declares.
func installedSkills(root string) []InstalledSkill {
	matches, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(installedSkillsDir), "*", skillFile))
	sort.Strings(matches)
	skills := make([]InstalledSkill, 0, len(matches))
	for _, abs := range matches {
		name := filepath.Base(filepath.Dir(abs))
		skills = append(skills, InstalledSkill{
			Name:        name,
			Description: skillDescription(abs),
			Path:        installedSkillsDir + "/" + name + "/" + skillFile,
		})
	}
	return skills
}

// skillDescription returns the description of a SKILL.md front matter, or ""
// when it declares none.
func skillDescription(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "---" {
		return ""
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "---" {
			return ""
		}
		if value, ok := strings.CutPrefix(line, "description:"); ok {
			return strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return ""
}

// guide returns the guide of project p.
func (r *frameworkReferenceResolver) guide(p *workspacemodel.Project) (ProjectGuide, error) {
	projDir := filepath.Join(r.root, p.Path)
	refs, err := r.references(p)
	if err != nil {
		return ProjectGuide{}, err
	}
	docDirs := map[string]string{}
	for _, ref := range refs {
		dir := filepath.Join(r.root, filepath.FromSlash(filepath.Dir(ref.Path)), taskPageDir)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			docDirs[ref.Package] = filepath.ToSlash(filepath.Dir(ref.Path)) + "/" + taskPageDir + "/"
		}
	}
	return ProjectGuide{
		Project:      p.ID,
		Dependencies: frameworkDependencies(readPackageManifest(projDir)),
		Tasks:        r.tasks(projDir),
		Skills:       installedSkills(r.root),
		AIDocs:       refs,
		DocDirs:      docDirs,
	}, nil
}

// ProjectGuideOf returns the guide of the project at the workspace-relative
// path projectPath of the workspace at wsRoot.
func ProjectGuideOf(wsRoot, projectPath string) (ProjectGuide, error) {
	workspace.InvalidateLoadCache(wsRoot)
	ws, err := workspace.Load(wsRoot)
	if err != nil {
		return ProjectGuide{}, fmt.Errorf("load workspace: %w", err)
	}
	want := filepath.ToSlash(filepath.Clean(projectPath))
	for _, p := range ws.Projects {
		if filepath.ToSlash(filepath.Clean(p.Path)) == want {
			return newFrameworkReferenceResolver(ws).guide(p)
		}
	}
	return ProjectGuide{}, cmderr.NotFoundf("no project at %s", projectPath)
}

// TaskPackCommand returns the one-line command that packs task for the
// project named project.
func TaskPackCommand(task, project string) string {
	return "putnami context pack --task " + task + " --project " + project
}

// parseTaskFlag returns the --task value of args and whether the flag is
// present. A present flag with no value returns "" and true.
func parseTaskFlag(args []string) (string, bool) {
	for i, arg := range args {
		if arg == "--task" {
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				return args[i+1], true
			}
			return "", true
		}
		if v, ok := strings.CutPrefix(arg, "--task="); ok {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// taskNames lists the task names of pages, joined for a message.
func taskNames(pages []TaskPage) string {
	names := make([]string, len(pages))
	for i, page := range pages {
		names[i] = page.Task
	}
	return strings.Join(names, ", ")
}

// findTask returns the page of task among pages.
func findTask(pages []TaskPage, task string) (TaskPage, bool) {
	for _, page := range pages {
		if page.Task == task {
			return page, true
		}
	}
	return TaskPage{}, false
}

// selectTaskProject returns the project a task pack reads and its guide: the
// project --project names, otherwise the one project whose packages ship the
// task.
func selectTaskProject(ws *workspacemodel.Workspace, resolver *frameworkReferenceResolver, args []string, task string) (*workspacemodel.Project, ProjectGuide, error) {
	selector, err := shared.ParseProjectFlag(args)
	if err != nil {
		return nil, ProjectGuide{}, err
	}
	if selector != "" {
		proj := shared.ResolveProjectSelector(ws, selector)
		if proj == nil {
			return nil, ProjectGuide{}, cmderr.NotFoundf("project not found: %s", selector)
		}
		guide, err := resolver.guide(proj)
		return proj, guide, err
	}
	projects := append([]*workspacemodel.Project(nil), ws.Projects...)
	sort.Slice(projects, func(i, j int) bool { return projects[i].ID < projects[j].ID })
	var shipping []*workspacemodel.Project
	shippers := map[string][]string{}
	for _, p := range projects {
		pages := resolver.tasks(filepath.Join(ws.Root, p.Path))
		if _, ok := findTask(pages, task); ok && task != "" {
			shipping = append(shipping, p)
		}
		for _, page := range pages {
			shippers[page.Task] = append(shippers[page.Task], p.Name)
		}
	}
	available := make([]string, 0, len(shippers))
	for name, names := range shippers {
		if len(names) == 1 {
			available = append(available, name+" (--project "+names[0]+")")
			continue
		}
		available = append(available, fmt.Sprintf("%s (%d projects)", name, len(names)))
	}
	sort.Strings(available)
	switch len(shipping) {
	case 1:
		guide, err := resolver.guide(shipping[0])
		return shipping[0], guide, err
	case 0:
		if len(available) == 0 {
			return nil, ProjectGuide{}, protocolcli.WithNext(
				cmderr.NotFoundf("no project of this workspace depends on a @putnami package that ships a %s%s<name>%s page", taskPageDir+"/", taskPagePrefix, taskPageSuffix),
				"putnami install")
		}
		return nil, ProjectGuide{}, cmderr.NotFoundf("%s: the tasks this workspace's projects ship are %s", unknownTask(task), strings.Join(available, ", "))
	default:
		names := make([]string, len(shipping))
		for i, p := range shipping {
			names[i] = p.Name
		}
		return nil, ProjectGuide{}, cmderr.Usagef("the projects %s ship the task %s: pass --project <p>", strings.Join(names, ", "), task)
	}
}

// unknownTask is the head of the error for a task no package ships.
func unknownTask(task string) string {
	return "no task " + task
}

// taskFooter renders the references printed after a task's page, one line
// each, under a heading.
func taskFooter(guide ProjectGuide, project string) []string {
	lines := []string{"", "---", "", "References of " + project + " (paths from the workspace root):"}
	for _, ref := range guide.AIDocs {
		line := "- " + ref.Package + ": " + ref.Path + fmt.Sprintf(" (%d tokens)", ref.Tokens.Estimated)
		if dir, ok := guide.DocDirs[ref.Package]; ok {
			line += ", guides under " + dir
		}
		lines = append(lines, line)
	}
	if len(guide.Skills) > 0 {
		names := make([]string, len(guide.Skills))
		for i, skill := range guide.Skills {
			names[i] = skill.Name
		}
		lines = append(lines, "- Skills: "+installedSkillsDir+"/<name>/"+skillFile+" for "+strings.Join(names, ", "))
	}
	if len(guide.Tasks) > 1 {
		lines = append(lines, "- Other tasks: "+TaskPackCommand("<name>", project)+" for "+taskNames(guide.Tasks))
	}
	return lines
}

// boundTaskContent joins page and footer within TaskPackMaxBytes. Footer
// lines are dropped from the end, with a line that says how many were cut;
// the page is kept whole. pageOnly reports a page that alone exceeds the
// bound, which is printed whole without the footer.
func boundTaskContent(page string, footer []string, project string) (content string, pageOnly bool) {
	if !strings.HasSuffix(page, "\n") {
		page += "\n"
	}
	join := func(lines []string) string {
		if len(lines) == 0 {
			return page
		}
		return page + strings.Join(lines, "\n") + "\n"
	}
	if whole := join(footer); len(whole) <= TaskPackMaxBytes {
		return whole, false
	}
	for keep := len(footer) - 1; keep >= 0; keep-- {
		cut := fmt.Sprintf("- %d more references: putnami context pack --project %s", len(footer)-keep, project)
		candidate := join(append(append([]string(nil), footer[:keep]...), cut))
		if len(candidate) <= TaskPackMaxBytes {
			return candidate, false
		}
	}
	return page, len(page) > TaskPackMaxBytes
}

// missingTaskError is the error for a task the packages of project p do not
// ship, when they ship no task page at all: their packages are not
// installed, or the installed versions ship no page.
func missingTaskError(resolver *frameworkReferenceResolver, p *workspacemodel.Project, guide ProjectGuide, task string) error {
	projDir := filepath.Join(resolver.root, p.Path)
	if len(guide.Dependencies) == 0 {
		return cmderr.NotFoundf("no task %s: %s depends on no @putnami package", task, p.Name)
	}
	var installed []string
	for _, name := range guide.Dependencies {
		dir := resolver.packageDir(projDir, name)
		if dir == "" {
			continue
		}
		label := name
		if version := readPackageVersion(dir); version != "" {
			label += " " + version
		}
		installed = append(installed, label)
	}
	if len(installed) == 0 {
		return protocolcli.WithNext(
			cmderr.NotFoundf("no task %s: the @putnami packages of %s are not installed", task, p.Name),
			"putnami install")
	}
	return protocolcli.WithNext(
		cmderr.NotFoundf("no task %s: no installed @putnami package of %s ships %s%s%s%s (installed: %s); a later version may, and putnami context pack --project %s lists their AI.md",
			task, p.Name, taskPageDir+"/", taskPagePrefix, task, taskPageSuffix, strings.Join(installed, ", "), p.Name),
		"putnami upgrade")
}

// readPackageVersion returns the version the package.json of dir declares,
// or "".
func readPackageVersion(dir string) string {
	var manifest struct {
		Version string `json:"version"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil || json.Unmarshal(data, &manifest) != nil {
		return ""
	}
	return manifest.Version
}

// contextTaskPack builds the task pack of task for the project args select.
// A task with no name is a usage error.
func contextTaskPack(ws *workspacemodel.Workspace, args []string, task string) (taskPackReport, error) {
	if task == "" {
		return taskPackReport{}, cmderr.Usagef("--task needs a task name: pass --task <name>, such as web-app")
	}
	resolver := newFrameworkReferenceResolver(ws)
	proj, guide, err := selectTaskProject(ws, resolver, args, task)
	if err != nil {
		return taskPackReport{}, err
	}
	page, ok := findTask(guide.Tasks, task)
	if !ok {
		if len(guide.Tasks) == 0 {
			return taskPackReport{}, missingTaskError(resolver, proj, guide, task)
		}
		return taskPackReport{}, cmderr.NotFoundf("%s for %s: its tasks are %s", unknownTask(task), proj.Name, taskNames(guide.Tasks))
	}
	data, err := os.ReadFile(filepath.Join(ws.Root, filepath.FromSlash(page.Path)))
	if err != nil {
		return taskPackReport{}, fmt.Errorf("read %s: %w", page.Path, err)
	}
	content, pageOnly := boundTaskContent(string(data), taskFooter(guide, proj.Name), proj.Name)
	report := taskPackReport{
		Task:    task,
		Project: proj.ID,
		Sources: []taskPackSource{{Path: page.Path, Bytes: len(data)}},
		Content: content,
	}
	if pageOnly {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"%s is %d bytes, over the %d-byte bound of a task pack: it is printed whole, without its references; putnami context pack --project %s lists them",
			page.Path, len(data), TaskPackMaxBytes, proj.Name))
	}
	return report, nil
}

// taskPackWarnings receives the warnings of a task pack printed as text.
var taskPackWarnings io.Writer = os.Stderr

// renderTaskPack prints a task pack: its content as text, each warning on
// stderr, or a success v2 envelope whose data is the report.
func renderTaskPack(outputFormat string, report taskPackReport) error {
	if protocolcli.OutputMode(outputFormat).IsStructured() {
		_, err := protocolcli.WriteResultV2(iox.Stdout(), protocolcli.OutputMode(outputFormat),
			protocolcli.NewResultV2("context pack", report, nil))
		return err
	}
	for _, warning := range report.Warnings {
		iox.Fprintln(taskPackWarnings, "warning: "+warning)
	}
	_, err := iox.Stdout().Write([]byte(report.Content))
	return err
}
