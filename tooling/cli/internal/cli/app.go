package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/artifactstore"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	extensionscmd "go.putnami.dev/tooling/cli/internal/commands/extensions"
	"go.putnami.dev/tooling/cli/internal/commands/lifecycle"
	"go.putnami.dev/tooling/cli/internal/engine"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/launch"
	"go.putnami.dev/tooling/cli/internal/machineproc"
	"go.putnami.dev/tooling/cli/internal/output"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/runnerprovider"
	"go.putnami.dev/tooling/cli/internal/sessionreporter"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/telemetry"
	"go.putnami.dev/tooling/cli/internal/useragent"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// Version is set at build time via -ldflags.
var Version = "dev"

// stderrIsTTY is replaceable in tests so the first-run telemetry notice can be
// exercised without depending on the test runner's file descriptors.
var stderrIsTTY = output.StderrIsTTY

// Exit codes. The taxonomy is owned by go.putnami.dev/protocol/cli — the
// single source of truth shared with the extension SDK and cloud's cli-core.
// These package-local names alias the canonical constants so the many existing
// call sites need not change:
//
//	ExitError          → Failure (1): a job failed, or an unexpected error.
//	ExitUsage          → Usage   (2): bad invocation, no match, validation.
//	ExitAuth           → Auth    (3): authentication/authorization failed.
//	ExitAPI            → API      (4): a remote/upstream API call failed.
//	ExitSignalReceived → Signal (130): interrupted by a signal.
const (
	ExitSuccess        = protocolcli.ExitSuccess
	ExitError          = protocolcli.ExitFailure
	ExitUsage          = protocolcli.ExitUsage
	ExitAuth           = protocolcli.ExitAuth
	ExitAPI            = protocolcli.ExitAPI
	ExitSignalReceived = protocolcli.ExitSignal
)

// App is the root CLI application.
type App struct{}

// NewApp creates a new App instance.
func NewApp() (*App, error) {
	useragent.SetVersion(Version)
	telemetry.SetCLIVersion(Version)
	return &App{}, nil
}

// registerArtifactRoot registers the workspace as a root of the machine-global
// artifact store, so its GC never evicts the CLI and extensions this workspace
// links to, and keeps the running binary warm. Best-effort: a failure only costs
// that protection.
func registerArtifactRoot(wsRoot string) {
	if wsRoot == "" {
		return
	}
	artifacts := artifactstore.New(store.ResolveArtifactStoreRoot(wsRoot))
	_ = artifacts.RegisterWorkspace(wsRoot)
	if self, err := os.Executable(); err == nil {
		artifacts.TouchExecutable(self)
	}
}

// recordHostHookRepository records the workspace's repository as one the
// host-hook relay serves: the person ran Putnami there, so its
// code already ran. A hosted run, or one in CI, records nothing, and a failure
// only leaves the relay refusing the repository.
func recordHostHookRepository(wsRoot string) {
	if wsRoot == "" || runcredential.Hosted() || hostHookCI(os.Getenv("CI")) {
		return
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		_ = launch.RecordHostHookRepository(home, wsRoot)
	}
}

