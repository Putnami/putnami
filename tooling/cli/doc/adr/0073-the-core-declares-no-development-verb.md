# ADR 0073 — The core declares no development verb

## Decision

The core CLI ships no job command, alias or default traits for development verbs such as `build`, `test`, `lint`, `serve`, `publish` or `deploy`. Extensions declare every verb, its vocabulary and its traits. The core plans only what loaded extensions declare, refuses a command no extension declares, and reads side effects, workloads and release-set use from declared traits, never from a command's name.

## Why

Extension authors build on this split: a command of any name gets the gating, narrowing and publication handling its declared traits call for, and a verb means what the extension that declares it says. Built-in verbs or name-based rules in the core would override declared traits and collide with extension vocabularies, so taking them back would break extensions that rely on their own declarations. It also keeps the core neutral to languages and delivery services.

## What would reopen it

A verb whose safety the core must guarantee whatever an extension declares, which declared traits cannot express.
