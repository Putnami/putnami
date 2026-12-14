package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	protocolcli "go.putnami.dev/protocol/cli"
	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	featureproto "go.putnami.dev/protocol/features"
	job "go.putnami.dev/protocol/job"
	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/cpubudget"
	"go.putnami.dev/sdk/extension/docslinks"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/treefacts"
	"go.putnami.dev/tooling/sdd/extension/internal/sdd"
	"go.putnami.dev/tooling/sdd/extension/internal/wsview"
)

// This file is the job half of @putnami/sdd: the task bodies the `validate` and
// `validate-workspace` commands run inside the DAG. Each is a thin adapter — build the view the wire entitles it
// to, call ONE engine builder, publish the diagnostics — because what a run
// DECIDES lives in internal/sdd and must be the same answer the interactive
// commands give.
//
// The two commands exist separately because their SUBJECTS differ, not for
// convenience. specs are about a project's own durable documents, so they run
// per project and their cache keys are that project's files. architecture is
// about the workspace graph, so it runs once and its key is the workspace's
// architecture declarations. Features run once too: their read set, and so
// their key, is the whole candidate cut, which every per-project copy keyed
// alike, and they state their findings as evidence fragments the CLI judges per
// selected project. One command cannot mix the two activations, which is what
// D1 settles.

// runFeaturesValidate is the features step of the workspace-scoped
// `validate-workspace` command: the durable feature manifests of every project
// and the evidence that backs them.
//
// It validates each project `validate` activates on as a per-project task
// would, and states what each evaluation reports as finding fragments in
// putnami-evidence.jsonl, its declared command-output file, which it writes on
// every run, empty when nothing is found. It publishes no diagnostic and
// succeeds whatever the findings say: the CLI reads the fragments after the
// session and fails the run on the error findings of the projects it selected.
// The task reads no selection, so it writes the same file under every
// selection.
//
// The task is cached (D8) on the input `git:**`, the workspace's Git candidate
// cut, an interim until the evidence collector keys each check on what it
// reads, and its findings read that cut and nothing else
// (sdd.BuildFeatureFindingsResult). An evidence source binding records
// each bound file's bytes or link text and its executable bit, which the key
// holds too; a submodule or an unmerged path produces no
// key, so a run that meets one is never served. Every project carries the
// tree base version, and nothing it writes names a commit, so two runs on one
// tree write the same bytes whatever the commit, the ref or the checkout.
//
// Across runs, the task keeps the evaluation of each project in a memo in the
// workspace scratch the job context names as its cacheRoot, and evaluates
// again only the projects whose reads answer otherwise (featuresMemo). The
// memo never changes what the task writes: a hit, a miss, a refused memo and
// none give the same bytes.
func runFeaturesValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	// The evaluations take the CPUs the scheduler grants the job, else the
	// CPUs Go grants the process.
	workspaceOptions, err := wsview.WorkspaceOptionsFromContext(ctx)
	if err != nil {
		return "", nil, protocolcli.Classify(err, protocolcli.ErrInvalidConfig)
	}
	report, fragments, err := sdd.BuildFeatureFindingsResultWithOptions(ws, workspaceOptions["sdd"], extensionReferences(ctx), cpubudget.Threads(), featuresMemo(ctx))
	if err != nil {
		return "", nil, err
	}
	if err := emitEvidenceFragments(ctx, emit, fragments); err != nil {
		return "", nil, err
	}
	emit.Summary(fmt.Sprintf("features: %d project(s), %d feature(s), %d requirement(s), %d evidence record(s); %d error and %d warning finding(s) stated as evidence",
		len(report.Projects), report.Summary.Features, report.Summary.Requirements, report.Summary.Evidence,
		report.Findings.Errors, report.Findings.Warnings))
	return finish(report, nil)
}

// featuresMemoFile is the memo of the features step, under the job's cacheRoot.
var featuresMemoFile = filepath.Join("sdd-features", "evaluations.memo")

// featuresMemo is the memo the features step keeps: a file under the
// workspace scratch directory the job context names as its cacheRoot, written
// by the code this executable holds. A context without an absolute cacheRoot,
// or an executable it cannot read, keeps no memo.
func featuresMemo(ctx *pctx.Context) sdd.FeatureFindingsMemo {
	if !filepath.IsAbs(ctx.CacheRoot) {
		return sdd.FeatureFindingsMemo{}
	}
	code := executableDigest()
	if code == "" {
		return sdd.FeatureFindingsMemo{}
	}
	return sdd.FeatureFindingsMemo{Path: filepath.Join(ctx.CacheRoot, featuresMemoFile), Code: code}
}

