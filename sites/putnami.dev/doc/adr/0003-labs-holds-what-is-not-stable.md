# ADR 0003 — Labs holds what is not stable

- **Status**: accepted
- **Scope**: `putnami.dev` (`sites/putnami.dev`)

## Context

A first-time visitor read spec-driven development, agent workflows,
`putnami observe`, nine stack extensions and four monorepo integrations next to
the CLI, TypeScript and Go. Nothing in the navigation told the supported core
from the experiments. The getting-started section also offered two paths: a new
workspace, and an existing repository read by `putnami observe`.

## Decision

**Labs is one docs section, `/docs/labs`, for every surface not stable yet.**
It holds spec-driven development, agent workflows, `putnami observe`, the stack
extensions and the monorepo integrations. Its index is generated from the
reviewed catalog, so each surface shows the status its extension carries
([ADR 0001](0001-the-support-catalog-is-rendered-never-restated.md)).

**Every Labs page carries its status.** The page renderer reads the subject of
the page from `src/lib/support/labs.ts` and shows the catalog status above the
content. A page that spans several subjects, such as an index, shows a generic
line and lets its table carry each status.

**The main navigation lists only supported surfaces.** The site header names
TypeScript, Go, the CLI, the docs and the Platform; Labs is one link, before
the Platform. Getting started, the guides, the reference and the system model
are one step away, under Docs. Getting started has one path, a new workspace.

**Old URLs answer a 301.** A page that moved into Labs keeps its old address
as a permanent redirect to the new one, so external links keep working.

**Python stays under `/docs/frameworks/python`.** It is browseable, never a
first-level anchor ([ADR 0002](0002-the-system-model-is-a-navigation-axis.md)),
and every surface presenting it says it is experimental. The Labs index lists
it with its status and links there.

## Consequences

- A surface that becomes stable leaves Labs: move its pages out, drop it from
  `LABS_SURFACES` and `MOVED_TO_LABS`, and redirect its Labs URLs to the new
  place.
- A new Labs surface is one entry in `LABS_SURFACES` and one folder under
  `doc/13-labs/` or one asset entry in `putnami.json`.

## Alternatives considered

- **A status badge on each experimental page in place.** It keeps the pages
  beside the core in every menu, so the navigation still mixes the two.
- **Separate Labs site.** It splits search, `llms.txt` and *Copy as Markdown*
  in two.
