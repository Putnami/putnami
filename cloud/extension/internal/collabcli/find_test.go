package collabcli

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	collab "go.putnami.dev/protocol/collaboration"
	"go.putnami.dev/protocol/features/spectest"
)

// listed is a proposal of the list read with the given id and state.
func listed(id string, state collab.ProposalState) collab.Proposal {
	p := proposal("main", "topic")
	p.Ref.ID, p.State = id, state
	return p
}

func findResult(t *testing.T, response collab.Response) collab.ProposalListResult {
	t.Helper()
	if response.Outcome != collab.OutcomeOK {
		t.Fatalf("outcome = %s: %+v", response.Outcome, response.Error)
	}
	var result collab.ProposalListResult
	if err := json.Unmarshal(response.Result, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func statesOf(items []collab.Proposal) []string {
	states := make([]string, len(items))
	for i, item := range items {
		states[i] = item.Ref.ID + ":" + string(item.State)
	}
	return states
}

// TestFindReadsAMergedProposalAsMerged reads each proposal Source's list
// answers closed once more through the status route: a pull request the merge
// queue merged answers merged, one closed without a merge stays closed, and
// an open one is not read again.
func TestFindReadsAMergedProposalAsMerged(t *testing.T) {
	spectest.Proves(t, feature, "reads-a-merged-proposal-as-merged", "collab-provider-find-reads-merged")
	root, env := linkedWorkspace(t)
	signIn(t, env)

	h := newHarness(t, root, env)
	h.source.listed = []collab.Proposal{listed("1749", collab.ProposalStateClosed), listed("1700", collab.ProposalStateClosed), listed("1886", collab.ProposalStateOpen)}
	h.source.states = map[string]collab.ProposalState{"1749": collab.ProposalStateMerged, "1700": collab.ProposalStateClosed}
	_, response := h.call(t, collab.ContractProposals, collab.OperationFind, `{"change":{"base":"main","head":"topic"}}`, "")
	if got, want := statesOf(findResult(t, response).Items), []string{"1749:merged", "1700:closed", "1886:open"}; !slices.Equal(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	var reads []string
	for _, call := range h.source.calls {
		if in, ok := call.input.(*collab.ProposalRefInput); ok {
			reads = append(reads, in.Ref.ID)
		}
	}
	if !slices.Equal(reads, []string{"1749", "1700"}) {
		t.Fatalf("status reads = %v, want one per closed proposal", reads)
	}

	// A find for merged proposals also asks Source for closed ones, on the
	// largest page, and answers only the merged ones.
	h = newHarness(t, root, env)
	h.source.listed = []collab.Proposal{listed("1749", collab.ProposalStateClosed), listed("1700", collab.ProposalStateClosed)}
	h.source.states = map[string]collab.ProposalState{"1749": collab.ProposalStateMerged, "1700": collab.ProposalStateClosed}
	_, response = h.call(t, collab.ContractProposals, collab.OperationFind, `{"change":{"base":"main","head":"topic"},"states":["merged"],"page":{"size":1}}`, "")
	if got := statesOf(findResult(t, response).Items); !slices.Equal(got, []string{"1749:merged"}) {
		t.Fatalf("items = %v, want the merged one alone", got)
	}
	asked, _ := h.source.calls[0].input.(*collab.ProposalFindInput)
	if asked == nil || !slices.Equal(asked.States, []collab.ProposalState{collab.ProposalStateMerged, collab.ProposalStateClosed}) ||
		asked.Page == nil || asked.Page.Size != collab.MaxPageSize {
		t.Fatalf("Source was asked %+v, want merged and closed on the largest page", h.source.calls[0].input)
	}

	// The answer keeps within the caller's page size, and a cursor stays a
	// request Source refuses.
	h = newHarness(t, root, env)
	h.source.listed = []collab.Proposal{listed("1749", collab.ProposalStateClosed), listed("1751", collab.ProposalStateClosed)}
	h.source.states = map[string]collab.ProposalState{"1749": collab.ProposalStateMerged, "1751": collab.ProposalStateMerged}
	_, response = h.call(t, collab.ContractProposals, collab.OperationFind, `{"change":{"base":"main","head":"topic"},"states":["merged"],"page":{"size":1}}`, "")
	if got := statesOf(findResult(t, response).Items); !slices.Equal(got, []string{"1749:merged"}) {
		t.Fatalf("items = %v, want one, as the caller's page holds", got)
	}
	if reads := len(h.source.calls) - 1; reads != 1 {
		t.Fatalf("status reads = %d, want one: none once the page is full", reads)
	}
	h = newHarness(t, root, env)
	_, response = h.call(t, collab.ContractProposals, collab.OperationFind, `{"change":{"base":"main","head":"topic"},"states":["merged"],"page":{"size":1,"cursor":"c2"}}`, "")
	asked, _ = h.source.calls[0].input.(*collab.ProposalFindInput)
	if asked == nil || asked.Page == nil || asked.Page.Cursor != "c2" {
		t.Fatalf("Source was asked %+v, want the caller's cursor", h.source.calls[0].input)
	}

	// A status read that fails fails the find: it never answers closed.
	h = newHarness(t, root, env)
	h.source.listed = []collab.Proposal{listed("1749", collab.ProposalStateClosed)}
	h.source.failures["ProposalStatus"] = &Refusal{Status: 404, Reason: "not_found"}
	_, response = h.call(t, collab.ContractProposals, collab.OperationFind, `{"change":{"base":"main","head":"topic"}}`, "")
	if response.Outcome != collab.OutcomeNotFound || response.Result != nil {
		t.Fatalf("outcome = %s, result %s; want the status read's not_found", response.Outcome, response.Result)
	}
	h = newHarness(t, root, env)
	h.source.listed = []collab.Proposal{listed("1749", collab.ProposalStateClosed)}
	h.source.failures["ProposalStatus"] = errors.New("connection reset")
	_, response = h.call(t, collab.ContractProposals, collab.OperationFind, `{"change":{"base":"main","head":"topic"}}`, "")
	if response.Outcome != collab.OutcomeUnavailable || response.Error == nil || !response.Error.Retryable {
		t.Fatalf("outcome = %s: %+v; want a retryable unavailable", response.Outcome, response.Error)
	}
}
