package specgate

import (
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"go.putnami.dev/cli/model/jobs"
	features "go.putnami.dev/protocol/features"
)

// SpecVerdictTask is the synthetic task a spec-owning project's failed spec
// verification is reported under: <project>:specs~verify.
const SpecVerdictTask = "specs~verify"

// MaxSummaryLines bounds the checks summary a human run prints.
const MaxSummaryLines = 10

// summaryNamedProjects bounds the projects one summary line names.
const summaryNamedProjects = 2

// summaryNamedChecks bounds the failed checks the summary names.
const summaryNamedChecks = 3

// SummaryInput is what a session's checks found: the planned tasks and their
// results, the commands whose tasks are checks, the spec verification record
// when the spec gate ran, and the evidence warnings of the counted projects.
type SummaryInput struct {
	Planned []*jobs.ScheduledJob
	Results map[string]*jobs.JobResult
	// Checks names the commands whose tasks are checks: the commands of the
	// criteria kind, such as validate and validate-workspace.
	Checks []string
	// Spec is the spec gate's record, nil when the gate did not run.
	Spec *features.SpecVerificationRecord
	// Warnings are the evidence warnings of the counted projects.
	Warnings []Finding
	// Detailed says the run prints the detail too (--verbose), so the summary
	// does not point to it.
	Detailed bool
}

// needsPerson are the evidence rules only a person can settle: a test that
// says the opposite, or an approval or a clarification nobody gave.
var needsPerson = map[string]bool{
	features.WarningCodeContradictedEvidence:       true,
	features.WarningCodeMissingHumanAuthority:      true,
	features.WarningCodeUnresolvedFeatureAuthority: true,
	features.FindingCodeSpecNeedsClarification:     true,
}

// missingProof are the evidence rules an agent settles by adding a proof.
var missingProof = map[string]bool{
	features.WarningCodeMissingEvidence:            true,
	features.WarningCodeStaleEvidence:              true,
	features.WarningCodeUnobservedRequirement:      true,
	features.WarningCodeUnsupportedHostRequirement: true,
}

// tally counts one kind of result and the projects it falls in.
type tally struct {
	count    int
	projects map[string]int
}

func (t *tally) add(project string, count int) {
	if count <= 0 {
		return
	}
	if t.projects == nil {
		t.projects = map[string]int{}
	}
	t.count += count
	t.projects[orWorkspace(project)] += count
}

// where names the projects of t, the largest share first, at most
// summaryNamedProjects of them.
func (t tally) where() string {
	names := make([]string, 0, len(t.projects))
	for name := range t.projects {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if t.projects[names[i]] != t.projects[names[j]] {
			return t.projects[names[i]] > t.projects[names[j]]
		}
		return names[i] < names[j]
	})
	if len(names) <= summaryNamedProjects {
		return "in " + joinWords(names)
	}
	rest := len(names) - summaryNamedProjects
	return fmt.Sprintf("in %s and %d more project%s", strings.Join(names[:summaryNamedProjects], ", "), rest, plural(rest))
}

