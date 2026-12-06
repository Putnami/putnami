# ADR 0141 — Telemetry counts CI and agent runs and sends no identifier

## Decision

Every job run and `putnami init` records usage, CI and coding-agent runs included, unless the user turns it off with `putnami telemetry off`, `DO_NOT_TRACK=1` or `PUTNAMI_TELEMETRY=off`. The first run that records on a machine prints a one-line notice on stderr, whether or not stderr is a terminal. No machine or user identifier leaves the machine: an event carries only closed `ci` and `agent` values and whether the session is the machine's first of its UTC week and month, computed from a local file.

## Why

CI jobs and coding agents are the main way the CLI runs, and their machines usually run it once, so turning telemetry off under CI missed most real usage. Showing the notice in every context that records keeps the collection visible in CI logs and agent transcripts. Two period flags give weekly and monthly active machines without any identifier, so nothing sent can link one machine's runs together.

## What would reopen it

A question the period flags cannot answer, such as how long one machine keeps using the CLI. Answering it would mean sending an identifier and changing what users were told.
