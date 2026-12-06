# ADR 0001 — The site content manifest travels inside the bundle, under one digest

## Decision

A site content bundle is one publishable `tar.gz` whose `bundle.json`, a
regular file at the archive root, declares the URL mounts, the exact file list
and a digest per file; one digest addresses manifest and payload together. The
consumer verifies before it merges anything: it gates on the `formatVersion`
major, verifies every listed digest and that every payload file is listed,
rejects traversal, symlinks and files outside a declared mount, then validates
mount ownership. Any failure merges nothing. Registry metadata, such as the
`{repo, commit}` source block, is provenance that verification never trusts.
Any further metadata document goes inside the archive.

## Why

The bundle crosses repositories and is pinned by digest, so a bad publish
cannot change what an earlier build served. Every path rule the consumer
enforces is checked against the manifest, which puts the manifest inside the
trust boundary; a manifest stored or served apart from the payload would put
the registry inside it.

## What would reopen it

A consumer that needs authenticity beyond the pinned digest, such as a
signature, which adds key distribution.
