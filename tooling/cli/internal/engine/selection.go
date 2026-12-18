package engine

import (
	"context"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	protocoljob "go.putnami.dev/protocol/job"
	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/tooling/cli/internal/agentartifacts"
	internalextension "go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/publication"
	"go.putnami.dev/tooling/cli/internal/jobs/remotecache"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
	"go.putnami.dev/tooling/cli/internal/workspace_state"
)

type autoProjectSelectionNote struct {
	enabled  bool
	mode     workspacemodel.AutoSelectionMode
	baseline string
	branch   string
	commands []string
	reason   workspacemodel.AutoSelectionReason
}

// selectProjects applies default, --impacted, and project filters, resolving the
// outcome onto req.Global (which is why it takes a pointer: --impacted becomes a
// concrete project-ID list that planning and the run markers both read).
//
// Unexported later: selection is an engine STAGE. It mutates
// req.Global, so a caller outside Engine.Run would be resolving selection for a
// run that never happens — the state the run markers and planning read.
func selectProjects(req *Request, ws *workspacemodel.Workspace, extensions ...*extension.ExtensionDescription) ([]*workspacemodel.Project, int) {
	if req.stageOut == nil {
		req.stageOut = os.Stderr
	}
	autoNote, code := applyBareProjectSelection(req, ws, extensions)
	if code != ExitSuccess {
		return nil, code
	}

	// Classify what the caller asked for BEFORE --impacted rewrites
	// req.Global.Projects into a concrete id list: after that rewrite an impacted
	// run is indistinguishable from an explicit selector.
	//
	// The rules are the ones shared.ProjectSelection.Requested applies on the
	// interactive surfaces, so one invocation cannot be reported two ways: `--all`
	// is the explicit spelling of the default and narrows nothing, the parser's
	// own sentinels ("*", "[impacted]") are modes rather than selectors, and any
	// filter makes the run scoped.
	selector := strings.TrimSpace(req.Global.Projects)
	selectionMode := protocoljob.SelectionModeAll
	switch {
	case req.Global.Impacted:
		selectionMode = protocoljob.SelectionModeImpacted
	case hasProjectSelectionFilters(req.Global),
		selector != "" && selector != "*" && selector != impactedProjectsSentinel:
		selectionMode = protocoljob.SelectionModeProjects
	}
	var selectionBaseline, selectionBaselineSource string
	req.selectionEvidence = selectionEvidence{}

	if req.Global.Impacted {
		// The task index is built from the extensions this run loaded, so the
		// selection reads the same task input declarations the cache keys on. A run that loaded none keeps the project-level mapping.
		// The run's resolver answers the input selectors of the changed
		// projects; a nil resolver's matcher selects every path.
		// An extension whose runtime is byte for byte the one the diff's base
		// prepares moved nothing its consumers run: the selection
		// compares the runtimes the first walk reached and walks again with the
		// proof.
		selection, err := workspace.ImpactedSelectionWithOptions(ws, req.Global.Baseline, workspace.ImpactedSelectionOptions{
			Tasks:    workspace.NewTaskIndex(ws, extensions, req.inputResolver.Matcher()),
			RunStart: req.runStart,
			CompareRuntimes: func(candidates []string, diffBase string) []workspace.RuntimeComparison {
				ctx := req.selectionCtx
				if ctx == nil {
					ctx = context.Background()
				}
				return scheduler.CompareExtensionRuntimes(ctx, ws, extensions, candidates, diffBase)
			},
			// A moved extension pin re-keys the tasks whose implementation
			// digest moved with it.
			ComparePins: func(diffBase string) []workspace.PinComparison {
				ctx := req.selectionCtx
				if ctx == nil {
					ctx = context.Background()
				}
				movement := func(ext *extension.ExtensionDescription, baseDir string) (bool, []string, error) {
					return cachekey.PinMovement(ws.Root, ext, baseDir, nil)
				}
				return workspace.CompareExtensionPins(ctx, ws, extensions, diffBase, false,
					workspace.AdmitPinnedArchive(ws), movement)
			},
			// A moved toolchain pin re-keys the tasks that declare the
			// toolchain.
			CompareToolchains: func(diffBase string) []workspace.ToolchainComparison {
				return workspace.CompareToolchainPins(ws, extensions, diffBase, false,
					toolchain.MovedRuntimeToolchains)
			},
			// A changed root file reaches only the projects the extensions
			// that compare it attribute the change to.
			CompareRootFiles: func(diffBase string, files []string) workspace.RootFileImpact {
				ctx := req.selectionCtx
				if ctx == nil {
					ctx = context.Background()
				}
				return compareRootFiles(ctx, req, ws, extensions, diffBase, files)
			},
		})
		switch {
		case err != nil && impactedFailureEndsRun(req, ws.Root, err):
			return nil, ExitError
		case err != nil:
			// Fallback to all — FilterProjects below uses ws.Projects. A
			// worker that holds the run prints the explanation again when it
			// answers a later identical run without selecting (Request.hold).
			iox.Fprintf(req.hold.notices(req.stageOut, true), impactedFallbackExplanation, err)
			req.Global.Projects = "*"
			// The wire block reports what RAN, not what was asked for. This
			// branch runs every project, so calling it "impacted" would tell an
			// extension it may validate a subset of a run that in fact covered
			// the whole workspace — a silent under-validation, in exactly the
			// case where the baseline was already untrustworthy. No baseline is
			// reported either: there is none that produced this project set.
			selectionMode = protocoljob.SelectionModeAll
		default:
			req.Global.Baseline = selection.Baseline
			selectionBaseline = selection.Baseline
			// The tier that produced the ref.
			// A consumer distrusts a fallback-tier baseline the same way the run
			// does, and cannot do so from the ref alone.
			selectionBaselineSource = string(selection.BaselineSource)
			req.selectionEvidence.changedPaths = append([]string{}, selection.ChangedFiles...)
			// The whole trace, uncapped, for the session record and the JSONL
			// stream: the block printed below under --verbose is its capped
			// rendering, and a hosted run has no terminal to print it on.
			req.selectionEvidence.openingEvents = []jobmodel.SessionRecord{{
				Type: workspace.ImpactTraceRecordType, Data: selection.TraceRecord().EventData(),
			}}
			// The per-project scope does not survive the flattening into
			// req.Global.Projects below; it rides the evidence to buildPlan,
			// which keeps a task-scoped project's jobs of the changed
			// extensions and drops the rest.
			req.selectionEvidence.taskScopes = selection.TaskScopes()
			// The selection explains itself BEFORE the outcome is announced: a
			// changed path that reached no project is why the count below can be
			// zero over a non-empty diff, or smaller than the commit looks — and a
			// fallback-tier baseline is why the count can be wrong in both
			// directions.
			if shouldPrintAutoProjectSelectionNote(req.Global) {
				if note := selection.BaselineExplanation(); note != "" {
					iox.Fprintln(req.stdout(), note)
				}
				if note := selection.UnownedRootFilesExplanation(); note != "" {
					iox.Fprintln(req.stdout(), note)
				}
				if note := selection.RunWrittenFilesExplanation(); note != "" {
					iox.Fprintln(req.stdout(), note)
				}
				// A selection the runtime comparison shrank says so: each
				// extension whose consumers it left out, and each it kept.
				if note := selection.RuntimeComparisonsExplanation(); note != "" {
					iox.Fprintln(req.stdout(), note)
				}
				if note := selection.PinComparisonsExplanation(); note != "" {
					iox.Fprintln(req.stdout(), note)
				}
				if note := selection.ToolchainComparisonsExplanation(); note != "" {
					iox.Fprintln(req.stdout(), note)
				}
				// A root file the extensions compared says what they
				// attributed it to, and which kept every project and why.
				for _, note := range selection.RootFileComparisonsExplanation() {
					iox.Fprintln(req.stdout(), note)
				}
				// The other direction — a selection that is too LARGE — is
				// explained on request: which file seeded which project, and
				// which edge pulled each of the others in. --verbose is the
				// catalog's "show more" switch, so no new flag; under --plan
				// the block precedes the table, which is where an operator
				// asking "why 106 projects?" is looking.
				if req.Global.Verbose || req.Global.Debug {
					for _, line := range selection.TraceExplanation() {
						iox.Fprintln(req.stdout(), line)
					}
				}
			}
			if len(selection.Projects) == 0 {
				if autoNote.enabled {
					maybePrintAutoProjectSelectionNote(req.stdout(), autoNote, req.Global, 0)
				} else if !machineOutputRequested(req) {
					// Name the measured-against ref: "nothing changed" is only as
					// trustworthy as the baseline it was computed from.
					iox.Fprintln(req.stdout(), "  No impacted projects found against "+selection.Baseline+". Nothing to do.")
				}
				// The engine still plans the workspace-scoped tasks of this run,
				// and one that reads the change since the baseline, such as the
				// breaking marker of validate-workspace, needs it.
				req.selection = planner.ResolvedRunSelection(
					protocoljob.SelectionModeImpacted, selection.Baseline, string(selection.BaselineSource), nil)
				req.selection.EmptyImpact = true
				return nil, ExitSuccess
			}
			// The change's size by category and the areas its code spans:
			// recorded beside the trace, printed after the run.
			shapeEvents, shapeNotes := selection.ChangeShapeEvidence(ws, workspace.ChangeShapeOptions{
				Managed: agentartifacts.ManagedPaths(ws.Root), Quiet: req.Global.Quiet, PlanOnly: req.Global.Plan,
			})
			req.selectionEvidence.openingEvents = append(req.selectionEvidence.openingEvents, shapeEvents...)
			req.selectionEvidence.closingNotes = shapeNotes
			// Pass actual impacted project IDs to FilterProjects
			ids := make([]string, len(selection.Projects))
			for i, p := range selection.Projects {
				ids[i] = p.ID
			}
			req.Global.Projects = strings.Join(ids, ",")
		}
	}

	var defaultExcludeTags []string
	if req.Config != nil && req.Config.Disable != nil {
		defaultExcludeTags = req.Config.Disable.Tags
	}
	// Direct targeting: the user explicitly named projects (not --all, --impacted, or ".").
	// In this case, default exclude tags should not filter out the targeted projects.
	directTarget := !req.Global.All && !req.Global.Impacted &&
		req.Global.Projects != "" && req.Global.Projects != "."
	selectedProjects := workspacemodel.FilterProjects(ws, workspacemodel.FilterOptions{
		Projects:           req.Global.Projects,
		FilterTag:          req.Global.FilterTag,
		ExcludeTag:         req.Global.ExcludeTag,
		Exclude:            req.Global.Exclude,
		DefaultExcludeTags: defaultExcludeTags,
		DirectTarget:       directTarget,
		ScopeIndex:         ws.ScopeIndex,
	})

	if len(selectedProjects) == 0 {
		if autoNote.enabled && req.Global.Impacted {
			maybePrintAutoProjectSelectionNote(req.stdout(), autoNote, req.Global, 0)
			return nil, ExitSuccess
		}
		if !machineOutputRequested(req) {
			iox.Fprintln(req.stdout(), "  No projects matched. Nothing to do.")
		}
		// --impacted's empty set is a legitimate no-op, and so is a lifecycle run
		// over a workspace with no (matching) projects: `putnami install` on an
		// empty or fully tag-excluded workspace has always exited 0
		// (Request.WorkspaceLifecycle note 3).
		if req.Global.Impacted || req.WorkspaceLifecycle {
			// A lifecycle run over a workspace that holds no project, with no
			// filter, has resolved its membership, and it is empty. Its
			// workspace-scoped tasks are told so: a sync task writes the empty
			// membership instead of refusing a selection it cannot tell from
			// one core forgot to pass, which has no Selection at all.
			if req.WorkspaceLifecycle && len(ws.Projects) == 0 && selectionMode == protocoljob.SelectionModeAll {
				req.selection = planner.ResolvedRunSelection(protocoljob.SelectionModeAll, "", "", nil)
			}
			return nil, ExitSuccess
		}
		// The notice above is the HUMAN presentation, and it lands on stdout,
		// which machine output suppresses so the document is the only thing
		// there. That left the FAILING exit with nothing on either stream: a
		// caller running `--output=json` and checking the status saw exit 2, an
		// empty stderr and no envelope, and could not tell an empty selection
		// from a crash. A failure names its cause on stderr in every
		// output format — the channel every other engine failure already uses.
		iox.Fprintf(req.stageOut, "putnami: no project matched %s; the workspace resolved %d project(s)\n",
			DescribeProjectSelection(req.Global), len(ws.Projects))
		// A workspace that holds no project yet is where a bare `putnami init`
		// leaves a new user: name the command that adds the first one.
		if len(ws.Projects) == 0 {
			iox.Fprintln(req.stageOut, "putnami: this workspace holds no project yet; add one with putnami projects create <name> --template <template>; putnami init --help names the templates of each language")
		}
		return nil, ExitUsage
	}
	if autoNote.enabled {
		maybePrintAutoProjectSelectionNote(req.stdout(), autoNote, req.Global, len(selectedProjects))
	}
	// The run's SCOPE is settled; resolve its cache policy against the same
	// workspace before anything is planned.
	if code := resolveNoCacheProjects(req, ws); code != ExitSuccess {
		return nil, code
	}
	// A projects selection names the projects its entries spell one by one;
	// --all, --impacted, a bare run, an auto-selected one and a watch
	// iteration, whose selection the loop rewrites into IDs, name none.
	if selectionMode == protocoljob.SelectionModeProjects && !req.Global.AutoSelected && !req.watchIteration {
		req.selectionEvidence.namedProjects = planner.NamedProjects(ws, req.Global.Projects)
	}
	req.selection = planner.ResolvedRunSelection(
		selectionMode, selectionBaseline, selectionBaselineSource, selectedProjects)
	return selectedProjects, ExitSuccess
}

