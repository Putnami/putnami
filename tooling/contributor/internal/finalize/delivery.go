package finalize

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	collab "go.putnami.dev/protocol/collaboration"
	"go.putnami.dev/sdk/extension/robustio"

	"go.putnami.dev/tooling/contributor/internal/agentsession"
)

// deliveryRecordVersion is the version of the hosted delivery record.
const deliveryRecordVersion = 1

// deliveryRecordKind names the record in its own document.
const deliveryRecordKind = "hosted-delivery"

// loopStages are the stages of the contribution loop, in order.
var loopStages = []string{"talk", "declare", "show", "code", "check", "prove", "validate", "merge"}

// SessionStages reads the loop stages that the agent session running the
// command recorded with `putnami agent stage`. It fails when no session is
// found, and names why.
type SessionStages func(ctx context.Context) (agentsession.SessionStages, error)

// AgentSessionStages reads them from the session store of the workspace at
// root, as `putnami agent stage` finds the current session.
func AgentSessionStages(root string) SessionStages {
	return func(ctx context.Context) (agentsession.SessionStages, error) {
		return agentsession.NewEnv(root, nil).RecordedStages(ctx)
	}
}

// DeliveryRecord is the record `change finalize --gate ci` writes for a task
// it delivers without --workflow-file. It says what the session recorded
// locally and what it owes to the hosted gate and to the merge, and claims
// no stage passed: the hosted checks, then the merge, settle what is owed.
type DeliveryRecord struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	// Task is the task the proposal delivers.
	Task collab.Ref `json:"task"`
	// TaskURL is the task's address, when the provider answers one.
	TaskURL string `json:"taskUrl,omitempty"`
	// Delivery is complete, which closes the task at merge, or partial,
	// which leaves it open.
	Delivery string `json:"delivery"`
	// TaskReference is the line the body carries for the task, if any.
	TaskReference string          `json:"taskReference,omitempty"`
	Binding       DeliveryBinding `json:"binding"`
	// Session is the agent session whose stages the record holds, or nil
	// with SessionUnavailable saying why none was read.
	Session            *DeliverySession `json:"session,omitempty"`
	SessionUnavailable string           `json:"sessionUnavailable,omitempty"`
	// Stages lists each loop stage, in order, as recorded or not-recorded by
	// the session. A recorded stage is one the session entered: the record
	// does not claim it passed.
	Stages []DeliveryStage `json:"stages"`
	// Owed lists what the hosted gate and the merge still run.
	Owed []OwedStep `json:"owed"`
}

// DeliveryBinding fixes the candidate the record describes.
type DeliveryBinding struct {
	Base        string `json:"base"`
	BaseSHA     string `json:"baseSHA"`
	Branch      string `json:"branch"`
	HeadSHA     string `json:"headSHA"`
	Fingerprint string `json:"fingerprint"`
}

// DeliverySession names the agent session the stages come from.
type DeliverySession struct {
	Engine string `json:"engine"`
	ID     string `json:"id"`
}

// DeliveryStage is one loop stage of the record.
type DeliveryStage struct {
	Stage string `json:"stage"`
	// State is recorded or not-recorded.
	State string `json:"state"`
	// At is when the session first entered it, when known.
	At string `json:"at,omitempty"`
}

// OwedStep is a step the record owes to a later gate: never passed here.
type OwedStep struct {
	// Step is final-gate or merge.
	Step string `json:"step"`
	// To names who runs it: the hosted checks, a merge queue or auto-merge.
	To string `json:"to"`
	// Checks are the hosted checks that stand for the final gate.
	Checks []string `json:"checks,omitempty"`
	// State is always owed.
	State string `json:"state"`
}

// FileRef is the exact bytes of a file the run wrote.
type FileRef struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// deliveryRecordNeeded reports whether the run writes a delivery record: a
// hosted gate that delivers a task without a workflow record.
func (c *publicationCandidate) deliveryRecordNeeded() bool {
	return c.opts.Gate == "ci" && c.opts.TaskID != "" && c.opts.WorkflowFile == ""
}