// executableDigest is the SHA-256 of the running executable, "" when it cannot
// be read.
func executableDigest() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return ""
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

// extensionReferences are the references a project's resolved extensions or
// dependencies name this extension by: its manifest name, the name the job
// context gives it, and, when it is loaded from a directory of the workspace,
// that directory's project id.
func extensionReferences(ctx *pctx.Context) []string {
	references := []string{extensionName}
	if ctx.Extension.Name != "" && ctx.Extension.Name != extensionName {
		references = append(references, ctx.Extension.Name)
	}
	if ctx.Extension.Root == "" || ctx.WorkspaceRoot == "" {
		return references
	}
	rel, err := filepath.Rel(ctx.WorkspaceRoot, ctx.Extension.Root)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return references
	}
	return append(references, wsproto.ProjectIDFromPath(filepath.ToSlash(rel)))
}

// emitEvidenceFragments writes fragments as the task's evidence fragment file,
// in the command output the job context names, and announces it under its
// reserved artifact id. It writes the file on every run, empty when there is
// no fragment, so a cache hit restores the same bytes a run writes.
//
// A string member longer than evidence.MaxStringBytes is cut at the last
// character boundary within it, as the protocol asks a producer to do. A file
// holds at most evidence.MaxFragments fragments: past it, the task fails and
// says so, since a file it cut short would hide findings.
func emitEvidenceFragments(ctx *pctx.Context, emit *jsonl.Emitter, fragments []evidence.Fragment) error {
	if ctx.OutputPath == "" {
		return protocolcli.Classify(
			fmt.Errorf("the job context names no output path for %s", evidence.FragmentFilename),
			protocolcli.ErrInvalidConfig,
		)
	}
	if len(fragments) > evidence.MaxFragments {
		return protocolcli.Classify(fmt.Errorf(
			"the validation found %d distinct findings, more than the %d one %s holds: fix the findings it reports, then run it again",
			len(fragments), evidence.MaxFragments, evidence.FragmentFilename), protocolcli.ErrInvalidConfig)
	}
	bounded := make([]evidence.Fragment, len(fragments))
	for i, fragment := range fragments {
		fragment.Source.Tool = boundedString(fragment.Source.Tool)
		fragment.Subject.Path = boundedString(fragment.Subject.Path)
		fragment.Subject.Symbol = boundedString(fragment.Subject.Symbol)
		fragment.Rule = boundedString(fragment.Rule)
		fragment.Message = boundedString(fragment.Message)
		bounded[i] = fragment
	}
	encoded, err := evidence.EncodeFragments(bounded)
	if err != nil {
		return protocolcli.Classify(fmt.Errorf("encode evidence fragments: %w", err), protocolcli.ErrInvalidConfig)
	}
	if err := os.MkdirAll(ctx.OutputPath, 0o755); err != nil {
		return protocolcli.Classify(fmt.Errorf("prepare evidence fragment output: %w", err), protocolcli.ErrInvalidConfig)
	}
	destination := filepath.Join(ctx.OutputPath, evidence.FragmentFilename)
	if err := os.WriteFile(destination, encoded, 0o644); err != nil {
		return protocolcli.Classify(fmt.Errorf("write evidence fragments: %w", err), protocolcli.ErrInvalidConfig)
	}
	emit.Artifact(evidence.FragmentArtifactID, "Evidence fragments", "report", destination)
	return nil
}

