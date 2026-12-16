package features

import (
	"fmt"
	"sort"
	"time"

	diag "go.putnami.dev/protocol/diagnostic"
)

const (
	// SpecVerificationRecordProtocolVersion is the exact integer version
	// accepted by persisted spec-verification records.
	SpecVerificationRecordProtocolVersion = 1

	// SpecVerificationRecordFilename is the canonical filename the record is
	// persisted under, beside a session's other documents, so `specs verify
	// --session` can reproduce what the gate decided without reinterpreting
	// deleted temporary files.
	SpecVerificationRecordFilename = "spec-verification.json"

	// specVerificationMaxGroups bounds one persisted record.
	specVerificationMaxGroups = 4096
)

// SpecVerificationRecord is the persisted verdict projection of one engine
// session's executable-spec verification pass: which spec-owning projects were
// judged, under which committed mode, what every textual requirement resolved
// to, and which observation reports (by digest) the decision read. It is
// derived history — an audit surface, never an input to current maturity.
type SpecVerificationRecord struct {
	// Schema is the optional URI of the JSON schema describing the record.
	Schema string `json:"$schema,omitempty"`
	// ProtocolVersion selects the record wire-contract version.
	ProtocolVersion int `json:"protocolVersion"`
	// SessionID names the engine session this record was decided in.
	SessionID string `json:"sessionId,omitempty"`
	// GeneratedAt is the RFC 3339 evaluation instant rolling freshness used.
	GeneratedAt string `json:"generatedAt"`
	// Groups holds one entry per (spec-owning project, feature), sorted by
	// project then feature.
	Groups []SpecVerificationGroup `json:"groups"`
	// Diagnostics carries collection findings that belong to no single group:
	// an unreadable report artifact, a duplicate projection, a dropped
	// observation. Sorted by the shared diagnostic order.
	Diagnostics []diag.Diagnostic `json:"diagnostics,omitempty"`
}

// SpecVerificationGroup is one spec-owning project's verdict for one feature.
type SpecVerificationGroup struct {
	// Project is the spec-hosting project's canonical ID. Its committed policy
	// — never the implementing or observing project's — owns Mode.
	Project string `json:"project"`
	// Feature is the feature identity the spec details. Empty only when the
	// project's criteria projection could not be read at all.
	Feature string `json:"feature,omitempty"`
	// Spec is the workspace-relative spec document path.
	Spec string `json:"spec,omitempty"`
	// Target is the maturity stage the feature aims at, copied from the
	// criteria group, so a reader of the record knows it without reading the
	// manifests. Empty when the criteria group names none, when the projection
	// could not be read, or when an older CLI wrote the record.
	Target MaturityStage `json:"target,omitempty"`
	// Mode is the effective verification mode and ModeSource its provenance.
	Mode       VerificationMode       `json:"mode"`
	ModeSource VerificationModeSource `json:"modeSource"`
	// AutomaticEvaluation is false when the effective mode is off: the group
	// was listed for the audit surface but nothing was collected or evaluated.
	AutomaticEvaluation bool `json:"automaticEvaluation"`
	// Blocked is the one decision core made for this group: true exactly when
	// the mode is enforce and at least one textual requirement did not resolve
	// verified (or the group's inputs were unreadable). Rendering surfaces
	// reproduce it; they never recompute a different one.
	Blocked bool `json:"blocked"`
	// Requirements is every textual requirement's verdict, sorted by ID.
	Requirements []SpecRequirementVerdict `json:"requirements,omitempty"`
	// Reports lists the observation reports the evaluation read, with digests.
	Reports []VerificationReportRef `json:"reports,omitempty"`
	// Counts is the bounded roll-up of Requirements.
	Counts SpecVerificationCounts `json:"counts"`
	// Diagnostics carries group-scoped collection findings.
	Diagnostics []diag.Diagnostic `json:"diagnostics,omitempty"`
	// Unconsulted lists, sorted by project, the candidate projects the gate
	// asked for this group's unresolved checks and could not consult, each with
	// why. Absent means "not recorded": the session's own observations closed
	// the group, every candidate answered, or an older CLI wrote the record.
	Unconsulted []UnconsultedCandidate `json:"unconsulted,omitempty"`
}

