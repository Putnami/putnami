# The npm packages reach npmjs.org only at the promotion

## Decision

This repository copies its public npm packages to npmjs.org only when a person
promotes a release to `latest`. The workspace registers npmjs.org as a
promotion target, `npmjs-promotion`, and `putnami.ci.json` declares no npm
mirror: a declared destination would make the tagged publish name that target,
which the release-set provider refuses. The promotion copies each public npm
member and moves its `latest` dist-tag; nobody moves a dist-tag on npmjs.org by
hand. After the promotion, the release owner checks that `latest` names the
version and that each tarball has the digest of the Putnami registry's, and
escalates a failed check.

## Why

npmjs.org lets a version be unpublished only within 72 hours, so what reaches
it stays. A copy at the publish ran before the install tests and the second
approval, and left a rejected candidate public. It also wrote only the
`putnami-mirror` dist-tag: the provider never moves the protected `latest` one
at a publish, so `npm install` kept installing the previous version.

## What would reopen it

A public registry that lets a published version be withdrawn, or a release-set
provider that copies at the publish only what passed the install tests and
moves `latest` itself.
