package build

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"

	"go.putnami.dev/go/extension/internal/parse"
	"go.putnami.dev/go/extension/internal/platform"
	"go.putnami.dev/go/extension/internal/releaseversion"
	"go.putnami.dev/go/extension/internal/toolchain"
	runtime "go.putnami.dev/protocol/runtime"
	"go.putnami.dev/sdk/extension/cli"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/procstat"
)

// A batched compile serves several projects' `build --phase compile` with one
// `go build` per governing Go workspace. Each member's result and outputs are
// the ones its solo run gives: a group that fails runs each of its members
// alone, and a member outside the common shape runs alone
// (tooling/cli/doc/adr/a-batched-artifact-task-keys-each-project-alone.md).

// batchResult is one member's slice of the batch wire the scheduler splits.
type batchResult struct {
	ProjectID   string                 `json:"projectId"`
	Status      string                 `json:"status"`
	Data        map[string]any         `json:"data,omitempty"`
	Diagnostics []parse.ToolDiagnostic `json:"diagnostics,omitempty"`
	Artifacts   []batchArtifact        `json:"artifacts,omitempty"`
	Metrics     []batchMetric          `json:"metrics,omitempty"`
	Summary     batchSummary           `json:"summary,omitempty"`
}

type batchArtifact struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Path string `json:"path"`
}

type batchMetric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

type batchSummary struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Infos    int `json:"infos"`
}

// batchMember is one project of the batch, with the context its solo run
// reads.
type batchMember struct {
	ref pctx.ProjectRef
	ctx *pctx.Context
	// root is the directory of the governing go.work; "" builds alone, as
	// does a member with no output directory of its own.
	root string
	env  []string
	// modulePath names the member's module, from which its packages' import
	// paths and so its binaries' names derive.
	modulePath string
	targets    []compileTarget
}

// runMemberAlone runs the solo compile of one member and reads its result.
// It is a variable so tests can count the members a batch runs alone; init
// sets it, because the solo run is Run, which reaches this file.
var runMemberAlone func(member *batchMember, args []string) batchResult

func init() {
	runMemberAlone = func(member *batchMember, args []string) batchResult {
		return captureSolo(member.ref.ID, func(emit *jsonl.Emitter) (string, map[string]any, error) {
			return Run(member.ctx, emit, args)
		})
	}
}

// runGoBuild runs one `go build` of a group. It is a variable so tests serve
// it.
var runGoBuild = func(goBinary string, args []string, dir string, env []string) ([]byte, error) {
	cmd := exec.Command(goBinary, args...)
	cmd.Dir = dir
	cmd.Env = env
	return procstat.CombinedOutput(cmd)
}

func runCompileBatch(ctx *pctx.Context, emit *jsonl.Emitter, args []string, flags map[string]string) (string, map[string]any, error) {
	members := make([]*batchMember, len(ctx.SelectedProjects))
	for i, ref := range ctx.SelectedProjects {
		members[i] = newBatchMember(ctx, ref)
	}
	results := make([]batchResult, len(members))
	answer := func() (string, map[string]any, error) {
		// A successful batch protocol may hold failed members: each keeps its
		// own outcome in the scheduler.
		return "OK", map[string]any{"batchResults": results}, nil
	}

	if reason := compileRunsAlone(ctx, flags); reason != "" {
		if reason == reasonVersion {
			for i, member := range members {
				results[i] = failedMember(member.ref.ID, reasonVersion)
			}
			return answer()
		}
		runAlone(members, args, results, func(i int) int { return i })
		return answer()
	}

	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		for i, member := range members {
			results[i] = failedMember(member.ref.ID, err.Error())
		}
		return answer()
	}
	hostBuild := toolchain.ResolveHostBuild(ctx, flags)
	commonFlags := hostBuild.BuildArgs(cli.FlagString(flags, "ldflags", ctx.Params.String("ldflags")))
	host := platform.HostTarget()
	binExt := ""
	if host.GOOS == "windows" {
		binExt = ".exe"
	}

	index := make(map[string]int, len(members))
	groups := make(map[string][]*batchMember)
	var order []string
	for i, member := range members {
		index[member.ref.ID] = i
		member.env = hostBuild.Env(os.Environ(), member.ctx.Project.FullPath, goBinary)
		member.env = setEnv(setEnv(member.env, "GOOS", host.GOOS), "GOARCH", host.GOARCH)
		member.modulePath = toolchain.GoModModulePath(filepath.Join(member.ctx.Project.FullPath, "go.mod"))
		if goWork := toolchain.FindGoWork(member.ctx.Project.FullPath); goWork != "" && member.modulePath != "" && member.ref.OutputPath != "" {
			member.root = filepath.Dir(goWork)
		}
		if member.ctx.Project.Type != projectTypeLibrary {
			member.targets = resolveCompileTargets(member.ctx, "", "", binExt)
		}
		key := member.ref.ID
		if member.root != "" {
			digest := sha256.Sum256([]byte(strings.Join(member.env, "\x00")))
			key = member.root + "\x00" + hex.EncodeToString(digest[:])
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], member)
	}

	emit.PhaseStart("compile")
	var alone []*batchMember
	for _, key := range order {
		group := groups[key]
		groupResults, ok := compileGroup(goBinary, commonFlags, host, binExt, group)
		if !ok {
			alone = append(alone, group...)
			continue
		}
		for _, result := range groupResults {
			results[index[result.ProjectID]] = result
		}
	}
	runAlone(alone, args, results, func(i int) int { return index[alone[i].ref.ID] })
	emit.PhaseEnd("compile", "success")
	return answer()
}

