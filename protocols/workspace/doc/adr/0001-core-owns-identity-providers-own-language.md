# ADR 0001 — Core owns project identity, and providers own language knowledge

## Decision

A provider answers a `ProbeRequest` with a `ProbeResult` that describes the
directories it recognizes; core alone assigns canonical project paths and ids.
Projects, dependencies, source files and watched files are repo-relative,
slash-separated paths, and a dependency edge is a project path core resolves,
never a module identifier a provider resolved. An explicit `putnami.json` value
overrides a probe value; two providers that report different non-empty scalars
for one project is an error unless the explicit file decides; lists are
unioned; a provider's own facts go under `metadata[<extension>]`.

`NormalizeProbeResult` and `ProbeResultDigest` make the result's digest
canonical. The protocol carries no timestamps and no file sizes, content
digests decide validity, and advisory diagnostics stay out of the digest. Core
runs `<executable> __putnami workspace-probe`, a reserved verb no task can
shadow: one bounded document in, one bounded document out, trailing data
refused, and `ServeProbe` writes nothing when its own answer fails validation.

## Why

Recognizing a project takes language knowledge that follows each ecosystem's
schedule, which core must not acquire, while project identity keys the graph,
impacted selection, cache keys and every selector: two providers minting
identity would give one workspace two answers. The result is a cache-key
input, so anything that varies between two runs over one tree would make every
run cold. Providers outside this repository implement the exchange, so a new
kind of fact goes under `metadata` or is asked for by the request.

## What would reopen it

An ecosystem whose projects cannot be named by paths core resolves, or a probe
cost that a one-shot exchange per run cannot bear.
