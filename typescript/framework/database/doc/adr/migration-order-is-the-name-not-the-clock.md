# Migration order is the name, not the clock

## Decision

Migrations of one datasource apply in the byte-wise order of their basename,
the name after its `<namespace>/`, then of their whole name
(`a < b ? -1 : a > b ? 1 : 0`), the order the Go runner uses, because both
runners share one state store keyed `${datasource}:${name}`. A migration
bundle keeps its own canonical order for its digest; a runner that applies it
sorts its migrations by this rule. Rollback, rollback-to and reset reverse that order and
never read `executed_at`. A name is a migration's identity: renaming an applied
migration makes a new one.

An applied migration is immutable. Every forward run re-hashes the body of each
applied migration and fails with both hashes on a mismatch; a rollback verifies
its stored down SQL against its stored hash and claims the state row before the
down body runs. A body and its success row commit in one transaction. Every
migration operation holds a PostgreSQL advisory lock on
`hashtext('putnami.migration:<datasource>')`, the literal and hash the Go runner
uses, so one writer runs per datasource across languages.

## Why

The state rows live in every application's database and outlive the code that
wrote them. Another hash or lock key would make an existing database replay or
double-apply a migration, or let a TypeScript and a Go runner migrate one
datasource at once; the order must be the same in both runners, on every locale.
`executed_at` cannot give the backward order: a batch ties within one
millisecond, and clock skew records a sequence that never happened.
`localeCompare` depends on ICU and the locale, where the Go runner compares
bytes.

The order reads the basename first because a modular monolith gives each module
a namespace of its own. Ordered by the whole name, `articles/…` applied before
`users/…` whatever the timestamps, and a foreign key to `users` failed unless
the namespaces were renamed to sort in dependency order. The timestamp that
starts a basename is written when the migration is, after the tables it
references, so it orders migrations across modules with no naming convention.
A forward run skips applied migrations by name, so the change of order applies
only to pending migrations; it does not replay or skip any. A migration set
that followed the earlier rule, a referencing namespace sorting later with
basenames that do not, such as `02-articles/0001_create_articles` beside
`01-users/0001_create_users`, now fails on a fresh database, and a rollback of
a database that applied it, in TypeScript or within one second of
`executed_at` in Go, follows the new order: its unapplied migrations take
basenames in dependency order, or its tables share one namespace.

## What would reopen it

A migration set whose references the timestamps of its basenames cannot order,
or a versioned state store, with a migration path for existing databases, that
the TypeScript and Go runners adopt together.
