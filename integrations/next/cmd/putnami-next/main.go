// Command putnami-next is the runtime of @putnami/next: the stack core run
// with the Next.js profile and detector, the run-script command its steps
// run, the adoption task that moves an app at the workspace root, the workspace sync task that writes each app's putnami.json, and the
// check that fails when one is stale.
package main

import (
	"fmt"
	"io"
	"os"

	"go.putnami.dev/integrations/next"
	"go.putnami.dev/sdk/extension/cli"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, func(jobs map[string]cli.JobFunc) {
		cli.RunSubcommand(jobs, cli.WithSkipEmptyProject(false))
	}))
}

// run dispatches one invocation and returns the exit code. A control call's
// stdout carries exactly one document, so errors go to stderr.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, runJobs func(map[string]cli.JobFunc)) int {
	stack, err := next.Stack()
	if err == nil {
		err = stack.Entrypoint(args, stdin, stdout, func(jobs map[string]cli.JobFunc) {
			jobs[next.SyncJob] = next.RunSync
			jobs[next.CheckJob] = next.RunCheck
			jobs[next.AdoptJob] = next.RunAdoptRoot
			runJobs(jobs)
		})
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", next.ExtensionName, err)
		return 1
	}
	return 0
}