// UnconsultedCandidate is one candidate project the gate could not consult:
// its test did not run in the session, and no cache entry answered for it.
type UnconsultedCandidate struct {
	// Project is the candidate project's canonical ID.
	Project string `json:"project"`
	// Reason is why, from the closed UnconsultedReason set.
	Reason UnconsultedReason `json:"reason"`
}

// UnconsultedReason is the closed set of reasons a candidate was not
// consulted. Each one matches a cause the unobserved-requirement warning
// states in prose.
type UnconsultedReason string

const (
	// UnconsultedRemoteUnreachable means the remote cache lookup for the
	// candidate's report task failed. Running the same change again can
	// answer it.
	UnconsultedRemoteUnreachable UnconsultedReason = "remote-unreachable"
	// UnconsultedRemoteTimeout means the remote cache did not answer that
	// lookup in time. Running the same change again can answer it.
	UnconsultedRemoteTimeout UnconsultedReason = "remote-timeout"
	// UnconsultedNoEntry means the caches answered, and hold no entry of the
	// report task for these inputs.
	UnconsultedNoEntry UnconsultedReason = "no-entry"
	// UnconsultedNoCache means the run reads no cache, under --no-cache or
	// without a cache store.
	UnconsultedNoCache UnconsultedReason = "no-cache"
	// UnconsultedNotCacheable means the report task has no cache key: it is
	// not cacheable, or it runs without its key, so no observation can be
	// recovered.
	UnconsultedNotCacheable UnconsultedReason = "not-cacheable"
	// UnconsultedPlanFailed means the candidates' test plan or cache keys
	// could not be derived.
	UnconsultedPlanFailed UnconsultedReason = "plan-failed"
)

// ValidUnconsultedReasons is the closed UnconsultedReason vocabulary.
var ValidUnconsultedReasons = map[UnconsultedReason]bool{
	UnconsultedRemoteUnreachable: true,
	UnconsultedRemoteTimeout:     true,
	UnconsultedNoEntry:           true,
	UnconsultedNoCache:           true,
	UnconsultedNotCacheable:      true,
	UnconsultedPlanFailed:        true,
}

// SpecRequirementVerdict is one textual requirement's decided state.
type SpecRequirementVerdict struct {
	// Requirement is the shared spec-local and feature-local identity.
	Requirement string `json:"requirement"`
	// State is the closed executable-verification state.
	State RequirementVerificationState `json:"state"`
	// Checks classifies every declared check, sorted by check identity. Empty
	// for unmapped and unexecutable requirements.
	Checks []SpecCheckVerdict `json:"checks,omitempty"`
}

// SpecCheckVerdict is one declared check's decided state with its bounded
// provenance.
type SpecCheckVerdict struct {
	Check string `json:"check"`
	// State is the closed per-check classification and Reason its stable code.
	State  CheckState `json:"state"`
	Reason string     `json:"reason,omitempty"`
	// Path and Symbol echo the observed declaration, relative to the reporting
	// project's root. Empty when the check was never observed.
	Path   string `json:"path,omitempty"`
	Symbol string `json:"symbol,omitempty"`
	// Measurement echoes a threshold observation's aggregate.
	Measurement *ObservationMeasurement `json:"measurement,omitempty"`
	// Hosts echoes the hosts an unsupported-host observation names: the
	// hosts whose run proves the check.
	Hosts []string `json:"hosts,omitempty"`
}

