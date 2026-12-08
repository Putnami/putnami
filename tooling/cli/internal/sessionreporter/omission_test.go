package sessionreporter

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/sessionstream"
)

const omissionRequirement = "an-oversize-event-leaves-as-an-omission"

// omissionTime is the time of every enveloped record.
const omissionTime = "2026-12-07T21:09:20.131966875Z"

// enveloped is a record of kind and key, as the engine writes one, whose
// bytes, with its LF, are exactly size: its payload member comes last.
func enveloped(kind, key string, size int) []byte {
	payload := "event"
	if kind == protocolcli.RecordTestCase {
		payload = "testCase"
	}
	head := fmt.Sprintf(`{"protocolVersion":2,"record":%q,"time":%q,"identity":{"key":%q,"scope":"project"},%q:{"type":"selection:impacted","pad":"`, kind, omissionTime, key, payload)
	tail := `"}}`
	return []byte(head + strings.Repeat("x", size-1-len(head)-len(tail)) + tail)
}

// omissionFor is the record that stands for a record of kind and key of size
// bytes.
func omissionFor(kind, key string, size int) string {
	return fmt.Sprintf(`{"protocolVersion":2,"record":"task:event","time":%q,"identity":{"key":%q,"scope":"project"},"event":{"type":"record:omitted","record":%q,"bytes":%d}}`+"\n", omissionTime, key, kind, size)
}

// placedRecords is every record of the task packages, by raw offset.
func placedRecords(t *testing.T, packages [][]byte) map[int64][]byte {
	t.Helper()
	out := map[int64][]byte{}
	for _, data := range packages {
		p := decodeTask(t, data)
		for i, r := range p.records {
			if _, twice := out[p.header.Offsets[i]]; twice {
				t.Fatalf("two records at raw offset %d", p.header.Offsets[i])
			}
			out[p.header.Offsets[i]] = r
		}
	}
	return out
}

// TestAnEventPastThePackageBoundLeavesAsAnOmission writes a task:event that
// fills a package to the byte, one a byte longer, a test:case past the bound
// and, as the unterminated tail of the stream, a task:event past it: the
// first leaves byte for byte, each other one as the task:event of its
// identity and time that names its record and bytes, in its task's package,
// at its raw offset, and every record around them leaves byte for byte.
func TestAnEventPastThePackageBoundLeavesAsAnOmission(t *testing.T) {
	spectest.Proves(t, framesFeature, omissionRequirement, "an-event-past-the-package-bound-leaves-as-an-omission")
	fits := enveloped(protocolcli.RecordTaskEvent, "fits", maxRecordBytes)
	over := enveloped(protocolcli.RecordTaskEvent, "k", maxRecordBytes+1)
	testCase := enveloped(protocolcli.RecordTestCase, "t", maxRecordBytes+4096)
	records := [][]byte{
		streamRecord(protocolcli.RecordTaskStart, "fits"), fits, streamRecord(protocolcli.RecordTaskEnd, "fits"),
		streamRecord(protocolcli.RecordTaskStart, "k"), over, streamRecord(protocolcli.RecordTaskEvent, "k", `,"event":{"type":"log"}`), streamRecord(protocolcli.RecordTaskEnd, "k"),
		streamRecord(protocolcli.RecordTaskStart, "t"), testCase, streamRecord(protocolcli.RecordTaskEnd, "t"),
	}
	var stream []byte
	offsets := make([]int64, len(records))
	for i, r := range records {
		offsets[i] = int64(len(stream))
		stream = append(append(stream, r...), '\n')
	}
	tailAt := int64(len(stream))
	tail := enveloped(protocolcli.RecordTaskEvent, "u", maxRecordBytes+2)
	tail = tail[:len(tail)-1]
	stream = append(stream, tail...)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sessionstream.EventsFile), stream, 0o644); err != nil {
		t.Fatal(err)
	}

	placed := placedRecords(t, collectAll(t, dir))
	want := map[int64]string{tailAt: omissionFor(protocolcli.RecordTaskEvent, "u", len(tail))}
	for i, r := range records {
		want[offsets[i]] = string(r) + "\n"
	}
	want[offsets[4]] = omissionFor(protocolcli.RecordTaskEvent, "k", len(over)+1)
	want[offsets[8]] = omissionFor(protocolcli.RecordTestCase, "t", len(testCase)+1)
	if len(placed) != len(want) {
		t.Fatalf("%d records left, want %d", len(placed), len(want))
	}
	at := make([]int64, 0, len(want))
	for offset := range want {
		at = append(at, offset)
	}
	sort.Slice(at, func(i, j int) bool { return at[i] < at[j] })
	for _, offset := range at {
		if got := placed[offset]; string(got) != want[offset] {
			t.Fatalf("the record at raw offset %d left as %.200q, want %.200q", offset, got, want[offset])
		}
	}
	if !bytes.Equal(readEvents(t, dir), stream) {
		t.Fatal("events.jsonl changed")
	}

	// Each record leaves in its task's package: k's omission sits between
	// k's start and k's log line.
	for _, data := range collectAll(t, dir) {
		p := decodeTask(t, data)
		for _, r := range p.records {
			if bytes.Contains(r, []byte(`"record:omitted"`)) && !bytes.Contains(r, []byte(fmt.Sprintf(`"key":%q`, *p.header.Key))) {
				t.Fatalf("an omission left in the package of %q", *p.header.Key)
			}
		}
	}
}

