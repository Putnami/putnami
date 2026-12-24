package main

import (
	"path/filepath"
	goruntime "runtime"
	"strings"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/build"
	"go.putnami.dev/typescript/extension/internal/errs"
	"go.putnami.dev/typescript/extension/internal/project"
)

func runBuild(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)

	flags := build.ResolveBuildFlags(
		ctx.Params.Bool("generate", false),
		ctx.Params.Bool("transpile", false),
		ctx.Params.Bool("types", false),
		ctx.Params.Bool("compile", false),
	)

	bunBin, err := resolveBunBin()
	if err != nil {
		return "FAILED", nil, err
	}

	// Phase 1: Generate
	var genResult *build.GenerateResult
	if flags.RunGenerate {
		emit.PhaseStart("generate")
		genResult, err = doGenerate(ctx, emit, projectPath, emit.Log)
		if err != nil {
			emit.PhaseEnd("generate", "failed")
			if !emitCapabilityDiagnostics(emit, err.Error()) {
				emit.DiagnosticWithCode("error", "Generate phase failed: "+err.Error(), "", 0, 0, codeOr(err, errs.CodeGenerateFailed).String())
			}
			return "FAILED", nil, nil
		}
		emit.PhaseEnd("generate", "success")
	} else {
		genResult = loadGenerateResult(projectPath)
	}

	if !flags.RunTranspile && !flags.RunTypes && !flags.RunCompile {
		emit.Log("info", "Generated artifacts for "+ctx.Project.Name)
		emit.Summary("generated")
		return "OK", nil, nil
	}

	// Phase 2: Transpile
	if flags.RunTranspile {
		emit.PhaseStart("transpile")
		libOutput := filepath.Join(ctx.OutputPath, "lib")
		params, err := transpileParams(ctx)
		if err != nil {
			emit.PhaseEnd("transpile", "failed")
			return "FAILED", nil, err
		}
		files, errors, err := build.RunTranspile(bunBin, projectPath, libOutput, params)
		if err != nil {
			emit.PhaseEnd("transpile", "failed")
			return "FAILED", nil, err
		}
		if len(errors) > 0 {
			emit.PhaseEnd("transpile", "failed")
			for _, e := range errors {
				emit.DiagnosticWithCode("error", e, "", 0, 0, errs.CodeTranspileError.String())
			}
			return "FAILED", nil, nil
		}
		if emitDiagnostics(emit, checkBunAPIsOnNode(bunBin, projectPath, params)) {
			emit.PhaseEnd("transpile", "failed")
			return "FAILED", nil, nil
		}
		emit.Metric("transpiled-files", len(files), "count")
		emit.PhaseEnd("transpile", "success")
	}

	// Phase 3: Types
	if flags.RunTypes {
		emit.PhaseStart("types")
		typesOutput := filepath.Join(ctx.OutputPath, "types")
		buildInfoDir := typesBuildInfoDir(ctx.CacheRoot, filepath.Base(ctx.OutputPath), ctx.Project.Path)
		typesResult, err := build.RunTypes(bunBin, projectPath, typesOutput, buildInfoDir, emitsDeclarations(ctx.Project.Type))
		if err != nil {
			emit.PhaseEnd("types", "failed")
			return "FAILED", nil, err
		}
		if len(typesResult.GeneratedFiles) > 0 {
			emit.Metric("type-declarations", len(typesResult.GeneratedFiles), "count")
		}
		if !typesResult.Success {
			for _, d := range typesResult.Diagnostics {
				emit.DiagnosticWithCode(d.Category, d.Message, d.File, d.Line, d.Column, d.Code)
			}
			if len(typesResult.Diagnostics) == 0 && typesResult.RawOutput != "" {
				emit.Log("error", typesResult.RawOutput)
			}
			reportPutnamiReleaseSkew(emit, ctx.WorkspaceRoot, projectPath)
			emit.PhaseEnd("types", "failed")
			return "FAILED", nil, nil
		}
		emit.PhaseEnd("types", "success")
	}

	// Phase 4: Compile
	if flags.RunCompile {
		emit.PhaseStart("compile")
		compileOutput := filepath.Join(ctx.OutputPath, "compile")
		entrypoint := resolveCompileEntrypoint(ctx, genResult)
		if entrypoint == "" {
			emit.Log("debug", "No compile entrypoint found — skipping compile phase.")
			emit.PhaseEnd("compile", "success")
		} else {
			outcome, err := compileProject(ctx, bunBin, projectPath, compileOutput, entrypoint)
			if err != nil {
				if errs.CodeOf(err) == errs.CodeUnknown {
					emit.PhaseEnd("compile", "failed")
					return "FAILED", nil, err
				}
				emit.DiagnosticWithCode("error", err.Error(), "", 0, 0, errs.CodeOf(err).String())
				emit.PhaseEnd("compile", "failed")
				return "FAILED", nil, nil
			}
			if len(outcome.errors) > 0 {
				for _, e := range outcome.errors {
					emit.DiagnosticWithCode("error", e, "", 0, 0, errs.CodeCompileError.String())
				}
				emit.PhaseEnd("compile", "failed")
				return "FAILED", nil, nil
			}
			for _, warning := range outcome.warnings {
				emit.Diagnostic("warning", warning, "", 0)
			}
			emit.Metric(outcome.metric, outcome.count, "count")
			emitCompileSummary(emit, ctx.WorkspaceRoot, projectPath, outcome.artifacts)
			emit.PhaseEnd("compile", "success")
		}
	}

	return "OK", nil, nil
}

