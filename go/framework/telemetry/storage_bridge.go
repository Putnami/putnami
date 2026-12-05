package telemetry

import (
	"context"
	stderrors "errors"
	"io/fs"
	"net/http"

	"go.opentelemetry.io/otel/trace"

	"go.putnami.dev/errors"
	otlp "go.putnami.dev/protocol/telemetry"
	"go.putnami.dev/storage"
)

// storageTelemetry records each object operation of a storage backend as a
// span by the telemetry protocol's storage convention, beneath the sampled
// span that runs it.
type storageTelemetry struct{}

var _ storage.OperationTelemetry = storageTelemetry{}

func (storageTelemetry) StartOperation(ctx context.Context, info storage.OperationInfo) (context.Context, func(storage.OperationResult)) {
	parent, ok := sampledParent(ctx)
	if !ok {
		return ctx, func(storage.OperationResult) {}
	}
	op := otlp.StorageOperation{System: info.System, Bucket: info.Bucket, Operation: info.Operation, Key: info.Key}
	shape := otlp.StorageSpan(op)
	ctx, span := parent.TracerProvider().Tracer(outboundInstrumentation).Start(ctx, shape.Name,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(shapeAttributes(shape)...),
	)
	// The storage span stands for the requests a backend sends for it: an
	// HTTP span beneath it would record in url.full the object key the
	// storage convention leaves out.
	ctx = withRequestSpan(ctx, span)
	return ctx, func(result storage.OperationResult) {
		op.Size = result.Size
		if result.Err != nil {
			op.ErrorType = storageErrorType(ctx, result.Err)
		}
		endShapedSpan(span, otlp.StorageSpan(op))
	}
}

// storageErrorType returns the error.type of a failed storage operation: one
// of otlp.StorageErrorTypes.
func storageErrorType(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, storage.CodeStorageNotFound), stderrors.Is(err, fs.ErrNotExist):
		return "not_found"
	case stderrors.Is(err, fs.ErrPermission):
		return "permission_denied"
	case stderrors.Is(err, fs.ErrExist):
		return "already_exists"
	}
	switch storageErrorStatus(err) {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "permission_denied"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict, http.StatusPreconditionFailed:
		return "already_exists"
	}
	return transportErrorType(ctx, err)
}

// storageErrorStatus returns the HTTP status a storage error records in its
// status attribute, or 0.
func storageErrorStatus(err error) int {
	var structured *errors.Error
	if !stderrors.As(err, &structured) {
		return 0
	}
	for _, attr := range structured.Attrs() {
		if attr.Key != "status" {
			continue
		}
		switch status := attr.Value.(type) {
		case int:
			return status
		case int64:
			return int(status)
		}
	}
	return 0
}