// hostHookCI reads CI the way the hook writer reads it: 1, true, yes or on.
func hostHookCI(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// Run executes the CLI with the given arguments.
func (a *App) Run(ctx context.Context, args []string) int {
	// The release-set coordinator invokes the already-authoritative executable,
	// so its private child transport is captured before even considering another
	// pin relaunch. This removes the bearer and marker before any workspace-owned
	// setup or subprocess can observe them.
	ctx, providerChild := captureEarlyReleaseSetProviderCapability(ctx)

	if err := enterProcess(args); err != nil {
		printCommandError(os.Stderr, err)
		return ExitUsage
	}

	// An agent host's hook runs the relay. It is served before
	// anything reads the workspace of this process's directory: the host may
	// have started it in a stale checkout, whose pin, extensions and bindings
	// must not serve the event. The relay hands the event to the workspace of
	// its cwd, whose own launcher then follows that workspace's pin.
	if !providerChild && len(args) > 0 && args[0] == launch.HostHookCommand {
		return launch.RunHostHook(ctx, args[1:], launch.ProcessHostHookEnv())
	}

	// Load config early for alias resolution
	cwd, _ := os.Getwd()
	wsRoot, _ := workspace.FindRoot(cwd)

	// The reporter selections and tokens leave the environment before any
	// process can inherit it: the bootstrap provider below, and the host-keyed
	// credential seam a pinned CLI's download asks on a run without the run
	// credential, which starts a CLI that loads the workspace's path extensions
	// (extension.AuthorizeRegistryRequestWithCLI). The relaunch hands the
	// captured entries to the pinned CLI alone, which captures them again.
	ctx = sessionreporter.Capture(ctx)

	// A hosted run, or one that enables the install provider, downloads the
	// pinned CLI and the lock-pinned extensions through the credential provider
	// of the user scope. The workspace's own provider is installed after the
	// parse, too late for those downloads. The bootstrap provider serves them
	// only, and ends before the relaunch execs and before the workspace's
	// provider is installed.
	boot := openBootstrapProvider(ctx, args, wsRoot, providerChild, os.Stderr)
	defer boot.close()

	// Re-exec into the workspace-pinned CLI when the running binary isn't it, so
	// putnami and putnamiw run one engine. On a successful
	// relaunch under Unix this call does not return.
	//
	// A pin is fail-closed: when the workspace pins a CLI this process could not
	// become, the run stops here rather than silently proceeding as a different
	// engine. The error names the recovery command, and is printed in human form
	// on stderr because it precedes output-mode resolution — nothing downstream,
	// including the parse, has run yet.
	//
	// A SOURCE WORKSPACE — one whose lock records `cli.source: "workspace"` —
	// is fail-closed too, for the mirror reason: it builds its own
	// engine, so there is no published binary to relaunch into and the only
	// acceptable binary is one built from that tree. `./putnamiw` proves that with
	// PUTNAMI_FROM_SOURCE plus PUTNAMI_FROM_SOURCE_KEY, the session's pin on the
	// content-keyed store blob it selected; anything else stops here with a hard
	// error naming `./putnamiw <this command>`. A Go test binary is accepted,
	// because `go test` produced it from that same tree.
	//
	// CLI-management invocations (`pin`, `cli list/use`, `upgrade
	// --from-source`) are exempt: they must run as the invoked binary so the
	// pinned engine can be changed or self-hosted from source even when it is
	// broken or predates the command/flag. That exemption is the way out of
	// every failure below; PUTNAMI_NO_RELAUNCH is the additional way out of a
	// broken PUBLISHED pin, and deliberately does not apply to a source
	// workspace.
	if !providerChild && !launch.IsExemptInvocation(args) {
		if err := launch.Relaunch(ctx, wsRoot, args, boot.launchBootstrap(), sessionreporter.Captured(ctx)...); err != nil {
			printCommandError(os.Stderr, err)
			return exitCodeForError(err)
		}
	}
	registerArtifactRoot(wsRoot)
	recordHostHookRepository(wsRoot)
	// Capture capability transports only after a possible pinned-CLI relaunch:
	// exec must carry them into the authoritative process. From this point on the
	// process environment is clean before artifact setup, extension discovery,
	// bootstrap, hooks, probes, cache providers, or repository jobs can spawn.
	if !providerChild {
		ctx = scheduler.CaptureProcessCapabilities(ctx)
	}
	// The credential-provider choice holds for this process; nothing it
	// starts inherits the variable.
	providersEnv := takeProvidersEnv()
	providerMode, err := scheduler.ValidateReleaseSetProviderInvocation(ctx, args)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: %v\n", err)
		return ExitUsage
	}
	launchedFromPin := launch.ConsumeLaunched()

	// A machine worker answers a run of a request it decided answerable with
	// what the held run's App.Run loaded before it dispatched: it then opens
	// no index, loads no configuration and discovers no extension
	// (takeHeldDispatch).
	held := takeHeldDispatch(wsRoot, args)

	// The configuration this process loads before a run (the workspace
	// configuration, and the projects that extension discovery names) is read
	// through the workspace's file index, read-only: this process does not yet
	// know whether its run may write. A file it reads rather than answers is
	// recorded by the index of a run that records (engine, fileindex.Adopt).
	// A held dispatch reuses the read-only index the held run opened, which
	// answers a file only while its stat is the recorded one.
	var index *fileindex.Index
	if wsRoot != "" {
		if held != nil && held.index != nil {
			index = held.index
		} else {
			index = fileindex.OpenReadOnly(fileindex.Path(wsRoot), fileindex.ExecutableIdentity())
		}
		restoreIndex := fileindex.Use(index)
		defer restoreIndex()
		defer wsproto.UseConfigReader(fileindex.ReadFile)()
	}

	var cfg *wsproto.Config
	if held != nil {
		cfg = held.cfg
	} else {
		cfg = wsproto.Load(wsRoot)
	}

	// A runner provider launched this process to execute a bound portable
	// request. The typed request is the only invocation authority: it
	// is consumed here, after the pinned-CLI relaunch and before any argv parse.
	if requestPath := os.Getenv(runnerprovider.BoundRequestEnv); requestPath != "" {
		return a.runBoundRequest(ctx, wsRoot, cfg, args, requestPath, providersEnv, boot)
	}

	// The bootstrap provider serves the lock-pinned extension downloads that
	// discovery below, or a structured command's install, would start, and ends
	// before the workspace's provider is installed.
	//
	// Discover extensions when the first argument might be an extension-owned
	// command group (e.g. "putnami cloud login"). Skip discovery for help/
	// version/flag-only invocations and for built-in commands so simple paths
	// stay fast.
	var extensions []*extension.ExtensionDescription
	var extensionGroups map[string]bool
	var probes map[string]string
	if held != nil {
		boot.close()
		extensions, extensionGroups = held.extensions, held.groups
	} else {
		boot.ensureArtifactsAndClose(ctx, wsRoot, cfg, bootstrapEnsuresArtifacts(wsRoot, providerMode))
		// What a worker may hold is witnessed before discovery reads it.
		probed := func() map[string]string { return nil }
		if machineproc.KeepsDispatch(wsRoot) {
			probed = extension.WitnessProbes(machineproc.Witness)
		}
		extensions, extensionGroups = discoverDispatchExtensions(ctx, args, wsRoot, cfg, providerMode)
		probes = probed()
	}
	loaded := held
	if loaded == nil {
		loaded = loadedDispatch(wsRoot, args, index, cfg, extensions, extensionGroups, probes)
	}

	aliases, aliasWarnings := processAliases(cfg, providerMode, extensions)
	parsed := parseArgs(args, aliases, extensionGroups)
	// The authoritative engine of this command is this process: the worker of
	// its build may run it instead, warm. Anything the machine
	// process does not serve runs here as before.
	if !providerChild && !providerMode && servesThroughMachine(parsed, aliases, extensionGroups) {
		if code, served := machineproc.Serve(ctx, args); served {
			return code
		}
	}
	if providerMode && !extensionGroups[parsed.Commands[0]] {
		iox.Fprintf(os.Stderr, "putnami: internal release-set provider command group is unavailable\n")
		return ExitUsage
	}

	if parsed.Global.Version {
		mode, err := protocolcli.ResolveOutputMode(parsed.Global.Output, parsed.Global.JSON)
		if err != nil {
			iox.Fprintf(os.Stderr, "putnami: %v\n", err)
			return ExitUsage
		}
		if mode.IsStructured() {
			result := protocolcli.NewResultV2("version", map[string]any{
				"version":                  Version,
				"launchedFromWorkspacePin": launchedFromPin,
			}, nil)
			code, writeErr := protocolcli.WriteResultV2(os.Stdout, mode, result)
			if writeErr != nil {
				iox.Fprintf(os.Stderr, "putnami: write version result: %v\n", writeErr)
				return ExitError
			}
			return code
		}
		if launchedFromPin {
			iox.Fprintf(os.Stdout, "putnami %s (launched from workspace pin)\n", Version)
		} else {
			iox.Fprintf(os.Stdout, "putnami %s\n", Version)
		}
		return ExitSuccess
	}

	// A root that left the core is refused here, before help, the workspace
	// bootstrap and planning, unless an extension declares it. So is a
	// subcommand that left a command word the core still answers.
	if len(parsed.Commands) > 0 {
		if err := refuseRemovedCoreRoot(parsed.Commands[0], extensionGroups, extensions); err != nil {
			printCommandError(os.Stderr, err)
			return exitCodeForError(err)
		}
		if err := refuseRemovedCoreSubcommand(parsed.Commands[0], typedSubcommand(parsed)); err != nil {
			printCommandError(os.Stderr, err)
			return exitCodeForError(err)
		}
	}

	if parsed.Global.Help {
		return printRequestedHelp(ctx, parsed, wsRoot, cfg, extensions, extensionGroups)
	}

	// The single parse-and-validation pass reports here, after
	// the help and version shortcuts so both keep working on a malformed
	// invocation. A usage error is exit 2 with the message on stderr; the
	// alias notices ride along on stderr and never block the run.
	if parsed.Err != nil {
		printCommandError(os.Stderr, parsed.Err)
		return exitCodeForError(parsed.Err)
	}
	if len(parsed.Commands) == 0 {
		printHelp(wsRoot, cfg, parsed.Global.All)
		return ExitSuccess
	}
	printParseWarnings(os.Stderr, parsed.Global, aliasWarnings)

	// Resolve --output / --json into a single canonical output mode, validating
	// the value and rejecting a --json/--output conflict. Done once here so every
	// downstream path (structured, job, extension) sees the resolved value.
	resolvedOutput, err := protocolcli.ResolveOutputMode(parsed.Global.Output, parsed.Global.JSON)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: %v\n", err)
		return ExitUsage
	}
	parsed.Global.Output = string(resolvedOutput)

	// Resolve the deployment profile (--profile flag > PUTNAMI_PROFILE > workspace
	// config > dev) once here, before dispatch, so every downstream path — job
	// commands, structured commands, and extension commands — reads the same
	// value off parsed.Global. A value outside dev|test|production is a hard usage
	// error.
	if err := resolveProfile(&parsed.Global, cfg); err != nil {
		iox.Fprintf(os.Stderr, "putnami: %v\n", err)
		return ExitUsage
	}
	// Resolve cache authority once, before hooks or bootstrap can mutate state.
	// Extension-owned command groups defer this until their flat job command is
	// known; built-in structured commands do not use the remote job cache.
	if err := resolveCommandCacheTrust(&parsed.Global, cfg, extensions, parsed.Commands, extensionGroups); err != nil {
		iox.Fprintf(os.Stderr, "putnami: %v\n", err)
		return ExitUsage
	}
	// A run that may publish reads its bound commit's ancestry now, before the
	// provider starts and before the bootstrap or an install runs repository
	// code that could rewrite refs; its engine run reuses that snapshot
	// (engine.CaptureAncestry).
	ctx = engine.CaptureAncestry(ctx, wsRoot, ancestryCommands(parsed, extensions, extensionGroups), nil, extensions...)
	// Resolve --cpu-policy and --providers, and start the credential provider
	// for the purposes the invocation enabled. From here on, bootstrap,
	// installs, extension commands and jobs download through it. Downloads
	// before the parse (lock materialization for dispatch) keep their
	// host-keyed credential, because the flag is not known yet. On a hosted
	// run they ask no host-keyed credential: the user scope's provider serves
	// them or they go out without one (extension.AuthorizeRegistryRequest).
	stopProviders, code := resolveExecutionPolicy(&parsed.Global, cfg, parsed.Commands, wsRoot, extensions, providersEnv)
	if code != ExitSuccess {
		return code
	}
	defer stopProviders()
	// Analysis-oriented reads need the exact locked extension manifests, tools
	// and documentation even in a fresh worktree. This narrow preparation never
	// invokes the full install lifecycle; failures degrade to the core local
	// answer.
	ctx = withInvocationReadPreparation(ctx, wsRoot, cfg, parsed)

	// First-use workspace bootstrap: a fresh checkout, a new worktree, or
	// a CI runner may have no installed workspace state yet, so the first
	// arbitrary command (build, test, or an extension command like "cloud ...")
	// would run before extension-local state (dependencies, Cloud link/cache,
	// registry token recipes) is restored. Lazily run `putnami install` when the
	// recorded install state is missing or stale. Built-in structured commands
	// (install, deps, ...) are excluded — they restore workspace state on their
	// own — and the guard is inert under --plan/--dry-run. It is best-effort on
	// a local run; a hosted run stops here when the install fails.
	bootstrapGlobal := parsed.Global
	engine.ApplyEnvOverrides(&bootstrapGlobal, cfg)
	// An --impacted selection counts the changes the operator made, not the
	// lockfile the implicit install below writes: record the tree first.
	ctx = workspace.CaptureRunStart(ctx, wsRoot, bootstrapGlobal.Impacted)
	// A hosted job command reads the remote cache through one provider, and
	// hands its reporters the run credential, which the bootstrap starts
	// before the implicit install's first repository code.
	hostedCache, hostedReporters := &engine.HostedRemoteCache{}, &engine.HostedReporters{}
	defer closeHostedHolders(hostedCache, hostedReporters)
	// A subcommand that declares workspaceState none reads no installed
	// state, so it answers without the install and the client restore.
	// A machine worker's settling run installs nothing.
	if !providerMode && wsRoot != "" && !isStructuredCommand(parsed.Commands[0]) && !machineproc.Settling() &&
		!readsNoWorkspaceState(parsed, wsRoot, extensions, extensionGroups) {
		if err := lifecycle.EnsureWorkspaceBootstrap(ctx, wsRoot, cfg, lifecycle.BootstrapOptions{
			Command:    parsed.Commands[0],
			Subcommand: parsed.Subcommand,
			Output:     bootstrapGlobal.Output,
			Display:    bootstrapLifecycleDisplay(bootstrapGlobal),
			// The implicit install's workspace-install pass runs through the same
			// engine adapter every explicit lifecycle command uses.
			// Bootstrap picks its OWN human writer from Output — stderr under a
			// structured mode — so it takes the runner alone, not a lifecycleEnv.
			RunJob:               RunWorkspaceJob,
			Plan:                 bootstrapGlobal.Plan,
			DryRun:               bootstrapGlobal.DryRun,
			BeforeRepositoryCode: startHostedHoldersOfJobCommand(hostedCache, hostedReporters, parsed, extensionGroups, wsRoot, cfg),
			// After a fresh worktree's install, the first-run pass restores its
			// generated clients through an ordinary cached engine run.
			RestoreClients: RestoreGeneratedClients,
		}); err != nil {
			return bootstrapFailureExit(ctx)
		}
	}

	// Extension-owned structured commands (e.g. "cloud login") are routed
	// before built-in structured commands so an extension can never shadow a
	// built-in by accident, but extension dispatch is checked first only when
	// the command name actually matches an extension group.
	if extensionGroups[parsed.Commands[0]] {
		return a.runExtensionStructuredCommand(
			ctx, parsed, cfg, wsRoot, extensions, os.Stdin, os.Stdout, os.Stderr,
		)
	}

	// Handle built-in structured commands
	if isStructuredCommand(parsed.Commands[0]) {
		return a.runStructuredCommand(ctx, parsed, cfg, wsRoot)
	}

	// Job commands require a workspace
	if wsRoot == "" {
		return noWorkspaceFound(os.Stderr)
	}

	// A job command's run leaves the worker what this App.Run loaded, which
	// the worker holds when it keeps the run.
	machineproc.KeepDispatch(wsRoot, loaded, held != nil)
	return a.runTerminalSession(ctx, cfg, parsed, wsRoot, hostedCache, hostedReporters, extensions...)
}

