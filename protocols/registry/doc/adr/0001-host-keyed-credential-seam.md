# ADR 0001 — Registry credentials come from a host-keyed cloud command

## Decision

Where no credential provider answers, a registry credential is resolved by
running `putnami cloud registry-token --host <host> [--materialize
[--for-run]]` (`registry-token/v1`). The framework stores no host list, recipe
or credential file; it knows only the invocation tokens (`cloud`,
`registry-token`, `host`, `materialize`, `for-run`), which this module pins.
Stdout carries a bare bearer and nothing else, and a value with whitespace
counts as no token. `--materialize` writes the host's native credential file
for an installer that takes no bearer. Absence is a supported answer: the
caller falls back to the standard floor (an explicit token, `.npmrc`, the
platform keychain). A job of a hosted run never starts this command.
`publish-provider` is a reserved spelling with no behavior.

## Why

Putnami Cloud lives in another repository and is optional: the framework must
build, test and publish to public registries without it, and the mapping from
a host to a credential is a cloud product decision. The invocation tokens are
frozen for the life of `registry-token/v1`: renaming one breaks every framework
build against every deployed cloud.

## What would reopen it

The retirement of `registry-token/v1`, once every path asks the workspace's
credential provider.
