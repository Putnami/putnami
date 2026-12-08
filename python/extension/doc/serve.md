---
order: 13
---

# Serve Command

**Command:** `putnami serve [project]`

**Purpose:** Start a Python server (e.g., FastAPI, Flask, Django) using UV.

The resident server is always planned as `NO-CACHE`; a cache hit cannot
reproduce a live process or bound port.

## Usage

```bash
putnami serve <project> [options]
```

## Arguments

- `project`: The name or directory of the package to serve.

## Options

- `--entrypoint <path>`: Entry point to run (default: `src/main.py`).
- `--port <number>`: With one selected project, places its address on this port for the run. Without it, the address is derived from the project id; see [Run your system locally](/docs/how-to/run-your-system-locally).
- `--watch` / `--no-watch`: Restart the server on `.py` and `.toml` file changes (default: enabled). Under `putnami serve`, the CLI's watch loop restarts the serve after each change and hands it `PUTNAMI_SERVE_RESTARTS=watch`. The loop watches files only once the server announces readiness, with the `putnami.ready` member of a structured log line; serve watches until then, and stops watching once the server is ready, so one change restarts the server once. A ready server then restarts only on the files the loop watches: a change to a Git-ignored file restarts it no more. A server that announces no readiness, such as the `python-server` template's uvicorn, keeps this watcher; served beside a project that has announced readiness, it can then restart twice after one change.

## Examples

```bash
putnami serve api-server
putnami serve api-server --entrypoint src/main.py
putnami serve api-server --port 8080
putnami serve api-server --no-watch
```
