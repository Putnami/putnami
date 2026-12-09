package sdd

import (
	"encoding/json"
	"fmt"
	"strings"

	job "go.putnami.dev/protocol/job"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
	sdkgit "go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/tooling/sdd/extension/internal/gitread"
)

// The feature-coverage ratchet of `validate-workspace`, which also holds the
// requirement-evidence debt list, options.sdd.requirementEvidence.debt, to
// the same rule (requirement_evidence.go).
//
// The debt list only shrinks. feature-coverage-validate judges the list as it
// stands and reads no history, so this step compares it with the list the
// change started from: options.sdd.featureCoverage.debt in
// putnami.workspace.json at the merge base of the run's impacted baseline and
// HEAD. Each current entry the merge base does not list fails, named. The merge
// base, not the baseline commit, is the comparison point: a branch behind its
// base still holds an entry the base removed since, and that entry is not new.
//
// The verdict reads Git history, which the candidate cut does not hold, so the
// task is uncached. A shallow clone is refused: its history can stop before the
// merge base.

// ErrorCodeGrownCoverageDebt reports a debt entry the list at the merge base
// does not hold.
const ErrorCodeGrownCoverageDebt = "sdd.grown_coverage_debt"

// ErrorCodeCoverageDebtBaselineUnavailable reports a debt list at the merge
// base that this step cannot read.
const ErrorCodeCoverageDebtBaselineUnavailable = "sdd.coverage_debt_baseline_unavailable"

// coverageBaselineMaxBytes bounds the putnami.workspace.json read from history.
const coverageBaselineMaxBytes = 8 << 20

// ErrorCodeGrownEvidenceDebt reports a requirement-evidence debt entry the
// list at the merge base does not hold.
const ErrorCodeGrownEvidenceDebt = "sdd.grown_evidence_debt"

// FeatureCoverageRatchetReport is the typed data of one ratchet judgment of
// the workspace debt lists: options.sdd.featureCoverage.debt and
// options.sdd.requirementEvidence.debt.
type FeatureCoverageRatchetReport struct {
	// Adopted reports that the workspace declares options.sdd.featureCoverage.
	Adopted bool `json:"adopted"`
	// EvidenceAdopted reports that the workspace declares
	// options.sdd.requirementEvidence.
	EvidenceAdopted bool `json:"evidenceAdopted"`
	// Baseline is the run's impacted baseline.
	Baseline string `json:"baseline,omitempty"`
	// MergeBase is the commit the debt lists were read at.
	MergeBase string `json:"mergeBase,omitempty"`
	// Debt lists the current coverage debt entries, in file order.
	Debt []string `json:"debt"`
	// BaselineDebt lists the coverage debt entries at the merge base, in file
	// order.
	BaselineDebt []string `json:"baselineDebt"`
	// Grown lists the current coverage entries the merge base does not list,
	// in file order.
	Grown []string `json:"grown"`
	// EvidenceDebt lists the current requirement-evidence debt entries, in
	// file order.
	EvidenceDebt []string `json:"evidenceDebt"`
	// BaselineEvidenceDebt lists the requirement-evidence debt entries at the
	// merge base, in file order.
	BaselineEvidenceDebt []string `json:"baselineEvidenceDebt"`
	// GrownEvidence lists the current requirement-evidence entries the merge
	// base does not list, in file order.
	GrownEvidence []string `json:"grownEvidence"`
	// Note explains a list the run compared with nothing.
	Note string `json:"note,omitempty"`
	// Diagnostics carries every finding.
	Diagnostics []diag.Diagnostic `json:"diagnostics,omitempty"`
}

// BuildFeatureCoverageRatchetResult compares each committed debt list with the
// list at the merge base of baseline and HEAD in the repository that holds
// root, the workspace root. workspaceOptions are the workspace option blocks the
// job context carries, and baseline is the run's impacted baseline, or empty.
func BuildFeatureCoverageRatchetResult(root string, workspaceOptions map[string]map[string]any, baseline string) (FeatureCoverageRatchetReport, error) {
	return BuildFeatureCoverageRatchetResultFrom(nil, root, workspaceOptions, baseline)
}

