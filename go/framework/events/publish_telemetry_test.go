package events

import (
	"context"
	"testing"
)

type recordingPublishTelemetry struct {
	infos  []PublishInfo
	errors []error
}

func (r *recordingPublishTelemetry) PublishAttributes(_ context.Context, attributes map[string]string) map[string]string {
	return attributes
}

func (r *recordingPublishTelemetry) StartDelivery(ctx context.Context, _ Envelope) (context.Context, func(error)) {
	return ctx, func(error) {}
}

func (r *recordingPublishTelemetry) StartPublish(ctx context.Context, info PublishInfo) (context.Context, func(error)) {
	r.infos = append(r.infos, info)
	return ctx, func(err error) { r.errors = append(r.errors, err) }
}

// TestPublishTelemetry_EachPublishIsObservedWithItsTransportKind proves a
// Publisher hands each publish to an installed PublishTelemetry, with the kind
// of the transport a router selects.
func TestPublishTelemetry_EachPublishIsObservedWithItsTransportKind(t *testing.T) {
	recorder := &recordingPublishTelemetry{}
	t.Cleanup(InstallDeliveryTelemetry(recorder))
	broker := NewMemoryBroker()
	server := &EventServerTransport{}
	router := NewRoutingTransport(RoutingTransportConfig{
		Transports:       map[TransportTarget]Transport{"managed": server, "local": broker},
		Routes:           []TransportRoute{{Topic: "orders.*", Target: "managed"}},
		DefaultTransport: "local",
	})
	topic := NewTopic[string]("audit.logged")
	if err := Publish(context.Background(), router, topic, "hello", WithMessageID("m-1")); err != nil {
		t.Fatal(err)
	}
	if len(recorder.infos) != 1 || recorder.infos[0] != (PublishInfo{Topic: "audit.logged", MessageID: "m-1"}) {
		t.Fatalf("observed = %+v, want the memory publish with no known kind", recorder.infos)
	}
	if recorder.errors[0] != nil {
		t.Errorf("error = %v, want nil", recorder.errors[0])
	}
	for _, c := range []struct {
		transport Transport
		topic     string
		want      string
	}{
		{router, "orders.created", TransportKindEventServer},
		{server, "orders.created", TransportKindEventServer},
		{&DirectPubSubTransport{}, "orders.created", TransportKindPubSub},
		{&GooglePubSubTransport{}, "orders.created", TransportKindPubSub},
		{broker, "orders.created", ""},
	} {
		if got := transportKindOf(c.transport, Envelope{Topic: c.topic}); got != c.want {
			t.Errorf("transportKindOf(%T, %s) = %q, want %q", c.transport, c.topic, got, c.want)
		}
	}
}

// TestPublishTelemetry_ADeliveryTelemetryAloneObservesNoPublish proves a
// telemetry that does not implement PublishTelemetry leaves a publish alone.
func TestPublishTelemetry_ADeliveryTelemetryAloneObservesNoPublish(t *testing.T) {
	t.Cleanup(InstallDeliveryTelemetry(nil))
	ctx := context.Background()
	got, end := startPublishSpan(ctx, NewMemoryBroker(), Envelope{Topic: "orders.created"})
	end(nil)
	if got != ctx {
		t.Error("the publish context changed without a PublishTelemetry")
	}
}