func runBuildTranspile(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	if len(ctx.SelectedProjects) > 0 {
		return runBuildTranspileBatch(ctx)
	}
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	if compilesWithTsc(ctx, projectPath) {
		emit.Info("the project compiles with tsc in the tsc step")
		return "OK", nil, nil
	}
	bunBin, err := resolveBunBin()
	if err != nil {
		return "FAILED", nil, err
	}

	emit.PhaseStart("transpile")
	libOutput := filepath.Join(ctx.OutputPath, "lib")
	params, err := transpileParams(ctx)
	if err != nil {
		emit.PhaseEnd("transpile", "failed")
		return "FAILED", nil, err
	}
	files, errors, err := build.RunTranspile(bunBin, projectPath, libOutput, params)
	if err != nil {
		emit.PhaseEnd("transpile", "failed")
		return "FAILED", nil, err
	}
	if len(errors) > 0 {
		for _, e := range errors {
			emit.DiagnosticWithCode("error", e, "", 0, 0, errs.CodeTranspileError.String())
		}
		emit.PhaseEnd("transpile", "failed")
		return "FAILED", nil, nil
	}
	if emitDiagnostics(emit, checkBunAPIsOnNode(bunBin, projectPath, params)) {
		emit.PhaseEnd("transpile", "failed")
		return "FAILED", nil, nil
	}
	emit.Metric("transpiled-files", len(files), "count")
	emit.PhaseEnd("transpile", "success")
	return "OK", nil, nil
}

func runBuildTypes(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	if len(ctx.SelectedProjects) > 0 {
		return runBuildTypesBatch(ctx)
	}
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	if compilesWithTsc(ctx, projectPath) {
		emit.Info("the project compiles with tsc in the tsc step")
		return "OK", nil, nil
	}
	bunBin, err := resolveBunBin()
	if err != nil {
		return "FAILED", nil, err
	}

	emit.PhaseStart("types")
	typesOutput := filepath.Join(ctx.OutputPath, "types")
	buildInfoDir := typesBuildInfoDir(ctx.CacheRoot, filepath.Base(ctx.OutputPath), ctx.Project.Path)
	typesResult, err := build.RunTypes(bunBin, projectPath, typesOutput, buildInfoDir, emitsDeclarations(ctx.Project.Type))
	if err != nil {
		emit.PhaseEnd("types", "failed")
		return "FAILED", nil, err
	}
	if len(typesResult.GeneratedFiles) > 0 {
		emit.Metric("type-declarations", len(typesResult.GeneratedFiles), "count")
	}
	if !typesResult.Success {
		for _, d := range typesResult.Diagnostics {
			emit.DiagnosticWithCode(d.Category, d.Message, d.File, d.Line, d.Column, d.Code)
		}
		if len(typesResult.Diagnostics) == 0 && typesResult.RawOutput != "" {
			emit.Log("error", typesResult.RawOutput)
		}
		emit.PhaseEnd("types", "failed")
		return "FAILED", nil, nil
	}
	emit.PhaseEnd("types", "success")
	return "OK", nil, nil
}

// emitsDeclarations reports whether the types step of a project of this type
// emits declarations: every project but an application, which nothing
// imports. An untyped project may be a library, so it keeps them.
func emitsDeclarations(projectType string) bool {
	return projectType != "application"
}

// typesBuildInfoDir derives the persistent warm directory that backs incremental
// `tsc` type-declaration builds for one project. It lives under ctx.CacheRoot —
// mutable per-workspace scratch that survives across cache misses (unlike the
// content-addressed OutputPath, which the scheduler clears each miss) — so the
// .tsbuildinfo and warm declaration output persist and a miss re-type-checks
// only the changed delta.
//
// The path is keyed by the command discriminator (the output-dir base: "build"
// for a combined build vs "build-types" for the solo/batched types command) and
// the project path, so two commands that can target the same project
// concurrently never share — and corrupt — one .tsbuildinfo.
//
// Returns "" when cacheRoot is empty (e.g. unit tests with no CacheRoot), which
// makes RunTypes fall back to cold, non-incremental compilation.
func typesBuildInfoDir(cacheRoot, cmd, projectPath string) string {
	if cacheRoot == "" {
		return ""
	}
	return filepath.Join(cacheRoot, "ts-types", cmd, projectPath)
}

