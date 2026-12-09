package jobs

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestReadJSONLEventsBoundsDetailWithoutChangingObservationOrHandshake(t *testing.T) {
	var stream strings.Builder
	for i := 0; i < 900; i++ {
		fmt.Fprintf(&stream, "{\"v\":2,\"type\":\"log\",\"level\":\"info\",\"message\":\"ordinary-%d\"}\n", i)
	}
	stream.WriteString("{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"FAILED\"}}\n")
	// The runtime handshake is execution-control evidence, so it must survive
	// independently even when the ordinary retention partition is already full.
	stream.WriteString("{\"v\":2,\"type\":\"meta\",\"message\":\"runtime reached\"}\n")

	forwarded := 0
	observed := 0
	events, result := ReadJSONLEventsObserved(
		strings.NewReader(stream.String()),
		func(RawJobEvent) { forwarded++ },
		nil,
		func() { observed++ },
	)

	if forwarded != 902 || observed != 902 {
		t.Fatalf("callbacks = (%d forwarded, %d observed), want every one of 902 valid events", forwarded, observed)
	}
	if len(events) >= forwarded {
		t.Fatalf("retained %d of %d events, want ordinary detail bounded", len(events), forwarded)
	}
	if result == nil || result.Status != "failed" || !result.EmittedMeta {
		t.Fatalf("result = %#v, want failed verdict with independent meta handshake", result)
	}
	foundFailedResult := false
	for _, event := range events {
		if event.Type == EventTypeResult && event.Data["status"] == "FAILED" {
			foundFailedResult = true
		}
	}
	if !foundFailedResult {
		t.Fatal("failure-priority result was crowded out by ordinary detail")
	}
}

func TestBoundedJobEventsKeepsFailureReserveAfterOrdinaryPartitionIsFull(t *testing.T) {
	ordinary, ok := ParseRawEvent(`{"v":2,"type":"log","level":"info","message":"ordinary"}`)
	if !ok {
		t.Fatal("ordinary fixture did not parse")
	}
	failure, ok := ParseRawEvent(`{"v":2,"type":"diagnostic","severity":"error","message":"late failure"}`)
	if !ok {
		t.Fatal("failure fixture did not parse")
	}

	input := make([]RawJobEvent, 900, 901)
	for i := range input {
		input[i] = ordinary
	}
	input = append(input, failure)
	retained := BoundedJobEvents(input)
	if len(retained) >= len(input) {
		t.Fatalf("retained %d events, want a strict cap below %d", len(retained), len(input))
	}
	if got := retained[len(retained)-1]; got.Type != EventTypeDiagnostic || got.Data["message"] != "late failure" {
		t.Fatalf("last retained event = %#v, want late failure from the reserved partition", got)
	}
}

// TestBoundedJobEventsKeepsArtifactsAfterOrdinaryPartitionIsFull pins the
// reserve that keeps a task's declared outputs readable. Artifact records are
// emitted late — after the whole test or build transcript — so on a chatty task
// they are exactly what an exhausted ordinary partition drops. Every consumer
// that resolves them (the spec gate joining verification reports, publish
// resolving images, coverage resolving profiles) reads this projection through
// TaskResultOf, and each one fails silently when the record is gone: the gate
// reports a mapped requirement as `missing` with no diagnostic at all.
func TestBoundedJobEventsKeepsArtifactsAfterOrdinaryPartitionIsFull(t *testing.T) {
	ordinary, ok := ParseRawEvent(`{"v":2,"type":"log","level":"info","message":"ordinary"}`)
	if !ok {
		t.Fatal("ordinary fixture did not parse")
	}
	artifact, ok := ParseRawEvent(
		`{"v":2,"type":"artifact","data":{"id":"putnami-feature-verification","kind":"report",` +
			`"path":".putnami/out/p/~test/putnami-feature-verification.json"}}`)
	if !ok {
		t.Fatal("artifact fixture did not parse")
	}

	input := make([]RawJobEvent, 900, 901)
	for i := range input {
		input[i] = ordinary
	}
	input = append(input, artifact)

	retained := BoundedJobEvents(input)
	if len(retained) >= len(input) {
		t.Fatalf("retained %d events, want a strict cap below %d", len(retained), len(input))
	}

	_, artifacts, _, _ := RecordsFromEvents(retained)
	if len(artifacts) != 1 {
		t.Fatalf("recovered %d artifacts from the bounded projection, want the late artifact to survive", len(artifacts))
	}
	if artifacts[0].ID != "putnami-feature-verification" {
		t.Fatalf("artifact ID = %q, want the declared output preserved", artifacts[0].ID)
	}
}

