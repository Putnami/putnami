# ADR 0001 — Route reachability is a fail-closed inventory of its own, not OpenAPI

## Decision

The framework emits `putnami.http-routes.v1`, a canonical inventory of every
route a workload serves, with a required `publicEdge` flag on each. Its match
language is smaller than any router: exact paths, segment templates with at
most one `{name...}` catch-all, and non-root prefixes. A producer reports a
pattern it cannot represent exactly, and the root prefix `/` is forbidden.
Overlapping routes with intersecting methods and different visibility are an
error, and a consumer never applies part of an invalid inventory. OpenAPI is
not an input.

Every validating decoder is strict, so a consumer that predates an optional
member refuses an inventory that carries it, and consumers upgrade before
producers write a new member. The committed form, `schema/http-routes.json`,
omits `digest`, and a reader derives it from the routes; the build artifact
under `.gen/` carries it. Changing matching, canonicalization, digest
semantics, a required field or a closed enum needs a new major identifier.

## Why

A deny-by-default edge must know exactly which paths and methods are public:
too narrow breaks the application, too wide publishes a private route. OpenAPI
covers typed endpoints only and states no reachability, and shipping router
patterns would export two languages' matching semantics to the edge. A route
not marked public breaks reachability rather than leaking, which is the
intended direction of failure.

## What would reopen it

An edge that needs a matching construct the grammar cannot express exactly.
