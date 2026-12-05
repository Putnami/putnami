package storage

import (
	"context"
	"io"
)

// The exported operations of the backends this package provides: each runs
// its implementation inside the span the installed OperationTelemetry starts.

// Put stores an object on the filesystem. It streams data into a temporary
// file in the object's directory and renames it over the object path only
// after the whole body is written, so a failing reader leaves any existing
// object and its metadata intact. Metadata is then replaced the same way; a
// Put without metadata removes the replaced object's metadata file.
//
// Put rejects a key with a path segment ending in fileMetaSuffix or
// fileTempSuffix, compared without regard to case: the backend reserves those
// names for metadata and temporary files, and a directory with such a name
// would block the metadata or temporary file of another key.
func (b *FileBackend) Put(ctx context.Context, bucket, key string, data io.Reader, meta *ObjectMetadata) (*PutResult, error) {
	return traceOperation(ctx, systemFile, operationPut, bucket, key, func(ctx context.Context) (*PutResult, error) {
		return b.putObject(ctx, bucket, key, data, meta)
	}, putSize)
}

// Get retrieves an object from the filesystem.
func (b *FileBackend) Get(ctx context.Context, bucket, key string) (*GetResult, error) {
	return traceOperation(ctx, systemFile, operationGet, bucket, key, func(ctx context.Context) (*GetResult, error) {
		return b.getObject(ctx, bucket, key)
	}, getSize)
}

// Stat returns the metadata of an object on the filesystem. A directory, a
// path below an object, and a key Put would reject for a reserved suffix hold
// no object.
func (b *FileBackend) Stat(ctx context.Context, bucket, key string) (*ObjectInfo, error) {
	return traceOperation(ctx, systemFile, operationStat, bucket, key, func(ctx context.Context) (*ObjectInfo, error) {
		return b.statObject(ctx, bucket, key)
	}, statSize)
}

// Delete removes an object from the filesystem.
func (b *FileBackend) Delete(ctx context.Context, bucket, key string) error {
	return traceError(ctx, systemFile, operationDelete, bucket, key, func(ctx context.Context) error {
		return b.deleteObject(ctx, bucket, key)
	})
}

// List returns objects in a bucket matching the given options.
func (b *FileBackend) List(ctx context.Context, bucket string, opts *ListOptions) (*ListResult, error) {
	return traceOperation(ctx, systemFile, operationList, bucket, "", func(ctx context.Context) (*ListResult, error) {
		return b.listObjects(ctx, bucket, opts)
	}, noSize[*ListResult])
}

// Exists checks whether an object exists on the filesystem.
func (b *FileBackend) Exists(ctx context.Context, bucket, key string) (bool, error) {
	return traceOperation(ctx, systemFile, operationExists, bucket, key, func(ctx context.Context) (bool, error) {
		return b.existsObject(ctx, bucket, key)
	}, noSize[bool])
}

// Copy duplicates an object within the same bucket.
func (b *FileBackend) Copy(ctx context.Context, bucket, source, destination string) error {
	return traceError(ctx, systemFile, operationCopy, bucket, destination, func(ctx context.Context) error {
		return b.copyObject(ctx, bucket, source, destination)
	})
}

// Put stores an object in memory.
func (b *MemoryBackend) Put(ctx context.Context, bucket, key string, data io.Reader, meta *ObjectMetadata) (*PutResult, error) {
	return traceOperation(ctx, systemMemory, operationPut, bucket, key, func(ctx context.Context) (*PutResult, error) {
		return b.putObject(ctx, bucket, key, data, meta)
	}, putSize)
}

// Get retrieves an object from memory.
func (b *MemoryBackend) Get(ctx context.Context, bucket, key string) (*GetResult, error) {
	return traceOperation(ctx, systemMemory, operationGet, bucket, key, func(ctx context.Context) (*GetResult, error) {
		return b.getObject(ctx, bucket, key)
	}, getSize)
}