// VerificationReportRef is bounded provenance for one observation report the
// gate read: which task produced it, where the bytes were read from, and the
// exact content digest recorded at read time.
type VerificationReportRef struct {
	// Task is the producing task's canonical key.
	Task string `json:"task"`
	// Project is the reporting project's canonical ID.
	Project string `json:"project"`
	// Path is the workspace-relative artifact path the bytes were read from.
	Path string `json:"path"`
	// Digest is the lower-case sha256:<hex> content address of those bytes.
	Digest string `json:"digest"`
	// Restored is true when Task did not run in the session that decided this
	// record: the bytes came from that task's own cache entry, read at the key
	// the current inputs derive. Recording it keeps Reports honest — a reader
	// must be able to tell evidence a run produced from evidence a run
	// recovered, even though both are the same bytes under the same key.
	Restored bool `json:"restored,omitempty"`
}

// SpecVerificationCounts is the bounded per-group roll-up.
type SpecVerificationCounts struct {
	SpecRequirements int `json:"specRequirements"`
	Executable       int `json:"executable"`
	Verified         int `json:"verified"`
	Unmapped         int `json:"unmapped"`
	Unexecutable     int `json:"unexecutable"`
	Missing          int `json:"missing"`
	Stale            int `json:"stale"`
	Contradicted     int `json:"contradicted"`
	// Unobserved counts the requirements whose unresolved checks had no
	// observation source in scope at all. They are executable and they are not
	// verified, but they are reported and warned rather than sanctioned — see
	// RequirementUnobserved and GroupBlocks.
	Unobserved int `json:"unobserved,omitempty"`
	// UnsupportedHost counts the requirements whose unresolved checks only
	// other hosts can run. They are executable and not verified, and they are
	// reported and warned rather than sanctioned — see
	// RequirementUnsupportedHost and GroupBlocks.
	UnsupportedHost int `json:"unsupportedHost,omitempty"`
}

// CountSpecVerdicts folds requirement verdicts into the closed roll-up, so
// every surface derives counts one way.
func CountSpecVerdicts(verdicts []SpecRequirementVerdict) SpecVerificationCounts {
	counts := SpecVerificationCounts{SpecRequirements: len(verdicts)}
	for _, verdict := range verdicts {
		switch verdict.State {
		case RequirementVerified:
			counts.Verified++
			counts.Executable++
		case RequirementUnmapped:
			counts.Unmapped++
		case RequirementUnexecutable:
			counts.Unexecutable++
		case RequirementMissing:
			counts.Missing++
			counts.Executable++
		case RequirementStale:
			counts.Stale++
			counts.Executable++
		case RequirementContradicted:
			counts.Contradicted++
			counts.Executable++
		case RequirementUnobserved:
			counts.Unobserved++
			counts.Executable++
		case RequirementUnsupportedHost:
			counts.UnsupportedHost++
			counts.Executable++
		}
	}
	return counts
}

// GroupBlocks is the one blocking rule every surface shares: a group blocks
// exactly when its committed mode is enforce and either a textual requirement
// resolved to a state other than verified, unobserved or unsupported-host, or
// the group's own inputs produced an error finding. Report and off never
// block, whatever was found.
//
// RequirementUnsupportedHost does not block either: the run's host cannot
// execute the check, and the hosts that can still prove it, since on one of
// them the check stays missing.
//
// RequirementUnobserved does not block either, and it is not a weakening of the rule: it means no producer that could have
// reported the check was in scope, so the run has no evidence either way and
// sanctioning it would fail a build for work it was never asked to observe.
// These two are the only non-verified states that do not block. Every state that rests on an observation that DID arrive — contradicted, a
// skipped check, an uninterpretable one, a stale one — still blocks, so a
// failing or skipped attestation can never reach this exemption.
func GroupBlocks(mode VerificationMode, verdicts []SpecRequirementVerdict, diagnostics []diag.Diagnostic) bool {
	if mode != VerificationModeEnforce {
		return false
	}
	if diag.HasErrors(diagnostics) {
		return true
	}
	for _, verdict := range verdicts {
		if verdict.State != RequirementVerified && verdict.State != RequirementUnobserved &&
			verdict.State != RequirementUnsupportedHost {
			return true
		}
	}
	return false
}