// boundedString cuts value to evidence.MaxStringBytes at the last character
// boundary within it.
func boundedString(value string) string {
	if len(value) <= evidence.MaxStringBytes {
		return value
	}
	cut := evidence.MaxStringBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

// runSpecsValidate is the second step: the specs that detail those features,
// their decision links, and the completeness gaps around them.
//
// Its declared inputs are the project's own authored features, in
// putnami.features.json or features/*.json, and its direct specs/*.json
// children, beside four workspace ports: the identity tier it resolves
// against, the external specs and decision records it reads, the support
// catalog its completeness assessment reads, and the spec length allowance. Together they are exactly the
// documents this evaluation reads, which is what makes it cacheable at all. The narrowing that follows is stated
// rather than hidden: a workspace-wide question ("is this feature id declared
// twice ANYWHERE?") is not this task's to answer, because answering it would
// mean reading every project's manifest under a key that names one project's
// files. `putnami specs validate` unscoped keeps that question.
func runSpecsValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, selection, err := projectValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	ws.NamesNoCommit = true
	report, projection, verdict := sdd.BuildSpecValidationWithCriteria(ws, selection)
	publishDiagnostics(emit, report.Diagnostics)
	if verdict == nil {
		if err := emitCriteriaProjection(ctx, emit, projection); err != nil {
			return "", nil, err
		}
	}
	emit.Summary(fmt.Sprintf("specs: %d spec(s) for %d authored feature(s), %d publishable project(s) assessed",
		report.Summary.Specs, report.Summary.AuthoredFeatures, report.Summary.PublishableProjects))
	return finish(report, verdict)
}

// emitCriteriaProjection writes the executable-criteria projection this
// project's specs derive (decision 9, fixed: the extension judges what a
// run is expected to prove; core collects observations and sanctions). The
// artifact is the task's declared output, so a cache hit restores the same
// bytes an uncached run writes; a project whose specs state no requirement
// writes nothing, which the declaration marks optional.
func emitCriteriaProjection(ctx *pctx.Context, emit *jsonl.Emitter, projection *featureproto.SpecCriteriaProjection) error {
	if projection == nil || len(projection.Groups) == 0 {
		return nil
	}
	if ctx.OutputPath == "" {
		return protocolcli.Classify(
			fmt.Errorf("the job context names no output path for the criteria projection"),
			protocolcli.ErrInvalidConfig,
		)
	}
	encoded, err := featureproto.MarshalSpecCriteriaProjection(projection)
	if err != nil {
		return protocolcli.Classify(fmt.Errorf("encode criteria projection: %w", err), protocolcli.ErrInvalidConfig)
	}
	if err := os.MkdirAll(ctx.OutputPath, 0o755); err != nil {
		return protocolcli.Classify(fmt.Errorf("prepare criteria projection output: %w", err), protocolcli.ErrInvalidConfig)
	}
	destination := filepath.Join(ctx.OutputPath, featureproto.SpecCriteriaProjectionFilename)
	if err := os.WriteFile(destination, encoded, 0o644); err != nil {
		return protocolcli.Classify(fmt.Errorf("write criteria projection: %w", err), protocolcli.ErrInvalidConfig)
	}
	// The event names the ABSOLUTE destination, the same spelling the Go
	// extension's coverage artifact uses: the CLI normalizes an absolute path
	// under the workspace to its workspace-relative display form, while a bare
	// filename would be resolved lexically against this task's project cwd and
	// point at a file that does not exist there.
	emit.Artifact(featureproto.SpecCriteriaProjectionArtifactID, "Executable criteria projection", "report", destination)
	return nil
}

// runArchitectureValidate is the whole of the workspace-scoped
// `validate-workspace` command: ARC/DARC declarations, and the exact
// cross-domain project edges the resolved workspace graph contains.
//
// It runs WITHOUT a baseline (D9). The comparison is a git read, and this
// task's declared inputs are committed file patterns only (ARC declarations,
// capability evidence, and the workspace policy file), so folding a commit into
// the verdict would make a cached answer depend on state the key does not name.
// Dropping it makes the check stricter rather than laxer — nothing is excused
// as known debt — and shrink-only ratcheting stays with the interactive
// command.
func runArchitectureValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	workspaceOptions, err := wsview.WorkspaceOptionsFromContext(ctx)
	if err != nil {
		return "", nil, protocolcli.Classify(
			fmt.Errorf("decode workspace architecture verification policy: %w", err),
			protocolcli.ErrInvalidConfig,
		)
	}
	mode, source, err := featureproto.ResolveWorkspaceVerificationMode(
		featureproto.VerificationDomainArchitecture,
		"putnami.workspace.json",
		workspaceOptions,
	)
	if err != nil {
		return "", nil, protocolcli.Classify(
			fmt.Errorf("resolve workspace architecture verification policy: %w", err),
			protocolcli.ErrInvalidConfig,
		)
	}
	taskReport := sdd.ArchitectureTaskReport{
		Mode:                mode,
		ModeSource:          source,
		AutomaticEvaluation: mode != featureproto.VerificationModeOff,
	}
	if mode == featureproto.VerificationModeOff {
		emit.Summary(fmt.Sprintf("architecture: automatic evaluation skipped (mode=%s source=%s)", mode, source))
		return finish(taskReport, nil)
	}

	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return finish(taskReport, err)
	}
	report, verdict := sdd.BuildArchitectureWorktreeValidationResult(ws)
	taskReport.ArchitectureValidationReport = &report
	publishDiagnostics(emit, report.Diagnostics)
	// Findings are the ratchet's verdict on the graph rather than a complaint
	// about one document, so they carry an edge and no path. They are published
	// with an empty file position instead of an invented one: guessing which of
	// the two manifests is "the" file would send half the readers to the wrong
	// one.
	for _, finding := range report.Findings {
		severity := finding.Severity
		if mode == featureproto.VerificationModeReport {
			severity = diag.Warning
		}
		emit.DiagnosticWithCode(string(severity), finding.Message, "", 0, 0, finding.Code)
	}
	emit.Summary(fmt.Sprintf("architecture: %d domain(s), %d declared edge(s), %d observed edge(s), %d finding(s), mode=%s source=%s",
		report.Summary.Domains, report.Summary.DeclaredEdges, report.Summary.ObservedEdges, report.Summary.Findings,
		mode, source))
	if mode == featureproto.VerificationModeReport && report.StructurallyCoherent() {
		verdict = nil
	}
	return finish(taskReport, verdict)
}