// TestARecordNoOmissionStandsForStillStopsTheCollector writes a task:end past
// the bound: the collector stops on it, as no put could carry it, rather than
// lose the end of its task.
func TestARecordNoOmissionStandsForStillStopsTheCollector(t *testing.T) {
	spectest.Proves(t, framesFeature, omissionRequirement, "an-event-past-the-package-bound-leaves-as-an-omission")
	stream := append(append(streamRecord(protocolcli.RecordTaskStart, "k"), '\n'), enveloped(protocolcli.RecordTaskEnd, "k", maxRecordBytes+1)...)
	stream = append(stream, '\n')
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sessionstream.EventsFile), stream, 0o644); err != nil {
		t.Fatal(err)
	}
	log, err := sessionstream.Open(dir, batchSessionID)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := log.Subscribe(SessionReporter.Name, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	c := newCollector(sub)
	for range 1000 {
		if _, _, err = c.next(collectorScanBytes); err != nil || c.done {
			break
		}
	}
	if !errors.Is(err, errPackageTooLarge) {
		t.Fatalf("the collector answered %v, want errPackageTooLarge", err)
	}
}

// TestASessionWithAnOversizeEventIsDelivered runs a session whose stream
// holds a task:event past the bound, as an --impacted selection of a large
// change records one: the delivery completes, with the omission in its
// task's package.
func TestASessionWithAnOversizeEventIsDelivered(t *testing.T) {
	spectest.Proves(t, framesFeature, omissionRequirement, "an-event-past-the-package-bound-leaves-as-an-omission")
	over := enveloped(protocolcli.RecordTaskEvent, "/workspace:session-events", maxRecordBytes+1024)
	h := newPlanHarness(t, planOf(100), over)
	rec := servePackages(t, h.run, true, nil, acceptAll)
	appendRecords(t, h.log, append(taskOf(0), streamRecord(protocolcli.RecordSessionEnd, "")))
	if err := finishWith(t, h, []byte(`{"protocolVersion":2}`)); err != nil {
		t.Fatalf("Finish = %v", err)
	}
	_, puts, manifests, _ := rec.snapshot()
	if len(manifests) != 1 || !manifests[0].Final {
		t.Fatalf("%d manifests, want one final manifest", len(manifests))
	}
	placed := placedRecords(t, taskPuts(puts))
	if got, want := string(placed[0]), omissionFor(protocolcli.RecordTaskEvent, "/workspace:session-events", len(over)+1); got != want {
		t.Fatalf("the oversize event left as %.200q, want %.200q", got, want)
	}
	if s := h.checkpoint(); !s.Complete || s.Packages == nil || !s.Packages.Manifest {
		t.Fatalf("checkpoint = %+v", s)
	}
	if got := subscriberEvidence(t, h.dir); got != protocolcli.SubscriberEvidenceDelivered {
		t.Fatalf("evidence = %s, want delivered", got)
	}
}
