package provider

import (
	"strings"
	"testing"
	"time"

	collab "go.putnami.dev/protocol/collaboration"
	"go.putnami.dev/protocol/features/spectest"
)

// A Claude Code cloud session's GitHub proxy refuses every GraphQL request
// and serves the REST API. These tests hold the provider to the REST routes
// that answer what GraphQL would have.

// discussionReads counts the reads of the REST discussion route.
func (h *harness) discussionReads() int {
	return h.fake.count("GET", `^/repos/acme/app/discussions/[0-9]+$`)
}

func TestAKeyedCreateAsksRESTWhichNumbersDiscussionsHold(t *testing.T) {
	spectest.Proves(t, feature, "rest-where-graphql-is-refused", "a-keyed-create-asks-rest-which-numbers-discussions-hold")
	h := newHarness(t)
	h.fake.sessionProxy = true
	h.seedIssue("Listed", "")
	h.fake.listLag = time.Hour
	// More discussions in a row than the lookup takes as the end of the
	// numbers given, opened while GitHub does not list the issue behind them.
	for i := 0; i < 2*notGivenRun; i++ {
		h.seedDiscussion()
	}
	created := h.createTask("Behind discussions", "behind-discussions")
	if asked := h.fake.count("POST", `^/graphql$`); asked != 1 {
		t.Fatalf("the refused query was sent %d times in one lookup", asked)
	}
	if h.discussionReads() == 0 || h.fake.count("POST", `/issues$`) != 1 {
		t.Fatalf("the create asked the REST route %d times after %d POSTs", h.discussionReads(), h.fake.count("POST", `/issues$`))
	}

	var replay collab.TaskCreateResult
	h.ok("tasks", "create", `{"title":"Behind discussions","idempotencyKey":"behind-discussions"}`, &replay)
	if replay.Created || replay.Task.Ref != created.Ref || h.fake.count("POST", `/issues$`) != 1 {
		t.Fatalf("a repeat behind %d discussions: %+v after %d POSTs", 2*notGivenRun, replay, h.fake.count("POST", `/issues$`))
	}

	// A repository that takes no discussions says so when it is read: no
	// number is asked about.
	h.discussionAccess(false, true)
	reads := h.discussionReads()
	if created := h.createTask("No discussions", "no-discussions"); created.Title != "No discussions" {
		t.Fatalf("a create in a repository without discussions: %+v", created)
	}
	if asked := h.discussionReads() - reads; asked != 0 {
		t.Fatalf("a repository without discussions was asked about %d numbers", asked)
	}
}

// A discussion route that answers 410, which may be a deleted discussion,
// does not end the run of numbers the lookup reads.
func TestAGoneDiscussionDoesNotHideARepeat(t *testing.T) {
	spectest.Proves(t, feature, "rest-where-graphql-is-refused", "a-keyed-create-asks-rest-which-numbers-discussions-hold")
	h := newHarness(t)
	h.fake.sessionProxy = true
	h.seedIssue("Listed", "")
	h.fake.listLag = time.Hour
	for i := 0; i < 2*notGivenRun; i++ {
		h.seedDiscussion()
	}
	created := h.createTask("Behind gone discussions", "behind-gone")
	h.fake.fail("GET", `^/repos/acme/app/discussions/[0-9]+$`, fault{before: true, status: 410, body: `{"message":"Gone"}`, times: 2 * notGivenRun})
	var replay collab.TaskCreateResult
	h.ok("tasks", "create", `{"title":"Behind gone discussions","idempotencyKey":"behind-gone"}`, &replay)
	if replay.Created || replay.Task.Ref != created.Ref || h.fake.count("POST", `/issues$`) != 1 {
		t.Fatalf("a repeat behind gone discussions: %+v after %d POSTs", replay, h.fake.count("POST", `/issues$`))
	}
}

