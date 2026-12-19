# The extension names what a settings answer read

## Decision

A runtime toolchain that declares `settings` may also declare
`settings.witness: true`. The extension then answers a control call,
`__putnami toolchain-settings-witness`, after a run whose settings command
ran. The answer names what the settings answer read: files by absolute path
and programs looked up on `PATH`. It can also say that the answer cannot be
held.

The CLI records the settings answer under that witness. A later run checks the
witness in its own process and runs the settings command only when a part
moved. The CLI keeps no knowledge of the toolchain: it checks file stats and
"name X resolves on `PATH` to Y". The record key holds the resolved
executable's identity, the settings arguments and the whole environment of
the settings command.

The CLI records an answer only when all of these are true:

1. The extension marks the answer holdable.
2. The extension ran the same command and got the same answer.
3. Every witnessed file, its directory, each looked-up file and each absolute
   `PATH` directory is older than the settings command's start minus 2 s
   (Git's racy-stat rule).

A refused answer is not recorded, so the next run runs the command again.

The member raises no contract stamp. A CLI below contract 43 drops it and runs
the settings command on every run, as before. That is slower, never stale, so
an older CLI keeps loading the extension.

For Go, putnami-go names the `GOENV` file, `$GOROOT/go.env`, and the C
compilers. Go 1.26 looks up only the default that the `go` binary was built
with, and only when the environment sets no `CC`. putnami-go also names the
`CC` of the environment and of the `GOENV` file, to be safe: that can cost a
miss, never a stale hit. On a miss it starts one `go env -json` call, which
prints the answer's variables, the facts the witness needs and `CC`; the
answer is those values, as the plain form prints them. It marks the answer not
holdable when that call fails, when `GOFLAGS` does not parse or sets
`-changed`, `-json`, `-u` or `-w`, when a value holds U+FFFD, when the `GOENV`
file sets `CC` that the environment does not and the target is the host,
when `GOTOOLCHAIN` is not `local`, when the
`go` release is not one whose inputs were read (1.26, 1.27), when `GOFIPS140`
names a snapshot, when `CC` is relative or does not parse, when
`$GOROOT/go.env` sets `CC`, when `GOENV` is not an absolute path, or when
the settings arguments ask for a variable that reads more than the
environment, these files and that lookup.

## Why

The settings command ran on every run, so an unchanged run started 1 `go`
process. The answer depends on files and a `PATH` lookup that only the
toolchain knows. For example, Go turns cgo off when it finds no C compiler.

Two designs were compared:

| | A. Fixed witness in the manifest | B. The extension names the witness |
|---|---|---|
| Who knows Go | the manifest; the CLI stays generic | putnami-go; the CLI stays generic |
| Cost of a miss | 1 `go`, the same as before | 1 `go`, plus putnami-go and its own `go` calls |
| First held answer | the run after the first miss | the run after a run that reached the extension's runtime |
| Exact | no: a toolchain built with another default C compiler and a `CC` set only in a config file can give a stale hit | yes: what it cannot express, it marks not holdable |
| Size | M | L |

A stale hit is never accepted, so B is the decision. The extension's runtime
is prepared after the toolchain resolves, so the witness cannot be asked
while the settings command runs. It is asked after the run.

## What would reopen it

A toolchain that prints the inputs of its own settings answer, or a runtime
that is available before the toolchain resolves.
