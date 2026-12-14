# Sample Shell Extension

A reference implementation of a Putnami extension using shell scripts.

This extension demonstrates how to build Putnami extensions in **any language** without requiring npm, TypeScript, or Bun. It provides `build` and `test` jobs for Makefile-based projects.

## Structure

```
shell-extension/
├── putnami.extension.json    # Extension manifest with embedded flag definitions
├── bin/
│   ├── putnami-jsonl.sh      # Reusable JSONL helper library (source this)
│   ├── build                 # Build job (shell script)
│   └── test                  # Test job (shell script)
└── README.md
```

## How It Works

1. **Manifest** (`putnami.extension.json`) declares jobs with embedded `flags` — the SDK generates CLI commands from these definitions instead of requiring TypeScript modules.

2. **Executables** (`bin/build`, `bin/test`) receive one argument,
   `--putnamiContext <file>`: a JSON file with the workspace, project and job
   parameters. A flag the manifest declares, such as `--target` or
   `--test-verbose`, never reaches the command line: its value, else the
   project's option, else the manifest default, is the job parameter of the
   same name. `context_param` reads one with `jq`, which the manifest lists in
   `pathTools`; without `jq`, the job fails.

3. **JSONL events** are emitted on stdout following the protocol specification. The `putnami-jsonl.sh` helper library provides emit functions for all event types.

## Environment

The manifest's `environment` catalog classes every variable `make` and the C
compiler read. Its cached tasks receive only those names, beside the machine
base the CLI gives every cached task (`PATH`, `HOME`, `TMPDIR`, the proxies,
`PUTNAMI_*`):

- `CC`, `CFLAGS`, `CPPFLAGS`, `LDFLAGS` and `MAKEFLAGS` are settings: they
  change what the build produces and have one value per workspace. Configure
  them in `putnami.workspace.json` or a project's `putnami.json`, under
  `options["sample/shell-extension"].environment`; `build-exec` and
  `test-exec` read each one through a `from: "setting"` input port, so its
  value is in their keys. A run whose environment sets one to another value
  than the configured one is refused before any task runs.
- `CPATH`, `LIBRARY_PATH` and `PKG_CONFIG_PATH` are machine values: they reach
  the tasks as the machine sets them, and their keys fold them.
- `make` and `cc` are found on `PATH`; their resolved paths are in the keys.

```json
{
  "options": {
    "sample/shell-extension": {
      "environment": { "CC": "clang", "CFLAGS": "-O2" }
    }
  }
}
```

## Registration

Add this extension to your workspace's `.putnamirc.json`:

```json
{
  "extensions": [
    "./tooling/samples/shell-extension"
  ]
}
```

## Protocol Reference

See the [Extension SDK](../../extension-sdk/README.md) for the shared protocol and helper libraries, including:

- Context file schema
- JSONL event types and formats
- Exit code conventions
- Examples in Go, Python, and Shell
