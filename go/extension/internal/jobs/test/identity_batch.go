package test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"

	"go.putnami.dev/go/extension/internal/parse"
	"go.putnami.dev/go/extension/internal/toolchain"
	protocolcli "go.putnami.dev/protocol/cli"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/scratch"
)

// A batched identity serves several projects' test-identity-exec with one
// `go env`, one `go list -m` and one `go list -export -deps` per governing Go
// workspace and environment. Each member's manifest is cut from those
// answers: the modules its go.mod requires, and the packages its own patterns
// match with every package they import. A content ID names a package's
// compiled output under the listing's flags and environment, whichever other
// packages the listing names (-pgo=off keeps a main package's profile from
// giving them profiled copies), and a Go workspace selects one version of each
// module for all its modules, so each member's manifest is the one its solo
// run writes. One listing also compiles each dependency package once, where
// concurrent solo listings compile a shared package in each go process. A
// member outside a Go workspace, a group of one, and every member of a group
// whose shared listing fails run alone
// (tooling/cli/doc/adr/a-batched-artifact-task-keys-each-project-alone.md).

// identityMember is one project of a batched identity.
type identityMember struct {
	ref            pctx.ProjectRef
	dir            string
	goMod          []byte
	env            []string
	dependencyDirs []string
	known          bool
	// required are the modules the member's go.mod requires; nil when it
	// does not parse, which its manifest reports as unresolved.
	required []string
	// root is the directory of the governing go.work; "" runs alone.
	root string
}

// runIdentityBatch writes the manifest of each selected project and returns
// one result per member for the scheduler to split.
func runIdentityBatch(ctx *pctx.Context, emit *jsonl.Emitter) (string, map[string]any, error) {
	results := make([]batchProjectResult, len(ctx.SelectedProjects))
	answer := func() (string, map[string]any, error) {
		// A successful batch protocol may hold failed members: each keeps its
		// own outcome in the scheduler.
		return "OK", map[string]any{"batchResults": results}, nil
	}
	goBinary, err := toolchain.ResolveGo()
	if err != nil {
		for i, ref := range ctx.SelectedProjects {
			results[i] = failedIdentity(ref.ID, err.Error())
		}
		return answer()
	}
	options := readBatchOptions(ctx)
	goTempDir := ""
	if goScratch, err := scratch.New("putnami-go-tmp-"); err != nil {
		emit.Diagnostic("warning", "create Go work directory scratch: "+err.Error(), "", 0)
	} else {
		defer func() { _ = goScratch.Remove() }()
		goTempDir = goScratch.Path()
	}

	index := make(map[string]int, len(ctx.SelectedProjects))
	groups := make(map[string][]*identityMember)
	var order []string
	for i, ref := range ctx.SelectedProjects {
		index[ref.ID] = i
		member, skip := newIdentityMember(ctx, ref, options, goBinary)
		if skip {
			results[i] = batchProjectResult{ProjectID: ref.ID, Status: "SKIP"}
			continue
		}
		// The environment is grouped before the batch's own Go temp
		// directory joins it: that directory holds no build input.
		key := ref.ID
		if member.root != "" {
			digest := sha256.Sum256([]byte(strings.Join(member.env, "\x00")))
			key = member.root + "\x00" + hex.EncodeToString(digest[:])
		}
		if goTempDir != "" {
			if member.env, err = withGoTempDir(member.env, goTempDir); err != nil {
				emit.Diagnostic("warning", err.Error(), "", 0)
			}
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], member)
	}

	emit.PhaseStart("list")
	var alone []*identityMember
	for _, key := range order {
		group := groups[key]
		manifests, ok := groupIdentity(goBinary, options, group)
		if !ok {
			alone = append(alone, group...)
			continue
		}
		for i, member := range group {
			if manifests[i] == nil {
				alone = append(alone, member)
				continue
			}
			results[index[member.ref.ID]] = identityResult(emit, member.ref, *manifests[i], nil)
		}
	}
	identitiesAlone(goBinary, options, alone, func(member *identityMember, manifest IdentityManifest, err error) {
		results[index[member.ref.ID]] = identityResult(emit, member.ref, manifest, err)
	})
	emit.PhaseEnd("list", "success")
	return answer()
}