// resolveReleaseSetSelections resolves this run's release-set mode and the
// selections a channel-backed publish needs, and hands the whole workspace to
// the coordinator.
//
// It exists because one such session answers two different questions. Which
// members are republished is decided by the channel head, so the publish starts
// from every project: none may be truncated by a stale diff, a cwd-derived
// default selection, or a workspace default tag exclusion. What lint, test,
// build and validate cover is decided by the caller's own flags, exactly as it
// would be without the publish — and letting the coordinator narrow that too is
// how a changed library's tests stopped running on every publishing CI run.
//
// The verification half is resolved FIRST, on a COPY of the request, because
// selectProjects mutates req.Global: the copy takes the `--impacted` rewrite,
// the resolved baseline and the reported mode, and the caller's own request
// stays untouched for the coordinator's whole-workspace pass. Nothing else is
// adopted from the copy — the run's marker eligibility, its cache policy and
// its flags are the session's, not this projection's.
//
// The verification half is nil for a session the coordinator does not decide,
// for a publish-only session and for a session that consumes the release set:
// the second verifies nothing beside its members, and the third keeps its own
// selection and WIDENS to the members instead. An empty
// selection is not nil: `--impacted` over a tree where nothing changed
// verifies nothing and still publishes what the head requires.
func resolveReleaseSetSelections(
	req *Request,
	ws *workspacemodel.Workspace,
	extensions ...*extension.ExtensionDescription,
) (publication.ReleaseSetOptions, *publication.ReleaseSetVerification, selectionEvidence, int) {
	if req != nil && req.stageOut == nil {
		req.stageOut = os.Stderr
	}
	// The release-set mode is what decides whether there are two selections at
	// all, so it is resolved here rather than beside the caller: a channel a
	// repository protects, or a tag this run cannot attribute to one line, is
	// refused before any selection resolves.
	options, err := buildReleaseSetOptions(req, ws, extensions...)
	if err != nil {
		iox.Fprintf(req.stageOut, "putnami: %v\n", err)
		return options, nil, selectionEvidence{}, protocolcli.ExitCodeForError(err)
	}
	if notice := publication.ReleaseSetReuseNotice(options); notice != "" {
		iox.Fprintf(req.stageOut, "putnami: %s\n", notice)
	}
	if req == nil || !publication.ReleaseSetPlansEveryProject(options) {
		return options, nil, selectionEvidence{}, ExitSuccess
	}
	verification, evidence, code := verificationSelection(req, ws, options.ConsumesReleaseSet, extensions...)
	if code != ExitSuccess {
		return options, nil, selectionEvidence{}, code
	}
	// "*" is an explicit workspace target and therefore overrides default tag
	// exclusions. --all is cleared too: selection treats that flag as the
	// ordinary default, which keeps those exclusions and leaves the coordinator
	// unable to key one of its members.
	req.Global.Impacted, req.Global.All, req.Global.Projects = false, false, "*"
	return options, verification, evidence, ExitSuccess
}

