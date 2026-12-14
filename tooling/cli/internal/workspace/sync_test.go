package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	diag "go.putnami.dev/protocol/diagnostic"
	extproto "go.putnami.dev/protocol/extension"
	wsproto "go.putnami.dev/protocol/workspace"
)

// countingProvider records how many times it was asked, which is how every
// zero-process invariant below is actually checked: "started no extension
// process" is only meaningful if something counts the starts.
type countingProvider struct {
	name    string
	calls   int
	answer  func(wsproto.ProbeRequest) wsproto.ProbeResult
	failure error
}

func (p *countingProvider) Name() string { return p.name }

func (p *countingProvider) Probe(request wsproto.ProbeRequest) (wsproto.ProbeResult, error) {
	p.calls++
	if p.failure != nil {
		return wsproto.ProbeResult{}, p.failure
	}
	if p.answer != nil {
		return p.answer(request), nil
	}
	return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: p.name}, nil
}

func scopeFor(t *testing.T, extension string, markers, inputs []string) ProviderScope {
	t.Helper()
	scope, ok := NewProviderScope(extension, &extproto.WorkspaceAdapter{Markers: markers, Inputs: inputs})
	if !ok {
		t.Fatalf("NewProviderScope(%q) rejected a valid adapter", extension)
	}
	return scope
}

func writeFileAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// syncFixture builds a two-project workspace: one npm package and one Go
// module, both declared members.
func syncFixture(t *testing.T) *workspacemodel.Workspace {
	t.Helper()
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "putnami.workspace.json"), `{"includes":["web","svc"]}`)
	writeFileAt(t, filepath.Join(root, "web", "package.json"), `{"name":"@acme/web"}`)
	writeFileAt(t, filepath.Join(root, "svc", "go.mod"), "module acme/svc\n\ngo 1.25\n")

	InvalidateLoadCache(root)
	t.Cleanup(func() { InvalidateLoadCache(root) })
	ws, err := Load(root)
	if err != nil {
		t.Fatalf("load workspace: %v", err)
	}
	return ws
}

func syncOnce(t *testing.T, ws *workspacemodel.Workspace, bindings []ProviderBinding) *SyncOutcome {
	t.Helper()
	outcome, err := Synchronize(SyncRequest{Workspace: ws, Providers: bindings, Reason: wsproto.ProbeReasonLoad})
	if err != nil {
		t.Fatalf("Synchronize: %v", err)
	}
	return outcome
}

// THE invariant of slice C3b: a workspace whose recorded metadata inputs still
// hash to their recorded digests starts NO provider. Everything else in this
// slice is arranged to make this true, so it is checked first.
func TestSynchronize_ValidSnapshotStartsNoProvider(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript"}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}

	first := syncOnce(t, ws, bindings)
	if first.Fresh || provider.calls != 1 {
		t.Fatalf("first sync: fresh=%v calls=%d, want a single probe", first.Fresh, provider.calls)
	}
	if !first.Persisted {
		t.Fatal("first sync did not persist the snapshot")
	}

	second := syncOnce(t, ws, bindings)
	if !second.Fresh {
		t.Fatalf("second sync over an unchanged tree was not fresh: reason=%q changed=%v", second.Reason, second.Changed)
	}
	if provider.calls != 1 {
		t.Fatalf("provider was asked %d times; a valid snapshot must start zero processes", provider.calls)
	}
	if len(second.Probed) != 0 {
		t.Fatalf("outcome reports probed=%v for a fresh snapshot", second.Probed)
	}
}

// A source-only edit is not a metadata input, so however many times it happens
// the probe never repeats. This is the watch invariant, expressed at the layer
// watch actually re-enters (every iteration re-runs Synchronize).
func TestSynchronize_SourceEditsNeverRepeatTheProbe(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript"}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}
	syncOnce(t, ws, bindings)

	for i := range 5 {
		writeFileAt(t, filepath.Join(ws.Root, "web", "src", "index.ts"), "export const n = "+string(rune('0'+i))+";")
		outcome := syncOnce(t, ws, bindings)
		if !outcome.Fresh {
			t.Fatalf("source edit %d invalidated the snapshot: %q %v", i, outcome.Reason, outcome.Changed)
		}
	}
	if provider.calls != 1 {
		t.Fatalf("provider was asked %d times across five source edits, want 1", provider.calls)
	}
}

// A provider that derives identity from source shape opts into source-set
// invalidation explicitly. Creating the first package main is the important
// case: the file had no path to record when the library snapshot was written,
// so only a recursive matched-set witness can make the owner re-probe and
// replace the recorded Type before planning.
func TestSynchronize_RecursiveClassificationWitnessReprobesItsOwner(t *testing.T) {
	ws := syncFixture(t)
	ts := &countingProvider{name: "@putnami/typescript"}
	golang := &countingProvider{name: "@putnami/go", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		projectType := "library"
		if _, err := os.Stat(filepath.Join(ws.Root, "svc", "cmd", "tool", "main.go")); err == nil {
			projectType = "application"
		}
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/go",
			Projects: []wsproto.ProbeProject{{Path: "svc", SourceName: "acme/svc", Type: projectType}},
		}
	}}
	bindings := []ProviderBinding{
		{Scope: scopeFor(t, ts.name, []string{"package.json"}, []string{"package.json"}), Provider: ts},
		{Scope: scopeFor(t, golang.name, []string{"go.mod"}, []string{"go.mod", "**/*.go"}), Provider: golang},
	}

	first := syncOnce(t, ws, bindings)
	if got := first.Merged["svc"].Type; got != "library" {
		t.Fatalf("initial type = %q, want library", got)
	}
	writeFileAt(t, filepath.Join(ws.Root, "svc", "cmd", "tool", "main.go"),
		"package main\n\nfunc main() {}\n")

	second := syncOnce(t, ws, bindings)
	if second.Fresh || golang.calls != 2 {
		t.Fatalf("classification witness: fresh=%v go calls=%d, want a second Go probe", second.Fresh, golang.calls)
	}
	if ts.calls != 1 {
		t.Fatalf("unaffected provider calls = %d, want 1", ts.calls)
	}
	if got := second.Merged["svc"].Type; got != "application" {
		t.Fatalf("type after creating package main = %q, want application", got)
	}
}

