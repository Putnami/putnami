package storage

import (
	"context"
	"sync/atomic"
)

// The putnami.storage.system of each backend this package provides, as the
// telemetry protocol's storage span convention names it.
const (
	systemFile   = "file"
	systemMemory = "memory"
	systemGCS    = "gcs"
	systemS3     = "s3"
)

// The putnami.storage.operation of each backend operation.
const (
	operationPut    = "put"
	operationGet    = "get"
	operationStat   = "stat"
	operationExists = "exists"
	operationList   = "list"
	operationDelete = "delete"
	operationCopy   = "copy"
)

// OperationInfo describes one object operation of a backend this package
// provides.
type OperationInfo struct {
	// System is the backend: file, memory, gcs or s3.
	System string
	// Bucket is the physical bucket the backend addresses.
	Bucket string
	// Operation is put, get, stat, exists, list, delete or copy.
	Operation string
	// Key is the object key; a copy gives its destination, a list none.
	Key string
}

// OperationResult is the outcome of one object operation.
type OperationResult struct {
	// Size is the object's size in bytes, sent by a put or read by a get or a
	// stat; nil otherwise.
	Size *int64
	// Err is the operation's error, nil on success.
	Err error
}

// OperationTelemetry observes the object operations of the backends this
// package provides. The telemetry plugin installs one that records each
// operation as a span by the telemetry protocol's storage convention.
type OperationTelemetry interface {
	// StartOperation starts observing op and returns the context the
	// operation runs in and the function that ends it with its result.
	StartOperation(ctx context.Context, op OperationInfo) (context.Context, func(OperationResult))
}

type operationTelemetryHolder struct {
	telemetry OperationTelemetry
}

var installedOperationTelemetry atomic.Pointer[operationTelemetryHolder]

// InstallOperationTelemetry installs telemetry for every backend of the
// process and returns the function that removes it. The removal restores the
// previous installation, unless another one replaced it since.
func InstallOperationTelemetry(telemetry OperationTelemetry) func() {
	previous := installedOperationTelemetry.Load()
	installed := &operationTelemetryHolder{telemetry: telemetry}
	installedOperationTelemetry.Store(installed)
	return func() {
		installedOperationTelemetry.CompareAndSwap(installed, previous)
	}
}

// traceOperation runs one operation inside the installed telemetry, or alone
// without one.
func traceOperation[T any](ctx context.Context, system, operation, bucket, key string, run func(context.Context) (T, error), size func(T) *int64) (T, error) {
	holder := installedOperationTelemetry.Load()
	if holder == nil || holder.telemetry == nil || ctx == nil {
		return run(ctx)
	}
	ctx, end := holder.telemetry.StartOperation(ctx, OperationInfo{System: system, Bucket: bucket, Operation: operation, Key: key})
	result, err := run(ctx)
	outcome := OperationResult{Err: err}
	if err == nil {
		outcome.Size = size(result)
	}
	end(outcome)
	return result, err
}

// traceError runs an operation that returns only an error.
func traceError(ctx context.Context, system, operation, bucket, key string, run func(context.Context) error) error {
	_, err := traceOperation(ctx, system, operation, bucket, key, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, run(ctx)
	}, noSize[struct{}])
	return err
}

func noSize[T any](T) *int64 { return nil }

func knownSize(size int64) *int64 {
	if size < 0 {
		return nil
	}
	return &size
}

func putSize(result *PutResult) *int64 {
	if result == nil {
		return nil
	}
	return knownSize(result.Size)
}

func getSize(result *GetResult) *int64 {
	if result == nil {
		return nil
	}
	return knownSize(result.Size)
}

func statSize(info *ObjectInfo) *int64 {
	if info == nil {
		return nil
	}
	return knownSize(info.Size)
}
