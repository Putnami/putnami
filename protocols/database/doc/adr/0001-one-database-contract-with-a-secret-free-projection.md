# ADR 0001 — One database contract, projected into infra without secrets

## Decision

`protocols/database` owns the cross-language database contract, keyed by
logical datasource name: `RequirementManifest` (secret-free needs), `Binding`
(a manifest plus a resolved `Connection`) and `TestBinding` (a binding plus
test policy). A `Connection` declares exactly one transport: `dsn`, `host` or
`instance`. A `RequirementManifest` has no `connection` field, so strict
parsing refuses one, and its projection, `RequirementManifest.Project()`
(`{Name, Engine, Schemas}`), is all `protocols/infra` receives. The engine
enum is closed (`postgres`).

## Why

Infra requirements are committed to git, so any path that lets a resolved
connection reach them commits a DSN, a password or an SSL flag. Secrets cannot
cross when no type on the infra side can carry them; an optional secret field
is a secret field.

## What would reopen it

A deployer that needs more than name, engine and schemas, which extends the
projection here and never infra.
