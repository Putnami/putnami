# ADR 0002 — Blobs cross the cache-provider boundary through an exchange directory

## Decision

Provider RPC control messages carry metadata only. Bytes move through a
content-addressed blob-exchange directory named in
`InitializeParams.BlobExchangeDir`, one file per blob at
`BlobExchangePath(exchangeDir, digest)` (`<exchangeDir>/<hex[:2]>/<hex>`):
`restore` downloads a hit's blobs there and returns the manifest, and `upload`
reads the blobs core exported there.

The exchange directory is the provider's only filesystem contact point. It is
not core's store, and core stays the sole writer of its store. The provider
creates its object-cache socket directly under the exchange directory, and
clients derive the directory as the socket's parent.

## Why

Bytes inline in JSONL would make every control line grow with the artifact
and double peak memory. Letting a provider write core's store would make its
atomicity, locking and garbage collection a contract between independently
released repositories, and a provider bug could corrupt the local cache. With
the boundary, a provider crash can lose an upload or a restore but never
corrupt the store, which is what lets every operation be best-effort.

## What would reopen it

A provider that cannot write to the local filesystem, such as a purely
networked one.
