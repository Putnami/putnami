# ADR 0145 — The npm packages reach npmjs.org at the promotion

- **Status**: accepted
- **Date**: 2026-12-07
- **Amends**: [ADR 0114](0114-a-mirror-copies-released-versions-only.md), for
  this repository only: the CLI rule of ADR 0114 is unchanged
- **Scope**: this repository's `putnami.ci.json`, the decision
  `released-npm-packages-are-copied-to-npmjs`, and
  [RELEASING.md](../../../../RELEASING.md#the-npm-packages-reach-npmjsorg)

## Context

Since 2026-11-29, `putnami.ci.json` declared
`distribution.registries.npm.mirror.to` as `https://registry.npmjs.org`. The
tagged publish carried that destination, and the release-set provider copied
every public npm member to npmjs.org at the publish, through a target with the
`release` trigger.

The 0.6.2 release showed what that leaves out. The copy writes one dist-tag,
`putnami-mirror`. The provider moves the dist-tag named after a channel only
when a release stored that channel as public. `latest` is protected: no release
lists it, so it has no stored level, and the provider never moves its
dist-tag. After the promotion of 0.6.2, `npm install @putnami/web` still
installed 0.6.1.

The copy at the publish also ran before the install tests. npmjs.org lets a
version be unpublished only within 72 hours, so a candidate the tests reject
stayed there.

The release-set provider also offers a target with the `promotion` trigger,
npm only. A `channel set` run by a person from the immutable channel
of a git tag onto a mutable channel copies each public npm member to every
promotion target of the workspace, and moves the dist-tag named after the
destination channel, whatever its level. The provider refuses a release that
names a promotion target. The trigger is fixed when the target is added.

## Decision

1. **This repository copies its npm packages to npmjs.org at the promotion.**
   The workspace registers npmjs.org as a promotion target, `npmjs-promotion`,
   and removes the release target `npmjs`.
2. **`putnami.ci.json` declares no npm mirror.** A declared destination would
   make the tagged publish name the promotion target, which the provider
   refuses.
3. **Nobody moves a dist-tag on npmjs.org by hand.** The release owner checks,
   after the promotion, that `latest` names the version and that the tarball
   has the digest of the Putnami registry's. A failed check is escalated to
   the release owner.

## Consequences

- `npm install @putnami/<name>` installs the version the `latest` channel
  names, and a rollback to the previous tag channel moves the dist-tag back.
  A rollback by `rs_` id moves no dist-tag.
- npmjs.org receives only a version that passed the install tests and the
  second approval. A release stopped between the approvals leaves nothing on
  npmjs.org.
- The copy runs after the promotion, so the check on npmjs.org moves from
  after the publish to after the promotion.
- A `channel set` by a CI or workspace token copies nothing: only a person
  promotes to npmjs.org.
- Any move from a tag channel onto a mutable channel is a promotion, a
  candidate channel such as `rc-0-6-2` included. The candidate of approval 1
  therefore moves by release id (`--from rs_<id>`), which copies nothing and
  writes no dist-tag on npmjs.org.
- The CLI rule of ADR 0114 still holds for every repository that declares a
  mirror. This repository no longer uses it.
