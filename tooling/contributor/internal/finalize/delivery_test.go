package finalize

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	collab "go.putnami.dev/protocol/collaboration"
	"go.putnami.dev/protocol/features/spectest"

	"go.putnami.dev/tooling/contributor/internal/agentsession"
)

const deliveryFeature = "tooling/contributor-executable"

// deliveryFixture is a hosted ready publication of task 42 without a
// workflow record, by a session that recorded every stage up to merge,
// through a provider that offers automerge and review, with passing checks.
func deliveryFixture(t *testing.T) (Finalizer, *finalizerGit, *finalizerProvider, Options) {
	t.Helper()
	f, git, provider, opts := finalizerFixture(t)
	withCIGate(t, f, `{"checks":["Putnami CI"]}`)
	provider.autoMergeOffered, provider.reviewOffered = true, true
	provider.checks = collab.Checks{State: collab.ChecksStatePassing, Commit: git.head,
		Items: []collab.Check{{Name: "Putnami CI", State: collab.CheckStatePassing}}}
	opts.Gate, opts.VerificationFile = "ci", ""
	opts.TaskSource, opts.TaskID = provider.task.Ref.Source, provider.task.Ref.ID
	f.Verify = func(context.Context, string, string) (Verified, error) {
		t.Fatal("the hosted route called the local verifier")
		return Verified{}, nil
	}
	f.Workflow = func(context.Context, HostedWorkflowRequest) (HostedWorkflowResult, error) {
		t.Fatal("a delivery without a workflow record reached the workflow verifier")
		return HostedWorkflowResult{}, nil
	}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f.Stages = func(context.Context) (agentsession.SessionStages, error) {
		var marks []agentsession.StageMark
		for i, stage := range []collab.LoopStage{"talk", "declare", "show", "code", "check", "code", "check", "prove", "validate", "merge"} {
			marks = append(marks, agentsession.StageMark{Stage: stage, At: at.Add(time.Duration(i) * time.Minute)})
		}
		return agentsession.SessionStages{Engine: "claude-code", Session: "session-1", Stages: marks}, nil
	}
	return f, git, provider, opts
}

// readDeliveryRecord reads the record the result names and checks its digest.
func readDeliveryRecord(t *testing.T, f Finalizer, result Result) (DeliveryRecord, string) {
	t.Helper()
	if result.DeliveryRecord == nil {
		t.Fatalf("the result names no delivery record: %+v", result)
	}
	data, err := os.ReadFile(filepath.Join(f.Root, result.DeliveryRecord.Path))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != result.DeliveryRecord.SHA256 {
		t.Fatalf("the delivery record digest %s does not match its bytes", result.DeliveryRecord.SHA256)
	}
	var record DeliveryRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	return record, string(data)
}