// runSpecsRatchetValidate is the second step of the workspace-scoped
// `validate-workspace` command: the rollout ratchet of the executable-spec
// gate. It derives the CURRENT enforce floor from the committed
// manifests and options and compares it against the committed
// specs.baseline.json files with the protocol's shrink-only rule, then fails a
// committed file that `putnami specs baseline --update` would rewrite.
//
// Like `architecture-validate` it runs over the CURRENT WORKTREE ONLY and
// reads no git history: both sides of the comparison are committed files the
// task's input patterns name, so a cached verdict never depends on state the
// key does not cover. The reviewed policy change the epic requires is an edit
// to the committed baseline in the same diff — which changes an input and
// re-keys the task.
func runSpecsRatchetValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	ws.NamesNoCommit = true
	report, verdict := sdd.BuildSpecsRatchetResult(ws)
	publishDiagnostics(emit, report.Diagnostics)
	enforced := 0
	if report.Current != nil {
		enforced = len(report.Current.Projects)
	}
	emit.Summary(fmt.Sprintf("specs ratchet: %d enforced project(s), baseline %d, %d regression(s), %d lost requirement(s), %d stale file(s)",
		enforced, report.Summary.BaselineProjects, report.Summary.RegressedProjects, report.Summary.LostRequirements, len(report.Stale)))
	return finish(report, verdict)
}

// runDecisionsValidate is the third step of the workspace-scoped
// `validate-workspace` command: every committed decision registry — the root
// one and each project's, a decisions/ directory or one decisions.json — read
// for what belongs to no single project (usable registries, unique ids,
// resolving ADR links, and a project that runs validate for each project
// registry), and the root registry's checks against the files they name.
//
// A check's read set is whatever its own `files` globs name, and those globs
// are authored per repository, so no task-input pattern can name it. The task
// is keyed on what the decisions:workspace input selector lists, so an edit
// to a file no root glob names replays it from the cache.
//
// There is no verification-mode knob. `architecture` has one because a
// workspace adopts a graph gradually; a decision a repository has written down
// and dated is either held or re-decided, and a "report" mode for it would be
// the silent re-decision the registry exists to prevent.
func runDecisionsValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	report, verdict := sdd.BuildWorkspaceDecisionsResult(ws)
	return publishDecisions(emit, report, verdict)
}

// runProjectDecisionsValidate is the decisions step of a project's
// `validate`: the project's own registry, proved against the files its checks
// name inside the project directory, keyed on what the decisions:project input
// selector lists.
func runProjectDecisionsValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, selection, err := projectValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	report, verdict := sdd.BuildProjectDecisionsResult(ws, selection.ProjectIDs[0])
	return publishDecisions(emit, report, verdict)
}

