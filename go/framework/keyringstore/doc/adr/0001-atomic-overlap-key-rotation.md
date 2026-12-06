# ADR 0001 — Durable signing keys rotate atomically through an overlap state

## Decision

Each signing key is one row of the `signing_keys` table. Its `material`
column holds the full private JWK document, which the deployment encrypts at
rest; its `state` and `retired_at` columns are authoritative, so a restart
keeps the overlap window.

One key is active. `Rotate` moves the predecessor from active to retiring with
a compare-and-set, inserts the successor and records the retirement instant in
one transaction; any outcome but `applied` rolls back, including a successor
conflict after the predecessor moved. A retiring key stays in the public JWKS
for the overlap window only; revoked and expired keys are neither loaded nor
published.

Public projections hold only public JWK parameters. Errors and metrics carry
key identifiers and fixed outcomes, never material. The scheduler owns timing
only: a caller policy decides whether and how to rotate.

## Why

Replacing a key at once invalidates the tokens issued just before. Committing
retirement and insertion separately can leave no active key after a conflict
or a crash. The signer must rebuild its private key after a restart, so the
material is stored, and its disclosure boundary is the column, never an
output.

## What would reopen it

Moving private material to an external key service where the table holds only
references. That changes the storage trust boundary and the format of rows
already persisted, so it ships with a migration of stored keyrings.