// Delete removes an object from memory.
func (b *MemoryBackend) Delete(ctx context.Context, bucket, key string) error {
	return traceError(ctx, systemMemory, operationDelete, bucket, key, func(ctx context.Context) error {
		return b.deleteObject(ctx, bucket, key)
	})
}

// List returns objects in a bucket matching the given options.
func (b *MemoryBackend) List(ctx context.Context, bucket string, opts *ListOptions) (*ListResult, error) {
	return traceOperation(ctx, systemMemory, operationList, bucket, "", func(ctx context.Context) (*ListResult, error) {
		return b.listObjects(ctx, bucket, opts)
	}, noSize[*ListResult])
}

// Exists checks whether an object exists in memory.
func (b *MemoryBackend) Exists(ctx context.Context, bucket, key string) (bool, error) {
	return traceOperation(ctx, systemMemory, operationExists, bucket, key, func(ctx context.Context) (bool, error) {
		return b.existsObject(ctx, bucket, key)
	}, noSize[bool])
}

// Stat returns the metadata of an object in memory.
func (b *MemoryBackend) Stat(ctx context.Context, bucket, key string) (*ObjectInfo, error) {
	return traceOperation(ctx, systemMemory, operationStat, bucket, key, func(ctx context.Context) (*ObjectInfo, error) {
		return b.statObject(ctx, bucket, key)
	}, statSize)
}

// Copy duplicates an object within the same bucket in memory.
func (b *MemoryBackend) Copy(ctx context.Context, bucket, source, destination string) error {
	return traceError(ctx, systemMemory, operationCopy, bucket, destination, func(ctx context.Context) error {
		return b.copyObject(ctx, bucket, source, destination)
	})
}

// Put stores an object in GCS using a streaming multipart upload, so the body is
// never buffered fully in memory. The request timeout bounds the token fetch
// and the storage side of the upload: GCS must take each part of the body data
// hands over, and answer once the body ends, within it. The time data takes to
// deliver the body is bounded only by ctx.
func (b *GCSBackend) Put(ctx context.Context, bucket, key string, data io.Reader, meta *ObjectMetadata) (*PutResult, error) {
	return traceOperation(ctx, systemGCS, operationPut, bucket, key, func(ctx context.Context) (*PutResult, error) {
		return b.putObject(ctx, bucket, key, data, meta)
	}, putSize)
}

// Get retrieves an object from GCS. Returns (nil, nil) if not found. The
// returned Body is a live stream, so its read is bounded only by ctx — not by a
// fixed client timeout — to avoid aborting large/slow downloads mid-stream.
func (b *GCSBackend) Get(ctx context.Context, bucket, key string) (*GetResult, error) {
	return traceOperation(ctx, systemGCS, operationGet, bucket, key, func(ctx context.Context) (*GetResult, error) {
		return b.getObject(ctx, bucket, key)
	}, getSize)
}

// Delete removes an object from GCS. Deleting a non-existent object is a no-op.
func (b *GCSBackend) Delete(ctx context.Context, bucket, key string) error {
	return traceError(ctx, systemGCS, operationDelete, bucket, key, func(ctx context.Context) error {
		return b.deleteObject(ctx, bucket, key)
	})
}

// Exists checks whether an object exists in GCS.
func (b *GCSBackend) Exists(ctx context.Context, bucket, key string) (bool, error) {
	return traceOperation(ctx, systemGCS, operationExists, bucket, key, func(ctx context.Context) (bool, error) {
		return b.existsObject(ctx, bucket, key)
	}, noSize[bool])
}

// Stat returns the metadata of an object in GCS with one object metadata read
// (objects.get without media). It never lists the bucket.
func (b *GCSBackend) Stat(ctx context.Context, bucket, key string) (*ObjectInfo, error) {
	return traceOperation(ctx, systemGCS, operationStat, bucket, key, func(ctx context.Context) (*ObjectInfo, error) {
		return b.statObject(ctx, bucket, key)
	}, statSize)
}