// TestBoundedJobEventsBoundsArtifactRecordsToo asserts the artifact reserve is
// a reserve and not an exemption: a task that emits artifact records without
// end is still capped, so retention stays bounded in every direction.
func TestBoundedJobEventsBoundsArtifactRecordsToo(t *testing.T) {
	artifact, ok := ParseRawEvent(
		`{"v":2,"type":"artifact","data":{"id":"a","kind":"report","path":".putnami/out/p/~test/a.json"}}`)
	if !ok {
		t.Fatal("artifact fixture did not parse")
	}

	input := make([]RawJobEvent, 5000)
	for i := range input {
		input[i] = artifact
	}

	retained := BoundedJobEvents(input)
	if len(retained) >= len(input) {
		t.Fatalf("retained %d artifact events, want the reserve to bound them below %d", len(retained), len(input))
	}
}

func TestReadJSONLEventsDiscardsAnOversizedLineAndKeepsReading(t *testing.T) {
	var stream strings.Builder
	stream.WriteString("{\"v\":2,\"type\":\"log\",\"level\":\"info\",\"message\":\"before\"}\n")
	stream.WriteString("{\"v\":2,\"type\":\"log\",\"message\":\"")
	stream.WriteString(strings.Repeat("x", maxJobEventBytes))
	stream.WriteString("\"}\n")
	stream.WriteString("{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\"}}")

	var forwarded []RawJobEvent
	events, result := ReadJSONLEvents(strings.NewReader(stream.String()), func(event RawJobEvent) {
		forwarded = append(forwarded, event)
	}, nil)

	if len(forwarded) != 3 || forwarded[0].Message != "before" || forwarded[2].Type != EventTypeResult {
		t.Fatalf("forwarded %d events, want before, the discard notice and the result", len(forwarded))
	}
	if notice := forwarded[1]; notice.Type != EventTypeLog || notice.Level != "error" ||
		!strings.Contains(notice.Message, "discarded an event line") {
		t.Fatalf("notice = %+v, want an error log naming the discarded line", notice)
	}
	if result == nil || result.Status != string(TaskStatusSuccess) {
		t.Fatalf("result = %+v, want the result read after the discarded line", result)
	}
	if len(events) != 3 {
		t.Fatalf("retained %d events, want 3", len(events))
	}
}

func TestReadJSONLEventsFailsATaskWhoseResultWasDiscarded(t *testing.T) {
	line := "{\"v\":2,\"type\":\"result\",\"data\":{\"status\":\"OK\",\"data\":{\"blob\":\"" +
		strings.Repeat("x", maxJobEventBytes) + "\"}}}\n"

	_, result := ReadJSONLEvents(strings.NewReader(line), nil, nil)

	if result == nil || result.Status != string(TaskStatusFailed) || result.Error == nil ||
		!strings.Contains(result.Error.Message, "no result event") {
		t.Fatalf("result = %+v, want a failure that names the discarded line", result)
	}
}

func TestReadEventLineKeepsALineAtTheLimit(t *testing.T) {
	atLimit := strings.Repeat("y", maxJobEventBytes)
	reader := bufio.NewReaderSize(strings.NewReader(atLimit+"\n"+atLimit+"z"), 64*1024)

	line, oversized, err := readEventLine(reader)
	if err != nil || oversized || len(line) != maxJobEventBytes {
		t.Fatalf("first line: %d bytes, oversized %v, err %v; want the whole line kept", len(line), oversized, err)
	}
	line, oversized, err = readEventLine(reader)
	if err != nil || !oversized || len(line) != 0 {
		t.Fatalf("second line: %d bytes, oversized %v, err %v; want it discarded", len(line), oversized, err)
	}
	if _, _, err := readEventLine(reader); !errors.Is(err, io.EOF) {
		t.Fatalf("err = %v, want io.EOF after the last line", err)
	}
}