const reasonVersion = "version-var is set: a batch carries one version, so each member must build alone"

// compileRunsAlone names why the batch runs each member alone, or "" when
// one `go build` per group serves it. Every input it reads is a parameter
// the batch key folds, so all members share the answer.
func compileRunsAlone(ctx *pctx.Context, flags map[string]string) string {
	versionVar := cli.FlagString(flags, "version-var", "")
	if versionVar == "" {
		versionVar = ctx.Params.String("version-var", "versionVar")
	}
	if versionVar != "" && releaseversion.Select(ctx.Version, ctx.Workspace.Version) != "" {
		return reasonVersion
	}
	if spec, err := platformsParam(ctx); err != nil || len(spec) > 0 {
		return "an explicit platform set"
	}
	for _, name := range []string{"target", "t", "entrypoint", "output_path", "o", "install"} {
		if cli.FlagString(flags, name, "") != "" || ctx.Params.String(name) != "" {
			return "the " + name + " parameter"
		}
	}
	return ""
}

// newBatchMember gives a member the context its solo run reads: its own
// project, its own output directory and no selection.
func newBatchMember(ctx *pctx.Context, ref pctx.ProjectRef) *batchMember {
	memberCtx := *ctx
	memberCtx.SelectedProjects = nil
	fullPath := ref.FullPath
	if fullPath == "" {
		fullPath = filepath.Join(ctx.WorkspaceRoot, ref.Path)
	}
	memberCtx.Project = pctx.Project{Name: ref.Name, Path: ref.Path, FullPath: fullPath, Type: projectType(ctx, ref)}
	if ref.OutputPath != "" {
		memberCtx.OutputPath = ref.OutputPath
	}
	return &batchMember{ref: ref, ctx: &memberCtx}
}

// projectType reads a member's resolved type from the workspace membership,
// where the orchestrator records it.
func projectType(ctx *pctx.Context, ref pctx.ProjectRef) string {
	for _, project := range ctx.WorkspaceProjects {
		if project.ID == ref.ID {
			return project.Type
		}
	}
	if ctx.Project.FullPath == ref.FullPath {
		return ctx.Project.Type
	}
	return ""
}

// compileGroup builds the members of one group with as few `go build` as
// their binary names allow, and reports false when a build fails or a
// binary is missing: the caller then runs each member alone.
func compileGroup(goBinary string, commonFlags []string, host platform.Target, binExt string, group []*batchMember) ([]batchResult, bool) {
	if len(group) == 1 || group[0].root == "" {
		return nil, false
	}
	root := group[0].root
	var libraries []string
	for _, member := range group {
		if member.ctx.Project.Type == projectTypeLibrary {
			pattern, err := relativePackagePattern(root, member.ctx.Project.FullPath, "...")
			if err != nil {
				return nil, false
			}
			libraries = append(libraries, pattern)
		}
	}
	rounds, ok := binaryRounds(group)
	if !ok {
		return nil, false
	}

	// The libraries compile-check in a `go build` of their own, without -o:
	// in a build with -o, a library's main package would write a binary that
	// can take an application's name.
	if len(libraries) > 0 {
		buildArgs := append(append([]string{"build"}, commonFlags...), libraries...)
		if _, err := runGoBuild(goBinary, buildArgs, root, group[0].env); err != nil {
			return nil, false
		}
	}
	if len(rounds) == 0 {
		return groupResults(group, host), true
	}

	// The scratch directory sits beside an output, on its file system, so
	// each binary reaches its output with one rename.
	var scratchParent string
	for _, member := range group {
		if len(member.targets) > 0 {
			scratchParent = member.ctx.OutputPath
			break
		}
	}
	if err := os.MkdirAll(scratchParent, 0o755); err != nil {
		return nil, false
	}
	scratch, err := os.MkdirTemp(scratchParent, ".go-build-*")
	if err != nil {
		return nil, false
	}
	defer os.RemoveAll(scratch)

	for i, round := range rounds {
		out := filepath.Join(scratch, fmt.Sprint(i))
		if err := os.MkdirAll(out, 0o755); err != nil {
			return nil, false
		}
		buildArgs := append([]string{"build", "-o", out + string(filepath.Separator)}, commonFlags...)
		for _, name := range sortedKeys(round) {
			buildArgs = append(buildArgs, round[name].pattern)
		}
		if _, err := runGoBuild(goBinary, buildArgs, root, group[0].env); err != nil {
			return nil, false
		}
		for _, name := range sortedKeys(round) {
			if err := moveFile(filepath.Join(out, name+binExt), round[name].target.binaryPath); err != nil {
				return nil, false
			}
		}
	}

	return groupResults(group, host), true
}

