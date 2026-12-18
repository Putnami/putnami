package planner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/tooling/cli/internal/repotest"
)

// coldRunProgramsFile records the programs a cold run starts, by step, each
// with its reason and what holds it (decision
// cold-run-programs-are-recorded-with-their-reasons).
const coldRunProgramsFile = "tooling/cli/cold-run-programs.json"

// goCallLedgerFile is the go-call ledger TestTheColdRunGoCallsHoldTheirLedger
// holds.
const goCallLedgerFile = "tooling/cli/go-call-ledger.json"

type coldRunPrograms struct {
	Traced struct {
		Processes int `json:"processes"`
	} `json:"traced"`
	Programs []coldRunProgramRow `json:"programs"`
}

type coldRunProgramRow struct {
	Steps   []string `json:"steps"`
	Program string   `json:"program"`
	Count   int      `json:"count"`
	Reason  string   `json:"reason"`
	HeldBy  []string `json:"heldBy"`
}

// coldRunHolders are what a row may name as holding it: the plan ledger,
// the go-call ledger, the engine's counts, the floor of the go processes of a
// cold run of several Go projects (TestAColdGoRunStartsTheFloorOfGoProcesses),
// or nothing.
var coldRunHolders = []string{"plan", "go-calls", "engine-counts", "cold-floor", "none"}

// TestTheColdRunProgramsRecordHoldsItsSteps holds the record of a cold run's
// programs against the ledgers, without measuring anything: its rows sum to
// the traced total the decision pins, each row names a program, a reason and
// steps that the plan ledger lists (or the engine, or * for every executed
// task), each holder is a known one, none stands alone, every step of a row
// the go-call ledger holds is a step that ledger holds calls for, every build,
// test or engine step of that ledger is in such a row, and engine-counts holds
// the engine's row alone.
func TestTheColdRunProgramsRecordHoldsItsSteps(t *testing.T) {
	repotest.Require(t)
	t.Parallel()
	repoRoot := findJobsRepoRoot(t)

	var record coldRunPrograms
	readRepoJSON(t, repoRoot, coldRunProgramsFile, &record)
	ledger := readPlanLedger(t, repoRoot)
	var goCalls struct {
		Calls map[string]json.RawMessage `json:"calls"`
	}
	readRepoJSON(t, repoRoot, goCallLedgerFile, &goCalls)

	planSteps := map[string]bool{}
	for _, steps := range ledger.Steps {
		for step := range steps {
			planSteps[step] = true
		}
	}

	var problems []string
	heldGoCalls := map[string]bool{}
	sum := 0
	for i, row := range record.Programs {
		name := fmt.Sprintf("row %d (%s)", i, row.Program)
		sum += row.Count
		if row.Count <= 0 || strings.TrimSpace(row.Program) == "" || strings.TrimSpace(row.Reason) == "" {
			problems = append(problems, name+": a row needs a program, a positive count and a reason")
		}
		if len(row.Steps) == 0 {
			problems = append(problems, name+": a row names the steps that start the program")
		}
		for _, step := range row.Steps {
			if step != "*" && step != "engine" && !planSteps[step] {
				problems = append(problems, name+": step "+step+" is in no plan ledger entry")
			}
		}
		if len(row.HeldBy) == 0 || (slices.Contains(row.HeldBy, "none") && len(row.HeldBy) > 1) {
			problems = append(problems, name+": heldBy names what holds the row, or none alone")
		}
		for _, holder := range row.HeldBy {
			if !slices.Contains(coldRunHolders, holder) {
				problems = append(problems, name+": unknown holder "+holder)
			}
		}
		if slices.Contains(row.HeldBy, "go-calls") {
			for _, step := range row.Steps {
				if _, ok := goCalls.Calls[step]; !ok {
					problems = append(problems, name+": held by go-calls, but the go-call ledger holds no call of "+step)
				}
				heldGoCalls[step] = true
			}
		}
		if slices.Contains(row.HeldBy, "engine-counts") && !slices.Equal(row.Steps, []string{"engine"}) {
			problems = append(problems, name+": engine-counts holds the engine's own row only")
		}
	}
	// The other direction: a step the go-call ledger holds calls for, in the
	// commands a cold run of build and test plans, is in a go-calls row.
	for step := range goCalls.Calls {
		if (step == "engine" || strings.HasPrefix(step, "build~") || strings.HasPrefix(step, "test~")) && !heldGoCalls[step] {
			problems = append(problems, "the go-call ledger holds calls of "+step+", which no go-calls row names")
		}
	}
	if sum != record.Traced.Processes {
		problems = append(problems, fmt.Sprintf("the rows sum to %d, traced.processes says %d", sum, record.Traced.Processes))
	}
	if len(problems) > 0 {
		t.Fatalf("%s does not hold:\n  %s", coldRunProgramsFile, strings.Join(problems, "\n  "))
	}
}

func readRepoJSON(t *testing.T, repoRoot, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}
