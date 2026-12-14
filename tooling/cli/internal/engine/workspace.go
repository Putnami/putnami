package engine

import (
	"io"
	"os"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// loadWorkspaceAndExtensions loads the workspace and resolves extensions, once
// per run. It returns the full discovery result so later stages can chain skip
// records into gate and guard errors.
//
// This is the run's ONLY extension resolution. The CLI shell still runs a
// cheap pre-parse discovery (App.Run) to decide whether argv[0] names an
// extension-owned command group, and that pass was deliberately NOT folded
// into this one: two things run between them that can install extensions —
// first-use workspace bootstrap and the lifecycle before-hooks — so reusing
// the pre-bootstrap snapshot here would make a fresh checkout plan against
// the extensions it had BEFORE `putnami install` materialized them.
//
// DO NOT FOLD THEM. An earlier note said this became safe once bootstrap
// moved inside the lifecycle. That change landed and did NOT do that: it
// routed bootstrap's install THROUGH the engine adapter, but the bootstrap
// call itself still fires in App.Run (internal/cli/app.go), between the two
// discoveries. The second pass is therefore still load-bearing, and the
// precondition that note described has never been met. Folding on the
// strength of the old wording would make zero-init worktrees plan against a
// pre-install extension set — the failure this comment exists to prevent.
// Corrected during a later integration review.
func loadWorkspaceAndExtensions(req *Request) (*workspace.Workspace, *extension.DiscoveryResult, int) {
	if reload := req.reload; reload != nil {
		// The configurations that changed were read again (held_reload.go);
		// discovery read none of them, and the worker witnessed what it read.
		ApplyEnvOverrides(&req.Global, req.Config)
		reportWorkspaceWarnings(req, reload.ws)
		provider, err := resolvePlacement(req.Global.Where, reload.held.run.discovered.Extensions)
		if err != nil {
			iox.Fprintf(os.Stderr, "putnami: %v\n", err)
			return nil, nil, ExitUsage
		}
		req.runnerProvider = provider
		return reload.ws, reload.held.run.discovered, ExitSuccess
	}
	ws, err := workspace.Load(req.WorkspaceRoot)
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: load workspace: %v\n", err)
		return nil, nil, ExitError
	}
	ApplyEnvOverrides(&req.Global, req.Config)
	reportWorkspaceWarnings(req, ws)

	projectPaths := make([]string, len(ws.Projects))
	for i, p := range ws.Projects {
		projectPaths[i] = p.Path
	}
	// A run that may be held witnesses what discovery reads before it reads
	// it (witnessDiscovery).
	probed := func() map[string]string { return nil }
	heldRuns.Lock()
	memory := heldRuns.memory
	heldRuns.Unlock()
	if memory != nil && req.hold != nil && !req.hold.complete {
		probed = extension.WitnessProbes(memory.Witness)
	}
	discovered, err := extension.DiscoverExtensionsDetailed(req.WorkspaceRoot, req.Config, projectPaths)
	probes := probed()
	if err != nil {
		iox.Fprintf(os.Stderr, "putnami: discover extensions: %v\n", err)
		return nil, nil, ExitError
	}
	req.witnessDiscovery(discovered, probes)
	// Resolve placement before runtime preparation, selection, or snapshot
	// capture. Absence follows this same local lifecycle exactly once. The
	// EXECUTING side of a portable request never resolves placement: it is the
	// remote, and re-resolving would recurse into another provider.
	if req.Portable == nil {
		provider, err := resolvePlacement(req.Global.Where, discovered.Extensions)
		if err != nil {
			iox.Fprintf(os.Stderr, "putnami: %v\n", err)
			return nil, nil, ExitUsage
		}
		req.runnerProvider = provider
	}
	if req.Global.Debug {
		iox.Fprintf(os.Stderr, "[debug] workspace: %s (%s)\n", ws.Name, req.WorkspaceRoot)
		iox.Fprintf(os.Stderr, "[debug] projects: %d\n", len(ws.Projects))
		iox.Fprintf(os.Stderr, "[debug] extensions: %d\n", len(discovered.Extensions))
		for _, ext := range discovered.Extensions {
			iox.Fprintf(os.Stderr, "[debug]   ext: %s (%d jobs)\n", ext.Name, len(ext.Jobs))
			for name := range ext.Jobs {
				iox.Fprintf(os.Stderr, "[debug]     job: %s\n", name)
			}
		}
		for _, skip := range discovered.Skipped {
			iox.Fprintf(os.Stderr, "[debug]   skipped ext: %s (%v)\n", skip.Name, skip.Reason)
		}
	}
	return ws, discovered, ExitSuccess
}