// bootstrapFailureExit is the exit code of a hosted run that its first-use
// install stopped: the interrupt code when a signal canceled the install, a
// failure otherwise.
func bootstrapFailureExit(ctx context.Context) int {
	if ctx.Err() != nil {
		return ExitSignalReceived
	}
	return ExitError
}

// ErrHostedExtensionCommand refuses an extension command group on a hosted
// run (runcredential.Flag), before anything starts. A hosted run supports job
// commands, such as build, and the built-in commands, such as install; the
// extension command itself runs without the flag, from a job that is not a
// hosted run.
var ErrHostedExtensionCommand = fmt.Errorf("an extension command group does not accept %s: "+
	"it resolves its remote cache after the workspace install ran repository code, and a hosted run starts its cache provider before that; "+
	"run a job command, such as build, or a built-in command, such as install, "+
	"or run the extension command without %s, from a job that is not a hosted run", runcredential.Flag, runcredential.Flag)

// refuseHostedWatch refuses, as a usage error, a hosted run whose commands
// watch: global.Watch, or a command whose resolved traits in extensions declare
// the serve workload, which the engine runs in watch mode by default
// (engine.ErrHostedWatch).
func refuseHostedWatch(hosted bool, global *GlobalFlags, extensions []*extension.ExtensionDescription, commands []string) error {
	serves := slices.ContainsFunc(commands, func(command string) bool {
		return scheduler.CommandWorkload(extensions, command) == extension.WorkloadServe
	})
	if !hosted || !global.Watch && !serves {
		return nil
	}
	return cmderr.Classify(engine.ErrHostedWatch, cmderr.ErrUsage)
}

