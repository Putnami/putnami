# ADR 0002 — Versions come from git, version lines are scopes, and registries are keyed by ecosystem

## Decision

No Putnami document carries a version. The CLI derives a commit's version from
git: the tag's version on a tagged commit, otherwise the line's next version
from conventional commits. A version line is a scope whose `putnami.json`
declares a `line` block with the pattern of the line's tags, `{version}` its
only placeholder; an empty block means `<scope path>/v{version}`, and a
workspace without a line is one line tagged `v{version}`. A project belongs to
its nearest ancestor scope that declares a line; lines do not nest and are not
inherited.

`registries` in `putnami.workspace.json` is keyed by ecosystem id. Each entry's
schema belongs to the ecosystem profile an extension declares, the workspace
schema validates only the outer map, and a project may override an entry. The
workspace document has no `distribution` section: release-set configuration
lives in `putnami.ci.json`, and who may pull a published artifact is the
`distribution.visibility` of a project or scope.

## Why

TypeScript, Go, Python and tooling release separately, and a version committed
beside the code drifts from the tags that published it. The tags a line has
pushed and the documents every workspace commits are persisted data the CLI
reads back, so their scheme cannot change without migrating repositories and
their tag history. Extensions own their ecosystems, so each registry's
configuration lives in one place they all read, and a workspace publishes to
any registry without Putnami Cloud.

## What would reopen it

An ecosystem whose published versions cannot be derived from git tags, or a
workspace that must release from a source other than git.
