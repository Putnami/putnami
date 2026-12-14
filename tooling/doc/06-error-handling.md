# Error handling

Putnami provides structured error output and built-in reliability mechanisms for both interactive development and CI pipelines.

## Error output

In text mode (default), errors are printed to stderr:

```text
  putnami: unknown command 'deploy'
```

With `--output=jsonl`, each task writes `task:start`, `task:event` and `task:end` records, and the run ends with one `session:end` record. A diagnostic of a task is the `event` of a `task:event` record:

```jsonl
{"protocolVersion":2,"record":"task:event","time":"2026-10-24T10:15:30Z","identity":{"key":"/apps/web:build~compile","scope":"project","provider":{"extension":"@putnami/typescript"},"project":{"id":"/apps/web","name":"web"},"task":{"name":"build~compile","command":"build","step":"compile","kind":"build"}},"event":{"type":"diagnostic","severity":"error","message":"Cannot find name 'foo'","code":"TS2304","location":{"file":"src/app.ts","line":10,"column":5}}}
```

The `task:end` record carries the task's `status` (`success`, `failed`, `canceled` or `skipped`) and `session:end` the verdict of the run; the fields are in the [machine result contract](https://github.com/Putnami/putnami/blob/main/protocols/cli/doc/02-result-v2.md).

### Text summaries

A run ends with a `Failures:` block that lists each failed command as `<project> · <command> · <cause>` with its first diagnostics. Canceled work is not a failure: it is listed under `Skipped:`. A run of `validate` or `validate-workspace` also ends with a summary of at most ten lines (passed, failed, not run, missing proof, next step); `--verbose` adds one line per finding and `--quiet` prints it only when something needs attention.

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