func runBuildCompile(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	if len(ctx.SelectedProjects) > 0 {
		return runBuildCompileBatch(ctx)
	}
	projectPath := filepath.Join(ctx.WorkspaceRoot, ctx.Project.Path)
	bunBin, err := resolveBunBin()
	if err != nil {
		return "FAILED", nil, err
	}

	genResult := loadGenerateResult(projectPath)
	entrypoint := resolveCompileEntrypoint(ctx, genResult)
	if entrypoint == "" {
		return "OK", nil, nil
	}

	emit.PhaseStart("compile")
	compileOutput := filepath.Join(ctx.OutputPath, "compile")
	outcome, err := compileProject(ctx, bunBin, projectPath, compileOutput, entrypoint)
	if err != nil {
		emit.PhaseEnd("compile", "failed")
		return "FAILED", nil, err
	}
	if len(outcome.errors) > 0 {
		// The compiler's own words are the verdict's only explanation: a failed
		// task with no diagnostic leaves CI (and its failure digest) naming a
		// key with no cause. Emit every collected error before failing, exactly
		// as the batched path reports per-project rows.
		for _, message := range outcome.errors {
			emit.Diagnostic("error", message, "", 0)
		}
		emit.PhaseEnd("compile", "failed")
		return "FAILED", nil, nil
	}
	for _, warning := range outcome.warnings {
		emit.Diagnostic("warning", warning, "", 0)
	}
	emit.Metric(outcome.metric, outcome.count, "count")
	emitCompileSummary(emit, ctx.WorkspaceRoot, projectPath, outcome.artifacts)
	emit.PhaseEnd("compile", "success")
	return "OK", nil, nil
}

// compileOutcome is what one project's compile step produced: the count of
// its artifacts under metric and their paths, or the errors that failed it.
type compileOutcome struct {
	metric    string
	count     int
	artifacts []string
	errors    []string
	// warnings are what the compile reports without failing, such as a
	// start check it skipped.
	warnings []string
}

// compileSummary is the line a compile prints once it succeeds: each
// executable or Node bundle it wrote, relative to the workspace root, and the
// directory to start it from. An executable serves the copy of its public files
// the compile wrote beside it. A Node bundle has none: the application resolves
// its public folder from the project root, the working directory unless
// PUTNAMI_PROJECT_ROOT names one, so a bundle started elsewhere answers
// 404 for every static file. It is "" when the compile wrote nothing.
func compileSummary(workspaceRoot, projectPath string, artifacts []string) string {
	if len(artifacts) == 0 {
		return ""
	}
	root := displayPath(workspaceRoot, projectPath)
	lines := make([]string, 0, len(artifacts))
	for _, artifact := range artifacts {
		lines = append(lines, "Compiled "+displayPath(workspaceRoot, artifact))
	}
	if project.FileExists(filepath.Join(filepath.Dir(artifacts[0]), build.PublicFiles)) {
		return strings.Join(lines, "\n") + "\nStart it from " + root +
			", its project root. It serves the copy of its public files beside it, in .gen/public: move them together."
	}
	return strings.Join(lines, "\n") + "\nStart it from " + root +
		", its project root, where it finds its public files, or set PUTNAMI_PROJECT_ROOT to that directory."
}

// emitCompileSummary prints compileSummary whatever the output mode.
func emitCompileSummary(emit *jsonl.Emitter, workspaceRoot, projectPath string, artifacts []string) {
	if summary := compileSummary(workspaceRoot, projectPath, artifacts); summary != "" {
		emit.SummaryWithData(summary, map[string]any{"visibility": "always"})
	}
}