func TestACompleteHostedDeliveryWritesItsRecordAndClosesTheTask(t *testing.T) {
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "the-hosted-gate-writes-the-delivery-record")
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "a-complete-hosted-delivery-closes-its-task")
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "owed-steps-are-never-passed")
	f, git, provider, opts := deliveryFixture(t)
	result, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(provider.proposal.Body, "Closes https://github.com/acme/app/issues/42") {
		t.Fatalf("the complete delivery lost its closing task reference: %s", provider.proposal.Body)
	}
	if provider.transitions != 1 || provider.task.State != "blocked" {
		t.Fatalf("the task was not delivered: transitions=%d state=%s", provider.transitions, provider.task.State)
	}
	if result.AutoMerge == nil || !result.AutoMerge.Enabled || len(provider.autoMerges) != 1 {
		t.Fatalf("auto-merge was not turned on: %+v", result.AutoMerge)
	}
	if result.Gate != "hosted checks passed on "+git.head || result.HostedWorkflowReceipt != nil || len(result.ReadyUnits) != 0 {
		t.Fatalf("the hosted gate claimed a workflow unit: %+v", result)
	}
	if result.DeliveryRecord == nil || result.DeliveryRecord.Path != ".putnami/42/hosted-delivery-012345678901.json" {
		t.Fatalf("the delivery record is not under the run directory: %+v", result.DeliveryRecord)
	}
	record, raw := readDeliveryRecord(t, f, result)
	if record.Version != 1 || record.Kind != "hosted-delivery" || record.Delivery != "complete" ||
		record.Task != provider.task.Ref || record.TaskURL != provider.task.URL ||
		record.TaskReference != "Closes https://github.com/acme/app/issues/42" {
		t.Fatalf("the delivery record names another delivery: %+v", record)
	}
	if record.Binding != (DeliveryBinding{Base: "main", BaseSHA: git.baseSHA, Branch: "topic", HeadSHA: git.head, Fingerprint: git.fingerprint}) {
		t.Fatalf("the delivery record binds another candidate: %+v", record.Binding)
	}
	if record.Session == nil || record.Session.Engine != "claude-code" || record.Session.ID != "session-1" || record.SessionUnavailable != "" {
		t.Fatalf("the delivery record lost the session: %+v", record)
	}
	if len(record.Stages) != 8 {
		t.Fatalf("the delivery record lists %d stages, want the eight loop stages", len(record.Stages))
	}
	for i, stage := range record.Stages {
		if stage.Stage != loopStages[i] || stage.State != "recorded" || stage.At == "" {
			t.Fatalf("stage %d is %+v", i, stage)
		}
	}
	// A stage entered twice keeps the time the session first entered it.
	if record.Stages[3].At != "2026-12-01T09:03:00Z" {
		t.Fatalf("the code stage was first entered at %s", record.Stages[3].At)
	}
	want := []OwedStep{
		{Step: "final-gate", To: "hosted checks on the head", Checks: []string{"Putnami CI"}, State: "owed"},
		{Step: "merge", To: "auto-merge (squash) through the repository's merge rules", State: "owed"},
	}
	if len(record.Owed) != len(want) {
		t.Fatalf("owed %+v", record.Owed)
	}
	for i := range want {
		if record.Owed[i].Step != want[i].Step || record.Owed[i].To != want[i].To || record.Owed[i].State != "owed" ||
			strings.Join(record.Owed[i].Checks, ",") != strings.Join(want[i].Checks, ",") {
			t.Fatalf("owed step %d is %+v, want %+v", i, record.Owed[i], want[i])
		}
	}
	if strings.Contains(raw, `"passed"`) {
		t.Fatalf("the delivery record claims a passed stage:\n%s", raw)
	}
	if len(provider.reviewBodies) != 1 || !strings.Contains(provider.reviewBodies[0],
		"- delivery record .putnami/42/hosted-delivery-012345678901.json: stages recorded: talk, declare, show, code, check, prove, validate, merge; "+
			"owed: merge to auto-merge (squash) through the repository's merge rules") {
		t.Fatalf("the verification comment does not name what is owed: %v", provider.reviewBodies)
	}
}

func TestAFailingHostedCheckReturnsTheDeliveryToDraft(t *testing.T) {
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "a-failing-hosted-check-returns-the-delivery-to-draft")
	f, git, provider, opts := deliveryFixture(t)
	provider.checks = collab.Checks{State: collab.ChecksStateFailing, Commit: git.head,
		Items: []collab.Check{{Name: "Putnami CI", State: collab.CheckStateFailing}}}
	_, err := f.Run(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "hosted checks failing; proposal returned to draft") {
		t.Fatalf("a failing hosted check did not fail the run: %v", err)
	}
	if provider.proposal.State != collab.ProposalStateDraft || provider.transitions != 0 || len(provider.autoMerges) != 0 || provider.reviews != 0 {
		t.Fatalf("a failing hosted check went on: state=%s transitions=%d automerges=%d reviews=%d",
			provider.proposal.State, provider.transitions, len(provider.autoMerges), provider.reviews)
	}
	if _, err := os.Stat(filepath.Join(f.Root, ".putnami", "42", "hosted-delivery-012345678901.json")); err != nil {
		t.Fatalf("the delivery record was not written before the publication: %v", err)
	}
}