// closeHostedHolders closes the reporters, then the remote cache provider,
// that a hosted job command started and its run did not adopt.
func closeHostedHolders(cache *engine.HostedRemoteCache, reporters *engine.HostedReporters) {
	reporters.Close()
	cache.Close()
}

// printRequestedHelp prints the help --help asks for and returns the exit
// code: the manual or Markdown form, the help of an extension command group,
// of a built-in command or of a job command, or the top-level help.
func printRequestedHelp(
	ctx context.Context,
	parsed *ParsedArgs,
	wsRoot string,
	cfg *wsproto.Config,
	extensions []*extension.ExtensionDescription,
	extensionGroups map[string]bool,
) int {
	switch {
	case parsed.Global.HelpMan:
		printHelpMan(os.Stdout, newHelpScope(wsRoot, cfg))
	case parsed.Global.HelpMD:
		printHelpMarkdown(os.Stdout, newHelpScope(wsRoot, cfg))
	case len(parsed.Commands) == 0 || parsed.Commands[0] == "help":
		printHelp(wsRoot, cfg, parsed.Global.All)
	case extensionGroups[parsed.Commands[0]]:
		printCommandGroupHelp(ctx, os.Stdout, wsRoot, cfg, extensions, parsed.Commands[0], parsed.Subcommand, parsed.Global.Output)
	case isStructuredCommand(parsed.Commands[0]):
		printSubcommandHelp(parsed.Commands[0], parsed.Subcommand, newHelpScope(wsRoot, cfg))
	default:
		return printJobCommandHelpForWorkspace(parsed.Commands[0], wsRoot, cfg, extensions)
	}
	return ExitSuccess
}