// displayPath is path relative to the workspace root, or path itself when it
// lies outside it; the workspace root itself is ".".
func displayPath(workspaceRoot, path string) string {
	rel, err := filepath.Rel(workspaceRoot, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.ToSlash(rel)
}

// compileProject runs the compile step of one project into compileOutput: a
// Node bundle of the entrypoint for a project on the node runtime, the Bun
// executables of the invocation's targets otherwise. The solo build, the
// compile command and its batch all run it.
func compileProject(ctx *pctx.Context, bunBin, projectPath, compileOutput, entrypoint string) (compileOutcome, error) {
	runtime, err := workloadRuntime(ctx)
	if err != nil {
		return compileOutcome{}, err
	}
	if runtime == project.RuntimeNode {
		bundle, bundleErrors, err := build.RunNodeBundle(bunBin, projectPath, compileOutput, entrypoint)
		outcome := compileOutcome{metric: "node-bundles", count: 1, errors: bundleErrors}
		if bundle != nil && len(bundleErrors) == 0 {
			outcome.artifacts = []string{filepath.Join(compileOutput, filepath.FromSlash(bundle.Entrypoint))}
		}
		return outcome, err
	}
	targets, err := compileTargets(ctx)
	if err != nil {
		return compileOutcome{}, errs.Wrap(err, errs.CodeCompileError)
	}
	splitting := ctx.Params.Bool("compile-splitting", false, "compileSplitting")
	files, compileErrors, err := build.RunCompile(bunBin, projectPath, compileOutput, entrypoint, targets, splitting)
	if err == nil && len(compileErrors) == 0 && build.StartsBundledServe(projectPath, entrypoint) {
		err = build.StagePublicFiles(projectPath, compileOutput)
	}
	var warnings []string
	if err == nil && len(compileErrors) == 0 && ctx.Params.Bool("compile-start-check", true, "compileStartCheck") {
		warnings, compileErrors = checkCompiledStarts(projectPath, entrypoint, targets, files)
	}
	return compileOutcome{metric: "compiled-executables", count: len(files), artifacts: files, errors: compileErrors, warnings: warnings}, err
}

// checkCompiledStarts starts, once, the executable of the bundled serve entry
// compiled for this machine, the one target it can run, and answers the
// warnings and the failure of its start check (see build.CheckCompiledStart).
// Another entry, such as a command-line tool's bin, is not started: it may act
// on its arguments. The project's compile-start-check option, false, skips it.
func checkCompiledStarts(projectPath, entrypoint string, targets, files []string) (warnings, failures []string) {
	if !build.StartsBundledServe(projectPath, entrypoint) {
		return nil, nil
	}
	host, err := build.HostCompileTarget(goruntime.GOOS, goruntime.GOARCH)
	if err != nil {
		return nil, nil
	}
	for i, target := range targets {
		if target != host || i >= len(files) {
			continue
		}
		warning, err := build.CheckCompiledStart(files[i])
		if warning != "" {
			warnings = append(warnings, warning)
		}
		if err != nil {
			failures = append(failures, err.Error())
		}
	}
	return warnings, failures
}

// compileTargets resolves the bun targets this invocation compiles, from
// plan-time parameters ONLY.
//
// `package --docker` schedules its compile step for one reason — the image —
// and an image carries one executable, so the compile is bound to the image's
// `--platform` and the other three targets are never built. `build --compile`
// is bound to no channel and builds the host's target, which the task's
// `hostPlatform` runtime input keys; `--compile-target all` asks for the
// distribution matrix.
//
// The docker intent is read as a PARAMETER rather than from the project's
// publish declaration, because the parameter is what the task's cache key can
// see and what a batched invocation shares across its projects. The `package`
// pipeline binds it on its compile step (`with: {"docker": {"value": true}}`):
// the step's `if: params.docker` gate resolves declared publish channels too,
// and the task's own params do not, so a project that declares the channel
// without `--docker` or `options.package.docker` would otherwise fall through
// to the host's target and miss the image's.
func compileTargets(ctx *pctx.Context) ([]string, error) {
	return build.ResolveCompileTargets(build.CompileTargetRequest{
		CompileTarget:  ctx.Params.String("compile-target", "compileTarget"),
		Docker:         ctx.Params.Bool("docker", false),
		DockerPlatform: ctx.Params.String("platform"),
		HostOS:         goruntime.GOOS,
		HostArch:       goruntime.GOARCH,
	})
}

// codeOr returns the structured diagnostic code carried by err, falling back to
// fallback when err carries no code (e.g. a plain fmt.Errorf). This lets emit
// sites thread the code through the error value instead of re-typing a literal.
func codeOr(err error, fallback errs.Code) errs.Code {
	if c := errs.CodeOf(err); c != errs.CodeUnknown {
		return c
	}
	return fallback
}

// resolveCompileEntrypoint picks the module the compile step bundles.
//
// The package.json facts it consults — `exports["./serve"]`, `bin`, `main` —
// arrive in this extension's OWN namespaced metadata block since an earlier
// migration (`project.metadata["@putnami/typescript"]`, published by this
// extension's workspace probe). Before that they were npm-shaped members on the
// job context itself, stamped there by a core that had parsed package.json; core
// no longer parses it, and no longer carries fields only one language can mean
// anything by.
func resolveCompileEntrypoint(ctx *pctx.Context, genResult *build.GenerateResult) string {
	if genResult != nil {
		if ep, ok := genResult.Exports["bundled-serve"]; ok {
			return ep
		}
	}

	metadata := workspaceMetadataOf(ctx)

	// Try ./serve from package.json
	serveExport := project.ResolveExportPath(metadata.Exports, "./serve")
	if serveExport != "" {
		return serveExport
	}

	// Try bin
	if binStr := metadata.BinString(); binStr != "" {
		return binStr
	}

	// Try main
	return metadata.Main
}