// unsafeRecordName matches what a task id may not bring into a file name.
var unsafeRecordName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// deliveryRecordPath is where the record of the candidate lives, under the
// ignored .putnami/<task>/ directory of the run.
func (c *publicationCandidate) deliveryRecordPath() string {
	task := strings.Trim(unsafeRecordName.ReplaceAllString(c.opts.TaskID, "-"), ".-")
	if task == "" {
		task = "task"
	}
	head := c.head
	if len(head) > 12 {
		head = head[:12]
	}
	return filepath.Join(".putnami", task, "hosted-delivery-"+head+".json")
}

// owedSteps names what the hosted gate and the merge still run for the
// candidate.
func (c *publicationCandidate) owedSteps() []OwedStep {
	checks := append([]string(nil), c.policy.Verification.CIGate.Checks...)
	gate := OwedStep{Step: "final-gate", To: "hosted checks on the head", Checks: checks, State: "owed"}
	merge := OwedStep{Step: "merge", To: "the repository's merge rules", State: "owed"}
	if c.queueGate() {
		gate.To = queueGatePrefix + c.opts.Base
		merge.To = queueGatePrefix + c.opts.Base
	}
	if c.policy.Publication.AutoMerge != "" {
		merge.To = "auto-merge (" + string(c.policy.Publication.AutoMerge) + ") through " + merge.To
	}
	return []OwedStep{gate, merge}
}

// deliveryRecord builds the record of the candidate from the session's
// recorded stages.
func (f Finalizer) deliveryRecord(ctx context.Context, c *publicationCandidate) DeliveryRecord {
	record := DeliveryRecord{Version: deliveryRecordVersion, Kind: deliveryRecordKind,
		Task: c.task.Ref, TaskURL: c.task.URL, Delivery: "complete", TaskReference: c.taskReference,
		Binding: DeliveryBinding{Base: c.opts.Base, BaseSHA: c.baseSHA, Branch: c.opts.Branch, HeadSHA: c.head, Fingerprint: c.fingerprint},
		Owed:    c.owedSteps()}
	if c.opts.PartialDelivery {
		record.Delivery = "partial"
	}
	entered := map[string]time.Time{}
	if f.Stages == nil {
		record.SessionUnavailable = "no session reader"
	} else if stages, err := f.Stages(ctx); err != nil {
		record.SessionUnavailable = err.Error()
	} else {
		record.Session = &DeliverySession{Engine: stages.Engine, ID: stages.Session}
		for _, mark := range stages.Stages {
			name := string(mark.Stage)
			if at, seen := entered[name]; !seen || at.IsZero() {
				entered[name] = mark.At
			}
		}
	}
	for _, stage := range loopStages {
		entry := DeliveryStage{Stage: stage, State: "not-recorded"}
		if at, ok := entered[stage]; ok {
			entry.State = "recorded"
			if !at.IsZero() {
				entry.At = at.UTC().Format(time.RFC3339)
			}
		}
		record.Stages = append(record.Stages, entry)
	}
	return record
}

// writeDeliveryRecord writes the record of the candidate, before any
// external write, and keeps its reference for the result.
func (f Finalizer) writeDeliveryRecord(ctx context.Context, c *publicationCandidate) error {
	if !c.deliveryRecordNeeded() {
		return nil
	}
	relative := c.deliveryRecordPath()
	ignored, err := f.Git.Ignored(filepath.ToSlash(relative))
	if err != nil {
		return fmt.Errorf("write the delivery record: %w", err)
	}
	if !ignored {
		return fmt.Errorf("the delivery record %s would dirty the tree, since git does not ignore it: ignore .putnami/ in .gitignore, as a Putnami workspace does", filepath.ToSlash(relative))
	}
	path := filepath.Join(f.Root, relative)
	// A rerun on the same candidate keeps the record it wrote first: the
	// verification comment, and its idempotency key, stay the same.
	if data, err := os.ReadFile(path); err == nil {
		var kept DeliveryRecord
		if json.Unmarshal(data, &kept) == nil && c.sameDelivery(kept) && wellFormedRecord(kept, data) {
			sum := sha256.Sum256(data)
			c.delivery = &kept
			c.deliveryRef = &FileRef{Path: filepath.ToSlash(relative), SHA256: hex.EncodeToString(sum[:])}
			return nil
		}
	}
	record := f.deliveryRecord(ctx, c)
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("write the delivery record: %w", err)
	}
	if err := robustio.WriteFile(path, data, 0o644, nil); err != nil {
		return fmt.Errorf("write the delivery record: %w", err)
	}
	sum := sha256.Sum256(data)
	c.delivery = &record
	c.deliveryRef = &FileRef{Path: filepath.ToSlash(relative), SHA256: hex.EncodeToString(sum[:])}
	return nil
}

