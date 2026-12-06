# ADR 0006 — An external spec is named by format and path, and a requirement name maps to one ID

## Decision

A version 3 manifest entry may carry `"spec": {"format": "<format>", "path":
"<path>"}`, a closed object that versions 1 and 2 refuse. The formats are a
closed list: `openspec`, `speckit`, `kiro` and `gherkin`. The path is
workspace-relative and cannot escape the workspace, and a project reads only
the formats it lists in `options.sdd.specFormats`. A reader is a pure function
of the bytes under the path.

A requirement name becomes an ID by one mapping, `NormalizeRequirementName`:
decompose to Unicode NFKD, drop the combining marks, lowercase ASCII letters,
keep ASCII digits, turn each other run of characters into one hyphen and trim
the ends. The code points it needs are committed in `unicode/ascii-fold.json`;
a Unicode version bump adds entries and never changes one. An anchor names a
requirement's ID explicitly: `<!-- putnami:id <id> -->` alone on the line above
it, or in Gherkin the tag `@putnami-id:<id>`, while `@putnami-check:<id>` names
a scenario's check. A requirement with no anchor whose ID comes from its
position, not its name, fails in `enforce`.

## Why

The `spec` reference is authored in committed manifests, and the format names
are public wire values. Requirement IDs are recorded in `specs.baseline.json`
files, so a mapping that changed would rename released requirements and fail
every ratchet; a positional ID moves when the file is reordered.

## What would reopen it

A new manifest version, with a move of every manifest that uses the reference,
or a change to the mapping shipped with a migration of every baseline.