func publishDecisions(emit *jsonl.Emitter, report sdd.DecisionsReport, verdict error) (string, map[string]any, error) {
	publishDiagnostics(emit, report.Diagnostics)
	// One diagnostic per violating file, anchored on that file rather than on
	// the registry: the reader has to open the file that broke the decision,
	// and the message already names the decision that was broken.
	for _, finding := range report.Findings {
		emit.DiagnosticWithCode(string(diag.Error), finding.Message, finding.Path, 0, 0,
			featureproto.ErrorCodeDecisionViolated)
	}
	if notice := sdd.ReviewOnlyNotice(report); notice != "" {
		emit.SummaryWithData(notice, map[string]any{"visibility": "always"})
	}
	emit.Summary(fmt.Sprintf("decisions: %d registr(ies), %d settled (%d enforced, %d review-only), %d file(s) checked, %d violation(s)",
		len(report.Registries), report.Summary.Decisions, report.Summary.Enforced, report.Summary.ReviewOnly,
		report.Summary.FilesChecked, report.Summary.Violations))
	return finish(report, verdict)
}

// runRecipesValidate is the fourth step of the workspace-scoped
// `validate-workspace` command: every committed `<lang>/samples/recipes.json`.
// A recipe that names a sample the worktree does not contain, or a
// second recipe for one intention, fails naming the index entry.
//
// It reads the candidate cut its context carries and is cached on what the
// recipes:workspace input selector lists, beside the listing of that cut: a
// sample directory exists when it holds a candidate file, so renaming,
// emptying or deleting one moves the key, and an edit to a file no index
// names replays the verdict.
func runRecipesValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	report, verdict := sdd.BuildRecipesResult(ws)
	publishDiagnostics(emit, report.Diagnostics)
	emit.Summary(fmt.Sprintf("recipes: %d recipe(s) in %d index(es), %d diagnostic(s)",
		report.Recipes, len(report.Indexes), len(report.Diagnostics)))
	return finish(report, verdict)
}

// runCodeownersSync is the fifth step of the workspace-scoped
// `validate-workspace` command. It renders .github/CODEOWNERS from the
// owners each putnami.json declares and rewrites the committed file when it
// differs, so the file follows the declarations without a command of its own.
// A stale or missing committed file is written on CI too, where the rule that
// fails a run whose gate changed the tree reports it.
//
// It reads the candidate cut and is cached on `git:` inputs that name every
// putnami.json and specs baseline it reads and the file it rewrites.
// The CLI never replays a run that rewrote the file: the next run is keyed on
// the rewritten bytes, and only its clean result is replayed.
func runCodeownersSync(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	workspaceOptions, err := wsview.WorkspaceOptionsFromContext(ctx)
	if err != nil {
		return "", nil, protocolcli.Classify(
			fmt.Errorf("decode workspace owners: %w", err),
			protocolcli.ErrInvalidConfig,
		)
	}
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	report, verdict := sdd.BuildCodeownersResult(ws, workspaceOptions)
	publishDiagnostics(emit, report.Diagnostics)
	switch {
	case verdict != nil:
		emit.Summary(fmt.Sprintf("codeowners: %d finding(s), %s not written", len(report.Diagnostics), sdd.CodeownersPath))
	case !report.Adopted:
		emit.Summary("codeowners: no owners declared, " + sdd.CodeownersPath + " left alone")
	case report.Written:
		emit.Summary(fmt.Sprintf("codeowners: %d rule(s), %s rewritten", len(report.Rules), sdd.CodeownersPath))
	default:
		emit.Summary(fmt.Sprintf("codeowners: %d rule(s), %s up to date", len(report.Rules), sdd.CodeownersPath))
	}
	return finish(report, verdict)
}

// runDocsLinksValidate is the sixth step of the workspace-scoped
// `validate-workspace` command. It checks the relative links of every
// document of the workspace, whatever the selection, with the SDK's docslinks
// rule: the one link check of the workspace.
//
// A link may name any file of the workspace, so the step reads the candidate
// cut through one docslinks.Reader. The task is cached on what the
// docs:workspace selector lists and on the listing of the cut: deleting or
// renaming a link target moves the key, and an ignored file is neither read
// nor keyed.
func runDocsLinksValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	workspaceOptions, err := wsview.WorkspaceOptionsFromContext(ctx)
	if err != nil {
		return "", nil, protocolcli.Classify(
			fmt.Errorf("decode workspace lint options: %w", err),
			protocolcli.ErrInvalidConfig,
		)
	}
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	report, findings, verdict := sdd.BuildDocsLinksResult(ws, workspaceOptions)
	docslinks.Emit(emit, ws.Root, findings)
	emit.Summary(fmt.Sprintf("docs-links: %d document(s), %d broken link(s)",
		report.Documents, len(report.Findings)))
	return finish(report, verdict)
}