// TestRecordPayloadOfABuiltEventIsTheParsedLines pins the task:event payload of
// an event the CLI builds itself, which holds its type, level and message on the
// struct only: a cache hit's synthesized result, a batch member's projected
// result, an upload node's published-member artifact. Its payload is the one
// the same runtime line gets when ParseRawEvent reads it from a subprocess, so
// a reader that switches on the event's type finds it.
func TestRecordPayloadOfABuiltEventIsTheParsedLines(t *testing.T) {
	for name, tc := range map[string]struct {
		line  string
		built RawJobEvent
	}{
		"synthesized result": {
			line: `{"v":2,"type":"result","data":{"status":"success","data":{"coverageSummary":{"percentage":78.57,"threshold":70}}}}`,
			built: RawJobEvent{Version: 2, Type: EventTypeResult, Data: map[string]any{
				"status": "success",
				"data":   map[string]any{"coverageSummary": map[string]any{"percentage": 78.57, "threshold": float64(70)}},
			}},
		},
		"projected result": {
			line: `{"v":2,"type":"result","level":"info","message":"Job OK","data":{"status":"OK","data":{"lintSummary":{"errors":0}}}}`,
			built: RawJobEvent{Version: 2, Type: EventTypeResult, Level: "info", Message: "Job OK", Data: map[string]any{
				"status": "OK",
				"data":   map[string]any{"lintSummary": map[string]any{"errors": float64(0)}},
			}},
		},
		"published member": {
			line: `{"v":2,"type":"artifact","data":{"id":"oci","name":"acme/api","kind":"published-member",` +
				`"ecosystem":"oci","coordinate":"acme/api","version":"1.0.0","artifactDigest":"sha256:abc"}}`,
			built: RawJobEvent{Version: 2, Type: EventTypeArtifact, Data: map[string]any{
				"id": "oci", "name": "acme/api", "kind": "published-member",
				"ecosystem": "oci", "coordinate": "acme/api", "version": "1.0.0", "artifactDigest": "sha256:abc",
			}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			parsed, ok := ParseRawEvent(tc.line)
			if !ok {
				t.Fatalf("fixture did not parse: %s", tc.line)
			}
			given := maps.Clone(tc.built.Data)

			got := tc.built.RecordPayload()
			if want := parsed.RecordPayload(); !reflect.DeepEqual(got, want) {
				t.Fatalf("payload of the built event = %v\nwant the parsed line's %v", got, want)
			}
			if got["type"] != tc.built.Type {
				t.Fatalf("payload type = %v, want %q", got["type"], tc.built.Type)
			}
			if !reflect.DeepEqual(tc.built.Data, given) {
				t.Fatalf("RecordPayload wrote to the event's Data: %v", tc.built.Data)
			}
		})
	}
}

// TestRecordPayloadKeepsWhatDataNames pins the two limits of the fold: a member
// Data already names wins over the struct's, and a payload with nothing to add
// is returned as it is, not copied.
func TestRecordPayloadKeepsWhatDataNames(t *testing.T) {
	parsed, ok := ParseRawEvent(`{"v":2,"type":"log","level":"warn","message":"from the line"}`)
	if !ok {
		t.Fatal("fixture did not parse")
	}
	if got := parsed.RecordPayload(); reflect.ValueOf(got).Pointer() != reflect.ValueOf(parsed.Data).Pointer() {
		t.Fatal("a payload that names every member was copied")
	}

	built := RawJobEvent{Type: EventTypeLog, Level: "info", Message: "from the struct", Data: map[string]any{"message": "from the data"}}
	if got := built.RecordPayload(); got["message"] != "from the data" || got["type"] != EventTypeLog || got["level"] != "info" {
		t.Fatalf("payload = %v, want Data's message beside the struct's type and level", got)
	}

	if got := (RawJobEvent{Type: EventTypeMeta}).RecordPayload(); !reflect.DeepEqual(got, map[string]any{"type": EventTypeMeta}) {
		t.Fatalf("payload of an event without Data = %v, want its type alone", got)
	}
	if got := (RawJobEvent{}).RecordPayload(); got != nil {
		t.Fatalf("payload of an empty event = %v, want none", got)
	}
}