// startHostedHoldersOfJobCommand is the first-use bootstrap's
// BeforeRepositoryCode for a job command: it starts the provider of the remote
// cache the command's run then reads (engine.Request.HostedRemoteCache), then
// the reporters that run's session adopts (engine.Request.HostedReporters),
// with the flags that run has. An extension command group resolves its cache
// trust only once its job command is known, and its run starts its own
// provider, so its bootstrap starts none; a hosted run refuses it before the
// bootstrap (ErrHostedExtensionCommand).
func startHostedHoldersOfJobCommand(hosted *engine.HostedRemoteCache, reporters *engine.HostedReporters, parsed *ParsedArgs, extensionGroups map[string]bool, wsRoot string, cfg *wsproto.Config) func(context.Context) error {
	if extensionGroups[parsed.Commands[0]] {
		return nil
	}
	return func(ctx context.Context) error {
		req := &engine.Request{WorkspaceRoot: wsRoot, Config: cfg, Global: parsed.Global}
		if _, err := hosted.Start(ctx, req); err != nil {
			return err
		}
		reporters.Start(ctx, req)
		return nil
	}
}

func bootstrapLifecycleDisplay(global GlobalFlags) lifecycle.LifecycleDisplay {
	colorEnabled := global.Color == nil || *global.Color
	return lifecycle.LifecycleDisplay{
		Verbose:     global.Verbose,
		Debug:       global.Debug,
		Quiet:       global.Quiet,
		NoColor:     !colorEnabled,
		Interactive: colorEnabled && !protocolcli.OutputMode(global.Output).IsMachineReadable() && output.ShouldUseLiveRenderer(os.Stdout),
	}
}