// SummaryLines states what a session's checks found in plain words, in at most
// MaxSummaryLines lines: what passed, what failed, what proof is missing, what
// needs a person, and what to do next. It returns nil when the session ran no
// check and the spec gate recorded nothing.
func SummaryLines(in SummaryInput) []string {
	passed, canceled := 0, 0
	var failedNames []string
	ran, othersFailed := false, false
	for _, job := range in.Planned {
		if job == nil || !slices.Contains(in.Checks, job.CommandName()) {
			continue
		}
		ran = true
		result := in.Results[job.Key()]
		if result == nil {
			canceled++
			continue
		}
		switch result.Status {
		case string(jobs.TaskStatusSuccess):
			passed++
		case string(jobs.TaskStatusFailed):
			failedNames = append(failedNames, checkName(job))
		case string(jobs.TaskStatusCanceled):
			canceled++
		}
	}
	keys := make([]string, 0, len(in.Results))
	for key := range in.Results {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		result := in.Results[key]
		if result == nil || (result.Status != string(jobs.TaskStatusFailed) && result.Status != string(jobs.TaskStatusCanceled)) {
			continue
		}
		othersFailed = true
		if result.Status != string(jobs.TaskStatusFailed) {
			continue
		}
		if project, ok := strings.CutSuffix(key, ":"+EvidenceVerdictTask); ok {
			failedNames = append(failedNames, "the evidence of "+project)
		} else if project, ok := strings.CutSuffix(key, ":"+SpecVerdictTask); ok {
			failedNames = append(failedNames, "the specs of "+project)
		}
	}

	var missing, person, other, specMissing, specContradicted, specEnvironment tally
	proved, specTotal := 0, 0
	if in.Spec != nil {
		for _, group := range in.Spec.Groups {
			if !group.AutomaticEvaluation {
				continue
			}
			counts := group.Counts
			environment := len(leftToEnvironment(group))
			specTotal += counts.SpecRequirements
			proved += counts.Verified
			specContradicted.add(group.Project, counts.Contradicted)
			specEnvironment.add(group.Project, environment)
			specMissing.add(group.Project, counts.SpecRequirements-counts.Verified-counts.Contradicted-environment)
		}
	}
	for _, finding := range in.Warnings {
		switch {
		case needsPerson[finding.Fragment.Rule]:
			person.add(finding.Project, 1)
		case missingProof[finding.Fragment.Rule]:
			missing.add(finding.Project, 1)
		default:
			other.add(finding.Project, 1)
		}
	}
	if !ran && specTotal == 0 && len(in.Warnings) == 0 && len(failedNames) == 0 {
		return nil
	}

	lines := []string{"Checks of this change"}
	var passedParts []string
	if ran {
		passedParts = append(passedParts, fmt.Sprintf("%d check%s", passed, plural(passed)))
	}
	if specTotal > 0 {
		passedParts = append(passedParts, fmt.Sprintf("%d of %d spec requirement%s proved by a test", proved, specTotal, plural(specTotal)))
	}
	passedLine := "Passed: " + strings.Join(passedParts, "; ")
	if len(passedParts) == 0 {
		passedLine = "Passed: no check ran"
	}
	// A run that failed or was cut short is never called clean: what it did
	// not reach is unknown, not absent.
	clean := !othersFailed && canceled == 0 && len(failedNames) == 0 && missing.count == 0 && person.count == 0 &&
		other.count == 0 && specMissing.count == 0 && specContradicted.count == 0
	if clean {
		passedLine += ". Nothing is missing and nothing needs a person. Next: nothing, for these checks."
	} else {
		passedLine += "."
	}
	lines = append(lines, passedLine)
	if len(failedNames) > 0 {
		named := failedNames
		more := ""
		if len(named) > summaryNamedChecks {
			more = fmt.Sprintf(" and %d more", len(named)-summaryNamedChecks)
			named = named[:summaryNamedChecks]
		}
		lines = append(lines, fmt.Sprintf("Failed: %d check%s (%s%s). Next: fix what each failure above says, then run again.",
			len(failedNames), plural(len(failedNames)), strings.Join(named, ", "), more))
	}
	if canceled > 0 {
		lines = append(lines, fmt.Sprintf("Not run: %d check%s, stopped by a failure. Next: fix it, then run again.", canceled, plural(canceled)))
	} else if othersFailed && len(failedNames) == 0 {
		lines = append(lines, "Not judged: the run failed, so its proof is not counted. Next: fix the failure above, then run again.")
	}
	if missing.count > 0 {
		lines = append(lines, fmt.Sprintf("Missing: %d feature requirement%s without evidence, %s. Next: prove each with a test or a source, or remove it.",
			missing.count, plural(missing.count), missing.where()))
	}
	if specMissing.count > 0 {
		lines = append(lines, fmt.Sprintf("Missing: %d spec requirement%s without a passing test in this run, %s. Next: run the tests that prove them, or add them.",
			specMissing.count, plural(specMissing.count), specMissing.where()))
	}
	// A requirement left to the environment that measures it is no missing
	// proof: no run proves it, so the run asks nothing of the reader for it.
	if specEnvironment.count > 0 {
		names := "each names"
		if specEnvironment.count == 1 {
			names = "it names"
		}
		lines = append(lines, fmt.Sprintf("Left to an environment: %d spec requirement%s measured by the environment %s, not by a run, %s.",
			specEnvironment.count, plural(specEnvironment.count), names, specEnvironment.where()))
	}
	if contradicted := specContradicted.count + person.count; contradicted > 0 {
		var all tally
		for project, count := range specContradicted.projects {
			all.add(project, count)
		}
		for project, count := range person.projects {
			all.add(project, count)
		}
		lines = append(lines, fmt.Sprintf("Needs a person: %d requirement%s a test contradicts, or waiting for an approval, %s. Next: ask the owner whether the spec or the code is right.",
			contradicted, plural(contradicted), all.where()))
	}
	if other.count > 0 {
		lines = append(lines, fmt.Sprintf("Also: %d other warning%s, %s.", other.count, plural(other.count), other.where()))
	}
	if !in.Detailed && !clean {
		lines = append(lines, "Detail: run the same command again with --verbose.")
	}
	return lines
}

