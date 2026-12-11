# An unreachable machine supervisor stops

## Decision

A supervisor of the machine process keeps the device and inode of the socket
its listener bound. Once that path names no file, or another one, no client
can reach the supervisor again, and it stops: it refuses new runs, lets a
run in progress end, closes its workers' channels and reaps them, then exits.
It removes its socket and its `supervisor.json` only while the socket is
known to be its own, so a successor that took the directory keeps both. A
path it cannot stat for another reason, such as an I/O error, neither stops
it nor lets it remove anything.

The supervisor never creates its directory: the client that starts it does.
A supervisor whose directory is gone when it looks for it, because a test
removed the home right after the run that detached it, exits and creates
nothing.

On Linux an inotify watch on the supervisor's directory checks the socket
after each change of its entries, so the supervisor stops as soon as its
socket or its directory goes. On macOS, which has no watcher without cgo, the
supervisor's minute check does the same. The minute check also runs on
Linux, for a watch that could not start.

```mermaid
flowchart TD
  look["supervisor looks up its directory"] -->|"gone"| none["exit, create nothing"]
  look -->|"there"| start["supervisor binds supervisor.sock<br/>keeps its device and inode"]
  start --> wait["serves runs"]
  wait --> event["an entry of its directory changes<br/>(inotify, Linux)"]
  wait --> tick["minute check<br/>(every platform)"]
  event --> check{"does supervisor.sock still<br/>name the bound file?"}
  tick --> check
  check -->|"yes"| wait
  check -->|"no: removed, directory removed,<br/>or a successor's socket"| stop["refuse new runs;<br/>a run in progress ends"]
  stop --> workers["close each worker's channel,<br/>reap it"]
  workers --> exit["exit, leaving supervisor.sock<br/>and supervisor.json in place"]
```

## Why

A test that gives the CLI a home of its own, such as the task-store test of
Putnami Cloud's `ci-runner` image, starts a supervisor and a worker under that
home and then removes it. Before this, the two stayed up for their idle
bounds, an hour for the worker and three for the supervisor, and each run of
the tests added two. A client finds a supervisor only through its socket, so
one whose socket is gone serves nothing: what it holds is memory no run will
read.

A supervisor that removed a successor's socket on its way out would make the
successor unreachable too, so the removal checks the socket's identity first.

## What would reopen it

A way for a client to find a supervisor other than its socket's path, such as
an abstract socket or a registry of supervisors.