// adoptVerificationEvidence binds, onto the run, the evidence for the half of a
// mixed session the coordinator did NOT decide.
//
// The evidence follows the selection it explains. A mixed session's
// verification half was chosen by the caller's own flags, so the changed
// paths and the impact trace are that resolution's, never the coordinator's
// whole-workspace view — and the recorded
// session's git block names the ref that resolution measured against, which is
// the ref the reported selection tier describes.
func adoptVerificationEvidence(req *Request, preparation *publication.ReleaseSetPreparation, evidence selectionEvidence) {
	if req == nil || preparation == nil || preparation.Verification == nil {
		return
	}
	req.selectionEvidence = evidence
	if req.selection != nil {
		req.Global.Baseline = req.selection.Baseline
	}
}

// verificationSelection is the projection of the caller's own flags a mixed
// session verifies over. resolveReleaseSetSelections is its only caller and
// states why it exists; this half answers WHICH projects, and refuses the two
// session shapes that have no verification half at all: a run that consumes
// the release set (ReleaseSetOptions.ConsumesReleaseSet), and a run whose
// every command publishes (internalextension.CommandPublishes).
func verificationSelection(
	req *Request,
	ws *workspacemodel.Workspace,
	consumesReleaseSet bool,
	extensions ...*extension.ExtensionDescription,
) (*publication.ReleaseSetVerification, selectionEvidence, int) {
	if consumesReleaseSet {
		return nil, selectionEvidence{}, ExitSuccess
	}
	if !slices.ContainsFunc(req.Commands, func(command string) bool { return !internalextension.CommandPublishes(extensions, command) }) {
		return nil, selectionEvidence{}, ExitSuccess
	}
	gate := *req
	// The copy's human notices are withheld. They narrate a SELECTION STAGE —
	// "No impacted projects found against origin/main. Nothing to do." — and
	// this is a projection of one half of a session that goes on to publish, so
	// printing them would announce a no-op the run is not. The session's own
	// plan output states what it runs, and the one message that names a cause
	// rather than an outcome, the unresolvable-baseline fallback, goes to stderr
	// and is unaffected.
	gate.Stdout = io.Discard
	projects, code := selectProjects(&gate, ws, extensions...)
	if code != ExitSuccess {
		return nil, selectionEvidence{}, code
	}
	// An `--impacted` run over an unchanged tree selects no project and records
	// the impacted no-op. That is a real answer: verify nothing, publish what
	// the head requires.
	return &publication.ReleaseSetVerification{
		Projects: projects, Selection: gate.selection,
	}, gate.selectionEvidence, ExitSuccess
}

