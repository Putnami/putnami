# Release rehearsal

**Verdict: GO.** All ten release checks pass. The tree satisfies every
non-destructive release input this rehearsal owns.

This report is the recorded output of the release rehearsal that
[RELEASE.md](../../../../RELEASE.md#release-rehearsal) describes. It does not
release anything.

`TestReleaseRehearsalReportRecordsTheCurrentVerdict` in
[`tooling/repository-checks/release_rehearsal_test.go`](../../../repository-checks/release_rehearsal_test.go)
runs ten checks over the candidate cut — the tracked tree plus every non-ignored
new file — and fails when the block below stops matching the tree, not when a
check is blocked. A NO-GO is a valid, recordable result; a stale record is not.
The declared inputs live in
[`tooling/cli/internal/cli/testdata/release-plan.json`](../../internal/cli/testdata/release-plan.json).

## Verdict

<!-- rehearsal:generated:begin -->
| Evidence | Check | Result | Blocking input |
| --- | --- | --- | --- |
| version and artifact manifest | `version-and-artifact-manifest` | pass | — |
| checksums and provenance | `checksums-and-provenance` | pass | — |
| support report | `support-report` | pass | — |
| migration report | `migration-report` | pass | — |
| scrub result | `scrub-result` | pass | — |
| golden-path result | `golden-path-result` | pass | — |
| governance checklist | `governance-checklist` | pass | — |
| label/scope bootstrap plan | `label-scope-bootstrap-plan` | pass | — |
| publish order | `publish-order` | pass | — |
| rollback plan | `rollback-plan` | pass | — |

**Verdict: GO** — all 10 release checks pass.
<!-- rehearsal:generated:end -->

## Evidence measured at this run

The numbers below are point-in-time and deliberately outside the generated
block: they would otherwise force a re-record on every unrelated project
addition. Re-read them from the test's log output at any time:

```
cd tooling/repository-checks
PUTNAMI_NO_RELAUNCH=1 go test ./ -run TestReleaseRehearsalReportRecordsTheCurrentVerdict -v
```

| Quantity | Value |
| --- | --- |
| Candidate files scanned | 9222 |
| Release series | 0.6.2 (from `tooling/CHANGELOG.md`) |
| Builder archive matrix | `darwin/amd64 darwin/arm64 linux/amd64 linux/arm64` |
| Publishable artifacts | 102 across `archives=19 docker=4 go=64 npm=15 template-archives=7` |
| Publish order | protocols → extension-sdk → go-framework → cloud-runtime → evidence-readers → typescript-framework → language-extensions → typescript-framework-extensions → cloud-extensions → cli → contributor-extensions → templates |
| Public-cut scrub findings | 0 unresolved beyond the reviewed baseline |

The `docker` channel carries four artifacts — the documentation site, the
telemetry service, and two samples. They are deployment artifacts of this
repository, not release artifacts, so the plan excludes them from the publish
order with that reason recorded.

## Non-destructive by construction

`TestReleaseRehearsalPerformsNoDestructiveOperation` reads the rehearsal's own
source and fails if it names a subprocess, a filesystem mutation, or a
publishing verb. The rehearsal reads the candidate cut through the public-cut
helpers and reads files; it cannot build, publish, tag, push, rewrite history,
or change repository visibility.

## Related decisions

- [`tooling/repository-checks/specs/release-rehearsal.json`](../../../repository-checks/specs/release-rehearsal.json)
- [`RELEASE.md`](../../../../RELEASE.md)