// groupResults gives each member of a built group the result its solo run
// gives.
func groupResults(group []*batchMember, host platform.Target) []batchResult {
	results := make([]batchResult, 0, len(group))
	for _, member := range group {
		result := batchResult{ProjectID: member.ref.ID, Status: "OK"}
		if member.ctx.Project.Type == projectTypeLibrary {
			result.Data = map[string]any{
				"compileChecked": true,
				"binaryPaths":    []string{},
				"platforms":      platformNames([]platform.Target{host}),
			}
			results = append(results, result)
			continue
		}
		binaryPaths := make([]string, 0, len(member.targets))
		for _, t := range member.targets {
			if info, err := os.Stat(t.binaryPath); err == nil {
				result.Metrics = append(result.Metrics, batchMetric{Name: "binary-size", Value: float64(info.Size()), Unit: "bytes"})
			}
			name := filepath.Base(t.binaryPath)
			result.Artifacts = append(result.Artifacts, batchArtifact{ID: name, Name: name, Kind: "binary", Path: t.binaryPath})
			binaryPaths = append(binaryPaths, t.binaryPath)
		}
		result.Data = map[string]any{
			"binaryPaths": binaryPaths,
			"platforms":   platformNames([]platform.Target{host}),
		}
		results = append(results, result)
	}
	return results
}

type roundTarget struct {
	pattern string
	target  compileTarget
}

// binaryRounds splits the group's app targets into rounds in which each
// binary name is unique: `go build -o <dir>/` names a binary by its package,
// and two packages of one name overwrite each other with exit 0.
func binaryRounds(group []*batchMember) ([]map[string]roundTarget, bool) {
	var rounds []map[string]roundTarget
	for _, member := range group {
		for _, t := range member.targets {
			if len(t.tags) > 0 {
				return nil, false
			}
			dir := filepath.Join(member.ctx.Project.FullPath, filepath.FromSlash(t.pkg))
			pattern, err := relativePackagePattern(member.root, dir, "")
			if err != nil {
				return nil, false
			}
			rel, err := filepath.Rel(member.ctx.Project.FullPath, dir)
			if err != nil {
				return nil, false
			}
			name := goBinaryName(path.Join(member.modulePath, filepath.ToSlash(rel)))
			placed := false
			for _, round := range rounds {
				if _, taken := round[name]; !taken {
					round[name] = roundTarget{pattern: pattern, target: t}
					placed = true
					break
				}
			}
			if !placed {
				rounds = append(rounds, map[string]roundTarget{name: {pattern: pattern, target: t}})
			}
		}
	}
	return rounds, true
}

// goBinaryName is the name `go build -o <dir>/` gives the binary of a main
// package: the last element of its import path, or the one before a major
// version suffix, by the go command's own rule (load.DefaultExecName).
func goBinaryName(importPath string) string {
	elements := strings.Split(importPath, "/")
	name := elements[len(elements)-1]
	if len(elements) > 1 && isMajorVersionElement(name) {
		name = elements[len(elements)-2]
	}
	return name
}