// Unobservable reports whether a verdict's only defect is a declared check that
// no observation reported: the requirement is missing, and each of its checks is
// either satisfied or missing with ReasonCheckNotObserved, at least one of them
// missing. A check reported skipped, failed, stale, duplicated or in a shape the
// criterion cannot read rests on an observation that DID arrive, so it never
// qualifies.
//
// It is the one eligibility rule for RequirementUnobserved. The collector
// reclassifies exactly these verdicts when an attester could not be consulted,
// and a verifier replaying a record accepts the state exactly where the pure
// evaluator yields such a verdict.
func Unobservable(verdict SpecRequirementVerdict) bool {
	if verdict.State != RequirementMissing {
		return false
	}
	unobserved := false
	for _, check := range verdict.Checks {
		switch {
		case check.State == CheckSatisfied:
		case check.State == CheckMissing && check.Reason == ReasonCheckNotObserved:
			unobserved = true
		default:
			return false
		}
	}
	return unobserved
}

// UnsupportedOnHost reports whether a verdict's only defect is checks that
// only other hosts can run: the requirement is missing, each of its checks is
// satisfied or missing with ReasonCheckUnsupportedHost, at least one of them
// missing, and none of those names host among its hosts. host is the
// GOOS/GOARCH pair the gate runs on.
//
// It is the one eligibility rule for RequirementUnsupportedHost. A check
// reported skipped, failed, stale, duplicated or never observed keeps the
// requirement out of it, and so does a check whose hosts include host: there
// the check could run, and a missing proof is a missing proof.
func UnsupportedOnHost(verdict SpecRequirementVerdict, host string) bool {
	if verdict.State != RequirementMissing {
		return false
	}
	elsewhere := false
	for _, check := range verdict.Checks {
		switch {
		case check.State == CheckSatisfied:
		case check.State == CheckMissing && check.Reason == ReasonCheckUnsupportedHost &&
			len(check.Hosts) > 0 && !HostRuns(check.Hosts, host):
			elsewhere = true
		default:
			return false
		}
	}
	return elsewhere
}

// ParseSpecVerificationRecord strictly parses one persisted record.
func ParseSpecVerificationRecord(data []byte) (*SpecVerificationRecord, []diag.Diagnostic) {
	if err := requireExactProtocolVersion(data, SpecVerificationRecordProtocolVersion); err != nil {
		return nil, []diag.Diagnostic{versionOrParseDiagnostic(err)}
	}
	var record SpecVerificationRecord
	if err := decodeStrictJSON(data, &record); err != nil {
		return nil, []diag.Diagnostic{parseDiagnostic(err)}
	}
	return &record, nil
}

