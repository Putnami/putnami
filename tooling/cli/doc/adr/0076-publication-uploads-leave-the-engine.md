# ADR 0076 — Publication uploads leave the engine

## Decision

A publication job packs its members into a private outbox and receives no registry or cloud credential. The engine checks each packed member against the release plan and the registries the workspace declares, then asks the credential provider session to upload it. The upload request carries no credential: the provider reads and re-hashes the bytes itself and keeps the publish bearer. A release moves a channel only for members whose upload the engine reported, and a provider session that cannot upload fails the command before any repository code runs.

## Why

Any process a publication job starts could read a credential handed to that job. With the bearer held only by the provider, behind a plan the engine checks member by member, repository code can pack only what the plan assigns and cannot publish on its own, and the engine never holds a publish bearer either. It also keeps registry clients and protocols out of the core, with the extension that owns them.

## What would reopen it

A registry that accepts uploads only from a process that also runs repository code, or a provider model that cannot keep the bearer out of the engine.