// One changed manifest starts exactly one probe: the provider that DECLARED
// that file as its metadata input, and no other.
func TestSynchronize_ChangedInputProbesOnlyItsOwner(t *testing.T) {
	ws := syncFixture(t)
	ts := &countingProvider{name: "@putnami/typescript", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/typescript",
			Projects: []wsproto.ProbeProject{{Path: "web", SourceName: "@acme/web"}},
		}
	}}
	golang := &countingProvider{name: "go.putnami.dev/go", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "go.putnami.dev/go",
			Projects: []wsproto.ProbeProject{{Path: "svc", SourceName: "acme/svc"}},
		}
	}}
	bindings := []ProviderBinding{
		{Scope: scopeFor(t, ts.name, []string{"package.json"}, []string{"package.json"}), Provider: ts},
		{Scope: scopeFor(t, golang.name, []string{"go.mod"}, []string{"go.mod", "go.sum"}), Provider: golang},
	}
	syncOnce(t, ws, bindings)
	if ts.calls != 1 || golang.calls != 1 {
		t.Fatalf("initial probe counts = ts:%d go:%d, want 1 each", ts.calls, golang.calls)
	}

	writeFileAt(t, filepath.Join(ws.Root, "web", "package.json"), `{"name":"@acme/web","version":"2.0.0"}`)
	outcome := syncOnce(t, ws, bindings)

	if ts.calls != 2 {
		t.Errorf("the owning provider was asked %d times, want 2", ts.calls)
	}
	if golang.calls != 1 {
		t.Errorf("an unaffected provider was re-asked (%d calls); only the owner of a changed input probes", golang.calls)
	}
	if len(outcome.Probed) != 1 || outcome.Probed[0] != ts.name {
		t.Errorf("probed = %v, want exactly [%s]", outcome.Probed, ts.name)
	}
	// The unprobed provider's answer must survive: dropping it would silently
	// delete its dependency edges, which is a wrong build rather than a slow one.
	if _, ok := outcome.Merged["svc"]; !ok {
		t.Fatalf("merged view lost the unprobed provider's project: %v", outcome.Merged)
	}
	if outcome.Merged["svc"].SourceName != "acme/svc" {
		t.Errorf("carried-forward answer = %+v", outcome.Merged["svc"])
	}
}

// A file a provider's answer names in its result-level WatchedFiles changes
// that answer: the snapshot records it as one of that provider's inputs, so
// creating, editing or deleting it asks that provider again, and only it.
func TestSynchronize_ResultWatchedFileReprobesItsProvider(t *testing.T) {
	ws := syncFixture(t)
	cloud := &countingProvider{name: "@putnami/cloud", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/cloud", WatchedFiles: []string{"putnami.ci.json"}}
	}}
	golang := &countingProvider{name: "go.putnami.dev/go"}
	bindings := []ProviderBinding{
		{Scope: scopeFor(t, cloud.name, []string{"package.json"}, []string{"package.json"}), Provider: cloud},
		{Scope: scopeFor(t, golang.name, []string{"go.mod"}, []string{"go.mod"}), Provider: golang},
	}
	syncOnce(t, ws, bindings)
	if outcome := syncOnce(t, ws, bindings); len(outcome.Probed) != 0 {
		t.Fatalf("an unchanged workspace probed %v", outcome.Probed)
	}
	for _, change := range []func(){
		func() { writeFileAt(t, filepath.Join(ws.Root, "putnami.ci.json"), `{"version":3}`) },
		func() { writeFileAt(t, filepath.Join(ws.Root, "putnami.ci.json"), `{"version":3,"envs":{}}`) },
		func() {
			if err := os.Remove(filepath.Join(ws.Root, "putnami.ci.json")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		change()
		outcome := syncOnce(t, ws, bindings)
		if !slices.Equal(outcome.Probed, []string{cloud.name}) {
			t.Fatalf("after a putnami.ci.json change, probed = %v, want only %s", outcome.Probed, cloud.name)
		}
	}
	if cloud.calls != 4 || golang.calls != 1 {
		t.Fatalf("probe counts = cloud:%d go:%d, want 4 and 1", cloud.calls, golang.calls)
	}
}

// A v4 index never recorded a provider's watched files, so it is re-probed
// once; from then on, editing the watched file asks that provider again.
func TestSynchronize_AV4IndexIsReprobedForItsWatchedFiles(t *testing.T) {
	ws := syncFixture(t)
	writeFileAt(t, filepath.Join(ws.Root, "putnami.ci.json"), `{"version":3}`)
	cloud := &countingProvider{name: "@putnami/cloud", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/cloud", WatchedFiles: []string{"putnami.ci.json"}}
	}}
	bindings := []ProviderBinding{{Scope: scopeFor(t, cloud.name, []string{"package.json"}, []string{"package.json"}), Provider: cloud}}
	syncOnce(t, ws, bindings)

	// What a v4 CLI wrote: the same answer, without the watched input.
	snapshot, err := LoadSnapshot(ws.Root)
	if err != nil || snapshot == nil {
		t.Fatalf("load snapshot: %v", err)
	}
	snapshot.Version = 4
	for index := range snapshot.Providers {
		snapshot.Providers[index].Inputs = slices.DeleteFunc(snapshot.Providers[index].Inputs, func(input SnapshotInput) bool {
			return input.Path == "putnami.ci.json"
		})
	}
	if err := WriteSnapshot(ws.Root, snapshot, SnapshotWritePolicy{}); err != nil {
		t.Fatal(err)
	}
	if outcome := syncOnce(t, ws, bindings); !slices.Contains(outcome.Probed, cloud.name) {
		t.Fatalf("a v4 index was trusted: probed %v", outcome.Probed)
	}
	writeFileAt(t, filepath.Join(ws.Root, "putnami.ci.json"), `{"version":3,"envs":{}}`)
	if outcome := syncOnce(t, ws, bindings); !slices.Equal(outcome.Probed, []string{cloud.name}) {
		t.Fatalf("after the upgrade, an edit probed %v", outcome.Probed)
	}
}