func automaticReadPreparationCommand(command, subcommand string) bool {
	switch command {
	case "workspace":
		return subcommand == "" || subcommand == "describe"
	case "projects":
		return subcommand == "" || subcommand == "list" || subcommand == "describe" ||
			subcommand == "owner" || subcommand == "deps" || subcommand == "why"
	case "extensions":
		return subcommand == "list"
	case "context":
		return subcommand == "map" || subcommand == "pack"
	}
	return false
}

// withInvocationReadPreparation applies withAutomaticReadPreparation to one
// parsed invocation. `extensions … --user` is exempt: it reads the user scope,
// never the workspace it happens to run in.
func withInvocationReadPreparation(ctx context.Context, wsRoot string, cfg *wsproto.Config, parsed *ParsedArgs) context.Context {
	if parsed.Commands[0] == "extensions" && extensionscmd.HasUserScopeFlag(parsed.RawJobArgs) {
		return ctx
	}
	return withAutomaticReadPreparation(ctx, wsRoot, cfg, parsed.Commands[0], parsed.Subcommand)
}

func withAutomaticReadPreparation(ctx context.Context, wsRoot string, cfg *wsproto.Config, command, subcommand string) context.Context {
	if wsRoot == "" || !automaticReadPreparationCommand(command, subcommand) {
		return ctx
	}
	report := lifecycle.PrepareReadOnly(ctx, wsRoot, cfg)
	return lifecycle.WithReadPreparation(ctx, report)
}

// ancestryCommands are the commands whose traits decide whether the run reads
// its ancestry: the parsed ones, or the flat command that an extension
// group's invocation runs (extension.GroupInvocationCommand).
func ancestryCommands(parsed *ParsedArgs, extensions []*extension.ExtensionDescription, extensionGroups map[string]bool) []string {
	group := parsed.Commands[0]
	if !extensionGroups[group] {
		return parsed.Commands
	}
	if command := extension.GroupInvocationCommand(extensions, group, parsed.Subcommand); command != "" {
		return []string{command}
	}
	return parsed.Commands
}

// resolveCommandCacheTrust resolves the remote cache authority of a job
// command. A built-in structured command reads no remote job cache, and an
// extension command group resolves it once its job command is known, after
// the first-use bootstrap. A hosted run starts its remote cache provider and
// its reporters before the bootstrap's repository code, so it refuses here,
// before anything starts, an extension command group
// (ErrHostedExtensionCommand) and a run that watches (refuseHostedWatch).
// extensions are the dispatch extensions, whose declared traits decide which
// command is a release.
func resolveCommandCacheTrust(global *GlobalFlags, cfg *wsproto.Config, extensions []*extension.ExtensionDescription, commands []string, extensionGroups map[string]bool) error {
	if err := refuseHostedWatch(runcredential.Hosted(), global, extensions, commands); err != nil {
		return err
	}
	if extensionGroups[commands[0]] && runcredential.Hosted() {
		return cmderr.Classify(fmt.Errorf("putnami %s: %w", commands[0], ErrHostedExtensionCommand), cmderr.ErrUsage)
	}
	if isStructuredCommand(commands[0]) || extensionGroups[commands[0]] {
		return nil
	}
	return resolveCacheTrust(global, cfg, extensions, commands)
}

// enterProcess takes what the invocation hands this process before anything
// else runs. The run credential is read, and its descriptor closed, before
// anything can start a process or replace this one: the relaunch hands it to
// the pinned CLI on a fresh descriptor, and nothing else inherits it.
//
// A CLI started inside the workspace-fetch of a hosted run runs beside the job
// credential, so it refuses first, before it reads a workspace, discovers an
// extension or starts anything (runcredential.HostedFetchEnv).
//
// The host RPC channel of an extension command that started this process is
// dropped first: it belongs to that command, and nothing this process starts
// may call it (dropInheritedHostRPC).
func enterProcess(args []string) error {
	dropInheritedHostRPC()
	if err := runcredential.RefuseInHostedFetch(os.Getenv); err != nil {
		return err
	}
	if err := runcredential.Capture(args); err != nil {
		return err
	}
	return requireHostedArtifactStore(runcredential.Hosted(), store.GlobalArtifactRoot)
}