func TestAPartialWithoutAWorkflowWritesTheDeliveryRecord(t *testing.T) {
	spectest.Proves(t, deliveryFeature, "squash-ready-publication", "a-partial-without-a-workflow-writes-the-delivery-record")
	f, _, provider, opts := deliveryFixture(t)
	opts.PartialDelivery = true
	result, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if provider.transitions != 0 || strings.Contains(provider.proposal.Body, "Closes ") ||
		!strings.Contains(provider.proposal.Body, "Refs https://github.com/acme/app/issues/42") {
		t.Fatalf("the partial delivery closed or moved its task: transitions=%d body=%s", provider.transitions, provider.proposal.Body)
	}
	if result.AutoMerge == nil || !result.AutoMerge.Enabled {
		t.Fatalf("the ready partial delivery did not turn auto-merge on: %+v", result.AutoMerge)
	}
	record, _ := readDeliveryRecord(t, f, result)
	if record.Delivery != "partial" || record.TaskReference != "Refs https://github.com/acme/app/issues/42" {
		t.Fatalf("the partial record names another delivery: %+v", record)
	}
}

func TestADeliveryWithoutASessionRecordsNoStage(t *testing.T) {
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "the-hosted-gate-writes-the-delivery-record")
	f, _, provider, opts := deliveryFixture(t)
	f.Stages = func(context.Context) (agentsession.SessionStages, error) {
		return agentsession.SessionStages{}, errors.New("no agent session found for this checkout: see /home/someone/.putnami/contributor/sessions/hook.log")
	}
	result, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	record, _ := readDeliveryRecord(t, f, result)
	if record.Session != nil || record.SessionUnavailable != "no agent session found for this checkout: see /home/someone/.putnami/contributor/sessions/hook.log" {
		t.Fatalf("the record invented a session: %+v", record)
	}
	for _, stage := range record.Stages {
		if stage.State != "not-recorded" || stage.At != "" {
			t.Fatalf("stage %+v recorded without a session", stage)
		}
	}
	// The local reason stays in the record: the public comment names no path
	// of this machine.
	if provider.transitions != 1 || !strings.Contains(provider.reviewBodies[0], "stages recorded: none (no session found); owed: merge") ||
		strings.Contains(provider.reviewBodies[0], "hook.log") {
		t.Fatalf("the delivery without a session: transitions=%d comment=%v", provider.transitions, provider.reviewBodies)
	}
}

func TestAQueueGateOwesTheFinalGateAndTheMergeToTheQueue(t *testing.T) {
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "owed-steps-are-never-passed")
	f, _, provider, opts := queueFixture(t)
	provider.reviewOffered = true
	opts.TaskSource, opts.TaskID = provider.task.Ref.Source, provider.task.Ref.ID
	f.Stages = func(context.Context) (agentsession.SessionStages, error) {
		return agentsession.SessionStages{Engine: "codex", Session: "thread", Stages: []agentsession.StageMark{{Stage: "check"}}}, nil
	}
	result, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	record, _ := readDeliveryRecord(t, f, result)
	if len(record.Owed) != 2 || record.Owed[0].To != "merge queue of main" ||
		record.Owed[1].To != "auto-merge (squash) through merge queue of main" {
		t.Fatalf("a queue gate owes %+v", record.Owed)
	}
	for _, stage := range record.Stages {
		if (stage.Stage == "check") != (stage.State == "recorded") || stage.At != "" {
			t.Fatalf("stage %+v", stage)
		}
	}
	if provider.transitions != 1 || len(provider.autoMerges) != 1 {
		t.Fatalf("the queued delivery: transitions=%d automerges=%d", provider.transitions, len(provider.autoMerges))
	}
	if len(provider.reviewBodies) != 1 || !strings.Contains(provider.reviewBodies[0],
		"stages recorded: check; owed: final-gate to merge queue of main (Putnami CI); merge to auto-merge (squash) through merge queue of main") {
		t.Fatalf("the queued verification comment: %v", provider.reviewBodies)
	}
}