// sameDelivery reports whether kept is the record of this candidate's
// delivery: the same version, task, delivery, reference, binding and owed
// steps.
func (c *publicationCandidate) sameDelivery(kept DeliveryRecord) bool {
	binding := DeliveryBinding{Base: c.opts.Base, BaseSHA: c.baseSHA, Branch: c.opts.Branch, HeadSHA: c.head, Fingerprint: c.fingerprint}
	delivery := "complete"
	if c.opts.PartialDelivery {
		delivery = "partial"
	}
	owed, _ := json.Marshal(c.owedSteps())
	keptOwed, _ := json.Marshal(kept.Owed)
	return kept.Version == deliveryRecordVersion && kept.Kind == deliveryRecordKind && kept.Task == c.task.Ref &&
		kept.Delivery == delivery && kept.TaskReference == c.taskReference && kept.Binding == binding &&
		string(owed) == string(keptOwed)
}

// wellFormedRecord reports whether data is a record this code writes: its
// exact encoding, the eight loop stages in order, each recorded or
// not-recorded at a valid time, and a session or the reason there is none.
// Anything else, such as a hand-edited record, is written again.
func wellFormedRecord(kept DeliveryRecord, data []byte) bool {
	encoded, err := json.MarshalIndent(kept, "", "  ")
	if err != nil || string(append(encoded, '\n')) != string(data) {
		return false
	}
	if (kept.Session == nil) == (kept.SessionUnavailable == "") || len(kept.Stages) != len(loopStages) {
		return false
	}
	for i, stage := range kept.Stages {
		if stage.Stage != loopStages[i] {
			return false
		}
		switch stage.State {
		case "recorded":
			if stage.At != "" {
				if _, err := time.Parse(time.RFC3339, stage.At); err != nil {
					return false
				}
			}
		case "not-recorded":
			if stage.At != "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// deliveryLine is the verification comment's line for the record: the
// stages the session recorded, and what is still owed once the hosted checks
// passed, the merge, and under a queue gate the final gate too. A session
// that was not found reads "none (no session found)": the local reason, which
// names paths of this machine, stays in the record.
func (c *publicationCandidate) deliveryLine() string {
	if c.delivery == nil {
		return ""
	}
	var recorded []string
	for _, stage := range c.delivery.Stages {
		if stage.State == "recorded" {
			recorded = append(recorded, stage.Stage)
		}
	}
	stages := "none"
	if len(recorded) > 0 {
		stages = strings.Join(recorded, ", ")
	} else if c.delivery.Session == nil {
		stages = "none (no session found)"
	}
	var owed []string
	for _, step := range c.delivery.Owed {
		if step.Step == "final-gate" && !c.queueGate() {
			// The comment follows the passing hosted checks.
			continue
		}
		text := step.Step + " to " + step.To
		if len(step.Checks) > 0 {
			text += " (" + strings.Join(step.Checks, ", ") + ")"
		}
		owed = append(owed, text)
	}
	return fmt.Sprintf("- delivery record %s: stages recorded: %s; owed: %s", c.deliveryRef.Path, stages, strings.Join(owed, "; "))
}
