# ADR 0008 — A verdict policy states what a gap costs, and a change cannot loosen the policy that judges it

## Decision

`putnami.verdict-policy.json` files, at the root, in a scope directory or in a
project directory, state which verdict gaps and declaration changes block a
change. The nearest file that names a key decides; a key no file names takes
the CI plane's default, under which a gap blocks until a person accepts it and
a declaration change waits for an approval. A key about a feature may take one
value per maturity, and an unknown maturity takes the strictest value of the
map. `unknown-impact` and `unknown-declarations` are set in the root file only.

A policy change is a declaration of kind `policy` and always waits for an
approval; no file can waive it. The CI plane reads the policy files at the
change's base. The policy decides what blocks and never changes the verdict.

## Why

A rule belongs next to the code it governs, and no task reads these files, so
editing one re-runs nothing but its validation. A file that could waive the
approval of its own change, or a change judged by the policy it edits, would
make every rule optional.

## What would reopen it

A CI plane that cannot read the base revision, or a policy key that must change
the verdict itself.