// runBreakingMarkerValidate is the seventh step of the workspace-scoped
// `validate-workspace` command. It compares the proposed squash message the
// runner sets in PUTNAMI_PROPOSAL_MESSAGE with the commits the change adds since
// the run's impacted baseline, and fails when a commit declares a breaking
// change the message drops.
//
// The baseline is the one the run's `--impacted` selection resolved, and only
// that one: a run that selected its projects another way names no range, and
// the engine refuses to compare a message against nothing. The step reads the
// history its job context carries, needs no membership, and is served from
// the cache under a key that holds the variable and that history.
func runBreakingMarkerValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	baseline := ""
	if ctx.Selection != nil && ctx.Selection.Mode == pctx.SelectionModeImpacted {
		baseline = ctx.Selection.Baseline
	}
	report, verdict := sdd.BuildBreakingMarkerResultFrom(changeHistory(ctx), ctx.WorkspaceRoot, os.Getenv(sdd.ProposalMessageEnv), baseline)
	publishDiagnostics(emit, report.Diagnostics)
	switch {
	case !report.Proposal:
		emit.Summary("breaking marker: " + report.Note)
	case verdict == nil:
		emit.Summary(fmt.Sprintf("breaking marker: %d commit(s) since %s, %d breaking, squash commit declares a break: %t",
			report.Commits, report.Baseline, len(report.Breaking), report.Declares))
	}
	return finish(report, verdict)
}

// runAgentAttributionValidate is the eighth step of the workspace-scoped
// `validate-workspace` command. When the workspace sets
// options.sdd.agentAttribution to "forbid", it reads the proposed squash
// message the runner sets in PUTNAMI_PROPOSAL_MESSAGE and fails naming each
// line that signs it for an agent: a "Generated by" footer, a Co-Authored-By
// trailer for a model, a link to the agent's session.
//
// The step reads no file and needs no membership. Its cache key holds the
// variable, as an env input, and the workspace config that holds the option.
func runAgentAttributionValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	workspaceOptions, err := wsview.WorkspaceOptionsFromContext(ctx)
	if err != nil {
		return "", nil, protocolcli.Classify(
			fmt.Errorf("decode workspace options: %w", err),
			protocolcli.ErrInvalidConfig,
		)
	}
	report, verdict := sdd.BuildAgentAttributionResult(os.Getenv(sdd.ProposalMessageEnv), workspaceOptions["sdd"])
	publishDiagnostics(emit, report.Diagnostics)
	switch {
	case report.Note != "":
		emit.Summary("agent attribution: " + report.Note)
	case verdict == nil:
		emit.Summary(fmt.Sprintf("agent attribution: the squash commit %q names no agent", report.Subject))
	}
	return finish(report, verdict)
}

// runFeatureCoverageValidate is the ninth step of the workspace-scoped
// `validate-workspace` command. Every member of the workspace carries a
// feature of its own, a spec, or a reviewed featureAuthority, unless the
// committed debt list in options.sdd.featureCoverage.debt names it; the list
// is exact, so an entry whose project is covered fails until it is removed. A
// workspace that declares no list has not adopted the gate and passes with a
// note.
//
// It reads the candidate cut and is cached on what the specs:workspace
// selector lists, every manifest and spec it reads, and on the listing of the
// cut. Each member's putnami.json reaches it on the wire, and the key holds
// the membership with its configs, so declaring a featureAuthority moves it.
func runFeatureCoverageValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	workspaceOptions, err := wsview.WorkspaceOptionsFromContext(ctx)
	if err != nil {
		return "", nil, protocolcli.Classify(
			fmt.Errorf("decode workspace options: %w", err),
			protocolcli.ErrInvalidConfig,
		)
	}
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	report, verdict := sdd.BuildFeatureCoverageResult(ws, workspaceOptions)
	publishDiagnostics(emit, report.Diagnostics)
	if report.Note != "" {
		emit.Summary("feature coverage: " + report.Note)
	} else {
		emit.Summary(fmt.Sprintf("feature coverage: %d project(s), %d with a feature or spec, %d with featureAuthority, %d in debt, %d finding(s)",
			report.Projects, report.FeatureOrSpec, report.Authority, len(report.Debt), len(report.Diagnostics)))
	}
	return finish(report, verdict)
}

