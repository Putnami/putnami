# ADR 0002 — Migration order is the name, not the clock

## Decision

Migrations apply in the byte-wise order of their names
(`a < b ? -1 : a > b ? 1 : 0`), the order the Go runner and the migration bundle
protocol use, because both runners share one state store keyed
`${datasource}:${name}`. Rollback, rollback-to and reset reverse that order and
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
wrote them. Another ordering rule, hash or lock key would make an existing
database replay, skip or double-apply a migration, or let a TypeScript and a Go
runner migrate one datasource at once. `executed_at` cannot give the backward
order: a batch ties within one millisecond, and clock skew records a sequence
that never happened. `localeCompare` depends on ICU and the locale, where the Go
runner compares bytes.

## What would reopen it

A versioned state store, with a migration path for existing databases, that the
TypeScript and Go runners adopt together.