// A provider that watches a file core records itself does not take that file
// over: putnami.workspace.json decides membership, so its change still asks
// every provider.
func TestSynchronize_AWatchedCoreFileStillReprobesEveryProvider(t *testing.T) {
	ws := syncFixture(t)
	cloud := &countingProvider{name: "@putnami/cloud", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/cloud", WatchedFiles: []string{wsproto.WorkspaceConfigFilename}}
	}}
	golang := &countingProvider{name: "go.putnami.dev/go"}
	bindings := []ProviderBinding{
		{Scope: scopeFor(t, cloud.name, []string{"package.json"}, []string{"package.json"}), Provider: cloud},
		{Scope: scopeFor(t, golang.name, []string{"go.mod"}, []string{"go.mod"}), Provider: golang},
	}
	syncOnce(t, ws, bindings)
	writeFileAt(t, filepath.Join(ws.Root, wsproto.WorkspaceConfigFilename), `{"includes":["web","svc"],"name":"acme"}`)
	outcome := syncOnce(t, ws, bindings)
	if len(outcome.Probed) != 2 || cloud.calls != 2 || golang.calls != 2 {
		t.Fatalf("after a putnami.workspace.json change, probed %v (cloud:%d go:%d); want every provider", outcome.Probed, cloud.calls, golang.calls)
	}
}

// A changed input NO provider claims — core's own putnami.json — invalidates
// every provider: it decides membership and explicit identity, so an unasked
// provider would be answering about a workspace that no longer exists.
func TestSynchronize_UnclaimedInputChangeProbesEveryProvider(t *testing.T) {
	ws := syncFixture(t)
	ts := &countingProvider{name: "@putnami/typescript"}
	golang := &countingProvider{name: "go.putnami.dev/go"}
	bindings := []ProviderBinding{
		{Scope: scopeFor(t, ts.name, []string{"package.json"}, []string{"package.json"}), Provider: ts},
		{Scope: scopeFor(t, golang.name, []string{"go.mod"}, []string{"go.mod"}), Provider: golang},
	}
	syncOnce(t, ws, bindings)

	writeFileAt(t, filepath.Join(ws.Root, "web", wsproto.ConfigFilename), `{"name":"web","tags":["ts"]}`)
	outcome := syncOnce(t, ws, bindings)

	if ts.calls != 2 || golang.calls != 2 {
		t.Fatalf("probe counts = ts:%d go:%d; a core-owned input change must re-ask everyone", ts.calls, golang.calls)
	}
	if len(outcome.Probed) != 2 {
		t.Errorf("probed = %v, want both providers", outcome.Probed)
	}
}

// The content digest decides validity. A rewrite to the same length within the
// same second is a real change: with no file index, the content is read.
func TestSynchronize_SameSizeSameTimestampRewriteInvalidates(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript"}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}
	syncOnce(t, ws, bindings)

	manifest := filepath.Join(ws.Root, "web", "package.json")
	info, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	// Same byte length, different content, and the modification time pinned
	// back to what the snapshot recorded.
	writeFileAt(t, manifest, `{"name":"@acme/wob"}`)
	if newInfo, err := os.Stat(manifest); err != nil || newInfo.Size() != info.Size() {
		t.Fatalf("fixture is not a same-size rewrite (err=%v)", err)
	}
	if err := os.Chtimes(manifest, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}

	outcome := syncOnce(t, ws, bindings)
	if outcome.Fresh {
		t.Fatal("a same-size, same-mtime rewrite was accepted as unchanged")
	}
	if provider.calls != 2 {
		t.Fatalf("provider calls = %d, want the rewrite to have re-probed", provider.calls)
	}
}

// `--plan` and `--dry-run` may probe in memory and must never persist:
// a speculative view must not become the workspace's recorded identity.
func TestSynchronize_PlanPolicyNeverPersists(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript"}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}

	outcome, err := Synchronize(SyncRequest{
		Workspace: ws, Providers: bindings,
		Reason: wsproto.ProbeReasonPlan,
		Policy: SnapshotWritePolicy{Plan: true},
	})
	if err != nil {
		t.Fatalf("Synchronize: %v", err)
	}
	if outcome.Persisted {
		t.Error("a --plan run reported the snapshot as persisted")
	}
	if outcome.Snapshot == nil {
		t.Error("a --plan run must still report the snapshot it WOULD have written")
	}
	if _, statErr := os.Stat(SnapshotPath(ws.Root)); !os.IsNotExist(statErr) {
		t.Fatalf("a --plan run wrote %s (stat err = %v)", WorkspaceIndexFilename, statErr)
	}
}

// A provider failure travels as a typed *ProbeFailure so the caller can apply
// the recovery-command policy; flattening it to a string is what makes a broken
// workspace unrecoverable.
func TestSynchronize_ProviderFailureIsTyped(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{
		name:    "@putnami/typescript",
		failure: wsproto.NewProbeFailure(wsproto.ProbeFailureTimeout, "@putnami/typescript", "took too long"),
	}
	_, err := Synchronize(SyncRequest{Workspace: ws, Providers: []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}})

	var failure *wsproto.ProbeFailure
	if !errors.As(err, &failure) {
		t.Fatalf("Synchronize error = %v (%T), want a *ProbeFailure", err, err)
	}
	if failure.Kind != wsproto.ProbeFailureTimeout {
		t.Errorf("failure kind = %q, want %q", failure.Kind, wsproto.ProbeFailureTimeout)
	}
	if _, statErr := os.Stat(SnapshotPath(ws.Root)); !os.IsNotExist(statErr) {
		t.Error("a failed probe wrote a snapshot; a half-known workspace must not be recorded")
	}
}

