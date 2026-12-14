package evidence

import (
	"slices"

	diag "go.putnami.dev/protocol/diagnostic"
)

// LocatedFinding is a finding fragment a task wrote, located in the
// workspace and stamped with the project that owns its path.
type LocatedFinding struct {
	// Project is the canonical id of the project that owns Path, or "" when
	// no project does.
	Project string
	// Path is the workspace-relative slash path of the subject.
	Path string
	// Task is the key of the task whose fragment file held the finding.
	Task string
	// Fragment is the fragment as ParseFragments read it.
	Fragment Fragment
}

// RefusedFile is a fragment file its reader refused: the task that wrote it,
// the project it ran for, and why.
type RefusedFile struct {
	// Project is the project the task ran for, "" for a workspace task.
	Project string
	// Task is the key of the task that wrote the file.
	Task string
	// File is the workspace-relative slash path of the refused file.
	File string
	// Diagnostics are why the reader refused the file.
	Diagnostics []diag.Diagnostic
}

// Selection is the projects a run counts: every project unless Scoped, else
// the Projects it names.
type Selection struct {
	// Scoped is true when the run selected some projects, not all.
	Scoped bool
	// Projects are the canonical ids a scoped run selected.
	Projects []string
}

// Counts reports whether the selection counts project. A finding no project
// owns, project "", counts under every selection.
func (s Selection) Counts(project string) bool {
	return project == "" || !s.Scoped || slices.Contains(s.Projects, project)
}

// FindingVerdict is what a run's findings fail under its selection, the rule
// the CLI and Delivery share: each counted project with an error finding
// fails with those findings; a refused fragment file fails the project its
// task ran for whatever the selection, since it may hold any project's
// findings; warnings of the counted projects are listed, never sanctioned.
// Failing keys each failing project, "" for findings no project owns, to its
// error findings and its refused files, in input order.
func FindingVerdict(findings []LocatedFinding, refusals []RefusedFile, selection Selection) (failing map[string]FindingSanction, warnings []LocatedFinding) {
	failing = map[string]FindingSanction{}
	for _, finding := range findings {
		if !selection.Counts(finding.Project) {
			continue
		}
		switch finding.Fragment.Severity {
		case FindingError:
			sanction := failing[finding.Project]
			sanction.Errors = append(sanction.Errors, finding)
			failing[finding.Project] = sanction
		case FindingWarning:
			warnings = append(warnings, finding)
		}
	}
	for _, refusal := range refusals {
		sanction := failing[refusal.Project]
		sanction.Refused = append(sanction.Refused, refusal)
		failing[refusal.Project] = sanction
	}
	return failing, warnings
}

// FindingSanction is why one project fails: its error findings, then the
// fragment files refused for it.
type FindingSanction struct {
	// Errors are the project's error findings, in input order.
	Errors []LocatedFinding
	// Refused are the fragment files refused for the project.
	Refused []RefusedFile
}