// BuildFeatureCoverageRatchetResultFrom is BuildFeatureCoverageRatchetResult
// reading the merge base and the debt lists there from history, the change
// history the job context carries for the same baseline
// (go.putnami.dev/protocol/job), and from Git when history is nil
// or names another baseline.
func BuildFeatureCoverageRatchetResultFrom(history *job.ChangeHistory, root string, workspaceOptions map[string]map[string]any, baseline string) (FeatureCoverageRatchetReport, error) {
	report := FeatureCoverageRatchetReport{Debt: []string{}, BaselineDebt: []string{}, Grown: []string{},
		EvidenceDebt: []string{}, BaselineEvidenceDebt: []string{}, GrownEvidence: []string{}}
	debt, adopted, findings := featureCoverageDebt(workspaceOptions["sdd"])
	if len(findings) > 0 {
		report.Diagnostics = findings
		return report, protocolcli.WithResultData(protocolcli.Classify(
			fmt.Errorf("feature coverage ratchet: options.sdd.%s is invalid", FeatureCoverageOption),
			protocolcli.ErrInvalidConfig), report)
	}
	evidenceDebt, evidenceAdopted, findings := requirementEvidenceDebt(workspaceOptions["sdd"])
	if len(findings) > 0 {
		report.Diagnostics = findings
		return report, protocolcli.WithResultData(protocolcli.Classify(
			fmt.Errorf("feature coverage ratchet: options.sdd.%s is invalid", RequirementEvidenceOption),
			protocolcli.ErrInvalidConfig), report)
	}
	if !adopted && !evidenceAdopted {
		report.Note = fmt.Sprintf("not adopted (no options.sdd.%s and no options.sdd.%s)", FeatureCoverageOption, RequirementEvidenceOption)
		return report, nil
	}
	report.Adopted = adopted
	report.EvidenceAdopted = evidenceAdopted
	report.Debt = append(report.Debt, debt...)
	report.EvidenceDebt = append(report.EvidenceDebt, evidenceDebt...)
	baseline = strings.TrimSpace(baseline)
	if baseline == "" {
		report.Note = "no impacted baseline to read the debt lists from: run validate with --impacted to refuse a new entry"
		return report, nil
	}
	report.Baseline = baseline

	if history != nil && history.Baseline != baseline {
		history = nil
	}
	shallow := history != nil && history.Shallow
	if history == nil {
		var err error
		shallow, err = sdkgit.IsShallow(root)
		if err != nil {
			return report, protocolcli.WithResultData(fmt.Errorf("feature coverage ratchet: %w", err), report)
		}
	}
	if shallow {
		return report, protocolcli.WithResultData(protocolcli.Classify(fmt.Errorf(
			"feature coverage ratchet: the repository is a shallow clone, so its history may stop before the merge base with %s; fetch the whole history",
			baseline), protocolcli.ErrInvalidConfig), report)
	}
	mergeBase, err := changeMergeBase(history, root, baseline)
	if err != nil {
		return report, protocolcli.WithResultData(fmt.Errorf("feature coverage ratchet: %w", err), report)
	}
	report.MergeBase = mergeBase

	var block map[string]any
	if history != nil {
		block, _, err = workspaceSDDOptionsOf(history.WorkspaceConfig)
	} else {
		block, _, err = workspaceSDDOptionsAt(root, mergeBase)
	}
	if err != nil {
		report.Diagnostics = []diag.Diagnostic{diag.Errorf(ErrorCodeCoverageDebtBaselineUnavailable,
			wsproto.WorkspaceConfigFilename, "read the debt lists at the merge base %s: %v", shortCommit(mergeBase), err)}
		return report, protocolcli.WithResultData(protocolcli.Classify(
			fmt.Errorf("feature coverage ratchet: %w", err), protocolcli.ErrInvalidConfig), report)
	}
	var notes []string
	lists := []struct {
		adopted bool
		option  string
		member  string
		current []string
		read    func(map[string]any) ([]string, bool, []diag.Diagnostic)
		code    string
		advice  string
		base    *[]string
		grown   *[]string
	}{
		{adopted, FeatureCoverageOption, featureCoverageDebtMember, debt, featureCoverageDebt, ErrorCodeGrownCoverageDebt,
			"give the project a feature, a spec or a featureAuthority instead", &report.BaselineDebt, &report.Grown},
		{evidenceAdopted, RequirementEvidenceOption, requirementEvidenceDebtMember, evidenceDebt, requirementEvidenceDebt, ErrorCodeGrownEvidenceDebt,
			"prove the requirement with a test or a threshold measurement, or remove it, instead", &report.BaselineEvidenceDebt, &report.GrownEvidence},
	}
	for _, list := range lists {
		if !list.adopted {
			continue
		}
		baselineDebt, baselineAdopted, baselineFindings := list.read(block)
		if len(baselineFindings) > 0 {
			report.Diagnostics = append(report.Diagnostics, diag.Errorf(ErrorCodeCoverageDebtBaselineUnavailable,
				wsproto.WorkspaceConfigFilename, "the debt list options.sdd.%s at the merge base %s is invalid: %s",
				list.option, shortCommit(mergeBase), baselineFindings[0].Message))
			return report, protocolcli.WithResultData(protocolcli.Classify(
				fmt.Errorf("feature coverage ratchet: the debt list options.sdd.%s at the merge base %s is invalid", list.option, shortCommit(mergeBase)),
				protocolcli.ErrInvalidConfig), report)
		}
		if !baselineAdopted {
			notes = append(notes, fmt.Sprintf("the merge base %s declares no options.sdd.%s: this change adopts the gate",
				shortCommit(mergeBase), list.option))
			continue
		}
		*list.base = append(*list.base, baselineDebt...)
		listed := make(map[string]bool, len(baselineDebt))
		for _, id := range baselineDebt {
			listed[id] = true
		}
		for i, id := range list.current {
			if listed[id] {
				continue
			}
			*list.grown = append(*list.grown, id)
			field := fmt.Sprintf("%s#options.sdd.%s.%s[%d]", wsproto.WorkspaceConfigFilename, list.option, list.member, i)
			report.Diagnostics = append(report.Diagnostics, diag.Errorf(list.code, field,
				"%s is a new debt entry: the list at the merge base %s with %s does not name it, and the list only shrinks; %s",
				id, shortCommit(mergeBase), baseline, list.advice))
		}
	}
	report.Note = strings.Join(notes, "; ")
	if len(report.Diagnostics) > 0 {
		grown := len(report.Grown) + len(report.GrownEvidence)
		return report, protocolcli.WithResultData(protocolcli.Classify(
			fmt.Errorf("feature coverage ratchet: %d new debt entr%s", grown, pluralY(grown)),
			protocolcli.ErrInvalidConfig), report)
	}
	return report, nil
}

