# Error handling

Putnami provides structured error output and built-in reliability mechanisms for both interactive development and CI pipelines.

## Error output

In text mode (default), errors are printed to stderr:

```text
  putnami: unknown command 'deploy'
```

With `--output=jsonl`, each task writes `task:start`, `task:event` and `task:end` records, and the run ends with one `session:end` record. A diagnostic of a task is the `event` of a `task:event` record:

```jsonl
{"protocolVersion":2,"record":"task:event","time":"2026-10-24T10:15:30Z","identity":{"key":"/apps/web:build~compile","scope":"project","project":{"id":"/apps/web","name":"web"},"task":{"name":"build~compile","command":"build","step":"compile","kind":"build"}},"event":{"type":"diagnostic","severity":"error","message":"Cannot find name 'foo'","code":"TS2304","location":{"file":"src/app.ts","line":10,"column":5}}}
```

The same task's `task:end` record carries its `status` (`success`, `failed`, `canceled` or `skipped`), and `session:end` the verdict and counts of the run. The record fields are in the [machine result contract](https://github.com/Putnami/putnami/blob/main/protocols/cli/doc/02-result-v2.md); the stream is bounded, and `.putnami/sessions/<id>/events.jsonl` holds it complete.

### Failures in the text summary

When a run ends, a `Failures:` block lists each failed command as `<project> · <command> · <cause>`, followed by its first diagnostics, then a hint:

```text
Failures:
@putnami/sdk · build · transpile failed
    src/index.ts:5:3 error[TS2345] Argument of type 'string' is not assignable...
core-api · test · 2 failing tests
    assertion failed: expected 200, got 500
Hint: re-run with --output=jsonl for structured diagnostics and a complete session artifact.
```

Details come from the structured diagnostics first, then from the job's error. Work that was canceled, for example by an interrupted run, is not a failure: it is listed under a separate `Skipped:` block.

### Checks summary

A run of `validate`, `validate-workspace` or a `test` the spec gate judged ends with a summary of at most ten lines: what passed, what failed, what did not run, what proof is missing, what needs a person, and what to do next.

```text
  Checks of this change
    Passed: 15 checks.
    Missing: 413 feature requirements without evidence, in /tooling/cli. Next: prove each with a test or a source, or remove it.
    Detail: run the same command again with --verbose.
```

`--verbose` adds one line per project and finding, with its diagnostic code. A run that failed or was cut short is never called clean. `--quiet` prints the summary only when something failed, is missing or needs a person. JSON and JSONL output print no summary.

## Common error types

| Type | Cause | What to check |
|------|-------|---------------|
| Validation error | Incorrect flags or arguments | `putnami <command> --help` |
| Configuration error | Invalid workspace or project config | Check `putnami.workspace.json` and `putnami.json` |
| Execution error | A job script failed | Re-run with `--verbose` or `--output=jsonl` |
| Command not found | Typo or missing extension | `putnami --help` to see available commands |
| No jobs matched | No projects matched the target expression | Check `--impacted` scope or use `--all` |

## Reliability flags

### Automatic retries

Use `--retry <N>` to retry failed jobs up to N times:

```bash
putnami build --all --retry 3
```

Each failed job is retried immediately, up to the configured number of attempts. The job only reports as failed after all attempts are exhausted.

### Continue on error

By default, Putnami stops on the first failure. Use `--continue-on-error` to proceed with independent jobs:

```bash
putnami test --all --continue-on-error
```

Dependent jobs are still skipped — if `pkg-a` fails, `pkg-b` that depends on it is skipped regardless.

## Diagnostics

### Verbose mode

Show job results, phase starts, and diagnostics:

```bash
putnami build --all --verbose
```

### Debug mode

Stream all job events in real-time — phases, logs, progress, metrics:

```bash
putnami build --all --debug
```

### JSONL output for CI

Re-run a failing job with `--output=jsonl` to get structured diagnostics with file, line, column, and message:

```bash
putnami test . --no-cache --output=jsonl
```

## Exit codes

| Code | Meaning |
|------|---------|
| `0` | Success |
| `1` | Failure: a job, build or test failed, or an unexpected internal error |
| `2` | Usage: bad flags or arguments, an unknown command, a selector that matched nothing, or a configuration or contract validation error |
| `3` | Authentication or authorization failed |
| `4` | A remote or upstream API call, such as a registry or the cloud, failed |
| `130` | Interrupted by a signal (SIGINT / Ctrl+C) |