// runFeatureCoverageRatchetValidate is the tenth step of the workspace-scoped
// `validate-workspace` command. It reads options.sdd.featureCoverage.debt in
// putnami.workspace.json at the merge base of the run's impacted baseline and
// HEAD, and fails naming each current entry that list does not hold: the debt
// list only shrinks. A run that selected its
// projects another way names no baseline and passes with a note.
//
// The step reads the history its job context carries, and the current lists
// from putnami.workspace.json: its key holds both.
func runFeatureCoverageRatchetValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	workspaceOptions, err := wsview.WorkspaceOptionsFromContext(ctx)
	if err != nil {
		return "", nil, protocolcli.Classify(
			fmt.Errorf("decode workspace options: %w", err),
			protocolcli.ErrInvalidConfig,
		)
	}
	baseline := ""
	if ctx.Selection != nil && ctx.Selection.Mode == pctx.SelectionModeImpacted {
		baseline = ctx.Selection.Baseline
	}
	report, verdict := sdd.BuildFeatureCoverageRatchetResultFrom(changeHistory(ctx), ctx.WorkspaceRoot, workspaceOptions, baseline)
	publishDiagnostics(emit, report.Diagnostics)
	switch {
	case report.Note != "":
		emit.Summary("feature coverage ratchet: " + report.Note)
	case verdict == nil:
		emit.Summary(fmt.Sprintf("feature coverage ratchet: no new debt entry (%d now, %d at the merge base %s with %s)",
			len(report.Debt), len(report.BaselineDebt), report.MergeBase[:min(12, len(report.MergeBase))], report.Baseline))
	}
	return finish(report, verdict)
}

// runVerdictPolicyValidate is the eleventh step of the workspace-scoped
// `validate-workspace` command: every putnami.verdict-policy.json of the
// workspace. A file whose content the ci protocol refuses fails with the
// protocol's code. A file that is not at the root, in a scope directory or in
// a project directory fails with sdd.verdict_policy_location. A workspace
// without a policy file passes.
//
// The step reads the policy files of the candidate cut, and the putnami.json of
// a directory above a project that holds one. Its cache key names the policy
// file, putnami.workspace.json and every putnami.json.
func runVerdictPolicyValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, err := workspaceValidationView(ctx)
	if err != nil {
		return "", nil, err
	}
	report, verdict := sdd.BuildVerdictPolicyResult(ws)
	publishDiagnostics(emit, report.Diagnostics)
	emit.Summary(fmt.Sprintf("verdict policy: %d file(s), %d diagnostic(s)", len(report.Policies), len(report.Diagnostics)))
	return finish(report, verdict)
}

// runVersionPinsValidate is the twelfth step of the workspace-scoped
// `validate-workspace` command: every Putnami version pin of the workspace
// names one version. An extension or template putnami.workspace.json pins to
// an exact release must be the release putnami.lock.json records, an
// @putnami/* npm package one version across every package.json, and a
// go.putnami.dev module one replace version across go.work and the go.mod of
// each module it uses. A failure says that pins move only through
// `putnami upgrade`.
//
// The step reads no project graph, only the files that hold pins, which its
// cache key names, and the candidate cut it lists package.json files from.
func runVersionPinsValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	ws, _ := wsview.FromContext(ctx)
	if ws == nil {
		return "", nil, protocolcli.Classify(fmt.Errorf("the job context carries no workspace"), protocolcli.ErrInvalidConfig)
	}
	report, verdict := sdd.BuildVersionPinsResult(ws)
	publishDiagnostics(emit, report.Diagnostics)
	if verdict == nil {
		emit.Summary(fmt.Sprintf("version pins: %d pin(s) in %d file(s) agree", report.Pins, len(report.Files)))
	}
	return finish(report, verdict)
}

