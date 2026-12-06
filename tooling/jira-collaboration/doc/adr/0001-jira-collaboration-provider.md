# ADR 0001 — The Jira provider's references, idempotency label and credential handling are a persisted contract

## Decision

A task is `{"source": "jira:<site>", "id": "<numeric issue id>"}`, and its
`key`, such as `PROJ-123`, is for people. The id stays when a ticket moves to
another project; the key does not.

A keyed create adds, in the create call itself, the label
`putnami-idempotency-<sha256 of the project and the key>` and the issue
property `putnami.idempotency` holding the digest of the request. The label
never appears in a task's `labels`, an update keeps it, and a request that
names one is `invalid`. Only an issue the credential's account created answers
for a key: the same request digest returns it, another digest is a conflict.

The provider reads `JIRA_EMAIL` and `JIRA_API_TOKEN` and sends them as HTTP
Basic credentials only to `https://<site>`, or to the loopback stand-in
`PUTNAMI_JIRA_API_URL` names. The runtime removes the token, its Basic form and
every string shaped like an Atlassian API token from everything it writes.

## Why

References are stored by the callers that receive them, and the label and the
property live in Jira issues that outlive any version of the provider. A
description has no hidden text, so the label is the only marker Jira's search
can find. A provider that changed them would stop finding its own tickets: a
stored reference would resolve to nothing, and a repeated keyed create would
open a duplicate. The token belongs to the person who runs the provider.

## What would reopen it

A Jira API that accepts an idempotency key on create, or a collaboration
contract version that changes the shape of every provider's references.