func TestAutoMergeGoesThroughTheSessionProxyRoute(t *testing.T) {
	spectest.Proves(t, feature, "rest-where-graphql-is-refused", "automerge-goes-through-the-session-proxy-route")
	h := newHarness(t)
	h.fake.sessionProxy = true
	proposal := h.openProposal("Merge me later")
	ref := refJSON(proposal.Ref)
	routed := func() int { return h.fake.count("PUT", `/pulls/[0-9]+/ccr/auto_merge$`) }
	h.fake.mu.Lock()
	h.fake.branches["topic-c"] = strings.Repeat("d", 40)
	h.fake.branches["topic-d"] = strings.Repeat("e", 40)
	h.fake.branches["topic-e"] = strings.Repeat("1", 40)
	h.fake.branches["topic-f"] = strings.Repeat("2", 40)
	h.fake.mu.Unlock()

	var queued collab.ProposalResult
	h.ok("proposals", "automerge", `{"ref":`+ref+`,"expectedHeadCommit":"bbbbbbb","method":"squash"}`, &queued)
	h.fake.mu.Lock()
	method := h.fake.pulls[number(t, proposal.Ref)].autoMerge
	h.fake.mu.Unlock()
	if queued.Proposal.State != collab.ProposalStateOpen || method != "squash" || routed() != 1 {
		t.Fatalf("auto-merge through the proxy: %+v, method %q after %d calls", queued.Proposal, method, routed())
	}
	h.ok("proposals", "automerge", `{"ref":`+ref+`,"expectedHeadCommit":"bbbbbbb","method":"squash"}`, &queued)
	if routed() != 1 {
		t.Fatalf("a repeat sent the route again: %d", routed())
	}

	// A push between the head read and the route arms auto-merge on a head
	// the caller did not name: it is turned off again, and the answer is a
	// conflict.
	pushed := h.openProposalOn("topic-c")
	h.fake.mu.Lock()
	h.fake.pushOnProxyAutoMerge = true
	h.fake.mu.Unlock()
	failure := h.fails("proposals", "automerge", `{"ref":`+refJSON(pushed.Ref)+`,"expectedHeadCommit":"`+pushed.Change.HeadCommit+`"}`, collab.OutcomeConflict)
	h.fake.mu.Lock()
	h.fake.pushOnProxyAutoMerge = false
	armed := h.fake.pulls[number(t, pushed.Ref)].autoMerge
	h.fake.mu.Unlock()
	if failure.Reason != reasonHeadMoved || armed != "" || h.fake.count("DELETE", `/ccr/auto_merge$`) != 1 {
		t.Fatalf("a head moved under the route: %+v, auto-merge %q", failure, armed)
	}

	// A head that moved and merged under the route is a conflict, with
	// nothing left to turn off.
	merged := h.openProposalOn("topic-e")
	h.fake.mu.Lock()
	h.fake.pushOnProxyAutoMerge, h.fake.mergeOnProxyAutoMerge = true, true
	h.fake.mu.Unlock()
	failure = h.fails("proposals", "automerge", `{"ref":`+refJSON(merged.Ref)+`,"expectedHeadCommit":"`+merged.Change.HeadCommit+`"}`, collab.OutcomeConflict)
	if failure.Reason != reasonHeadMoved || h.fake.count("DELETE", `/ccr/auto_merge$`) != 1 {
		t.Fatalf("a moved head merged under the route: %+v", failure)
	}
	mustContain(t, failure.Message, "GitHub merged it")

	// Turning auto-merge off again fails: the outcome is unresolved.
	h.fake.mu.Lock()
	h.fake.mergeOnProxyAutoMerge = false
	h.fake.mu.Unlock()
	stuck := h.openProposalOn("topic-f")
	h.fake.fail("DELETE", `/ccr/auto_merge$`, fault{before: true, status: 403, body: `{"message":"no"}`})
	failure = h.fails("proposals", "automerge", `{"ref":`+refJSON(stuck.Ref)+`,"expectedHeadCommit":"`+stuck.Change.HeadCommit+`"}`, collab.OutcomeUnresolved)
	mustContain(t, failure.Message, "turning it off again failed")
	h.fake.mu.Lock()
	h.fake.pushOnProxyAutoMerge = false
	h.fake.mu.Unlock()

	// Without a method, the route is sent GraphQL's default.
	plain := h.openProposalOn("topic-d")
	h.ok("proposals", "automerge", `{"ref":`+refJSON(plain.Ref)+`,"expectedHeadCommit":"`+plain.Change.HeadCommit+`"}`, &queued)
	h.fake.mu.Lock()
	method = h.fake.pulls[number(t, plain.Ref)].autoMerge
	h.fake.mu.Unlock()
	if method != "merge" {
		t.Fatalf("auto-merge without a method: %q", method)
	}

	other := h.openProposalOn("topic-b")
	h.fake.mu.Lock()
	h.fake.autoMergeOff = true
	h.fake.mu.Unlock()
	failure = h.fails("proposals", "automerge", `{"ref":`+refJSON(other.Ref)+`,"expectedHeadCommit":"`+other.Change.HeadCommit+`"}`, collab.OutcomeConflict)
	if failure.Reason != reasonAutoMergeRefused {
		t.Fatalf("the proxy's refusal: %+v", failure)
	}
	mustContain(t, failure.Message, "Auto merge is not allowed for this repository")
}

