package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.putnami.dev/errors"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
	"go.putnami.dev/storage"
)

type storageFixture struct {
	Cases []struct {
		Name      string          `json:"name"`
		Operation json.RawMessage `json:"operation"`
		Span      json.RawMessage `json:"span"`
	} `json:"cases"`
}

// storageFailureOf returns an error a storage backend returns for an
// error.type.
func storageFailureOf(errorType string) error {
	switch errorType {
	case "":
		return nil
	case "not_found":
		return errors.New(storage.CodeStorageNotFound, "object not found")
	case "permission_denied":
		return errors.New(storage.CodeStorageRead, "get failed", errors.Int("status", http.StatusForbidden))
	case "already_exists":
		return fs.ErrExist
	}
	return failureOf(errorType)
}

func TestStorageSpans_TheGoRuntimeFollowsTheStorageFixture(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "storage-spans", "each-storage-operation-is-a-conventional-client-span")
	var fixture storageFixture
	readConventionFixture(t, "storage-spans.json", &fixture)
	exporter, plugin := configureSpanTelemetry(t)

	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var op otlp.StorageOperation
			if err := json.Unmarshal(c.Operation, &op); err != nil {
				t.Fatal(err)
			}
			ctx, root := sampledRoot(t, plugin)
			_, end := storageTelemetry{}.StartOperation(ctx, storage.OperationInfo{
				System: op.System, Bucket: op.Bucket, Operation: op.Operation, Key: op.Key,
			})
			end(storage.OperationResult{Size: op.Size, Err: storageFailureOf(op.ErrorType)})
			root.End()

			children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
			if len(children) != 1 {
				t.Fatalf("storage spans = %d, want 1", len(children))
			}
			assertConventionSpan(t, children[0], fixtureShape(t, c.Span))
		})
	}
}

func TestStorageSpans_EachBackendOperationIsASpan(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "storage-spans", "each-storage-operation-is-a-conventional-client-span")
	exporter, plugin := configureSpanTelemetry(t)
	backend := storage.NewMemoryBackend()

	ctx, root := sampledRoot(t, plugin)
	if _, err := backend.Put(ctx, "uploads", "avatars/42.png", strings.NewReader("hello"), nil); err != nil {
		t.Fatal(err)
	}
	got, err := backend.Get(ctx, "uploads", "avatars/42.png")
	if err != nil {
		t.Fatal(err)
	}
	_ = got.Body.Close()
	if _, err := backend.Stat(ctx, "uploads", "avatars/42.png"); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Exists(ctx, "uploads", "avatars/42.png"); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.List(ctx, "uploads", nil); err != nil {
		t.Fatal(err)
	}
	if err := backend.Copy(ctx, "uploads", "avatars/42.png", "avatars/43.png"); err != nil {
		t.Fatal(err)
	}
	if err := backend.Delete(ctx, "uploads", "avatars/42.png"); err != nil {
		t.Fatal(err)
	}
	root.End()

	size := int64(5)
	want := []otlp.StorageOperation{
		{System: "memory", Bucket: "uploads", Operation: "put", Key: "avatars/42.png", Size: &size},
		{System: "memory", Bucket: "uploads", Operation: "get", Key: "avatars/42.png", Size: &size},
		{System: "memory", Bucket: "uploads", Operation: "stat", Key: "avatars/42.png", Size: &size},
		{System: "memory", Bucket: "uploads", Operation: "exists", Key: "avatars/42.png"},
		{System: "memory", Bucket: "uploads", Operation: "list"},
		{System: "memory", Bucket: "uploads", Operation: "copy", Key: "avatars/43.png"},
		{System: "memory", Bucket: "uploads", Operation: "delete", Key: "avatars/42.png"},
	}
	children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
	if len(children) != len(want) {
		t.Fatalf("storage spans = %d, want %d", len(children), len(want))
	}
	for i, span := range children {
		assertConventionSpan(t, span, otlp.StorageSpan(want[i]))
	}

	// Outside a sampled span, an operation records nothing.
	exporter.Reset()
	if _, err := backend.Exists(context.Background(), "uploads", "avatars/43.png"); err != nil {
		t.Fatal(err)
	}
	if spans := flushSpans(t, plugin, exporter); len(spans) != 0 {
		t.Errorf("spans outside a sampled span = %d, want none", len(spans))
	}
}

func TestStorageSpans_AFailedOperationRecordsItsErrorType(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "storage-spans", "a-failed-storage-operation-records-its-error-type")
	exporter, plugin := configureSpanTelemetry(t)
	backend := storage.NewMemoryBackend()

	ctx, root := sampledRoot(t, plugin)
	if _, err := backend.Stat(ctx, "uploads", "missing.png"); err == nil {
		t.Fatal("a missing object was read")
	}
	root.End()
	children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
	if len(children) != 1 {
		t.Fatalf("storage spans = %d, want 1", len(children))
	}
	assertConventionSpan(t, children[0], otlp.StorageSpan(otlp.StorageOperation{
		System: "memory", Bucket: "uploads", Operation: "stat", Key: "missing.png", ErrorType: "not_found",
	}))

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, c := range []struct {
		ctx  context.Context
		err  error
		want string
	}{
		{context.Background(), errors.New(storage.CodeStorageRead, "get failed", errors.Int("status", http.StatusNotFound)), "not_found"},
		{context.Background(), errors.New(storage.CodeStorageWrite, "put failed", errors.Int("status", http.StatusUnauthorized)), "permission_denied"},
		{context.Background(), errors.New(storage.CodeStorageWrite, "put failed", errors.Int64("status", http.StatusPreconditionFailed)), "already_exists"},
		{context.Background(), fs.ErrNotExist, "not_found"},
		{context.Background(), fs.ErrPermission, "permission_denied"},
		{canceled, errors.Wrapf(context.Canceled, storage.CodeStorageRead, "get failed"), "canceled"},
		{context.Background(), failureOf("timeout"), "timeout"},
		{context.Background(), failureOf("connection"), "connection"},
		{context.Background(), io.ErrClosedPipe, otlp.ErrorTypeOther},
	} {
		if got := storageErrorType(c.ctx, c.err); got != c.want {
			t.Errorf("storageErrorType(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

func TestStorageSpans_TheBackendRequestsRecordNoKeyTheSpanLeavesOut(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "storage-spans", "each-storage-operation-is-a-conventional-client-span")
	exporter, plugin := configureSpanTelemetry(t)
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	backend := storage.NewS3Backend(storage.S3Config{Endpoint: server.URL, AccessKey: "access", SecretKey: "secret"})

	ctx, root := sampledRoot(t, plugin)
	const key = "users/42/password-reset-token.json"
	if err := backend.Delete(ctx, "bkt", key); err != nil {
		t.Fatal(err)
	}
	root.End()

	if len(paths) != 1 || !strings.Contains(paths[0], "password-reset-token") {
		t.Fatalf("requests = %v, want the one delete of the key", paths)
	}
	spans := flushSpans(t, plugin, exporter)
	children := childrenOf(spans, root.SpanContext())
	if len(children) != 1 {
		t.Fatalf("spans beneath the request = %d, want the storage span", len(children))
	}
	assertConventionSpan(t, children[0], otlp.StorageSpan(otlp.StorageOperation{
		System: "s3", Bucket: "bkt", Operation: "delete", Key: key,
	}))
	for _, span := range spans {
		for _, attribute := range span.Attributes {
			if strings.Contains(attribute.Value.Emit(), "password-reset-token") {
				t.Errorf("span %q records the key in %s", span.Name, attribute.Key)
			}
		}
	}
}
