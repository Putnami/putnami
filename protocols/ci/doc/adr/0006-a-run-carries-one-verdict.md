# ADR 0006 — A run carries one verdict, an in-toto statement about the tree it tested

## Decision

A verdict is an unsigned in-toto Statement v1 with the predicate type
`https://putnami.dev/verdict/v1`. A later version is a new predicate type, and
`ValidateVerdict` refuses every type but its own. The one subject is the
repository URL with the head commit as `gitCommit`. `change.tree` is the tree
the run tested, and `change.testedCheckout` says whether it is the head
(`head`) or the head merged into `change.base` (`merge`). A run that tested no
tree has no verdict.

The answer is the fold of the required checks, most severe first: `failed`,
`infrastructure`, `canceled`, `unanswered`, then `passed`; `unsupported` never
blocks, and an advisory check never changes the answer. A passed verdict is
`verified` with no gap and `checked` with at least one. Only a verified
requirement counts as proven, every gap is listed, and every list is
canonical. A producer states what it does not know with a gap
(`unknown-impact`, `unknown-requirements`, `unknown-declarations`), never with
an empty list or zero counts. `revision` counts the computations of a change's
verdict at its head commit, across runs; the producer takes the next revision
in one atomic step, and a higher revision replaces every lower one.

## Why

Consumers that show a change, gate a merge or keep a history need one answer,
and two consumers that fold the same checks their own way disagree. The tested
tree is what every cache key and artifact digest of the run hashes, while the
merge commit a runner builds resolves nowhere. An empty list reads as "none",
so an unknown must be said. A revision counted per run could not order two
runs at one head.

## What would reopen it

A fact a consumer needs that the predicate cannot carry additively, which opens
predicate version 2.