// reportWorkspaceWarnings reports the warnings of the workspace ws the run
// loaded, or a machine worker held. They go to the
// caller's report when it passes one (e.g., name divergence, malformed
// package.json/go.mod). Otherwise they go to stderr unless the run is quiet or
// supervised: a supervised serve run's stderr is its serve log, and its
// supervisor reports the warnings of its own load of the workspace. Every
// result envelope the run writes carries them, quiet or not.
func reportWorkspaceWarnings(req *Request, ws *workspace.Workspace) {
	req.workspaceWarnings = req.WarningReport
	if req.workspaceWarnings == nil {
		var warningOut io.Writer = os.Stderr
		if req.Global.Quiet || SupervisedServe(&req.Global) {
			warningOut = nil
		}
		req.workspaceWarnings = workspace.NewWarningReport(warningOut)
	}
	req.workspaceWarnings.Report(ws)
	if req.latestWarnings != nil {
		req.latestWarnings.Store(req.workspaceWarnings)
	}
}

// loadRunWorkspace is loadWorkspaceAndExtensions for a run, which also refuses
// a hosted run whose CI configuration needs a provider that only a path
// extension declares (requireHostedProviders), before any job. A run that
// reads the remote cache was already refused before its hooks
// (startHostedRemoteCache); this refuses one that does not. It then refuses
// the commands no loaded extension declares (refuseUndeclaredCommands), once
// for every entry point, before any flag, policy or selection is read. The
// executing engine of a portable request of either version then refuses a
// workload or source-rewriting command, read from the manifests the request
// pins (refuseUnportableCommands), as a usage error. It prints the refusal and
// returns its exit code and error.
func loadRunWorkspace(req *Request) (*workspace.Workspace, *extension.DiscoveryResult, int, error) {
	ws, discovered, code := loadWorkspaceAndExtensions(req)
	if code != ExitSuccess {
		return nil, nil, code, nil
	}
	if err := requireHostedProviders(req, discovered); err != nil {
		iox.Fprintf(req.ErrorOut, "putnami: %v\n", err)
		return nil, nil, protocolcli.ExitCodeForError(err), err
	}
	if err := refuseUndeclaredCommands(req, discovered); err != nil {
		// A structured run writes the failure envelope, whose error.next
		// carries a suggested command line; a terminal run prints it under
		// the message as "  Try: <next>", as a structured command does.
		iox.Fprintf(req.ErrorOut, "putnami: %v\n", err)
		if machineOutputRequested(req) {
			result := protocolcli.NewResultV2(strings.Join(req.Commands, ","), protocolcli.ResultData(err), err)
			result.WorkspaceWarnings = req.workspaceWarnings.Envelope()
			_, _ = protocolcli.WriteResultV2(req.stdout(), protocolcli.OutputMode(req.Global.Output), result)
		} else if next := protocolcli.SuggestedNext(err); next != "" {
			iox.Fprintf(req.ErrorOut, "  Try: %s\n", next)
		}
		return nil, nil, protocolcli.ExitCodeForError(err), err
	}
	if req.Portable != nil {
		if err := refuseUnportableCommands(discovered.Extensions, req.Commands); err != nil {
			iox.Fprintf(os.Stderr, "putnami: portable execution refused: %v\n", err)
			return nil, nil, ExitUsage, nil
		}
	}
	raiseReleaseCacheTrust(req, discovered.Extensions)
	return ws, discovered, ExitSuccess, nil
}

// raiseReleaseCacheTrust raises the remote cache trust of a run from any to ci
// when a command it runs declares registry side effects in extensions, so a
// release never reads a cache entry that a developer machine wrote. The CLI
// resolves the trust before the first-use bootstrap, from the extensions
// installed then; an extension that the bootstrap installs can only raise the
// trust here, never lower it.
func raiseReleaseCacheTrust(req *Request, extensions []*extension.ExtensionDescription) {
	if store.CacheTrust(req.Global.CacheTrust) != store.CacheTrustAny {
		return
	}
	for _, command := range req.Commands {
		if extension.CommandPublishes(extensions, command) {
			req.Global.CacheTrust = string(store.CacheTrustCI)
			return
		}
	}
}
