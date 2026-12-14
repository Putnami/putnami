// Command putnami-dev is the runtime of the @putnami/dev extension.
//
// Usage:
//
//	putnami-dev __putnami runtime-info          (the runtime handshake)
//	putnami-dev version get [flags]             (putnami version get)
//	putnami-dev version notes [flags]           (putnami version notes)
//	putnami-dev version tag [flags]             (putnami version tag)
//	putnami-dev serve up [flags]                (putnami serve, its supervisor)
//	putnami-dev qualify run <project> [flags]   (putnami qualify <project>)
//	putnami-dev validate version-pins [flags]   (the version pin step of putnami validate)
//
// It answers the runtime handshake, serves the version and qualify commands,
// supervises `putnami serve` (serve-up, the supervisor its serve verb names),
// runs the version pin check, the one workspace-once step of the validate
// command it declares, and refuses every other invocation. putnami launches each command
// as an interactive subcommand in the workspace root and appends
// --putnamiContext <file>; the command reads the output mode, --dry-run, the
// output flags (--verbose, --quiet, --no-color), the workspace membership and
// the warnings of putnami's workspace load from that job context, and serve-up
// the projects it supervises. serve-up and qualify start each member of a
// composition as a serve run of the putnami executable that
// launched them, which putnami names in PUTNAMI_CLI_EXECUTABLE. The
// development verbs the manifest declares run in the language extensions,
// never here.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/cli"
	"go.putnami.dev/sdk/extension/resultv2"
	"go.putnami.dev/sdk/extension/runtimeinfo"

	"go.putnami.dev/tooling/dev/internal/compose"
	"go.putnami.dev/tooling/dev/internal/host"
	"go.putnami.dev/tooling/dev/internal/parent"
	"go.putnami.dev/tooling/dev/internal/qualify"
	"go.putnami.dev/tooling/dev/internal/version"
)

// extensionName must equal the manifest's name: core compares the runtime
// handshake against the manifest that declared the runtime.
const extensionName = "@putnami/dev"

// contextFlag is the flag putnami appends to every launch, followed by the
// path of the job context file.
const contextFlag = "--putnamiContext"

// versionRemedy names the launch that opens the host channel, for a version
// command that runs without one.
const versionRemedy = "this command needs an interactive launch by putnami, which opens the host channel it reads the version lines through; run `putnami version %s`"

// run is main with its process dependencies passed in. It returns the exit
// code.
func run(args []string, stdout, stderr io.Writer) int {
	handled, err := runtimeinfo.HandleFromManifest(args, stdout, extensionName)
	if err != nil {
		fmt.Fprintf(stderr, "putnami-dev: %v\n", err)
		return 1
	}
	if handled {
		return 0
	}
	contextFile := contextPath(args)
	args = withoutContext(args)
	switch {
	case len(args) >= 2 && args[0] == "version" && slices.Contains([]string{"get", "notes", "tag"}, args[1]):
		return runVersion(args[1], args[2:], contextFile, stdout, stderr)
	case len(args) >= 2 && args[0] == "serve" && args[1] == "up":
		return runWorkload(compose.CommandPath, args[2:], contextFile, stdout, stderr, func(launch workloadLaunch) int {
			if launch.supervisor == nil {
				return resultv2.EmitWithWarnings(stdout, stderr, launch.output, compose.CommandPath, "", nil,
					errors.New("serve-up needs the supervisor launch of `putnami serve`, whose job context names the projects it serves; run `putnami serve`"),
					launch.warnings)
			}
			return compose.Run(compose.Request{
				Ctx: launch.ctx, Workspace: launch.workspace, Args: launch.args, Output: launch.output,
				Selection: compose.Selection{
					Serveable:      launch.supervisor.Serveable,
					Selected:       launch.supervisor.Selected,
					Excluded:       launch.supervisor.Excluded,
					WholeWorkspace: launch.wholeWorkspace,
				},
				Profile:     launch.profile,
				NoCache:     launch.noCache,
				FailOnDrift: launch.failOnDrift,
				Flags:       launch.serveFlags,
				Executable:  launch.executable, Verbose: launch.verbose, Quiet: launch.quiet, NoColor: launch.noColor,
				Warnings: launch.warnings, Stdout: stdout, Stderr: stderr,
			})
		})
	case len(args) >= 2 && args[0] == "qualify" && args[1] == "run":
		return runWorkload(qualify.CommandPath, args[2:], contextFile, stdout, stderr, func(launch workloadLaunch) int {
			return qualify.Run(qualify.Request{
				Ctx: launch.ctx, Workspace: launch.workspace, Args: launch.args, Output: launch.output,
				Executable: launch.executable, Verbose: launch.verbose, Quiet: launch.quiet, NoColor: launch.noColor,
				Warnings: launch.warnings, Stdout: stdout, Stderr: stderr,
			})
		})
	case len(args) >= 2 && args[0] == "validate" && args[1] == "version-pins":
		// The task launches the step as a job: the SDK runner reads its flags
		// and the --putnamiContext pair from os.Args, without the two words.
		jobArgs := append([]string{os.Args[0]}, args[2:]...)
		if contextFile != "" {
			jobArgs = append(jobArgs, contextFlag, contextFile)
		}
		os.Args = jobArgs
		cli.Run(runVersionPinsValidate, cli.WithSkipEmptyProject(false))
		return 0
	}
	fmt.Fprintln(stderr, "putnami-dev: unknown invocation; this runtime answers the Putnami runtime handshake, the version get, notes and tag, serve up and qualify run commands, and the validate version-pins job")
	return 2
}