// projectValidationView builds the membership and the projection a PROJECT-
// SCOPED validation task runs over.
//
// The two are deliberately different sizes, and that is the engines' own
// two-tier contract rather than a convenience here (internal/features/scope.go).
// MEMBERSHIP is the whole workspace: durable feature manifests are the only
// artifacts that mint an identity, and a feature relation resolves against
// every one of them, so a view that saw one project reported a real
// cross-project relation as dangling — measured on go/templates/go-library,
// whose parent feature is authored in tooling/scaffold. PROJECTION is the job's
// OWN project: everything this task OWNS and reports is its project's.
//
// The projection is never the run's selection. The run selection says which
// projects the invocation acts on; this task acts on exactly one of them, and
// scoping it to the rest would make its verdict depend on how many siblings
// happened to be selected beside it — the same key, two answers.
//
// The selection report names no baseline either. The task that reads this
// view is cached, and no key reads the ref an impacted run measured against:
// a replayed report would name another run's ref.
func projectValidationView(ctx *pctx.Context) (*wsview.Workspace, sdd.Selection, error) {
	ws, _ := wsview.FromContext(ctx)
	if ws == nil || len(ws.Projects) == 0 {
		return nil, sdd.Selection{}, protocolcli.Classify(
			fmt.Errorf("the job context names no project to validate"),
			protocolcli.ErrInvalidConfig,
		)
	}
	own := wsproto.ProjectIDFromPath(ctx.Project.Path)
	if ws.ProjectByID(own) == nil {
		return nil, sdd.Selection{}, protocolcli.Classify(
			fmt.Errorf("the job runs for project %q, which the workspace membership on the wire does not contain", own),
			protocolcli.ErrInvalidConfig,
		)
	}
	selection := sdd.Selection{
		Mode:       pctx.SelectionModeProjects,
		Scoped:     true,
		ProjectIDs: []string{own},
	}
	return ws, selection, nil
}

// workspaceValidationView builds the membership a WORKSPACE-SCOPED validation
// task runs over, and refuses when the wire did not publish one.
//
// The refusal is the point. `architecture validate` asks two workspace-wide
// questions — is every project a manifest names a real member, and does any
// project depend across a domain boundary without a declared binding — and
// neither is answerable from a subset. Given only the selection, a narrowed run
// reports a real member as absent and never walks an edge into an unselected
// project: a false violation and a missed one. wsview attaches the
// incomplete-view warning in that case and the engine fails closed on it; this
// only turns the missing membership into a message that names the cause.
func workspaceValidationView(ctx *pctx.Context) (*wsview.Workspace, error) {
	ws, _ := wsview.FromContext(ctx)
	if ws == nil {
		return nil, protocolcli.Classify(
			fmt.Errorf("the job context carries no workspace"),
			protocolcli.ErrInvalidConfig,
		)
	}
	if len(ctx.WorkspaceProjects) == 0 {
		return nil, protocolcli.Classify(
			fmt.Errorf("the job context carries no workspace membership (`workspaceProjects`), "+
				"so no workspace-wide architecture verdict is provable; this orchestrator predates the member"),
			protocolcli.ErrInvalidConfig,
		)
	}
	return ws, nil
}

// publishDiagnostics forwards the engine's findings onto the JSONL wire so the
// CLI renders them the way it renders every other task's, and so a reader sees
// WHICH document failed rather than only that something did.
//
// The diagnostic Field is either "<path>" or "<path>#<member>", the convention
// discovery and the protocol validators already share, so it lands in the file
// position unchanged. There is no line number to report: these documents are
// validated as parsed JSON, not as text.
func publishDiagnostics(emit *jsonl.Emitter, diagnostics []diag.Diagnostic) {
	for _, finding := range diagnostics {
		emit.DiagnosticWithCode(string(finding.Severity), finding.Message, finding.Field, 0, 0, finding.Code)
	}
}

// finish turns an engine report into the JSONL result payload.
//
// The report travels whole: the engine already decided what a run may claim,
// and re-projecting it here would be a second opinion about the same verdict.
// A failing verdict returns the error as well, which is what selects the
// process exit code through the shared taxonomy.
func finish(report any, verdict error) (string, map[string]any, error) {
	data, err := reportData(report)
	if err != nil {
		return "", nil, err
	}
	if verdict != nil {
		return "", data, verdict
	}
	return "OK", data, nil
}

func reportData(report any) (map[string]any, error) {
	encoded, err := json.Marshal(report)
	if err != nil {
		return nil, protocolcli.Classify(fmt.Errorf("encode validation report: %w", err), protocolcli.ErrInvalidConfig)
	}
	var data map[string]any
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, protocolcli.Classify(fmt.Errorf("decode validation report: %w", err), protocolcli.ErrInvalidConfig)
	}
	return data, nil
}

// changeHistory is the history of the change since the run's impacted baseline
// the job context carries, or nil (treefacts.ChangeHistory).
func changeHistory(ctx *pctx.Context) *job.ChangeHistory {
	history, _ := treefacts.From(ctx).ChangeHistory()
	return history
}
