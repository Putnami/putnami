# ADR 0005 — A member's provenance fields are optional, part of its identity, and one-way once a head carries them

## Decision

`ReleaseSetMember` carries optional provenance: `project`, the canonical
logical id of the publishing project; `kind`, from the closed role vocabulary
`image`, `config`, `migration`, `doc`, `library`, `archive`, `deployment`;
`sourceTree`, the full git tree of the clean checkout it was built from; and
`frameworks`, a bounded map from a framework module or package to the version
the project's module graph resolved, a lower bound of what the build selected.
An empty value is omitted from the canonical bytes, so a set without the fields
keeps its reference, and a set that states them is a different immutable set.

The publisher emits each field only when `putnami.ci.json` opts in
(`distribution.memberAttribution`, `memberSourceTree`, `memberFrameworks`), off
by default. Every later plan inherits a field a head carries, so an opt-in is
one-way for every channel it reaches and is turned on only after every reader
of those channels knows the field. A new kind token is appended, never
inserted, renamed or removed, and readers learn it before any extension emits
it.

## Why

A control plane that holds only a channel head must tell which member is a
workload's image, configuration or migrations, whether two members hold the
same content, and whether an image was built with a framework below a floor.
Every reader decodes strictly, so a reader built without a field refuses a set
that carries it; the opt-in and the readers-first order keep that from failing
a publication.

## What would reopen it

A provenance fact a consumer must read that cannot be added as an optional
field, which needs a new protocol version.