// isMajorVersionElement reports whether s is a major version suffix, v2 or
// above: v0 and v1 name packages like any other element.
func isMajorVersionElement(s string) bool {
	if len(s) < 2 || s[0] != 'v' || s[1] == '0' || (s[1] == '1' && len(s) == 2) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// relativePackagePattern is the `go build` pattern of dir from root, with
// suffix "..." for every package under it: a directory pattern stops at a
// nested module, as a solo `./...` does.
func relativePackagePattern(root, dir, suffix string) (string, error) {
	rel, err := filepath.Rel(root, dir)
	if err != nil || filepath.IsAbs(rel) || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside Go workspace %s", dir, root)
	}
	pattern := "./" + filepath.ToSlash(rel)
	if rel == "." {
		pattern = "."
	}
	if suffix != "" {
		pattern = strings.TrimSuffix(pattern, "/") + "/" + suffix
	}
	return pattern, nil
}

func sortedKeys(round map[string]roundTarget) []string {
	return slices.Sorted(maps.Keys(round))
}

func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Across file systems, the copy lands beside dst and replaces it with
	// one rename, so no reader sees a partial binary.
	staged := dst + ".tmp"
	if err := copyFile(src, staged); err != nil {
		return err
	}
	if err := os.Chmod(staged, 0o755); err != nil {
		return err
	}
	return os.Rename(staged, dst)
}

func failedMember(projectID, message string) batchResult {
	diagnostics := []parse.ToolDiagnostic{{Severity: "error", Description: message}}
	return batchResult{ProjectID: projectID, Status: "FAILED", Diagnostics: diagnostics, Summary: batchSummary{Errors: 1}}
}

// runAlone runs members alone, a few at a time as the scheduler's workers
// would, and writes each result at the slot slot(i) names.
func runAlone(members []*batchMember, args []string, results []batchResult, slot func(i int) int) {
	limit := max(1, min(len(members), goruntime.NumCPU()/2))
	work := make(chan int)
	var wg sync.WaitGroup
	for range limit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				results[slot(i)] = runMemberAlone(members[i], args)
			}
		}()
	}
	for i := range members {
		work <- i
	}
	close(work)
	wg.Wait()
}

// lockedBuffer collects one solo run's events; a job may emit from several
// goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// captureSolo runs a member's solo job with its events written to its own
// buffer, and reads them back as the member's batch result: its diagnostics,
// artifacts and metrics, then the status and data the job returns.
func captureSolo(projectID string, job func(emit *jsonl.Emitter) (string, map[string]any, error)) batchResult {
	var out lockedBuffer
	status, data, jobErr := func() (status string, data map[string]any, err error) {
		defer func() {
			if r := recover(); r != nil {
				status, err = "FAILED", fmt.Errorf("%v", r)
			}
		}()
		return job(jsonl.NewWriter(&out))
	}()
	out.mu.Lock()
	read := readEvents(&out.buf)
	out.mu.Unlock()

	result := batchResult{ProjectID: projectID, Status: status, Data: data}
	for _, event := range read {
		switch event.Type {
		case runtime.EventDiagnostic:
			diagnostic := parse.ToolDiagnostic{Description: event.Message}
			if event.Severity != nil {
				diagnostic.Severity = string(*event.Severity)
			}
			if event.Location != nil {
				diagnostic.File, diagnostic.Line, diagnostic.Column = event.Location.File, event.Location.Line, event.Location.Column
			}
			result.Diagnostics = append(result.Diagnostics, diagnostic)
		case runtime.EventArtifact:
			result.Artifacts = append(result.Artifacts, batchArtifact{ID: event.ID, Name: event.Name, Kind: event.Kind, Path: event.Path})
		case runtime.EventMetric:
			if event.Value != nil {
				result.Metrics = append(result.Metrics, batchMetric{Name: event.Name, Value: *event.Value, Unit: event.Unit})
			}
		}
	}
	if jobErr != nil {
		result.Status = "FAILED"
		result.Diagnostics = append(result.Diagnostics, parse.ToolDiagnostic{Severity: "error", Description: jobErr.Error()})
	}
	if result.Status == "" {
		result.Status = "FAILED"
	}
	result.Summary = summarize(result.Diagnostics)
	return result
}

func readEvents(r io.Reader) []*runtime.Event {
	var events []*runtime.Event
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var event runtime.Event
		if json.Unmarshal(scanner.Bytes(), &event) == nil {
			events = append(events, &event)
		}
	}
	_, _ = io.Copy(io.Discard, r)
	return events
}

func summarize(diagnostics []parse.ToolDiagnostic) batchSummary {
	var summary batchSummary
	for _, diagnostic := range diagnostics {
		switch diagnostic.Severity {
		case "error":
			summary.Errors++
		case "warning":
			summary.Warnings++
		default:
			summary.Infos++
		}
	}
	return summary
}
