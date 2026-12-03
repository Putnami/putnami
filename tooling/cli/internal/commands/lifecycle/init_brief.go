package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"go.putnami.dev/tooling/cli/internal/commands/agentctx"
	"go.putnami.dev/tooling/cli/internal/template"
)

// The brief `putnami init` ends with once it created a project: the layout it
// made, the commands to run next, and an index of what to read for a task.
// Every path it names is one it found on disk, from the workspace root, so an
// agent reads it instead of listing the workspace and every guidance file.

const (
	// initBriefEntriesPerLine bounds the entries a layout line lists.
	initBriefEntriesPerLine = 10
	// initBriefDescriptionMax bounds a skill description in the index.
	initBriefDescriptionMax = 110
)

// initBriefRootFiles are the workspace root files the layout names when they
// exist: the guidance and the workspace configuration.
var initBriefRootFiles = []string{"AGENTS.md", "CLAUDE.md", "putnami.workspace.json"}

// initBrief returns the lines of the brief for the project named project at
// the workspace-relative projectPath of the workspace at cwd, created from
// the template named templateName, with next as its commands. Each line is
// indented for the init summary.
func initBrief(cwd, project, projectPath, templateName string, next []string) []string {
	lines := []string{"  Layout (paths from the workspace root):"}
	lines = append(lines, initLayout(cwd, projectPath)...)
	lines = append(lines, "", "  Next:")
	for _, command := range next {
		lines = append(lines, "    "+command)
	}
	if index := initReadingIndex(cwd, project, projectPath, initTemplateTask(cwd, templateName)); len(index) > 0 {
		lines = append(lines, "", "  Before you code, read:")
		lines = append(lines, index...)
	}
	return lines
}

// initSkillsLine is the summary line on the agent skills installed in the
// workspace at cwd: how many, where, and whether the brief lists them.
func initSkillsLine(cwd string, briefed bool) string {
	skills := agentctx.InstalledSkills(cwd)
	switch {
	case len(skills) == 0:
		return "Agent skills: none installed"
	case briefed:
		return fmt.Sprintf("Agent skills: %d under .agents/skills (listed below)", len(skills))
	default:
		return fmt.Sprintf("Agent skills: %d under .agents/skills", len(skills))
	}
}

// initLayout lists the project directory, one line for its files and one per
// folder with that folder's entries, then the guidance and configuration
// files of the workspace root. A folder ends with a slash.
func initLayout(cwd, projectPath string) []string {
	dir := filepath.ToSlash(filepath.Clean(projectPath)) + "/"
	files, folders := initLayoutEntries(filepath.Join(cwd, projectPath))
	lines := []string{"    " + dir + " " + strings.Join(initBounded(files), " ")}
	for _, folder := range folders {
		childFiles, childFolders := initLayoutEntries(filepath.Join(cwd, projectPath, folder))
		entries := childFiles
		for _, child := range childFolders {
			entries = append(entries, child+"/")
		}
		sort.Strings(entries)
		lines = append(lines, "    "+dir+folder+"/ "+strings.Join(initBounded(entries), " "))
	}
	var root []string
	for _, name := range initBriefRootFiles {
		if _, err := os.Stat(filepath.Join(cwd, name)); err == nil {
			root = append(root, name)
		}
	}
	if len(root) > 0 {
		lines = append(lines, "    "+strings.Join(root, " "))
	}
	return lines
}

// initLayoutEntries returns the names of the files and of the folders of dir,
// each list sorted, without hidden entries and node_modules.
func initLayoutEntries(dir string) (files, folders []string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		if entry.IsDir() {
			folders = append(folders, name)
			continue
		}
		files = append(files, name)
	}
	return files, folders
}

// initBounded keeps the first initBriefEntriesPerLine names of a sorted list
// and marks the cut with an ellipsis.
func initBounded(names []string) []string {
	if len(names) <= initBriefEntriesPerLine {
		return names
	}
	kept := append([]string(nil), names[:initBriefEntriesPerLine]...)
	return append(kept, "…")
}

// initTemplateTask returns the task the template named name declares, the
// learning page its project starts from, or "" when the workspace at cwd
// finds no such template or it declares none.
func initTemplateTask(cwd, name string) string {
	if name == "" {
		return ""
	}
	templates, err := template.DiscoverTemplates(cwd, nil)
	if err != nil {
		return ""
	}
	if found := template.FindByName(templates, name); found != nil {
		return found.Task
	}
	return ""
}

// initTasks keeps, of the tasks a project's packages ship, the one its
// template declares, when they ship it: a starter has one page to start
// from. Otherwise it keeps them all.
func initTasks(tasks []agentctx.TaskPage, declared string) []agentctx.TaskPage {
	for _, task := range tasks {
		if declared != "" && task.Task == declared {
			return []agentctx.TaskPage{task}
		}
	}
	return tasks
}

// initReadingIndex is the "to do this, read that" part of the brief: the
// task pack command of the task the project's template declares, or of each
// task the project's @putnami packages ship when it declares none, the
// skills installed in the workspace, then the AI.md of each @putnami package
// the project depends on. With @putnami dependencies whose AI.md is not
// installed, it names the install command instead.
func initReadingIndex(cwd, project, projectPath, declaredTask string) []string {
	guide, err := agentctx.ProjectGuideOf(cwd, projectPath)
	if err != nil {
		return nil
	}
	var lines []string
	for _, task := range initTasks(guide.Tasks, declaredTask) {
		lines = append(lines, "    Task "+task.Task+", first: "+agentctx.TaskPackCommand(task.Task, project))
	}
	for _, skill := range guide.Skills {
		label := skill.Name
		if skill.Description != "" {
			label = initShorten(skill.Description, initBriefDescriptionMax)
		}
		lines = append(lines, "    "+label+": "+skill.Path)
	}
	for _, ref := range guide.AIDocs {
		lines = append(lines, "    "+ref.Package+" reference: "+ref.Path)
	}
	if len(guide.AIDocs) == 0 && len(guide.Dependencies) > 0 {
		lines = append(lines, "    The @putnami references: run putnami install, then putnami context pack --project "+project)
	}
	return lines
}

// initShorten cuts text to at most max bytes at a word boundary, with an
// ellipsis when it cut.
func initShorten(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := text[:max]
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, ",;: ") + "…"
}