// ErrHostedArtifactStore refuses a hosted run whose artifact store would fall
// back to the workspace: with no $HOME and no PUTNAMI_ARTIFACT_DIR, the store
// is <workspace>/.putnami/artifacts, where the repository can commit the
// pinned CLI or an extension runtime that the run then trusts without a
// download.
var ErrHostedArtifactStore = fmt.Errorf("a hosted run (%s) needs an artifact store outside the workspace: "+
	"set HOME or PUTNAMI_ARTIFACT_DIR", runcredential.Flag)

// requireHostedArtifactStore refuses a hosted run whose artifact store
// resolves inside the workspace (ErrHostedArtifactStore). globalRoot is
// store.GlobalArtifactRoot, which reports false when the store would fall
// back to the workspace.
func requireHostedArtifactStore(hosted bool, globalRoot func() (string, bool)) error {
	if !hosted {
		return nil
	}
	if _, ok := globalRoot(); !ok {
		return cmderr.Classify(ErrHostedArtifactStore, cmderr.ErrUsage)
	}
	return nil
}

func captureEarlyReleaseSetProviderCapability(ctx context.Context) (context.Context, bool) {
	providerChild := scheduler.HasInternalReleaseSetProviderCapability()
	if providerChild {
		ctx = scheduler.CaptureProcessCapabilities(ctx)
	}
	return ctx, providerChild
}

func ensureArtifactsForProcessMode(
	ctx context.Context,
	wsRoot string,
	cfg *wsproto.Config,
	providerMode bool,
) {
	if providerMode {
		return
	}
	_ = lifecycle.EnsureArtifacts(ctx, wsRoot, cfg)
}

// processAliases returns the alias tables this process resolves a command name
// through, with the serve-workload commands of extensions and the resolver of
// their command groups' invocations, and a warning for each vocabulary alias a
// workspace alias hides.
func processAliases(
	cfg *wsproto.Config,
	providerMode bool,
	extensions []*extension.ExtensionDescription,
) (commandAliases, []string) {
	if providerMode {
		// The coordinator owns the exact protocol argv. Neither repository
		// aliases nor an extension's vocabulary aliases may redirect `cloud` to
		// another structured group or flat command.
		return commandAliases{}, nil
	}
	user := workspaceAliases(cfg)
	vocabulary := commandVocabulary(extensions, user).AliasMap()
	serveWorkloads := scheduler.CommandsOfWorkload(extensions, extension.WorkloadServe)
	groupCommand := func(group, word string) string {
		return extension.GroupInvocationCommand(extensions, group, word)
	}
	groupSubcommand := func(group, word string) bool {
		_, _, ok := extension.LookupSubcommand(extensions, group, word)
		return ok
	}
	return commandAliases{vocabulary: vocabulary, user: user, serveWorkloads: serveWorkloads, groupCommand: groupCommand, groupSubcommand: groupSubcommand},
		hiddenAliasWarnings(extensions, user)
}

// shouldDiscoverExtensions reports whether App.Run should pre-load extensions
// to identify extension-owned command groups. Discovery is skipped for
// flag-only invocations (--help, --version), built-in structured commands,
// and when no workspace is present.
func shouldDiscoverExtensions(args []string, wsRoot string) bool {
	if wsRoot == "" {
		return false
	}
	if len(args) == 0 {
		return false
	}
	first := args[0]
	if first == "" || strings.HasPrefix(first, "-") {
		return false
	}
	// Built-in structured commands never compete with extension groups, so we
	// skip discovery for them. Job commands and their aliases, which only a
	// loaded extension declares, still trigger discovery: the cost is paid
	// once per CLI run and the extension list is needed by the job pipeline
	// anyway.
	if isStructuredCommand(first) {
		return false
	}
	return true
}

// discoverDispatchExtensions loads the extensions whose command groups App.Run
// dispatches: the workspace's inside a workspace, the user scope's outside one,
// and none for an invocation that cannot name an extension command group.
func discoverDispatchExtensions(
	ctx context.Context,
	args []string,
	wsRoot string,
	cfg *wsproto.Config,
	providerMode bool,
) ([]*extension.ExtensionDescription, map[string]bool) {
	if shouldDiscoverExtensions(args, wsRoot) {
		// Materialize declared extensions from the lock before discovery so a
		// fresh git worktree resolves them with no explicit `putnami install`
		// (zero-init). Best-effort: a genuinely un-installable extension is
		// surfaced by the missing-extension guard in the run plan, not here.
		ensureArtifactsForProcessMode(ctx, wsRoot, cfg, providerMode)
		extensions, _ := extension.DiscoverExtensions(wsRoot, cfg, projectPathsForRoot(wsRoot))
		return extensions, commandGroupsFor(extensions, wsRoot, providerMode)
	}
	if !providerMode && shouldDiscoverUserScope(args, wsRoot) {
		// Outside any workspace the only extensions are the ones pinned in the
		// user scope. Their command groups dispatch like a workspace's, and only
		// a subcommand declared `workspace: optional` runs; a failure here is a
		// warning, so a built-in never depends on the user scope.
		extensions := discoverUserScopeExtensions(ctx, os.Stderr)
		return extensions, extension.CommandGroupNames(extensions)
	}
	return nil, nil
}

