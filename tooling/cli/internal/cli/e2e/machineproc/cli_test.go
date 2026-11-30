package machineproc_test

import (
	"context"

	"go.putnami.dev/tooling/cli/internal/cli"
	"go.putnami.dev/tooling/cli/internal/extension"
)

// cliArg makes the test binary the CLI, in a process of its own: it runs the
// arguments that follow as a command.
const cliArg = "__cli"

// testRoles are the roles the test binary plays when its first argument names
// one: TestMain runs the role with the arguments that follow, and exits with
// the code it returns. A file adds its own roles from init.
var testRoles = map[string]func(args []string) int{cliArg: runCLI}

// runCLI runs args as the CLI does in its own process, and returns its exit
// code.
func runCLI(args []string) int {
	// No run starts the host's CLI to resolve a registry credential.
	extension.ResolveRegistryToken = func(string) (string, string) { return "", "" }
	app, err := cli.NewApp()
	if err != nil {
		return cli.ExitError
	}
	return app.Run(context.Background(), args)
}
