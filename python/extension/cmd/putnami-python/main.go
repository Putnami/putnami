// Command putnami-python is the unified entry point for all Python extension jobs.
// It dispatches to subcommands: workspace-install, lint-format, lint-check, test, serve.
//
// Usage:
//
//	putnami-python <command> [flags]
//
// Commands:
//
//	workspace-install  Sync UV workspace and lock dependencies
//	workspace-sync     Align pyproject.toml identities with resolved project names
//	lint-format        Format Python code with ruff
//	lint-check         Check Python code with ruff
//	test               Run Python tests with pytest
//	serve              Serve a Python application with hot-reload
//	run                Run a Python workload once and forward its exit code
//	package-docker     Assemble the OCI image of an application
//	publish-docker     Push the image of an application to its registry
package main

import (
	"fmt"
	"io"
	"os"

	"go.putnami.dev/python/extension/internal/jobs"
	"go.putnami.dev/sdk/extension/cli"
	"go.putnami.dev/sdk/extension/imageload"
	"go.putnami.dev/sdk/extension/runtimeinfo"
)

func commandHandlers() map[string]cli.JobFunc {
	return map[string]cli.JobFunc{
		"workspace-install": jobs.WorkspaceInstall,
		"workspace-sync":    runWorkspaceSync,
		"deps-upgrade":      jobs.DepsUpgrade,
		"lint-format":       jobs.LintFormat,
		"lint-check":        jobs.LintCheck,
		"test":              jobs.Test,
		"serve":             jobs.Serve,
		"run":               jobs.Run,
		"package-docker":    jobs.PackageDocker,
		"publish-docker":    jobs.PublishDocker,

		// The load into the local Docker daemon is its own uncached step, so a
		// cache hit of package-docker still loads the image.
		"package-docker-load": imageload.Run,
	}
}

func runEntrypoint(
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	runSubcommands func(map[string]cli.JobFunc),
) error {
	if handled, err := runtimeinfo.HandleFromManifest(args, stdout, pythonExtensionName); handled {
		return err
	}

	// The workspace probe is a reserved CONTROL call, not a job: core spawns it
	// with one request on stdin and expects one result document on stdout, with
	// no job context and no result file. It is handled beside the runtime
	// handshake, before cli.RunSubcommand, because that dispatcher would demand
	// a --putnamiContext the probe deliberately does not have. A failure returns
	// an error and writes nothing to stdout, so core sees "no result document"
	// rather than a partial answer it might merge.
	if handled, err := handleWorkspaceProbe(args, stdin, stdout); handled {
		if err != nil {
			return fmt.Errorf("workspace-probe: %w", err)
		}
		return nil
	}

	// The toolchain-resolve call is a reserved control call too, with the
	// probe's transport: one request on stdin, one result document on stdout,
	// and nothing on stdout when it fails.
	if handled, err := handleToolchainResolve(args, stdin, stdout); handled {
		if err != nil {
			return fmt.Errorf("toolchain-resolve: %w", err)
		}
		return nil
	}

	runSubcommands(commandHandlers())
	return nil
}

func main() {
	err := runEntrypoint(os.Args[1:], os.Stdin, os.Stdout, func(commands map[string]cli.JobFunc) {
		cli.RunSubcommand(commands, cli.WithSkipEmptyProject(false))
	})
	if err != nil {
		// Human output goes to stderr, never stdout: a control call's stdout
		// carries exactly one result document, and a message printed there
		// would make the caller reject a well-formed answer as trailing data.
		fmt.Fprintf(os.Stderr, "putnami-python: %v\n", err)
		os.Exit(1)
	}
}