// cliExecutableEnv names the putnami executable that launched an interactive
// command. A composition starts its members' serve runs with it.
const cliExecutableEnv = "PUTNAMI_CLI_EXECUTABLE"

// workloadLaunch is what an interactive serve-up or qualify launch reads from
// putnami before the command runs.
type workloadLaunch struct {
	// ctx ends once the putnami process that launched the command is gone
	// (parent.Watch), which cancels the command as a terminal signal does.
	ctx context.Context
	// args are the user's arguments after the subcommand.
	args []string
	// output is the output mode putnami resolved.
	output protocolcli.OutputMode
	// verbose, quiet and noColor are the --verbose (or --debug), --quiet and
	// --no-color the user typed, which putnami consumed as its own flags.
	verbose bool
	quiet   bool
	noColor bool
	// warnings are the warnings of putnami's workspace load, which it already
	// wrote on stderr unless --quiet; every result envelope the command writes
	// carries them.
	warnings []protocolcli.WorkspaceWarning
	// workspace is the workspace membership the job context carries.
	workspace *compose.Workspace
	// executable is the absolute path of the putnami executable.
	executable string
	// supervisor names the projects a supervisor launch supervises; nil on
	// any other launch. wholeWorkspace reports that the invocation named no
	// selector, and profile is the deployment profile putnami resolved.
	supervisor     *job.Supervisor
	wholeWorkspace bool
	profile        string
	noCache        bool
	failOnDrift    bool
	// serveFlags are serve-up's own flags as putnami resolved them into the
	// job context's params.
	serveFlags *compose.ServeFlags
}

// runWorkload reads a serve-up or qualify launch, then runs the command. It
// takes the host channel out of the environment first, so no serve run the
// command starts inherits it. A launch that names no job context, no
// workspace membership or no absolute putnami executable is refused before
// anything starts. The command runs under a watch of its parent: a putnami
// killed outright signals nothing, so its loss cancels the command, which then
// tears its composition down as it does on a terminal signal.
func runWorkload(command string, args []string, contextFile string, stdout, stderr io.Writer, run func(workloadLaunch) int) int {
	_ = host.Take("").Close()
	if contextFile == "" {
		fmt.Fprintf(stderr, "putnami: %s needs the job context of an interactive launch by putnami; run `putnami %s <project>`\n", command, command)
		return protocolcli.ExitFailure
	}
	launchContext, err := job.ParseFile(contextFile)
	if err != nil {
		fmt.Fprintf(stderr, "putnami: %s: %v\n", command, err)
		return protocolcli.ExitFailure
	}
	launch := workloadLaunch{
		args:           args,
		output:         protocolcli.OutputMode(launchContext.Params.String("output")),
		verbose:        launchContext.Params.Bool("verbose", false),
		quiet:          launchContext.Params.Bool("quiet", false),
		noColor:        !launchContext.Params.Bool("color", true),
		warnings:       launchContext.WorkspaceWarnings,
		supervisor:     launchContext.Supervisor,
		wholeWorkspace: launchContext.Selection != nil && launchContext.Selection.Mode == job.SelectionModeAll,
		profile:        launchContext.Params.String("profile"),
		noCache:        launchContext.Params.Bool("no-cache", false),
		failOnDrift:    launchContext.Params.Bool("fail-on-drift", false),
	}
	if launch.supervisor != nil {
		launch.serveFlags = serveFlagsOf(launchContext.Params)
	}
	launch.workspace, launch.executable, err = readWorkloadLaunch(command, launchContext)
	if err != nil {
		return resultv2.EmitWithWarnings(stdout, stderr, launch.output, command, "", nil, err, launch.warnings)
	}
	ctx, stop := parent.Watch(context.Background())
	defer stop()
	launch.ctx = ctx
	return run(launch)
}