// resolveNoCacheProjects turns the raw --no-cache-projects selector into the id
// set the scheduler consults per task.
//
// It runs HERE, in the selection stage, for three reasons: the workspace is
// resolved, the selector grammar is the one --projects already speaks (paths,
// aliases, groups, project names), and a selector that names nothing is a usage
// error this stage already knows how to report.
//
// A selector that matches no project FAILS the run instead of quietly selecting
// nothing. The flag exists to take a project OUT of the cache, so a typo that
// silently left it in would hand back a cached verdict for exactly the task the
// caller asked to re-derive — the fail-open a guard cannot afford.
//
// Tag filters, --exclude and the workspace's default tag exclusions are NOT
// applied: this is a cache-policy target list, not the run's scope, and a
// provider carrying a default-excluded tag must still be nameable here (it is
// the case @putnami/clientgen's workspace check depends on). DirectTarget says
// exactly that to the shared filter.
//
// Nothing it computes reaches a cache key, a run marker, or task params.
func resolveNoCacheProjects(req *Request, ws *workspacemodel.Workspace) int {
	req.noCacheProjects = nil
	selector := strings.TrimSpace(req.Global.NoCacheProjects)
	if selector == "" {
		return ExitSuccess
	}
	// --no-cache already refuses the cache for every task, so the narrower
	// statement of the same intent has nothing left to add.
	if req.Global.NoCache {
		return ExitSuccess
	}
	scoped := workspacemodel.FilterProjects(ws, workspacemodel.FilterOptions{
		Projects:     selector,
		DirectTarget: true,
		ScopeIndex:   ws.ScopeIndex,
	})
	if len(scoped) == 0 {
		iox.Fprintf(req.stageOut,
			"putnami: no project matched --no-cache-projects %q; the workspace resolved %d project(s)\n",
			selector, len(ws.Projects))
		return ExitUsage
	}
	ids := make(map[string]bool, len(scoped))
	for _, project := range scoped {
		ids[project.ID] = true
	}
	req.noCacheProjects = ids
	return ExitSuccess
}

