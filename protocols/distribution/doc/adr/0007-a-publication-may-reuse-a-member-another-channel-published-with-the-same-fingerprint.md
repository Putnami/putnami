# ADR 0007 — A publication reuses only artifacts built by the run of the reviewed final head

## Decision

A publication may name one reuse channel it reads and never advances, with the
reuse source revision, the reviewed final head of the pull request, which the
runner states (`publish --reuse-channel <c> --reuse-source-revision <commit>`).
The baseline head alone decides which members are selected and supplies every
inherited record. A selected member is reused instead of built only when the
reuse head carries it with the selection fingerprint this run computed and
with exactly the reuse source revision as its `sourceRevision`, when its
version sorts strictly above the member's record in the baseline and advanced
heads, and when the two versions differ only by the commit-derived suffix. A
reused member is the reuse head's record rebound to this publication's
revision and tree. The CLI applies these rules, and the extension SDK verifies
them on the plan.

## Why

A pull-request channel carries what every push published: a push that does not
rebuild a member keeps an earlier push's record, and a tampered build can carry
the fingerprint that a later, reverted tree computes. Requiring the reviewed
final head's revision means a merge releases nothing a reviewer did not see
built. Rebinding the revision keeps every head an ancestor of the next `main`
commit after a squash merge.

## What would reopen it

A publication plan protocol that binds the reuse channel, its source revision
and the reused members into the plan tuple, so the broker and the provider can
check reuse themselves instead of trusting the CLI and the SDK.