// List returns objects in a GCS bucket matching the given options. Pagination
// uses the object name as the continuation token, matching the other backends;
// listing stops as soon as MaxKeys objects are collected.
func (b *GCSBackend) List(ctx context.Context, bucket string, opts *ListOptions) (*ListResult, error) {
	return traceOperation(ctx, systemGCS, operationList, bucket, "", func(ctx context.Context) (*ListResult, error) {
		return b.listObjects(ctx, bucket, opts)
	}, noSize[*ListResult])
}

// Copy duplicates an object within a GCS bucket using the server-side rewrite
// API, looping until a large rewrite completes.
func (b *GCSBackend) Copy(ctx context.Context, bucket, source, destination string) error {
	return traceError(ctx, systemGCS, operationCopy, bucket, destination, func(ctx context.Context) error {
		return b.copyObject(ctx, bucket, source, destination)
	})
}

// Put stores an object in S3. Sized readers are streamed directly to the wire
// with a Content-Length and UNSIGNED-PAYLOAD, which is the SigV4 single-payload
// mode. Unsized unsigned uploads may use HTTP chunked transfer. Unsized signed
// uploads are first spooled to a temporary file so the actual S3 request still
// has a Content-Length; generic HTTP chunked transfer is not valid with
// UNSIGNED-PAYLOAD and real S3 requires the separate aws-chunked SigV4 protocol
// for chunked signed bodies.
func (b *S3Backend) Put(ctx context.Context, bucket, key string, data io.Reader, meta *ObjectMetadata) (*PutResult, error) {
	return traceOperation(ctx, systemS3, operationPut, bucket, key, func(ctx context.Context) (*PutResult, error) {
		return b.putObject(ctx, bucket, key, data, meta)
	}, putSize)
}

// Get retrieves an object from S3. The returned Body is a live stream, so its
// read is bounded only by ctx — not by a fixed client timeout — to avoid
// aborting large/slow downloads mid-stream.
func (b *S3Backend) Get(ctx context.Context, bucket, key string) (*GetResult, error) {
	return traceOperation(ctx, systemS3, operationGet, bucket, key, func(ctx context.Context) (*GetResult, error) {
		return b.getObject(ctx, bucket, key)
	}, getSize)
}

// Delete removes an object from S3.
func (b *S3Backend) Delete(ctx context.Context, bucket, key string) error {
	return traceError(ctx, systemS3, operationDelete, bucket, key, func(ctx context.Context) error {
		return b.deleteObject(ctx, bucket, key)
	})
}

// List returns objects in S3 matching the given options using the ListObjectsV2 API.
func (b *S3Backend) List(ctx context.Context, bucket string, opts *ListOptions) (*ListResult, error) {
	return traceOperation(ctx, systemS3, operationList, bucket, "", func(ctx context.Context) (*ListResult, error) {
		return b.listObjects(ctx, bucket, opts)
	}, noSize[*ListResult])
}

// Exists checks whether an object exists in S3 using a HEAD request.
func (b *S3Backend) Exists(ctx context.Context, bucket, key string) (bool, error) {
	return traceOperation(ctx, systemS3, operationExists, bucket, key, func(ctx context.Context) (bool, error) {
		return b.existsObject(ctx, bucket, key)
	}, noSize[bool])
}

// Stat returns the metadata of an object in S3 with one HEAD request
// (HeadObject). A status other than 200 and 404, such as the 301 of a
// wrong-region endpoint, is an error rather than an absent object.
func (b *S3Backend) Stat(ctx context.Context, bucket, key string) (*ObjectInfo, error) {
	return traceOperation(ctx, systemS3, operationStat, bucket, key, func(ctx context.Context) (*ObjectInfo, error) {
		return b.statObject(ctx, bucket, key)
	}, statSize)
}

// Copy duplicates an object within S3. Uses get+put for simplicity.
func (b *S3Backend) Copy(ctx context.Context, bucket, source, destination string) error {
	return traceError(ctx, systemS3, operationCopy, bucket, destination, func(ctx context.Context) error {
		return b.copyObject(ctx, bucket, source, destination)
	})
}