// Two providers claiming different non-empty values for one scalar is a hard
// error, not a silent pick — silently choosing one is how a workspace starts
// building differently depending on extension load order.
func TestSynchronize_MergeConflictIsTyped(t *testing.T) {
	ws := syncFixture(t)
	left := &countingProvider{name: "a-ext", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: "a-ext",
			Projects: []wsproto.ProbeProject{{Path: "web", SourceName: "left"}}}
	}}
	right := &countingProvider{name: "b-ext", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: "b-ext",
			Projects: []wsproto.ProbeProject{{Path: "web", SourceName: "right"}}}
	}}
	_, err := Synchronize(SyncRequest{Workspace: ws, Providers: []ProviderBinding{
		{Scope: scopeFor(t, left.name, []string{"package.json"}, []string{"package.json"}), Provider: left},
		{Scope: scopeFor(t, right.name, []string{"package.json"}, []string{"package.json"}), Provider: right},
	}})

	var failure *wsproto.ProbeFailure
	if !errors.As(err, &failure) || failure.Kind != wsproto.ProbeFailureConflict {
		t.Fatalf("Synchronize error = %v, want a merge-conflict ProbeFailure", err)
	}
}

// The workspace root is a probe candidate and no project. When a go.mod and a
// package.json at the root name it differently, the conflict names the root as
// "." and the putnami.json beside putnami.workspace.json, whose name resolves
// it.
func TestSynchronize_TheRootPutnamiJSONResolvesARootNameConflict(t *testing.T) {
	root := t.TempDir()
	writeFileAt(t, filepath.Join(root, "putnami.workspace.json"), `{"name":"myorg"}`)
	writeFileAt(t, filepath.Join(root, "package.json"), `{"name":"myorg"}`)
	writeFileAt(t, filepath.Join(root, "go.mod"), "module github.com/acme/monorepo\n\ngo 1.25\n")
	InvalidateLoadCache(root)
	t.Cleanup(func() { InvalidateLoadCache(root) })
	rootClaim := func(name, sourceName string) ProviderBinding {
		provider := &countingProvider{name: name, answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
			return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: name,
				Projects: []wsproto.ProbeProject{{Path: wsproto.ProbeRootPath, SourceName: sourceName}}}
		}}
		return ProviderBinding{Scope: scopeFor(t, name, []string{"package.json", "go.mod"}, []string{"package.json", "go.mod"}), Provider: provider}
	}
	providers := []ProviderBinding{rootClaim("@putnami/go", "github.com/acme/monorepo"), rootClaim("@putnami/typescript", "myorg")}
	load := func() *workspacemodel.Workspace {
		InvalidateLoadCache(root)
		ws, err := Load(root)
		if err != nil {
			t.Fatalf("load workspace: %v", err)
		}
		return ws
	}

	_, err := Synchronize(SyncRequest{Workspace: load(), Providers: providers})
	var failure *wsproto.ProbeFailure
	if !errors.As(err, &failure) || failure.Kind != wsproto.ProbeFailureConflict || len(failure.Diagnostics) != 1 {
		t.Fatalf("Synchronize error = %v, want one merge conflict", err)
	}
	if got := failure.Diagnostics[0]; got.Field != "." || !strings.Contains(got.Message, `set "name" in putnami.json to resolve`) {
		t.Fatalf("conflict = %q: %q, want the root as \".\" and the root putnami.json as the remedy", got.Field, got.Message)
	}

	writeFileAt(t, filepath.Join(root, "putnami.json"), `{"name":"myorg"}`)
	outcome, err := Synchronize(SyncRequest{Workspace: load(), Providers: providers})
	if err != nil {
		t.Fatalf("Synchronize with a root name: %v", err)
	}
	if got := outcome.Merged[wsproto.ProbeRootPath].SourceName; got != "myorg" {
		t.Fatalf("root source name = %q, want the root putnami.json name", got)
	}
}

// A workspace with no adapter-declaring extension still gets an index: the
// snapshot is core's own record, not only the providers'.
func TestSynchronize_NoProvidersStillWritesTheIndex(t *testing.T) {
	ws := syncFixture(t)
	outcome, err := Synchronize(SyncRequest{Workspace: ws})
	if err != nil {
		t.Fatalf("Synchronize: %v", err)
	}
	if !outcome.Persisted || outcome.Snapshot == nil {
		t.Fatalf("outcome = %+v, want a persisted core-only snapshot", outcome)
	}
	again, err := Synchronize(SyncRequest{Workspace: ws})
	if err != nil {
		t.Fatalf("Synchronize: %v", err)
	}
	if !again.Fresh || again.Persisted {
		t.Errorf("an unchanged tree rewrote the index: fresh=%v persisted=%v", again.Fresh, again.Persisted)
	}
}

// A fresh snapshot must produce the SAME merged view a probing run produces.
// Without that, a consumer's behavior would depend on whether this particular
// run happened to start a provider.
func TestSynchronize_FreshSnapshotRebuildsTheMergedView(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/typescript",
			Projects: []wsproto.ProbeProject{{Path: "web", SourceName: "@acme/web", Type: "library"}}}
	}}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}

	probed := syncOnce(t, ws, bindings)
	adopted := syncOnce(t, ws, bindings)
	if !adopted.Fresh {
		t.Fatal("second sync was not fresh")
	}
	if probed.Merged["web"].SourceName != adopted.Merged["web"].SourceName ||
		probed.Merged["web"].Type != adopted.Merged["web"].Type {
		t.Fatalf("adopted view %+v differs from the probed view %+v", adopted.Merged["web"], probed.Merged["web"])
	}
}