// workspaceSDDOptionsAt reads options.sdd of the workspace config at commit.
// found is false when the commit holds no workspace config, or one without an
// options.sdd block.
func workspaceSDDOptionsAt(root, commit string) (map[string]any, bool, error) {
	top, prefix, err := gitread.RepositoryLocation(root)
	if err != nil {
		return nil, false, err
	}
	entry, exists, err := gitread.TreeEntryAt(top, commit, prefix+wsproto.WorkspaceConfigFilename)
	if err != nil {
		return nil, false, err
	}
	if !exists {
		return nil, false, nil
	}
	if entry.Type != "blob" || (entry.Mode != "100644" && entry.Mode != "100755") {
		return nil, false, fmt.Errorf("%s is not a regular file", wsproto.WorkspaceConfigFilename)
	}
	data, err := gitread.ReadTreeBlob(top, entry.ObjectID, coverageBaselineMaxBytes)
	if err != nil {
		return nil, false, err
	}
	return workspaceSDDOptions(data)
}

// workspaceSDDOptionsOf reads options.sdd of config, the workspace config the
// merge base holds as the change history carries it; nil is no config.
func workspaceSDDOptionsOf(config *string) (map[string]any, bool, error) {
	if config == nil {
		return nil, false, nil
	}
	return workspaceSDDOptions([]byte(*config))
}

// changeMergeBase returns the merge base of baseline and HEAD: from history
// when the job context carries it, from Git otherwise.
func changeMergeBase(history *job.ChangeHistory, root, baseline string) (string, error) {
	if history == nil {
		return gitread.MergeBase(root, baseline)
	}
	return history.MergeBase, nil
}

// workspaceSDDOptions reads options.sdd of a workspace config's bytes.
func workspaceSDDOptions(data []byte) (map[string]any, bool, error) {
	var document struct {
		Options map[string]json.RawMessage `json:"options"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, false, fmt.Errorf("decode %s: %w", wsproto.WorkspaceConfigFilename, err)
	}
	raw, found := document.Options["sdd"]
	if !found {
		return nil, false, nil
	}
	var block map[string]any
	if err := json.Unmarshal(raw, &block); err != nil {
		return nil, false, fmt.Errorf("decode %s#options.sdd: %w", wsproto.WorkspaceConfigFilename, err)
	}
	return block, true, nil
}

func pluralY(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}