// identitiesAlone lists each member alone, a few at a time as the
// scheduler's workers would, and hands each manifest to done, one call at a
// time.
func identitiesAlone(goBinary string, options batchOptions, members []*identityMember, done func(*identityMember, IdentityManifest, error)) {
	limit := max(1, min(len(members), goruntime.NumCPU()/2))
	work := make(chan *identityMember)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range limit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for member := range work {
				manifest, err := identityOf(goBinary, member.dir, member.env, options, member.goMod, member.dependencyDirs, member.known)
				mu.Lock()
				done(member, manifest, err)
				mu.Unlock()
			}
		}()
	}
	for _, member := range members {
		work <- member
	}
	close(work)
	wg.Wait()
}

// newIdentityMember reads what a member's solo run reads, or reports a skip
// for a project without go.mod. Its dependencies come from the workspace
// membership, whose entries name every project's direct dependencies.
func newIdentityMember(ctx *pctx.Context, ref pctx.ProjectRef, options batchOptions, goBinary string) (*identityMember, bool) {
	dir := ref.FullPath
	if dir == "" {
		dir = filepath.Join(ctx.WorkspaceRoot, ref.Path)
	}
	goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil, true
	}
	member := &identityMember{ref: ref, dir: dir, goMod: goMod, env: testCompileEnv(dir, options.race, goBinary)}
	member.dependencyDirs, member.known = memberDependencyDirs(ctx, ref)
	if _, required, err := identityRequirements(goMod); err == nil {
		member.required = required
	}
	if goWork := toolchain.FindGoWork(dir); goWork != "" {
		member.root = filepath.Dir(goWork)
	}
	return member, false
}

// memberDependencyDirs returns the directory of each direct dependency of
// the member that holds a Go module, sorted, and whether the workspace
// membership names the member: inside the membership, an entry without
// dependencies declares none.
func memberDependencyDirs(ctx *pctx.Context, ref pctx.ProjectRef) ([]string, bool) {
	var direct []string
	found := false
	for _, project := range ctx.WorkspaceProjects {
		if project.ID == ref.ID {
			direct, found = project.Dependencies, true
			break
		}
	}
	if !found {
		return nil, false
	}
	var dirs []string
	for _, project := range ctx.WorkspaceProjects {
		if !slices.Contains(direct, project.ID) {
			continue
		}
		dir := project.FullPath
		if dir == "" {
			dir = filepath.Join(ctx.WorkspaceRoot, project.Path)
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			dirs = append(dirs, filepath.Clean(dir))
		}
	}
	slices.Sort(dirs)
	return slices.Compact(dirs), true
}

// errUnmatchedPattern reports a member pattern the group's listing names no
// package for: the go command spelled it otherwise in Match, or the
// directory holds no package. The member lists alone, which answers both.
var errUnmatchedPattern = errors.New("a pattern matches no package of the shared listing")

// groupIdentity returns the manifest of each member of a group from one
// listing of each kind in the group's Go workspace, or false when the group
// runs alone: it is outside a Go workspace, it has one member, or one of
// its shared listings failed. A nil manifest is a member that lists alone,
// because one of its patterns matches no package of the shared listing.
func groupIdentity(goBinary string, options batchOptions, group []*identityMember) ([]*IdentityManifest, bool) {
	root := group[0].root
	if root == "" || len(group) < 2 {
		return nil, false
	}
	env := group[0].env
	facts, err := identityToolchain(goBinary, root, env)
	if err != nil {
		return nil, false
	}
	flags := binaryFlags{race: options.race}

	var required []string
	for _, member := range group {
		required = append(required, member.required...)
	}
	slices.Sort(required)
	required = slices.Compact(required)
	modules := map[string]listedModule{}
	if len(required) > 0 {
		listed, err := listRequiredModules(goBinary, root, env, required)
		if err != nil {
			return nil, false
		}
		for _, module := range listed {
			modules[module.Path] = module
		}
	}
	modulesOf := func(required []string) []listedModule {
		var out []listedModule
		for _, path := range required {
			if module, ok := modules[path]; ok {
				out = append(out, module)
			}
		}
		return out
	}

	var patterns []string
	for _, member := range group {
		_, local, _ := selectedVersions(modulesOf(member.required))
		patterns = append(patterns, identityPatterns(root, member.dependencyDirs, local)...)
	}
	slices.Sort(patterns)
	patterns = slices.Compact(patterns)
	var listed []listedPackage
	if len(patterns) > 0 {
		listed, err = listDependencyPackages(goBinary, root, env, flags, patterns)
		if err != nil {
			return nil, false
		}
	}

	manifests := make([]*IdentityManifest, len(group))
	for i, member := range group {
		manifest, err := identityFrom(facts, flags, member.goMod, member.dependencyDirs, member.known, identityLister{
			modules: func(required []string) ([]listedModule, error) { return modulesOf(required), nil },
			packages: func(dependencyDirs, localModules []string) ([]listedPackage, error) {
				patterns := identityPatterns(root, dependencyDirs, localModules)
				if !matchesEach(listed, patterns) {
					return nil, errUnmatchedPattern
				}
				return packagesOf(listed, patterns), nil
			},
		})
		if err != nil {
			return nil, false
		}
		if !errors.Is(manifest.cause, errUnmatchedPattern) {
			manifests[i] = &manifest
		}
	}
	return manifests, true
}