func TestADeliveryRecordNameKeepsTheTaskIDInsideTheRunDirectory(t *testing.T) {
	c := publicationCandidate{opts: Options{TaskID: "../x/42"}, head: "abc"}
	if got := c.deliveryRecordPath(); got != filepath.Join(".putnami", "x-42", "hosted-delivery-abc.json") {
		t.Fatalf("path %q", got)
	}
	c.opts.TaskID = ".."
	if got := c.deliveryRecordPath(); got != filepath.Join(".putnami", "task", "hosted-delivery-abc.json") {
		t.Fatalf("path %q", got)
	}
}

func TestADeliveryRecordGitWouldTrackStopsTheRunBeforeAnyWrite(t *testing.T) {
	f, git, provider, opts := deliveryFixture(t)
	git.notIgnored = true
	_, err := f.Run(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "the delivery record .putnami/42/hosted-delivery-012345678901.json would dirty the tree") ||
		git.pushes != 0 || provider.upserts != 0 {
		t.Fatalf("a tracked record path reached a write: err=%v pushes=%d upserts=%d", err, git.pushes, provider.upserts)
	}
}

func TestARerunOnTheSameHeadKeepsItsRecordAndItsComment(t *testing.T) {
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "the-hosted-gate-writes-the-delivery-record")
	f, _, provider, opts := deliveryFixture(t)
	first, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	// The session goes on between the two runs, or is no longer found.
	f.Stages = func(context.Context) (agentsession.SessionStages, error) {
		return agentsession.SessionStages{}, errors.New("no agent session found for this checkout")
	}
	provider.task.State, provider.task.Revision = collab.TaskStateInProgress, "task-revision"
	second, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if *second.DeliveryRecord != *first.DeliveryRecord {
		t.Fatalf("the rerun rewrote the record: %+v then %+v", first.DeliveryRecord, second.DeliveryRecord)
	}
	if len(provider.reviewBodies) != 2 || provider.reviewBodies[0] != provider.reviewBodies[1] {
		t.Fatalf("the rerun sent another verification comment under the same key: %q", provider.reviewBodies)
	}
	// Another candidate writes its own record.
	opts.PartialDelivery = true
	third, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	record, _ := readDeliveryRecord(t, f, third)
	if record.Delivery != "partial" || record.Session != nil {
		t.Fatalf("a partial rerun kept the complete record: %+v", record)
	}
}

func TestAHandEditedRecordIsWrittenAgain(t *testing.T) {
	spectest.Proves(t, deliveryFeature, "hosted-delivery-record", "owed-steps-are-never-passed")
	f, _, provider, opts := deliveryFixture(t)
	first, err := f.Run(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.Root, first.DeliveryRecord.Path)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*DeliveryRecord){
		"a forged stage name": func(r *DeliveryRecord) { r.Stages[0].Stage = "talk\n- ordinary gate: passed (forged)" },
		"a passed stage":      func(r *DeliveryRecord) { r.Stages[4].State = "passed" },
		"a lost session":      func(r *DeliveryRecord) { r.Session = nil },
		"a bad time":          func(r *DeliveryRecord) { r.Stages[1].At = "yesterday" },
	} {
		var record DeliveryRecord
		if err := json.Unmarshal(original, &record); err != nil {
			t.Fatal(err)
		}
		edit(&record)
		data, _ := json.MarshalIndent(record, "", "  ")
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		provider.task.State, provider.task.Revision = collab.TaskStateInProgress, "task-revision"
		result, err := f.Run(context.Background(), opts)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rewritten, _ := os.ReadFile(path)
		if string(rewritten) != string(original) || *result.DeliveryRecord != *first.DeliveryRecord {
			t.Fatalf("%s: the edited record was kept:\n%s", name, rewritten)
		}
	}
	// A record with other bytes than its encoding is written again too.
	if err := os.WriteFile(path, append([]byte(" "), original...), 0o644); err != nil {
		t.Fatal(err)
	}
	provider.task.State, provider.task.Revision = collab.TaskStateInProgress, "task-revision"
	if _, err := f.Run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if rewritten, _ := os.ReadFile(path); string(rewritten) != string(original) {
		t.Fatalf("a reformatted record was kept")
	}
	for _, body := range provider.reviewBodies {
		if strings.Contains(body, "forged") || strings.Contains(body, "passed (") {
			t.Fatalf("an edited record reached the comment: %s", body)
		}
	}
}