// TestExtractResultReadsTheExtensionsTimeoutMark pins how a result event's
// error becomes a JobResult: error.timedOut sets TimedOut, and an error with
// neither message nor code leaves Error nil, so the runner still supplies the
// message a CLI deadline or a non-zero exit gives the failure.
func TestExtractResultReadsTheExtensionsTimeoutMark(t *testing.T) {
	cases := []struct {
		name         string
		event        string
		wantTimedOut bool
		wantError    *JobError
	}{
		{
			name:         "a timeout mark alone",
			event:        `{"v":2,"type":"result","data":{"status":"FAILED","error":{"timedOut":true}}}`,
			wantTimedOut: true,
		},
		{
			name:         "a timeout mark with a message",
			event:        `{"v":2,"type":"result","data":{"status":"FAILED","error":{"message":"deadline","code":"E_TIME","timedOut":true}}}`,
			wantTimedOut: true,
			wantError:    &JobError{Message: "deadline", Code: "E_TIME"},
		},
		{
			name:      "a failure without the mark",
			event:     `{"v":2,"type":"result","data":{"status":"FAILED","error":{"message":"assertion failed"}}}`,
			wantError: &JobError{Message: "assertion failed"},
		},
		{
			name:  "a mark that is not true",
			event: `{"v":2,"type":"result","data":{"status":"FAILED","error":{"timedOut":"yes"}}}`,
		},
		{
			name:  "an empty error",
			event: `{"v":2,"type":"result","data":{"status":"FAILED","error":{}}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, result := ReadJSONLEventsObserved(strings.NewReader(tc.event+"\n"), nil, nil, nil)
			if result == nil || result.Status != "failed" {
				t.Fatalf("result = %#v, want a failed verdict", result)
			}
			if result.TimedOut != tc.wantTimedOut {
				t.Errorf("TimedOut = %v, want %v", result.TimedOut, tc.wantTimedOut)
			}
			if !reflect.DeepEqual(result.Error, tc.wantError) {
				t.Errorf("Error = %#v, want %#v", result.Error, tc.wantError)
			}
		})
	}
}

// TestParseRawEventRefusesTheRunnersProcessType pins that only the job runner
// names a step's process group: a producer line of the CLI-built process type
// is refused like a malformed one, whatever it claims.
func TestParseRawEventRefusesTheRunnersProcessType(t *testing.T) {
	if _, ok := ParseRawEvent(`{"v":2,"type":"process","group":1,"leaderStart":"1"}`); ok {
		t.Fatal("ParseRawEvent accepted a producer line of the process type")
	}
	stream := "{\"v\":2,\"type\":\"process\",\"data\":{\"group\":1}}\n{\"v\":2,\"type\":\"log\",\"message\":\"kept\"}\n"
	var seen []string
	events, _ := ReadJSONLEventsObserved(strings.NewReader(stream), func(event RawJobEvent) {
		seen = append(seen, event.Type)
	}, nil, nil)
	if !reflect.DeepEqual(seen, []string{EventTypeLog}) || len(events) != 1 {
		t.Fatalf("observed %v and retained %d events, want only the log line", seen, len(events))
	}
}

// TestExtractResultReadsTheExtensionsHostDependence pins how a result event's
// hostDependence becomes a JobResult: a string sets HostDependence on any
// status, and any other value leaves it empty.
func TestExtractResultReadsTheExtensionsHostDependence(t *testing.T) {
	cases := []struct {
		name       string
		event      string
		wantStatus string
		want       string
	}{
		{
			name:       "a success that skipped suites without a test database",
			event:      `{"v":2,"type":"result","data":{"status":"OK","hostDependence":"1 suite(s) skipped without a test database: TestStore"}}`,
			wantStatus: "success",
			want:       "1 suite(s) skipped without a test database: TestStore",
		},
		{
			name:       "a failure that also skipped them",
			event:      `{"v":2,"type":"result","data":{"status":"FAILED","error":{"message":"assertion failed"},"hostDependence":"no database"}}`,
			wantStatus: "failed",
			want:       "no database",
		},
		{
			name:       "a result without the member",
			event:      `{"v":2,"type":"result","data":{"status":"OK"}}`,
			wantStatus: "success",
		},
		{
			name:       "a member that is not a string",
			event:      `{"v":2,"type":"result","data":{"status":"OK","hostDependence":true}}`,
			wantStatus: "success",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, result := ReadJSONLEventsObserved(strings.NewReader(tc.event+"\n"), nil, nil, nil)
			if result == nil || result.Status != tc.wantStatus {
				t.Fatalf("result = %#v, want status %q", result, tc.wantStatus)
			}
			if result.HostDependence != tc.want {
				t.Errorf("HostDependence = %q, want %q", result.HostDependence, tc.want)
			}
		})
	}
}