// A provider's install inputs and language are recorded with its answer and
// survive the write and the next load unchanged. A provider whose adapter
// declares neither records neither, so its index entry keeps the bytes it had
// before the members existed.
func TestSynchronize_RecordedProviderRoundTripsItsDeclarations(t *testing.T) {
	ws := syncFixture(t)
	ts := &countingProvider{name: "@putnami/typescript"}
	goProvider := &countingProvider{name: "@putnami/go"}
	bindings := []ProviderBinding{
		{
			Scope: mustScope(t, ts.name, &extproto.WorkspaceAdapter{
				Markers:       []string{"package.json"},
				Inputs:        []string{"package.json"},
				InstallInputs: []string{"bun.lockb", "bun.lock"},
				Language:      "typescript",
			}),
			Provider: ts,
		},
		{
			Scope:    scopeFor(t, goProvider.name, []string{"go.mod"}, []string{"go.mod"}),
			Provider: goProvider,
		},
	}

	if outcome := syncOnce(t, ws, bindings); !outcome.Persisted {
		t.Fatal("first sync did not persist the snapshot")
	}
	loaded, err := LoadSnapshot(ws.Root)
	if err != nil || loaded == nil {
		t.Fatalf("LoadSnapshot = %v, %v", loaded, err)
	}
	recorded, ok := recordedProvider(loaded, ts.name)
	if !ok {
		t.Fatalf("no recorded provider %s", ts.name)
	}
	if !slices.Equal(recorded.InstallInputs, []string{"bun.lock", "bun.lockb"}) || recorded.Language != "typescript" {
		t.Fatalf("recorded declarations = %v %q, want [bun.lock bun.lockb] typescript",
			recorded.InstallInputs, recorded.Language)
	}
	bare, ok := recordedProvider(loaded, goProvider.name)
	if !ok {
		t.Fatalf("no recorded provider %s", goProvider.name)
	}
	if bare.InstallInputs != nil || bare.Language != "" {
		t.Fatalf("a provider without the declarations recorded %v %q", bare.InstallInputs, bare.Language)
	}

	raw, err := os.ReadFile(SnapshotPath(ws.Root))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(raw), `"installInputs"`); got != 1 {
		t.Errorf("index carries %d installInputs members, want one: only the declaring provider writes it", got)
	}
	if got := strings.Count(string(raw), `"language"`); got != 1 {
		t.Errorf("index carries %d language members, want one: only the declaring provider writes it", got)
	}
}

// A changed declaration is a reason to write the index even when every answer
// and every recorded input still holds: otherwise a full sync over an unchanged
// tree would keep a record of what the adapter USED to declare.
func TestSynchronize_FullSyncRecordsAChangedDeclaration(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/python"}
	before := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"pyproject.toml"}, []string{"pyproject.toml"}),
		Provider: provider,
	}}
	if outcome := syncOnce(t, ws, before); !outcome.Persisted {
		t.Fatal("first sync did not persist the snapshot")
	}

	after := []ProviderBinding{{
		Scope: mustScope(t, provider.name, &extproto.WorkspaceAdapter{
			Markers:       []string{"pyproject.toml"},
			Inputs:        []string{"pyproject.toml"},
			InstallInputs: []string{"uv.lock"},
			Language:      "python",
		}),
		Provider: provider,
	}}
	outcome, err := Synchronize(SyncRequest{Workspace: ws, Providers: after, Reason: wsproto.ProbeReasonLoad, Full: true})
	if err != nil {
		t.Fatalf("Synchronize: %v", err)
	}
	if !outcome.Persisted {
		t.Fatal("a full sync whose adapter declarations changed did not rewrite the index")
	}
	loaded, err := LoadSnapshot(ws.Root)
	if err != nil {
		t.Fatal(err)
	}
	recorded, _ := recordedProvider(loaded, provider.name)
	if !slices.Equal(recorded.InstallInputs, []string{"uv.lock"}) || recorded.Language != "python" {
		t.Fatalf("recorded declarations = %v %q, want [uv.lock] python", recorded.InstallInputs, recorded.Language)
	}

	// The same declaration again is no reason to write.
	again, err := Synchronize(SyncRequest{Workspace: ws, Providers: after, Reason: wsproto.ProbeReasonLoad, Full: true})
	if err != nil {
		t.Fatalf("Synchronize: %v", err)
	}
	if again.Persisted {
		t.Fatal("a full sync over an unchanged tree and unchanged declarations rewrote the index")
	}
}