// matchesEach reports whether every pattern matches a package of listed.
func matchesEach(listed []listedPackage, patterns []string) bool {
	matched := map[string]bool{}
	for _, entry := range listed {
		for _, pattern := range entry.Match {
			matched[pattern] = true
		}
	}
	for _, pattern := range patterns {
		if !matched[pattern] {
			return false
		}
	}
	return true
}

// packagesOf cuts from a group's listing the listing of patterns alone: the
// packages they match and every package those import, each marked DepOnly
// when none of patterns matches it, as the listing of patterns alone marks
// it. It is nil when patterns is empty, as a member with nothing to list
// makes no listing.
func packagesOf(listed []listedPackage, patterns []string) []listedPackage {
	if len(patterns) == 0 {
		return nil
	}
	wanted := map[string]bool{}
	matched := map[string]bool{}
	for _, entry := range listed {
		if !slices.ContainsFunc(entry.Match, func(pattern string) bool { return slices.Contains(patterns, pattern) }) {
			continue
		}
		matched[entry.ImportPath] = true
		wanted[entry.ImportPath] = true
		for _, dependency := range entry.Deps {
			wanted[dependency] = true
		}
	}
	var out []listedPackage
	for _, entry := range listed {
		if !wanted[entry.ImportPath] {
			continue
		}
		entry.DepOnly = !matched[entry.ImportPath]
		out = append(out, entry)
	}
	return out
}

// identityResult writes a member's manifest and returns its slice of the
// batch result: the status and data its solo run returns. The logs of its
// solo run go to the member's own transcript.
func identityResult(emit *jsonl.Emitter, ref pctx.ProjectRef, manifest IdentityManifest, err error) batchProjectResult {
	if err != nil {
		return failedIdentity(ref.ID, err.Error())
	}
	outputPath := ref.OutputPath
	if outputPath == "" {
		return failedIdentity(ref.ID, "the job context names no output directory for the project")
	}
	status, data, err := writeIdentityManifest(outputPath, manifest)
	if err != nil {
		return failedIdentity(ref.ID, err.Error())
	}
	member := map[string]any{protocolcli.BatchProjectLogContextKey: ref.ID}
	if why := manifest.unresolvedReason(); why != "" {
		emit.LogEvent("info", why, member, nil)
	}
	emit.LogEvent("info", manifest.summary(), member, nil)
	return batchProjectResult{ProjectID: ref.ID, Status: status, Data: data}
}

// failedIdentity is a member whose manifest could not be written.
func failedIdentity(projectID, message string) batchProjectResult {
	diagnostics := []parse.ToolDiagnostic{{
		Category:    "GO_TEST_IDENTITY",
		Severity:    "error",
		Description: fmt.Sprintf("test identity: %s", message),
	}}
	return batchProjectResult{
		ProjectID:   projectID,
		Status:      "FAILED",
		Diagnostics: diagnostics,
		Summary:     summarizeDiagnostics(diagnostics),
	}
}
