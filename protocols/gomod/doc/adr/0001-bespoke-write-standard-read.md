# ADR 0001 — Go modules publish through a bespoke authenticated write and resolve through the standard proxy read

## Decision

A Go module publish is two authenticated, content-addressed steps:
`POST /{module}/-/blobs/upload` (`application/zip`), whose answer is the digest
of the stored bytes, then `PUT /{module}/@v/{version}` (`application/json`),
which echoes that digest. The bearer comes from the `registry` credential seam.
Making a version public is a separate operation,
`POST /{module}/@v/{version}/release`: authenticated, idempotent, one-way, and
never called by the framework publisher, because no plan, channel or other
repository input authorizes visibility. The read path is the unmodified Go
module proxy protocol and is not modelled here.

The server owns the field names (`go_mod`, `zip_digest`, `dist_tag`, and the
release fields `module`, `version`, `visibility`), and this module pins them.
Both sides decode strictly, so a new capability takes a new endpoint.

## Why

Publishing by pushing a tag cannot keep a private module from resolving through
an unauthenticated fetch, and a release channel is a property of a publish, not
of a version string. Everything else about consuming Go modules already works
with standard tools. The server lives in another repository, so the wire cannot
change under it.

## What would reopen it

A standard Go mechanism for authenticated publication and release channels.