// checkName names a check in words: its step and its project, such as
// "specs of @acme/billing" for the task validate~specs of @acme/billing.
func checkName(job *jobs.ScheduledJob) string {
	name := job.Key()
	if job.JobDef != nil {
		name = job.JobDef.Name
	}
	if _, step, ok := strings.Cut(name, "~"); ok {
		name = step
	}
	name = strings.ReplaceAll(name, "-", " ")
	if job.Project != nil {
		project := job.Project.Name
		if project == "" {
			project = job.Project.ID
		}
		name += " of " + project
	}
	return name
}

func plural(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

// joinWords joins names as "a", "a and b".
func joinWords(names []string) string {
	switch len(names) {
	case 0:
		return "the workspace"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// SummarizesChecks says a run states its checks in a summary for a person:
// its output is text. A machine output (json, jsonl, cloud-logging, or the
// cloud-logging a hosted service selects) keeps the detail lines it always
// printed on stderr, and no summary.
func SummarizesChecks(output string) bool {
	switch output {
	case "json", "jsonl", "cloud-logging":
		return false
	}
	return os.Getenv("K_SERVICE") == ""
}

// ChecksDetail is where a run prints the detail of its checks, one line per
// project and finding: stderr for a machine output and with --verbose or
// --debug (verbose), nowhere for a text run, whose checks summary states them.
func ChecksDetail(output string, verbose bool) io.Writer {
	if !SummarizesChecks(output) || verbose {
		return os.Stderr
	}
	return io.Discard
}

// SummaryPrinter states, after the evidence verdict, what a session's checks
// found in at most MaxSummaryLines lines, on a text run. After computes the
// summary inside the session; Print writes it once the renderer finished, so
// a live terminal's last frame does not erase it and the failures it points
// to are above it.
type SummaryPrinter struct {
	Planned []*jobs.ScheduledJob
	// Checks names the commands whose tasks are checks.
	Checks []string
	// Output, Verbose and Quiet are the run's output flags; Verbose stands
	// for --verbose and --debug.
	Output         string
	Verbose, Quiet bool
	// Spec answers the spec gate's record once the gate applied it, nil
	// otherwise. It may be nil.
	Spec     func() *features.SpecVerificationRecord
	Out      io.Writer
	warnings []Finding
	lines    []string
}

// Observe keeps the evidence verdict's counted warnings.
func (p *SummaryPrinter) Observe(warnings []Finding) { p.warnings = warnings }

// After runs evidence, then computes the summary Print writes. A quiet run
// keeps it only when something failed, is missing or needs a person.
func (p *SummaryPrinter) After(evidence func(map[string]*jobs.JobResult)) func(map[string]*jobs.JobResult) {
	return func(results map[string]*jobs.JobResult) {
		p.warnings, p.lines = nil, nil
		evidence(results)
		if !SummarizesChecks(p.Output) {
			return
		}
		in := SummaryInput{Planned: p.Planned, Results: results, Checks: p.Checks, Warnings: p.warnings, Detailed: p.Verbose}
		if p.Spec != nil {
			in.Spec = p.Spec()
		}
		lines := SummaryLines(in)
		if p.Quiet && len(lines) <= 2 {
			return
		}
		p.lines = lines
	}
}

// Print writes the summary After computed, once. It writes nothing when the
// session computed none.
func (p *SummaryPrinter) Print() {
	if p == nil || len(p.lines) == 0 {
		return
	}
	fmt.Fprintf(p.Out, "\n  %s\n", p.lines[0])
	for _, line := range p.lines[1:] {
		fmt.Fprintf(p.Out, "    %s\n", line)
	}
	fmt.Fprintln(p.Out)
	p.lines = nil
}