// An index written before a provider record carried the declarations, or
// rewritten by a CLI that does not know them, records none. The first ordinary
// load re-asks each provider that declares them and records the declaration,
// and the load after it starts no provider.
func TestSynchronize_OrdinaryLoadRecordsTheDeclarationAnOlderIndexLacks(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript"}
	bindings := []ProviderBinding{{
		Scope: mustScope(t, provider.name, &extproto.WorkspaceAdapter{
			Markers:       []string{"package.json"},
			Inputs:        []string{"package.json"},
			InstallInputs: []string{"bun.lockb", "bun.lock"},
			Language:      "typescript",
		}),
		Provider:       provider,
		Implementation: "runtime-1",
	}}
	syncOnce(t, ws, bindings)

	// Rewrite the index the way an older CLI writes it: the same answers and
	// inputs, without the two members.
	older, err := LoadSnapshot(ws.Root)
	if err != nil || older == nil {
		t.Fatalf("LoadSnapshot = %v, %v", older, err)
	}
	for i := range older.Providers {
		older.Providers[i].InstallInputs = nil
		older.Providers[i].Language = ""
	}
	if err := WriteSnapshot(ws.Root, older, SnapshotWritePolicy{}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(SnapshotPath(ws.Root))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"installInputs"`) || strings.Contains(string(raw), `"language"`) {
		t.Fatalf("the older index still records a declaration:\n%s", raw)
	}

	outcome := syncOnce(t, ws, bindings)
	if outcome.Fresh || !outcome.Persisted {
		t.Fatalf("ordinary load over an older index: fresh=%v persisted=%v, want a rewrite", outcome.Fresh, outcome.Persisted)
	}
	if !slices.Equal(outcome.Probed, []string{provider.name}) || provider.calls != 2 {
		t.Fatalf("probed=%v calls=%d, want the declaring provider asked once more", outcome.Probed, provider.calls)
	}
	if !strings.Contains(outcome.Reason, "install inputs or language changed") {
		t.Errorf("reason = %q, want it to name the changed declaration", outcome.Reason)
	}
	loaded, err := LoadSnapshot(ws.Root)
	if err != nil {
		t.Fatal(err)
	}
	recorded, _ := recordedProvider(loaded, provider.name)
	if !slices.Equal(recorded.InstallInputs, []string{"bun.lock", "bun.lockb"}) || recorded.Language != "typescript" {
		t.Fatalf("recorded declarations = %v %q, want [bun.lock bun.lockb] typescript", recorded.InstallInputs, recorded.Language)
	}

	again := syncOnce(t, ws, bindings)
	if !again.Fresh || provider.calls != 2 {
		t.Fatalf("load after the refresh: fresh=%v calls=%d, want fresh with no provider started", again.Fresh, provider.calls)
	}
}

// A workspace-local extension can edit only the workspace block of its
// manifest. Its implementation identity covers its runtime, not that block,
// so the ordinary load compares the declaration itself: a changed one is
// re-asked and recorded, a removed one is dropped from the record, and an
// unchanged one starts no provider.
func TestSynchronize_OrdinaryLoadRecordsAChangedDeclaration(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@acme/local"}
	declare := func(adapter *extproto.WorkspaceAdapter) []ProviderBinding {
		adapter.Markers = []string{"package.json"}
		adapter.Inputs = []string{"package.json"}
		return []ProviderBinding{{
			Scope:          mustScope(t, provider.name, adapter),
			Provider:       provider,
			Implementation: "runtime-unchanged",
		}}
	}
	recordedDeclaration := func() SnapshotProvider {
		t.Helper()
		loaded, err := LoadSnapshot(ws.Root)
		if err != nil || loaded == nil {
			t.Fatalf("LoadSnapshot = %v, %v", loaded, err)
		}
		recorded, ok := recordedProvider(loaded, provider.name)
		if !ok {
			t.Fatalf("no recorded provider %s", provider.name)
		}
		return recorded
	}

	first := declare(&extproto.WorkspaceAdapter{InstallInputs: []string{"bun.lock"}, Language: "typescript"})
	if outcome := syncOnce(t, ws, first); !outcome.Persisted || provider.calls != 1 {
		t.Fatalf("first sync: persisted=%v calls=%d", outcome.Persisted, provider.calls)
	}

	changed := declare(&extproto.WorkspaceAdapter{InstallInputs: []string{"bun.lockb", "bun.lock"}, Language: "typescript"})
	outcome := syncOnce(t, ws, changed)
	if outcome.Fresh || !outcome.Persisted || provider.calls != 2 {
		t.Fatalf("changed declaration: fresh=%v persisted=%v calls=%d, want one probe and a rewrite",
			outcome.Fresh, outcome.Persisted, provider.calls)
	}
	if recorded := recordedDeclaration(); !slices.Equal(recorded.InstallInputs, []string{"bun.lock", "bun.lockb"}) ||
		recorded.Language != "typescript" {
		t.Fatalf("recorded declarations = %v %q, want [bun.lock bun.lockb] typescript", recorded.InstallInputs, recorded.Language)
	}

	if outcome := syncOnce(t, ws, changed); !outcome.Fresh || provider.calls != 2 {
		t.Fatalf("unchanged declaration: fresh=%v calls=%d, want fresh with no provider started", outcome.Fresh, provider.calls)
	}

	removed := declare(&extproto.WorkspaceAdapter{})
	if outcome := syncOnce(t, ws, removed); !outcome.Persisted || provider.calls != 3 {
		t.Fatalf("removed declaration: persisted=%v calls=%d, want one probe and a rewrite", outcome.Persisted, provider.calls)
	}
	if recorded := recordedDeclaration(); recorded.InstallInputs != nil || recorded.Language != "" {
		t.Fatalf("a removed declaration is still recorded: %v %q", recorded.InstallInputs, recorded.Language)
	}
}

// The recorded snapshot is not consulted for validity by its own timestamps: a
// snapshot whose file mtime moved but whose inputs did not is still valid.
func TestSynchronize_SnapshotFileTimestampIsNotTheOracle(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript"}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}
	syncOnce(t, ws, bindings)

	future := time.Now().Add(48 * time.Hour)
	if err := os.Chtimes(SnapshotPath(ws.Root), future, future); err != nil {
		t.Fatal(err)
	}
	if outcome := syncOnce(t, ws, bindings); !outcome.Fresh {
		t.Fatalf("moving the snapshot's own mtime invalidated it: %q", outcome.Reason)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
}

// ONE TREE, ONE KEY.
//
// This is the invariant the design rests on. Since the core parsers were
// deleted, a project's identity — and therefore its metadata digest, and
// therefore every cache key that observes it — comes from the merged provider
// view. A run that PROBED and a run that replayed the RECORDED answer must
// resolve the same workspace, or the same tree would key two different ways
// depending on whether a provider happened to run. That is the cache-poisoning
// shape this repository has paid for more than once, including in
// version.json's buildTime.
//
// The check is deliberately made over a FRESH *Workspace for the replay: reusing
// the probed one would compare a value to itself.
func TestSynchronize_ProbedAndReplayedRunsResolveOneIdentity(t *testing.T) {
	ws := syncFixture(t)
	answer := func(request wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/typescript",
			Projects: []wsproto.ProbeProject{{
				Path: "web", SourceName: "@acme/web", Type: "library",
				Dependencies: []string{"svc"},
				Metadata:     []byte(`{"main":"dist/index.js"}`),
			}},
		}
	}
	provider := &countingProvider{name: "@putnami/typescript", answer: answer}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}

	probed := syncOnce(t, ws, bindings)
	if probed.Fresh || provider.calls != 1 {
		t.Fatalf("first sync: fresh=%v calls=%d, want one probe", probed.Fresh, provider.calls)
	}
	web := ws.ProjectByPath("web")
	if web == nil || web.Name != "@acme/web" || web.Type != "library" {
		t.Fatalf("probed identity = %+v, want the provider's answer adopted", web)
	}
	if len(web.Dependencies) != 1 || web.Dependencies[0] != ws.ProjectByPath("svc").Name {
		t.Fatalf("probed dependencies = %v, want the reported path resolved to a name", web.Dependencies)
	}
	probedDigest := ws.MetadataDigestFor(web)
	probedIdentity := ws.IdentityDigest()

	// A brand-new *Workspace over the same tree: Load adopts the RECORDED answer
	// from the index, and Synchronize confirms it without starting a process.
	InvalidateLoadCache(ws.Root)
	replayed, err := Load(ws.Root)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	replayedProvider := &countingProvider{name: "@putnami/typescript", answer: answer}
	replayedBindings := []ProviderBinding{{
		Scope:    scopeFor(t, replayedProvider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: replayedProvider,
	}}
	outcome := syncOnce(t, replayed, replayedBindings)
	if !outcome.Fresh || replayedProvider.calls != 0 {
		t.Fatalf("replayed sync: fresh=%v calls=%d, want a zero-process replay", outcome.Fresh, replayedProvider.calls)
	}

	replayedWeb := replayed.ProjectByPath("web")
	if replayedWeb == nil || replayedWeb.Name != web.Name || replayedWeb.Type != web.Type {
		t.Fatalf("replayed identity = %+v, want the probed one %+v", replayedWeb, web)
	}
	if got := replayed.MetadataDigestFor(replayedWeb); got != probedDigest {
		t.Errorf("metadata digest depends on whether this run probed: %q (probe) vs %q (replay)", probedDigest, got)
	}
	if got := replayed.IdentityDigest(); got != probedIdentity {
		t.Errorf("workspace identity depends on whether this run probed: %q vs %q", probedIdentity, got)
	}
}

// A run whose providers could not be resolved must NOT erase the recorded
// answers. Overwriting the index with a provider-less snapshot would delete
// every project's language identity and dependency edges, and the next load —
// which adopts whatever the index says — would resolve a different workspace for
// an unchanged tree.
func TestSynchronize_NoBindingsPreservesRecordedProviderAnswers(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/typescript",
			Projects: []wsproto.ProbeProject{{Path: "web", SourceName: "@acme/web"}},
		}
	}}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}
	syncOnce(t, ws, bindings)

	InvalidateLoadCache(ws.Root)
	degraded, err := Load(ws.Root)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	outcome := syncOnce(t, degraded, nil)
	if !outcome.Fresh {
		t.Fatalf("a provider-less run rebuilt the index: %+v", outcome)
	}

	stored, err := LoadSnapshot(ws.Root)
	if err != nil || stored == nil {
		t.Fatalf("snapshot = %+v err = %v", stored, err)
	}
	if len(stored.Providers) != 1 {
		t.Fatalf("recorded providers = %d, want the answer preserved", len(stored.Providers))
	}
	if got := degraded.ProjectByPath("web").Name; got != "@acme/web" {
		t.Errorf("web name = %q, want the recorded identity still adopted", got)
	}
}

// A workspace that genuinely has no providers still gets an index: it is core's
// own, and `projects sync` is still the command that writes it.
func TestSynchronize_NoBindingsAndNoRecordedAnswersStillWritesTheIndex(t *testing.T) {
	ws := syncFixture(t)
	outcome := syncOnce(t, ws, nil)
	if !outcome.Persisted {
		t.Fatalf("a provider-less workspace lost its index: %+v", outcome)
	}
	stored, err := LoadSnapshot(ws.Root)
	if err != nil || stored == nil {
		t.Fatalf("snapshot = %+v err = %v", stored, err)
	}
	if len(stored.Projects) != 2 {
		t.Errorf("recorded projects = %d, want core's own resolution", len(stored.Projects))
	}
}

// A provider that did not resolve for THIS run must not have its recorded
// answer deleted from the index.
//
// The `providers` rebuild ranges over the CURRENT bindings, and
// snapshotStillHolds treats a shorter provider list as a reason to WRITE — so a
// recorded provider whose artifact vanished from the gitignored `.putnami/`,
// whose `deps install` was interrupted, or whose runtime was garbage-collected
// used to be silently dropped. Every project only that provider described then
// reverted to authored-config-only identity: no source name, no type, no
// metadata, and no provider-derived dependency edges, so `--impacted` computed
// over an incomplete graph while the tree never changed.
//
// This is the per-provider form of the all-or-nothing refusal above, and it is
// held to the same three obligations: keep the record, keep the VIEW consistent
// with it, and say so.
func TestSynchronize_UnresolvedProviderKeepsItsRecordedAnswer(t *testing.T) {
	ws := syncFixture(t)
	tsProvider := &countingProvider{name: "@putnami/typescript", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/typescript",
			Projects: []wsproto.ProbeProject{{Path: "web", SourceName: "@acme/web", Type: "application"}},
		}
	}}
	goProvider := &countingProvider{name: "@putnami/go", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/go",
			Projects: []wsproto.ProbeProject{{
				Path: "svc", SourceName: "acme/svc", Type: "library",
				Dependencies: []string{"web"},
			}},
		}
	}}
	tsBinding := ProviderBinding{
		Scope:    scopeFor(t, tsProvider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: tsProvider,
	}
	goBinding := ProviderBinding{
		Scope:    scopeFor(t, goProvider.name, []string{"go.mod"}, []string{"go.mod"}),
		Provider: goProvider,
	}
	syncOnce(t, ws, []ProviderBinding{tsBinding, goBinding})

	// The Go extension does not resolve this time, and a TypeScript metadata
	// input moved, so this run really does rebuild rather than stay fresh.
	writeFileAt(t, filepath.Join(ws.Root, "web", "package.json"), `{"name":"@acme/web","version":"2.0.0"}`)
	InvalidateLoadCache(ws.Root)
	degraded, err := Load(ws.Root)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	outcome := syncOnce(t, degraded, []ProviderBinding{tsBinding})

	stored, err := LoadSnapshot(ws.Root)
	if err != nil || stored == nil {
		t.Fatalf("snapshot = %+v err = %v", stored, err)
	}
	if len(stored.Providers) != 2 {
		t.Fatalf("recorded providers = %d (%v), want the unresolved provider's answer kept",
			len(stored.Providers), snapshotProviderNames(stored))
	}
	var carried *SnapshotProvider
	for i := range stored.Providers {
		if stored.Providers[i].Extension == "@putnami/go" {
			carried = &stored.Providers[i]
		}
	}
	if carried == nil {
		t.Fatalf("the unresolved provider is gone from the index: %v", snapshotProviderNames(stored))
	}
	if len(carried.Inputs) == 0 {
		t.Error("the carried provider lost its recorded inputs; the snapshot would stay valid across any change to them")
	}

	// The VIEW this run adopted must agree with what it persisted, or the next
	// load would resolve a different workspace than the run that wrote the index.
	svc := degraded.ProjectByPath("svc")
	if svc == nil || svc.Name != "acme/svc" || svc.Type != "library" {
		t.Fatalf("svc identity = %+v, want the carried-forward provider answer", svc)
	}
	if len(svc.Dependencies) != 1 || svc.Dependencies[0] != degraded.ProjectByPath("web").Name {
		t.Fatalf("svc dependencies = %v, want the carried-forward edge", svc.Dependencies)
	}

	// And it must SAY so: "the index was kept because nobody answered for it" and
	// "the index is current" are the same silence otherwise.
	var named bool
	for _, d := range outcome.Diagnostics {
		if strings.Contains(d.Message, "@putnami/go") && strings.Contains(d.Message, "kept") {
			named = true
		}
	}
	if !named {
		t.Errorf("no diagnostic names the provider whose answer was carried forward: %+v", outcome.Diagnostics)
	}
}

// The invalid-manifest warning is a statement about the tree, not an
// announcement.
//
// A provider's `invalid-manifest` diagnostic IS persisted, inside
// SnapshotProvider.Result.Diagnostics — but nothing read it back, so the
// zero-probe path produced an empty outcome. Run 1 after corrupting a manifest
// printed the warning and recorded the new (invalid) digest; runs 2..n printed
// NOTHING while the project stayed degraded and renamed to its directory
// basename. engine/workspace.go still promises this warning by name.
func TestSynchronize_FreshRunReplaysRecordedDiagnostics(t *testing.T) {
	ws := syncFixture(t)
	provider := &countingProvider{name: "@putnami/typescript", answer: func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/typescript",
			Projects: []wsproto.ProbeProject{{Path: "web"}},
			Diagnostics: []diag.Diagnostic{
				diag.Warningf("invalid-manifest", "web/package.json", "package.json is not valid JSON"),
			},
		}
	}}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}

	probed := syncOnce(t, ws, bindings)
	if !hasInvalidManifestDiagnostic(probed.Diagnostics) {
		t.Fatalf("the probing run did not report the provider's finding: %+v", probed.Diagnostics)
	}

	// A brand-new workspace over the same tree: nothing probes, and the finding
	// must still be reported.
	InvalidateLoadCache(ws.Root)
	replayed, err := Load(ws.Root)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	replayedProvider := &countingProvider{name: "@putnami/typescript"}
	outcome := syncOnce(t, replayed, []ProviderBinding{{
		Scope:    scopeFor(t, replayedProvider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: replayedProvider,
	}})
	if !outcome.Fresh || replayedProvider.calls != 0 {
		t.Fatalf("replay: fresh=%v calls=%d, want a zero-process replay", outcome.Fresh, replayedProvider.calls)
	}
	if !hasInvalidManifestDiagnostic(outcome.Diagnostics) {
		t.Fatalf("a zero-probe run went silent about a degraded project: %+v", outcome.Diagnostics)
	}
}

// A provider that ACTUALLY probed contributes its fresh findings and must not
// also contribute its recorded copy, or every probing run would print each
// finding twice.
func TestSynchronize_ProbingRunDoesNotDoublePrintARecordedDiagnostic(t *testing.T) {
	ws := syncFixture(t)
	answer := func(wsproto.ProbeRequest) wsproto.ProbeResult {
		return wsproto.ProbeResult{
			Version: wsproto.ProbeProtocolVersion, Extension: "@putnami/typescript",
			Projects: []wsproto.ProbeProject{{Path: "web"}},
			Diagnostics: []diag.Diagnostic{
				diag.Warningf("invalid-manifest", "web/package.json", "package.json is not valid JSON"),
			},
		}
	}
	provider := &countingProvider{name: "@putnami/typescript", answer: answer}
	bindings := []ProviderBinding{{
		Scope:    scopeFor(t, provider.name, []string{"package.json"}, []string{"package.json"}),
		Provider: provider,
	}}
	syncOnce(t, ws, bindings)

	// Move the provider's own metadata input so this run re-probes it.
	writeFileAt(t, filepath.Join(ws.Root, "web", "package.json"), `{"name":"@acme/web","version":"3.0.0"}`)
	outcome := syncOnce(t, ws, bindings)
	if len(outcome.Probed) != 1 {
		t.Fatalf("probed = %v, want the provider re-asked", outcome.Probed)
	}
	if got := countInvalidManifestDiagnostics(outcome.Diagnostics); got != 1 {
		t.Fatalf("the same finding was reported %d times on one probing run: %+v", got, outcome.Diagnostics)
	}
}

func hasInvalidManifestDiagnostic(diagnostics []diag.Diagnostic) bool {
	return countInvalidManifestDiagnostics(diagnostics) > 0
}

func countInvalidManifestDiagnostics(diagnostics []diag.Diagnostic) int {
	count := 0
	for _, d := range diagnostics {
		if d.Code == "invalid-manifest" {
			count++
		}
	}
	return count
}
