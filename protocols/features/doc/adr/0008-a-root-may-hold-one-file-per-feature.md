# ADR 0008 — A root holds its features in one file or one file per feature, and a requirement text may be a list of sentences

## Decision

A workspace or project root holds its authored features either in
`putnami.features.json` or as `features/<feature>.json`, each direct child one
feature document that carries `$schema`, `protocolVersion`, `namespace` and
one `feature`. A root that holds both contributes no feature and reports
`features.manifest_form_conflict`. The file name takes no part in identity. A
spec requirement `text` is a string or an array of strings joined by one space,
bounded as one statement.

## Why

Every feature of a project in one array, and one long requirement string per
line, make concurrent pull requests conflict and diffs unreadable. The single
file and the string text shipped in a release, so both stay readable.

## What would reopen it

A layout that needs a third form, or a reader that can no longer read a
released form.