// shouldDiscoverUserScope reports whether App.Run should load the user scope:
// outside any workspace, for a first argument that could name an extension
// command group. Flag-only invocations and built-in structured commands
// (`--version`, `init`, `upgrade`, `help`, `completion`, …) never read it.
func shouldDiscoverUserScope(args []string, wsRoot string) bool {
	if wsRoot != "" || len(args) == 0 {
		return false
	}
	first := args[0]
	if first == "" || strings.HasPrefix(first, "-") {
		return false
	}
	return !isStructuredCommand(first)
}

// discoverUserScopeExtensions loads the extensions pinned in the user scope.
// The first process of a nested chain repairs missing links through the
// artifact store or a verified download; the processes it spawns only load.
// Every failure is reported on stderr and leaves the extension out, never
// failing the invocation.
func discoverUserScopeExtensions(ctx context.Context, stderr io.Writer) []*extension.ExtensionDescription {
	userRoot, err := extension.ResolveUserScopeRoot()
	if err != nil {
		return nil
	}
	var installer *extension.Installer
	if extension.ClaimUserScopeRepair(userRoot) {
		installer = extension.NewUserScopeInstaller(userRoot)
	}
	result, err := extension.DiscoverUserScopeExtensions(ctx, userRoot, installer)
	if err != nil {
		iox.Fprintf(stderr, "putnami: warning: %v\n", err)
		return nil
	}
	for _, skipped := range result.Skipped {
		iox.Fprintf(stderr, "putnami: warning: %v\n", skipped.Reason)
	}
	return result.Extensions
}

// noWorkspaceFound reports a command that needs a workspace and found none. It
// is the message of every job command and every extension subcommand that is
// not declared `workspace: optional`.
func noWorkspaceFound(stderr io.Writer) int {
	iox.Fprintf(stderr, "putnami: no workspace found (looking for %s)\n", wsproto.WorkspaceConfigFilename)
	return ExitError
}

// projectPathsForRoot returns the workspace-relative project paths used by
// extension discovery. Extracted for use by App.Run, which discovers
// extensions before runJobCommands has a chance to load the workspace.
func projectPathsForRoot(wsRoot string) []string {
	ws, err := workspace.Load(wsRoot)
	if err != nil || ws == nil {
		return nil
	}
	paths := make([]string, len(ws.Projects))
	for i, p := range ws.Projects {
		paths[i] = p.Path
	}
	return paths
}

// runTerminalSession owns the once-per-process telemetry session around a job
// command: the notice, the run gates, the single session:end, the failure
// report of a first serve that ended before any step was ready, and, in CI or
// under a coding agent, the delivery of the buffer before the run returns.
func (a *App) runTerminalSession(ctx context.Context, cfg *wsproto.Config, parsed *ParsedArgs, wsRoot string, hostedCache *engine.HostedRemoteCache, hostedReporters *engine.HostedReporters, extensions ...*extension.ExtensionDescription) (exitCode int) {
	telemetryStartedAt := time.Now()
	machineproc.MarkJobCommand()
	tc := telemetry.NewClient()
	if machineproc.Settling() {
		// A machine worker's settling run is no run of the user's.
		tc = telemetry.Silent()
	}
	interactive := stderrIsTTY()
	if tc.PrepareRun() {
		iox.Fprintln(os.Stderr, telemetry.FirstRunNotice)
	}
	defer func() {
		// A serve whose steps claimed readiness already reported the machine's
		// first serve as a success, so this report is a no-op for it.
		if reportsFirstServeFailure(parsed) {
			tc.ReportFirstRun(telemetry.FirstRun{Command: telemetry.FirstRunServe, Success: false})
		}
		// Lifecycle hooks may run `putnami telemetry off` after the client was
		// created. Re-read persisted consent so the stale client cannot restore
		// the deleted buffer with an end event.
		if !tc.CanCollect() {
			tc.Discard()
			return
		}
		tc.TrackSessionEnd(telemetry.SessionEnd{
			ExitCode:    exitCode,
			DurationMS:  time.Since(telemetryStartedAt).Milliseconds(),
			Interactive: interactive,
		})
		_ = tc.Flush()
		// A CI or agent machine may be reclaimed once the run exits: send the
		// buffer now, within the sender's two-second limit, even when a signal
		// canceled the run.
		if tc.DeliversBeforeExit() {
			drainTelemetry(context.WithoutCancel(ctx))
		}
	}()

	return a.runJobCommands(ctx, parsed, cfg, wsRoot, tc, interactive, hostedCache, hostedReporters, extensions...)
}
