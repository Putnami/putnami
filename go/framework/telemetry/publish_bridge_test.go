package telemetry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/events"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
)

type publishFixture struct {
	Cases []struct {
		Name      string          `json:"name"`
		Operation json.RawMessage `json:"operation"`
		Span      json.RawMessage `json:"span"`
	} `json:"cases"`
}

// transportKindOfSystem returns the transport kind whose messaging.system is
// system.
func transportKindOfSystem(t *testing.T, system string) string {
	t.Helper()
	for _, kind := range []string{events.TransportKindEventServer, events.TransportKindPubSub} {
		if otlp.MessagingSystemOf(kind) == system {
			return kind
		}
	}
	if system != "" {
		t.Fatalf("no transport kind has the messaging system %q", system)
	}
	return ""
}

func TestPublishSpans_TheGoRuntimeFollowsThePublishFixture(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "publish-spans", "a-publish-is-a-conventional-producer-span")
	var fixture publishFixture
	readConventionFixture(t, "publish-spans.json", &fixture)
	exporter, plugin := configureSpanTelemetry(t)
	bridge := newEventTelemetry(plugin.tp)

	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var op otlp.PublishOperation
			if err := json.Unmarshal(c.Operation, &op); err != nil {
				t.Fatal(err)
			}
			ctx, root := sampledRoot(t, plugin)
			_, end := bridge.StartPublish(ctx, events.PublishInfo{
				Topic: op.Topic, MessageID: op.MessageID, TransportKind: transportKindOfSystem(t, op.System),
			})
			end(failureOf(op.ErrorType))
			root.End()

			children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
			if len(children) != 1 {
				t.Fatalf("publish spans = %d, want 1", len(children))
			}
			assertConventionSpan(t, children[0], fixtureShape(t, c.Span))
		})
	}

	// Outside a sampled span, a publish records nothing.
	exporter.Reset()
	_, end := bridge.StartPublish(context.Background(), events.PublishInfo{Topic: "orders.created"})
	end(nil)
	if spans := flushSpans(t, plugin, exporter); len(spans) != 0 {
		t.Errorf("spans outside a sampled span = %d, want none", len(spans))
	}
}

func TestPublishSpans_TheEventServerRequestNamesThePublishSpan(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "publish-spans", "the-event-traceparent-names-the-publish-span")
	exporter, plugin := configureSpanTelemetry(t)
	var mu sync.Mutex
	var traceparents []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		traceparents = append(traceparents, r.Header.Get(otlp.HeaderTraceparent))
		mu.Unlock()
		http.Error(w, "unavailable", http.StatusInternalServerError)
	}))
	defer server.Close()
	transport, err := events.NewEventServerTransport(events.EventServerTransportConfig{
		ContractVersion: events.EventServerContractVersionV1,
		Endpoint:        server.URL,
		Audience:        "urn:putnami:events",
		Protocol:        events.ProtocolVersion,
		CredentialSource: events.CredentialSourceFunc(func(context.Context, string) (string, error) {
			return "token", nil
		}),
		MaxAttempts: 1,
		BaseBackoff: time.Microsecond,
		MaxBackoff:  time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	topic := events.NewTopic("orders.created", events.WithTopicVersion[orderCreated]("1"))

	ctx, root := sampledRoot(t, plugin)
	err = events.Publish(ctx, transport, topic, orderCreated{OrderID: "order-1"}, events.WithMessageID("m-1"))
	if err == nil {
		t.Fatal("the publish to a failing Event Server succeeded")
	}
	root.End()

	children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
	if len(children) != 1 {
		t.Fatalf("spans beneath the publishing span = %d, want the publish span", len(children))
	}
	publish := children[0]
	assertConventionSpan(t, publish, otlp.PublishSpan(otlp.PublishOperation{
		System: "putnami_eventserver", Topic: "orders.created", MessageID: "m-1", ErrorType: otlp.ErrorTypeOther,
	}))
	if beneath := childrenOf(flushSpans(t, plugin, exporter), publish.SpanContext); len(beneath) != 0 {
		t.Errorf("the publish span has %d spans beneath it, want none: it stands for its requests", len(beneath))
	}
	want := "00-" + publish.SpanContext.TraceID().String() + "-" + publish.SpanContext.SpanID().String() + "-01"
	mu.Lock()
	defer mu.Unlock()
	if len(traceparents) == 0 {
		t.Fatal("the Event Server received no request")
	}
	for _, got := range traceparents {
		if got != want {
			t.Errorf("traceparent = %q, want the publish span %q", got, want)
		}
	}
}
