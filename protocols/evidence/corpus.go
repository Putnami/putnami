package evidence

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"time"

	features "go.putnami.dev/protocol/features"
)

// The reduction corpus: cases the CLI's tests and Delivery's tests both
// replay, so the two reduce the same fragments to the same requirement
// states, sanctions and gaps. A case states the fragment files of a run's
// tasks, the criteria of the requirements they prove, the run's selection
// and the instant it is judged at, then what they reduce to.

//go:embed corpus/*.json
var corpusFiles embed.FS

// Case is one case of the reduction corpus.
type Case struct {
	// Name is the case's file name, without its extension.
	Name string `json:"-"`
	// Description says what the case pins.
	Description string `json:"description"`
	// At is the RFC 3339 instant the case is judged at.
	At string `json:"at"`
	// Selection is the run's selection.
	Selection CaseSelection `json:"selection"`
	// Tasks are the fragment files the run's tasks wrote.
	Tasks []CaseTask `json:"tasks"`
	// Criteria are the requirements of each spec-owning project's features.
	Criteria []CaseCriteria `json:"criteria"`
	// Expect is what the case reduces to.
	Expect Outcome `json:"expect"`
}

// CaseSelection is the projects a case's run selected.
type CaseSelection struct {
	// Scoped is true when the run selected some projects, not all.
	Scoped bool `json:"scoped"`
	// Projects are the projects a scoped run selected.
	Projects []string `json:"projects,omitempty"`
}

// CaseTask is one task's fragment file.
type CaseTask struct {
	// Task is the task's key.
	Task string `json:"task"`
	// Project is the project the task ran for, "" for a workspace task.
	Project string `json:"project"`
	// Fragments are the lines of its fragment file, each one JSON value.
	Fragments []json.RawMessage `json:"fragments"`
}

// CaseCriteria is one feature of a spec-owning project and its requirements.
type CaseCriteria struct {
	// Project is the spec-owning project's canonical id.
	Project string `json:"project"`
	// Feature is the feature the requirements belong to.
	Feature string `json:"feature"`
	// Requirements are the feature's requirements, with their criteria.
	Requirements []features.Requirement `json:"requirements"`
}

// Outcome is what a case reduces to.
type Outcome struct {
	// States holds, per spec-owning project, each requirement's state by
	// feature#requirement.
	States map[string]map[string]features.RequirementVerificationState `json:"states"`
	// Sanctions holds, per failing project ("" for findings no project owns),
	// the rules of its error findings in order, then "refused:<task>" for each
	// fragment file refused for it.
	Sanctions map[string][]string `json:"sanctions"`
	// Warnings are the counted warning findings, as <project> <rule>.
	Warnings []string `json:"warnings"`
	// Gaps are the unproven-requirement gaps, as <project> <feature#requirement>.
	Gaps []string `json:"gaps"`
}

// UnprovenRequirements are the requirements of states that are not verified,
// as feature#requirement, sorted: each is an unproven-requirement gap.
func UnprovenRequirements(states map[string]features.RequirementVerificationState) []string {
	var unproven []string
	for requirement, state := range states {
		if state != features.RequirementVerified {
			unproven = append(unproven, requirement)
		}
	}
	sort.Strings(unproven)
	return unproven
}

// Corpus reads the cases the module ships, sorted by name.
func Corpus() ([]Case, error) {
	entries, err := corpusFiles.ReadDir("corpus")
	if err != nil {
		return nil, err
	}
	cases := make([]Case, 0, len(entries))
	for _, entry := range entries {
		data, err := corpusFiles.ReadFile(path.Join("corpus", entry.Name()))
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		var c Case
		if err := decoder.Decode(&c); err != nil {
			return nil, fmt.Errorf("corpus case %s: %w", entry.Name(), err)
		}
		c.Name = entry.Name()[:len(entry.Name())-len(path.Ext(entry.Name()))]
		cases = append(cases, c)
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].Name < cases[j].Name })
	return cases, nil
}

// Replay reduces a case's fragments as the CLI does: the proofs of every
// task to each requirement's state by EvaluateRequirement, the findings to
// sanctions under the selection by FindingVerdict, and the states to gaps by
// UnprovenRequirements. A finding is owned by its task's project.
func Replay(c Case) (Outcome, error) {
	at, err := time.Parse(time.RFC3339, c.At)
	if err != nil {
		return Outcome{}, fmt.Errorf("case %s: at: %w", c.Name, err)
	}
	var findings []LocatedFinding
	var refusals []RefusedFile
	var observations []features.VerificationObservation
	for _, task := range c.Tasks {
		fragments, diags := ParseFragments(joinLines(task.Fragments))
		if diags != nil {
			refusals = append(refusals, RefusedFile{Project: task.Project, Task: task.Task, File: FragmentFilename, Diagnostics: diags})
			continue
		}
		for _, fragment := range fragments {
			switch fragment.Kind {
			case FragmentKindProof:
				observations = append(observations, fragment.Observation())
			case FragmentKindFinding:
				findings = append(findings, LocatedFinding{Project: task.Project, Path: fragment.Subject.Path, Task: task.Task, Fragment: fragment})
			}
		}
	}
	outcome := Outcome{States: map[string]map[string]features.RequirementVerificationState{}, Sanctions: map[string][]string{}}
	for _, criteria := range c.Criteria {
		states := outcome.States[criteria.Project]
		if states == nil {
			states = map[string]features.RequirementVerificationState{}
			outcome.States[criteria.Project] = states
		}
		for _, requirement := range criteria.Requirements {
			states[criteria.Feature+"#"+requirement.ID] = EvaluateRequirement(criteria.Feature, requirement, observations, at).State
		}
	}
	projects := make([]string, 0, len(outcome.States))
	for project := range outcome.States {
		projects = append(projects, project)
	}
	sort.Strings(projects)
	for _, project := range projects {
		for _, requirement := range UnprovenRequirements(outcome.States[project]) {
			outcome.Gaps = append(outcome.Gaps, project+" "+requirement)
		}
	}
	failing, warnings := FindingVerdict(findings, refusals, Selection{Scoped: c.Selection.Scoped, Projects: c.Selection.Projects})
	for project, sanction := range failing {
		var reasons []string
		for _, finding := range sanction.Errors {
			reasons = append(reasons, finding.Fragment.Rule)
		}
		for _, refused := range sanction.Refused {
			reasons = append(reasons, "refused:"+refused.Task)
		}
		outcome.Sanctions[project] = reasons
	}
	for _, warning := range warnings {
		outcome.Warnings = append(outcome.Warnings, warning.Project+" "+warning.Fragment.Rule)
	}
	return outcome, nil
}

// joinLines is the fragment file of a case task's lines.
func joinLines(lines []json.RawMessage) []byte {
	var file bytes.Buffer
	for _, line := range lines {
		// A case states each line as an indented JSON value; its file holds
		// it on one line.
		if json.Compact(&file, line) != nil {
			file.Write(line)
		}
		file.WriteByte('\n')
	}
	return file.Bytes()
}