// impactedFailureEndsRun reports whether a failed impact analysis ends the
// run, and prints why. It always does where Git does not manage the workspace
// root: the fallback to every project widens a run whose baseline git could
// not resolve, and there is no repository to resolve one in. Inside a
// repository it does under --impacted-strict only.
func impactedFailureEndsRun(req *Request, wsRoot string, err error) bool {
	if unmanaged := gitread.Unmanaged(wsRoot); unmanaged != nil {
		iox.Fprintf(req.stageOut, "putnami: --impacted needs git history: %v\n", unmanaged)
		return true
	}
	if req.Global.ImpactedStrict {
		iox.Fprintf(req.stageOut, "putnami: --impacted failed: %v\n", err)
		return true
	}
	return false
}

// applyStandaloneBaseline turns a --baseline that names no other selection
// into the --impacted run it asks for. The ref is only ever read by impact
// analysis. Tag filters keep narrowing the
// impacted set. Beside named projects or --all the baseline still changes no
// selection: those name their projects, and there is nothing to compare.
//
// Engine.Run applies it before the release-set mode is derived, because that
// mode and the strict deploy both read --impacted: a channel publish given a
// baseline alone is an impacted publish, and its deploy must not fall back to
// every project on a ref git cannot resolve.
func applyStandaloneBaseline(req *Request, ws *workspacemodel.Workspace) int {
	if req.stageOut == nil {
		req.stageOut = os.Stderr
	}
	if req.Global.Impacted || req.Global.All ||
		strings.TrimSpace(req.Global.Projects) != "" ||
		strings.TrimSpace(req.Global.Baseline) == "" {
		return ExitSuccess
	}
	// Refused here rather than by --impacted's own check, so the one-line
	// refusal names the flag the caller typed.
	if unmanaged := gitread.Unmanaged(ws.Root); unmanaged != nil {
		iox.Fprintf(req.stageOut, "putnami: --baseline needs git history: %v\n", unmanaged)
		return ExitError
	}
	req.Global.Impacted = true
	req.Global.Projects = impactedProjectsSentinel
	return ExitSuccess
}

