# ADR 0003 — The GitLab component is published as `putnami/observe` on gitlab.com, a copy of its source here

## Decision

The component's source is `tooling/observe/gitlab/`: `templates/observe.yml`,
its README and `project.gitlab-ci.yml`, the catalog project's own pipeline.
This repository's gate runs the template's script against a fake CLI. The
gitlab.com catalog project `putnami/observe` holds only releases, and a
pipeline includes the component as
`gitlab.com/putnami/observe/observe@<version>`, where `@1` selects the newest
`1.x.y`. A release that breaks an input or a default takes the next major
version.

An owner runs `release.sh` against a clone of the project with their own
gitlab.com credentials: it replaces the project's root with the component, its
README, its pipeline as `.gitlab-ci.yml` and the licence, tags `X.Y.Z` without
a `v`, and moves the branch and the tag in one atomic push; it refuses a
version that is not `X.Y.Z` or that exists. The project's tag pipeline creates
the release, which publishes the version to the CI/CD catalog. No workflow of
this repository pushes to gitlab.com, and this repository holds no gitlab.com
token.

The job declares one ID token, for the Putnami auth server's audience only,
and its script keeps the tokens it hands to `putnami observe`, and the job
token, away from the installer.

## Why

The catalog lists a component only from a catalog project whose root holds it
under `templates/`, and only for a release that project's own pipeline
creates on a semantic version tag; every pipeline that uses it names that
coordinate. Keeping the source beside `putnami observe` lets a change to the
command and to its component land, tested, in one pull request. A release an
owner takes a few times a year does not justify storing a gitlab.com write
token here.

## What would reopen it

The catalog listing a component from a project outside gitlab.com, or a
release cadence that makes an automated push from this repository worth a
stored token.
