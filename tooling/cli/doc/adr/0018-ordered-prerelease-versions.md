# ADR 0018 — Pre-release versions order by commit time

## Decision

A pre-release version suffix is `<commitTime>-<sha>`, with `-<dirtyHash>` appended for a dirty tree. `commitTime` is the committer time of the bound commit in UTC, written as fixed-width `yyyymmddHHMMSS`, and the SHA stays the last segment of a clean build. Two publications of one commit stamp the same version.

## Why

npm and Go pick the newest pre-release by comparing identifiers as strings, so a suffix made of a SHA alone makes `@latest` answer an arbitrary commit, while a fixed-width time makes string order equal time order. Committer time is what changes when a commit is rebased or amended, and the trailing SHA is how cleanup recognizes a commit-stamped artifact. Published versions cannot be withdrawn from these registries, so any later format must still sort above every version already published.

## What would reopen it

A registry or selector that orders pre-releases by something other than string comparison, or a need to publish more than one distinct build of the same commit.