func applyBareProjectSelection(req *Request, ws *workspacemodel.Workspace, extensions []*extension.ExtensionDescription) (autoProjectSelectionNote, int) {
	if !isBareProjectSelection(req) {
		return autoProjectSelectionNote{}, ExitSuccess
	}

	sessStore := workspace_state.NewSessionStore(ws.Root)
	commandParams := req.runMarkerParams()
	paramsHash := workspace_state.LastBuildParamsHash(commandParams)
	selection, err := workspace.ResolveAutoSelection(ws, req.Commands, func(branch string, commands []string) (string, error) {
		sha, err := sessStore.LastBuildSHA(branch, commands, commandParams)
		if err != nil {
			if req.Global.Debug {
				iox.Fprintf(req.stageOut, "[debug] last build state ignored: %v\n", err)
			}
			return "", nil
		}
		if strings.TrimSpace(sha) != "" || req.Global.NoCache {
			return sha, nil
		}
		// Remote successful-run markers do not carry provenance yet. They may
		// narrow a permissive developer run, but must never let an authoritative
		// CI run skip projects based on an unproven developer marker.
		trust := store.CacheTrust(req.Global.CacheTrust)
		if !trust.AllowsRemoteRunMarkers() {
			return "", nil
		}

		// Speculative run-marker lookup during auto-selection. The degraded-cache
		// notice is not printed here: execute prints it once, from the same
		// load (Request.runRemote), which also hands the build the provider
		// this lookup starts, so a run starts one provider process. The
		// provider starts with the run's cache manager, so its exchange
		// directory is the one the build would choose.
		//
		// A hosted run reads the marker through the provider it started before
		// the hooks (startHostedRemoteCache), and reads none when it started
		// none: a provider started now would receive the run credential after
		// repository code ran.
		remote := req.hostedRemote
		if !runcredential.Hosted() {
			remote, _ = req.runRemote.Load(context.Background(), ws.Root, extensions, nil, trust, launchCacheProvider, remoteCacheOptions()...)
			if req.runRemote == nil {
				defer remote.Close()
			}
			_ = remote.StartProvider(context.Background(), ws, newRunCacheManager(req, ws))
		}
		remoteSHA, ok := remote.LookupRunMarker(context.Background(), remotecache.RunMarkerWorkspaceID(ws), branch, commands, paramsHash)
		if !ok {
			return "", nil
		}
		if !git.CommitReachableFromHead(ws.Root, remoteSHA) {
			if req.Global.Debug {
				iox.Fprintf(req.stageOut, "[debug] remote run marker ignored: sha %q is not reachable from HEAD in this checkout\n", remoteSHA)
			}
			return "", nil
		}
		return remoteSHA, nil
	})
	if err != nil {
		iox.Fprintf(req.stageOut, "putnami: resolve default project selection: %v\n", err)
		return autoProjectSelectionNote{}, ExitError
	}

	note := autoProjectSelectionNote{
		enabled:  true,
		mode:     selection.Mode,
		baseline: selection.Baseline,
		branch:   selection.Branch,
		commands: append([]string(nil), req.Commands...),
		reason:   selection.Reason,
	}
	switch selection.Mode {
	case workspacemodel.AutoSelectionAll:
		req.Global.All = true
		req.Global.Projects = "*"
		req.Global.AutoSelected = true
	case workspacemodel.AutoSelectionImpacted:
		req.Global.Impacted = true
		req.Global.Projects = "[impacted]"
		req.Global.Baseline = selection.Baseline
		req.Global.AutoSelected = true
	default:
		iox.Fprintf(req.stageOut, "putnami: unknown default project selection mode %q\n", selection.Mode)
		return autoProjectSelectionNote{}, ExitError
	}
	return note, ExitSuccess
}