// ValidateSpecVerificationRecord validates one record in isolation.
func ValidateSpecVerificationRecord(input *SpecVerificationRecord) []diag.Diagnostic {
	if input == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeParseError, "", "spec verification record is nil")}
	}
	var diagnostics []diag.Diagnostic
	if input.ProtocolVersion != SpecVerificationRecordProtocolVersion {
		diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidProtocolVersion, "protocolVersion",
			"protocolVersion %d is not supported (want exactly %d)", input.ProtocolVersion, SpecVerificationRecordProtocolVersion))
	}
	if _, err := time.Parse(time.RFC3339, input.GeneratedAt); err != nil {
		diagnostics = append(diagnostics, diag.Errorf(ErrorCodeParseError, "generatedAt",
			"generatedAt must be an RFC 3339 instant"))
	}
	if input.Groups == nil {
		diagnostics = append(diagnostics, diag.Errorf(ErrorCodeParseError, "groups", "groups is required and must be an array"))
	}
	if len(input.Groups) > specVerificationMaxGroups {
		diagnostics = append(diagnostics, diag.Errorf(ErrorCodeSensitiveContent, "groups",
			"record exceeds the bounded group limit of %d", specVerificationMaxGroups))
		sortDiagnostics(diagnostics)
		return diagnostics
	}
	seen := make(map[string]bool, len(input.Groups))
	for i, group := range input.Groups {
		field := fmt.Sprintf("groups[%d]", i)
		if group.Project == "" {
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidID, field+".project", "group project is required"))
		}
		if !validVerificationModes[group.Mode] {
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidVerification, field+".mode",
				"mode %q is not a verification mode", group.Mode))
		}
		if group.Target != "" {
			if _, valid := StageRank(group.Target); !valid {
				diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidStage, field+".target",
					"target %q is not a maturity stage", group.Target))
			}
		}
		for j, verdict := range group.Requirements {
			if !ValidRequirementVerificationStates[verdict.State] {
				diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidVerification,
					fmt.Sprintf("%s.requirements[%d].state", field, j),
					"state %q is not an executable-verification state", verdict.State))
			}
		}
		for j, candidate := range group.Unconsulted {
			candidateField := fmt.Sprintf("%s.unconsulted[%d]", field, j)
			if candidate.Project == "" {
				diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidID, candidateField+".project",
					"unconsulted candidate project is required"))
			}
			if !ValidUnconsultedReasons[candidate.Reason] {
				diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidVerification, candidateField+".reason",
					"reason %q is not an unconsulted-candidate reason", candidate.Reason))
			}
		}
		key := group.Project + "\x00" + group.Feature
		if seen[key] {
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeDuplicateSpec, field,
				"group (%q, %q) is duplicated", group.Project, group.Feature))
		}
		seen[key] = true
	}
	sortDiagnostics(diagnostics)
	return diagnostics
}

// CanonicalSpecVerificationRecord returns a deterministically ordered copy.
func CanonicalSpecVerificationRecord(input *SpecVerificationRecord) *SpecVerificationRecord {
	if input == nil {
		return nil
	}
	out := *input
	// Groups stays a non-nil array on the wire: appending zero elements onto a
	// nil slice would turn an empty record's groups into JSON null, which the
	// record's own strict validator refuses — a test session with no
	// spec-owning projection in scope must still persist a readable record.
	out.Groups = append(make([]SpecVerificationGroup, 0, len(input.Groups)), input.Groups...)
	for i := range out.Groups {
		group := &out.Groups[i]
		group.Requirements = append([]SpecRequirementVerdict(nil), group.Requirements...)
		for j := range group.Requirements {
			group.Requirements[j].Checks = append([]SpecCheckVerdict(nil), group.Requirements[j].Checks...)
			for k := range group.Requirements[j].Checks {
				check := &group.Requirements[j].Checks[k]
				if len(check.Hosts) > 0 {
					check.Hosts = append([]string(nil), check.Hosts...)
					sort.Strings(check.Hosts)
				}
			}
			sort.Slice(group.Requirements[j].Checks, func(a, b int) bool {
				return group.Requirements[j].Checks[a].Check < group.Requirements[j].Checks[b].Check
			})
		}
		sort.Slice(group.Requirements, func(a, b int) bool {
			return group.Requirements[a].Requirement < group.Requirements[b].Requirement
		})
		group.Reports = append([]VerificationReportRef(nil), group.Reports...)
		sort.Slice(group.Reports, func(a, b int) bool {
			if group.Reports[a].Task != group.Reports[b].Task {
				return group.Reports[a].Task < group.Reports[b].Task
			}
			return group.Reports[a].Path < group.Reports[b].Path
		})
		group.Unconsulted = append([]UnconsultedCandidate(nil), group.Unconsulted...)
		sort.Slice(group.Unconsulted, func(a, b int) bool {
			return group.Unconsulted[a].Project < group.Unconsulted[b].Project
		})
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		if out.Groups[i].Project != out.Groups[j].Project {
			return out.Groups[i].Project < out.Groups[j].Project
		}
		return out.Groups[i].Feature < out.Groups[j].Feature
	})
	return &out
}

// MarshalSpecVerificationRecord encodes the canonical wire form.
func MarshalSpecVerificationRecord(record *SpecVerificationRecord) ([]byte, error) {
	return marshalCanonical(CanonicalSpecVerificationRecord(record))
}
