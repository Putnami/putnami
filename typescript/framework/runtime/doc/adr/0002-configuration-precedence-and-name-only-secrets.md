# ADR 0002 — Configuration precedence is fixed, and secrets are name-only

## Decision

A workload's configuration merges, lowest first: `conf/.env.yaml`,
`conf/.env.<env>.yaml`, `.gen/conf/.env.<env>.yaml` (merged at build time from
dependencies), `conf/.secrets.<env>.yaml`, extension sources at their declared
priority, then `CONFIG_DATA`. A field-level `Env()` fills only a key still absent
afterwards, so a file or `CONFIG_DATA` value beats an ambient variable. `${VAR}`
and `${VAR:-default}` references are interpolated after the merge. The browser
entry reads none of these sources: it applies declared defaults and call-site
overrides only.

A `Sensitive()` field is name-only. It is redacted in validation errors and in
the configuration description, and it contributes only its name to the
infrastructure requirements, so a committed manifest states which secrets exist
and never their values. Parsed configuration is untrusted: `__proto__`,
`constructor` and `prototype` keys are stripped before the merge.

## Why

Committed files, deployed workloads and the values a platform passes in
`CONFIG_DATA` all rely on one answer to "which value won". Changing the order
changes the value a running application reads without any schema change, and an
ambient variable that silently beat a committed value would be invisible to
review. Configuration is the most quoted value in an application, in startup
logs, validation errors, debug dumps and manifests, so redaction follows the
declaration, not each call site or log sink.

## What would reopen it

A configuration source whose place this list cannot express. Moving a source is
a breaking change for every workload.
