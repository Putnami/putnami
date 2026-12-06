# ADR 0001 — The template manifest declares identity, not behavior

## Decision

`putnami.template.json` declares only identity and requirements: `name`,
`description`, `version`, the `extension` the produced project needs, bounded
`testVariables`, the `task` page the project starts from, and the `$schema`
pointer. Rendering syntax, render variables, discovery, packaging and install
layout are behavior of the templating engine in `@putnami/cli` and are never
declared. Unknown fields are rejected by the strict decoder and the schema. A
manifest declares no hook: post-creation work belongs to the project's
extension.

## Why

The manifest travels inside published distribution archives, so whatever it
declares is a compatibility surface between a template packaged today and a
CLI released years later. A post-create hook would execute arbitrary code from
a downloaded archive.

## What would reopen it

A second templating engine that needs declared behavior, or a manifest that
gains a protocol version.