// serveFlagsOf reads serve-up's own flags from the job context's params, which
// putnami resolved with the framework's boolean vocabulary.
func serveFlagsOf(params job.Params) *compose.ServeFlags {
	flags := &compose.ServeFlags{}
	if _, set := params["reset-databases"]; set {
		reset := params.Bool("reset-databases", false)
		flags.ResetDatabases = &reset
	}
	if _, set := params["watch"]; set {
		watch := params.Bool("watch", true)
		flags.Watch = &watch
	}
	if _, set := params["port"]; set {
		port := params.String("port")
		flags.Port = &port
	}
	if _, set := params["ready-timeout"]; set {
		timeout := params.String("ready-timeout")
		flags.ReadyTimeout = &timeout
	}
	return flags
}

// readWorkloadLaunch returns the workspace membership and the putnami
// executable of a launch.
func readWorkloadLaunch(command string, launchContext *job.Context) (*compose.Workspace, string, error) {
	if len(launchContext.WorkspaceProjects) == 0 {
		return nil, "", fmt.Errorf("%s: the job context carries no workspace membership; run `putnami %s <project>` in a workspace", command, command)
	}
	ws, err := compose.NewWorkspace(launchContext.WorkspaceRoot, wsproto.Load(launchContext.WorkspaceRoot), launchContext.WorkspaceProjects)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", command, err)
	}
	executable := os.Getenv(cliExecutableEnv)
	if executable == "" || !filepath.IsAbs(executable) {
		return nil, "", errors.New(command + ": " + cliExecutableEnv + " names no absolute putnami executable to start the serve runs with; run `putnami " + command + " <project>`")
	}
	return ws, executable, nil
}

// contextIndex returns the index of the last --putnamiContext <file> pair,
// or -1 when args has none.
func contextIndex(args []string) int {
	for i := len(args) - 2; i >= 0; i-- {
		if args[i] == contextFlag {
			return i
		}
	}
	return -1
}

// contextPath returns the file of the last --putnamiContext <file> pair, or
// "" when args has none.
func contextPath(args []string) string {
	if i := contextIndex(args); i >= 0 {
		return args[i+1]
	}
	return ""
}

// withoutContext returns args without the last --putnamiContext <file> pair.
func withoutContext(args []string) []string {
	if i := contextIndex(args); i >= 0 {
		return append(append([]string{}, args[:i]...), args[i+2:]...)
	}
	return args
}

// runVersion runs `putnami version <sub>` in the workspace root, which is the
// working directory putnami launches the command in. It takes the host
// channel out of the environment before it starts any process. SIGINT and
// SIGTERM cancel the run.
func runVersion(sub string, args []string, contextFile string, stdout, stderr io.Writer) int {
	channel := host.Take(fmt.Sprintf(versionRemedy, sub))
	defer func() { _ = channel.Close() }()
	command := version.Command{Host: channel, Stdout: stdout, Stderr: stderr}
	if contextFile != "" {
		launch, err := job.ParseFile(contextFile)
		if err != nil {
			fmt.Fprintf(stderr, "version %s: %v\n", sub, err)
			return protocolcli.ExitFailure
		}
		command.Output = protocolcli.OutputMode(launch.Params.String("output"))
		command.DryRun = launch.Params.Bool("dry-run", false)
	}
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "version %s: %v\n", sub, err)
		return protocolcli.ExitFailure
	}
	command.Root = root
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch sub {
	case "get":
		return command.Get(ctx, args)
	case "notes":
		return command.Notes(ctx, args)
	}
	return command.Tag(ctx, args)
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