func isBareProjectSelection(req *Request) bool {
	if req == nil {
		return false
	}
	return !req.Global.All &&
		!req.Global.Impacted &&
		req.Global.Projects == "" &&
		!hasProjectSelectionFilters(req.Global)
}

func hasProjectSelectionFilters(g GlobalFlags) bool {
	return g.FilterTag != "" || g.ExcludeTag != "" || g.Exclude != ""
}

// DescribeProjectSelection renders what the run ASKED FOR, for a diagnostic
// that has to be actionable from a log alone. It quotes the flags rather than
// the resolved project list because an empty outcome is a question about the
// request: "--projects "/a,/b" matched nothing" says where to look, "0 projects
// matched" does not.
//
// It reads the request, so callers must use it BEFORE --impacted rewrites
// Projects into a concrete id list — or, as the empty-selection guard does,
// only on a branch --impacted never reaches.
//
// It is exported for an adapter that refuses an empty selection in the
// engine's words without planning, such as the launch of a verb's supervisor.
func DescribeProjectSelection(g GlobalFlags) string {
	var described string
	selector := strings.TrimSpace(g.Projects)
	switch {
	case g.Impacted || selector == impactedProjectsSentinel:
		described = "the impacted selection"
	case selector == "" || selector == "*":
		described = "the default selection (every project)"
	default:
		described = "--projects " + strconv.Quote(selector)
	}
	var filters []string
	if g.FilterTag != "" {
		filters = append(filters, "--tag "+strconv.Quote(g.FilterTag))
	}
	if g.ExcludeTag != "" {
		filters = append(filters, "--exclude-tag "+strconv.Quote(g.ExcludeTag))
	}
	if g.Exclude != "" {
		filters = append(filters, "--exclude "+strconv.Quote(g.Exclude))
	}
	if len(filters) > 0 {
		described += " filtered by " + strings.Join(filters, " ")
	}
	return described
}

