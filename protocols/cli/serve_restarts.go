package cli

import (
	"os"
	"strings"
)

// ServeRestartsEnv names the environment variable a CLI sets on the process of
// a serve step it runs inside its watch loop, with the value
// ServeRestartsWatch. The loop restarts that step after every change it sees,
// and runs the step's generation again first, so a step that reads the
// variable starts its program once and runs no file watcher of its own: a
// second watcher would restart the program a second time after the same
// change, and the loop would then stop the program that watcher started.
//
// The variable is execution-only, like ParentSessionEnv: it reaches the serve
// step's process environment and never a job context document, a task
// parameter or a cache key. A serve the CLI runs outside its watch loop, such
// as one run with --no-watch, does not receive it, and its own watch flag
// decides as before.
const ServeRestartsEnv = "PUTNAMI_SERVE_RESTARTS"

// ServeRestartsWatch is the value of ServeRestartsEnv that hands every restart
// of a serve step to the CLI's watch loop.
const ServeRestartsWatch = "watch"

// ServeRestartedByWatch reports whether the current process is a serve step
// whose restarts the CLI's watch loop owns.
func ServeRestartedByWatch() bool {
	return strings.TrimSpace(os.Getenv(ServeRestartsEnv)) == ServeRestartsWatch
}
