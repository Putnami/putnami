# ADR 0001 — Registry extensions are optional, probe-gated fast paths

## Decision

Putnami registry extensions are additive fast paths, never requirements. A
client calls `GET /v2/_putnami/capabilities` and uses an extension only when its
exact capability string, such as `tag-digest/v1`, is advertised. A probe error,
an authentication failure or a non-2xx extension answer falls back to the
standard OCI distribution API, and the publish succeeds. A breaking change
ships as a new capability string. The reserved namespace is `_putnami`,
authentication reuses the distribution token flow, and no extension offers
behavior a standard registry cannot emulate.

## Why

Putnami must keep publishing to registries it does not control (gcr, ghcr,
Docker Hub, Harbor) without lock-in, while a Putnami-managed registry can
assign every tag of a release in one call. A repository name component cannot
start with `_`, so the namespace cannot collide with a repository.

## What would reopen it

A publish that only a Putnami registry can perform, which would turn an
optimization into a dependency.