func maybePrintAutoProjectSelectionNote(w io.Writer, note autoProjectSelectionNote, g GlobalFlags, count int) {
	if !shouldPrintAutoProjectSelectionNote(g) {
		return
	}
	printAutoProjectSelectionNote(w, note, count)
}

// impactedProjectsSentinel is what internal/cli's parser writes into
// Global.Projects for `--impacted`. It is a MODE, never a selector: reading
// Projects raw would classify an impacted run as an explicit selection.
const impactedProjectsSentinel = "[impacted]"

// impactedFallbackExplanation states the ONE branch that turns `--impacted`
// into a whole-workspace run. It is a format string taking the cause.
//
// That branch is not a selection: the change set could not be computed at all
// (an unresolvable baseline, a diff git refused), so the engine runs everything
// because running nothing would report a green gate over an unverified tree. The text names the cause, the consequence and the flag that turns the
// consequence into a failure, on stderr, which no adapter treats as a protocol
// channel.
const impactedFallbackExplanation = "putnami: --impacted could not compute the change set (%v) — " +
	"selecting EVERY project. Pass --impacted-strict to fail instead of running the whole workspace.\n"

// shouldPrintAutoProjectSelectionNote reports whether this run has a human
// notice stream to explain itself on: not quiet, not a machine channel, not a
// hosted run.
//
// The machine channels are named, rather than "any --output at all".
func shouldPrintAutoProjectSelectionNote(g GlobalFlags) bool {
	if g.Quiet {
		return false
	}
	switch protocolcli.OutputMode(g.Output) {
	case protocolcli.OutputAuto, protocolcli.OutputText:
	default:
		return false
	}
	return os.Getenv("K_SERVICE") == ""
}

// selectionEvidence is what the selection stage learned beyond the resolved
// selection itself: the changed paths an impacted run measured, its trace and
// the notices it prints after the run.
type selectionEvidence struct {
	changedPaths []string
	// openingEvents are the session records execute hands the scheduler to
	// record after its opening event: the --impacted selection's complete
	// trace (workspace.ImpactedSelection.TraceRecord), nil for any other
	// selection.
	openingEvents []jobmodel.SessionRecord
	// closingNotes are printed after the run: the --impacted change's size by
	// category and its mixed-intent warning
	// (workspace.ImpactedSelection.ChangeShapeEvidence), "" for any other
	// selection.
	closingNotes string
	// namedProjects holds the IDs of the projects the caller named one by
	// one with --projects or a positional target (planner.NamedProjects), nil for a
	// selection that named none, such as --all, --impacted or a bare run.
	namedProjects map[string]bool
	// taskScopes maps a selected project ID to the sorted IDs of the impacted
	// in-workspace extension projects whose tasks it runs
	// (workspace.ImpactedSelection.TaskScopes). buildPlan keeps those tasks
	// and their predecessors on such a project and drops the rest; a project
	// absent from the map runs every task. Nil for any other selection.
	taskScopes map[string][]string
}