func TestARefusalOfBothAPIsNamesTheCallAndEachAPI(t *testing.T) {
	spectest.Proves(t, feature, "rest-where-graphql-is-refused", "a-refusal-of-both-apis-names-the-call-and-each-api")
	h := newHarness(t)
	h.seedIssue("Listed", "")

	// The proxy refuses GraphQL, and the credential cannot read discussions.
	h.fake.sessionProxy = true
	h.discussionAccess(true, false)
	failure := h.fails("tasks", "create", `{"title":"Blind","idempotencyKey":"blind"}`, collab.OutcomeDenied)
	if failure.Reason != reasonKeyUnverifiable || h.fake.count("POST", `/issues$`) != 0 {
		t.Fatalf("a create neither API answers: %+v", failure)
	}
	mustContain(t, failure.Message, "ask whether a discussion holds #2 of acme/app")
	mustContain(t, failure.Message, "GitHub's GraphQL API refused the query")
	mustContain(t, failure.Message, "REST route discussions/2 answered")
	mustContain(t, failure.Message, "give the credential read access to discussions")

	// Outside a session proxy, GraphQL refuses auto-merge and the draft
	// flag, and the proxy routes are not served.
	h.fake.sessionProxy = false
	h.discussionAccess(true, true)
	proposal := h.openProposal("Refused")
	h.fake.fail("POST", `^/graphql$`, fault{before: true, status: 403, body: `{"message":"Resource protected by organization SAML enforcement"}`})
	failure = h.fails("proposals", "automerge", `{"ref":`+refJSON(proposal.Ref)+`,"expectedHeadCommit":"`+proposal.Change.HeadCommit+`"}`, collab.OutcomeDenied)
	mustContain(t, failure.Message, "enablePullRequestAutoMerge")
	mustContain(t, failure.Message, "REST route pulls/")
	mustContain(t, failure.Message, "/ccr/auto_merge")
	mustContain(t, failure.Message, "SAML")

	h.fake.fail("POST", `^/graphql$`, fault{before: true, status: 403, body: `{"message":"Resource protected by organization SAML enforcement"}`})
	failure = h.fails("proposals", "upsert", `{"change":{"base":"main","head":"topic-a"},"title":"Refused","draft":true}`, collab.OutcomeDenied)
	mustContain(t, failure.Message, "change the draft flag of pull request")
	mustContain(t, failure.Message, "GitHub's GraphQL API, then the REST route pulls/")
	mustContain(t, failure.Message, "/ccr/convert_to_draft")
}
