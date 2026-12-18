package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/sdk/extension/dirlink"
	"go.putnami.dev/tooling/cli/internal/artifactstore"
	"go.putnami.dev/tooling/cli/internal/extension"
	putnamigit "go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/jobs/machineprobe"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// Reasons CompareExtensionRuntimes gives when it cannot call a runtime
// unchanged. They end up in the selection's explanation line.
const (
	runtimeReasonDiffers            = "its runtime differs from the base's"
	runtimeReasonBaseNotPrepared    = "the base runtime is not in the artifact store"
	runtimeReasonNoBase             = "the diff has no base commit"
	runtimeReasonNoBaseExtension    = "the extension does not exist at the base"
	runtimeReasonToolchains         = "its locked prepare toolchains differ from the base's"
	runtimeReasonHeadNotPrepared    = "this tree's runtime is not in the artifact store"
	runtimeReasonNotSourceWorkspace = "a hosted run compares runtimes only in a workspace that builds its own CLI"
)

// CompareExtensionRuntimes answers, for each candidate project that is an
// in-workspace extension preparing its runtime from source, whether the
// runtime this tree prepares is byte for byte the one diffBase prepares
// (workspace.ImpactedSelectionOptions.CompareRuntimes). A candidate that is no
// such extension gets no answer.
//
// The base runtime comes from the files of diffBase, written as raw blobs, and
// lands in the same artifact store, under the digest of the base's inputs, so
// a later run against the same base finds it. A run that holds the run
// credential prepares neither runtime: it executes no repository code during
// the run. It compares only in a workspace that builds its own CLI,
// answers equal locked digests unchanged, and otherwise looks both runtimes up
// in the store, where `putnami extensions prepare` admitted them before the run; an extension either is missing for keeps its edge. Two runtimes
// whose locked prepare toolchains differ never compare unchanged. Every failure
// keeps the edge too: selection may only shrink on a proof.
func CompareExtensionRuntimes(
	ctx context.Context,
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	candidates []string,
	diffBase string,
) []workspace.RuntimeComparison {
	if ws == nil || len(candidates) == 0 {
		return nil
	}
	byProject := sourcePreparedExtensionsByProject(ws, extensions)
	var compared []*extensionmodel.ExtensionDescription
	var projects []string
	for _, id := range candidates {
		if ext := byProject[id]; ext != nil {
			compared = append(compared, ext)
			projects = append(projects, id)
		}
	}
	if len(compared) == 0 {
		return nil
	}
	artifacts := artifactstore.New(store.ResolveArtifactStoreRoot(ws.Root))
	hosted := runcredential.Hosted()
	answers := make([]workspace.RuntimeComparison, len(compared))
	for i, id := range projects {
		answers[i] = workspace.RuntimeComparison{Project: id}
	}
	if strings.TrimSpace(diffBase) == "" {
		for i := range answers {
			answers[i].Reason = runtimeReasonNoBase
		}
		return answers
	}
	root, err := dirlink.Resolve(ws.Root)
	if err != nil {
		root = ws.Root
	}
	// A hosted run answers, before writing the base tree, every extension it
	// cannot compare, and writes none when no extension is left.
	headDigests := make([]string, len(compared))
	if hosted {
		// Only a source workspace's store holds runtimes this tree's own
		// `./putnamiw --print-engine` prepared before the run; another
		// workspace's store holds nothing a hosted run may trust for it.
		if !extension.SourceWorkspace(root) {
			for i := range answers {
				answers[i].Reason = runtimeReasonNotSourceWorkspace
			}
			return answers
		}
		for i, ext := range compared {
			digest, err := sourceBuiltRuntimeDigest(root, ext)
			if err != nil {
				answers[i].Reason = "digest this tree's runtime inputs: " + err.Error()
				continue
			}
			headDigests[i] = digest
		}
		if !answersPending(answers) {
			return answers
		}
	}
	baseRoot, cleanup, err := checkoutBase(root, diffBase)
	if err != nil {
		for i := range answers {
			if answers[i].Reason == "" {
				answers[i].Reason = "check out the base: " + err.Error()
			}
		}
		return answers
	}
	defer cleanup()

	baseWS := &workspacemodel.Workspace{Root: baseRoot}
	for i, ext := range compared {
		if answers[i].Reason != "" {
			continue
		}
		answers[i].Unchanged, answers[i].Reason = compareOneRuntime(ctx, ws, baseWS, root, artifacts, ext, hosted, headDigests[i])
	}
	return answers
}

// compareOneRuntime compares the runtime of ext prepared from this tree with
// the one prepared from the base tree. A run that holds the run credential
// answers unchanged when the two locked digests are equal, and otherwise looks
// both up in the artifact store, the head's under hostedHeadDigest, and
// prepares neither: it compares only the runtimes `putnami extensions
// prepare` admitted before the run (prepareComparisonRuntimes).
func compareOneRuntime(
	ctx context.Context,
	ws, baseWS *workspacemodel.Workspace,
	root string,
	artifacts *artifactstore.Store,
	ext *extensionmodel.ExtensionDescription,
	hosted bool,
	hostedHeadDigest string,
) (bool, string) {
	resolved, err := dirlink.Resolve(ext.Path)
	if err != nil {
		resolved = ext.Path
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, "the extension is outside the workspace"
	}
	// The base is its own description: its toolchains resolve against the
	// base's lock, never through the head's resolutions.
	base := *ext
	base.Path = filepath.Join(baseWS.Root, rel)
	base.RuntimeExecutable, base.RuntimeDigest, base.RuntimeToolchains = "", "", nil
	if _, err := os.Stat(filepath.Join(base.Path, extensionmodel.ManifestFilename)); err != nil {
		return false, runtimeReasonNoBaseExtension
	}

	// A runtime built by another compiler is another runtime, whatever its
	// sources: the edge stays when the toolchains the two locks pin for the
	// preparation differ.
	refs := ext.Runtime.Prepare.Toolchains
	headToolchains, err := toolchain.LockedRuntimeToolchainIdentityForRefs(root, ext, refs)
	if err != nil {
		return false, "read this tree's locked prepare toolchains: " + err.Error()
	}
	baseToolchains, err := toolchain.LockedRuntimeToolchainIdentityForRefs(baseWS.Root, &base, refs)
	if err != nil {
		return false, "read the base's locked prepare toolchains: " + err.Error()
	}
	if headToolchains != baseToolchains {
		return false, runtimeReasonToolchains
	}

	var headDigest, baseDigest string
	if hosted {
		headDigest = hostedHeadDigest
		if baseDigest, err = sourceBuiltRuntimeDigest(baseWS.Root, &base); err != nil {
			return false, "digest the base runtime inputs: " + err.Error()
		}
		// The same inputs under the same toolchains prepare the same
		// runtime: nothing needs to be in the store to say so.
		if headDigest == baseDigest {
			return true, ""
		}
		if !artifacts.Has(headDigest) {
			return false, runtimeReasonHeadNotPrepared
		}
		if !artifacts.Has(baseDigest) {
			return false, runtimeReasonBaseNotPrepared
		}
	} else {
		if err := SynchronizeExtensionRuntimes(ctx, ws, []*extensionmodel.ExtensionDescription{ext}, nil); err != nil {
			return false, "prepare this tree's runtime: " + err.Error()
		}
		headDigest = ext.RuntimeDigest
		if err := SynchronizeExtensionRuntimes(ctx, baseWS, []*extensionmodel.ExtensionDescription{&base}, nil); err != nil {
			return false, "prepare the base runtime: " + err.Error()
		}
		baseDigest = base.RuntimeDigest
	}
	if headDigest == baseDigest {
		return true, ""
	}
	same, err := sameRuntimeContents(
		filepath.Join(artifacts.Path(headDigest), "runtime"),
		filepath.Join(artifacts.Path(baseDigest), "runtime"),
	)
	if err != nil {
		return false, "compare the runtimes: " + err.Error()
	}
	if !same {
		return false, runtimeReasonDiffers
	}
	return true, ""
}

// answersPending reports whether any answer still lacks a reason.
func answersPending(answers []workspace.RuntimeComparison) bool {
	for _, answer := range answers {
		if answer.Reason == "" {
			return true
		}
	}
	return false
}

// sourcePreparedExtensionsByProject maps each project of ws to the extension
// rooted at its directory whose runtime it prepares from local source.
func sourcePreparedExtensionsByProject(
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
) map[string]*extensionmodel.ExtensionDescription {
	byDir := make(map[string]*extensionmodel.ExtensionDescription, len(extensions))
	for _, ext := range extensions {
		if ext == nil || ext.Runtime == nil || ext.Runtime.Prepare == nil || !extension.WorkspacePathExtension(ws.Root, ext) {
			continue
		}
		dir, err := dirlink.Resolve(ext.Path)
		if err != nil {
			continue
		}
		byDir[filepath.Clean(dir)] = ext
	}
	byProject := make(map[string]*extensionmodel.ExtensionDescription)
	for _, project := range ws.Projects {
		dir, err := dirlink.Resolve(filepath.Join(ws.Root, filepath.FromSlash(project.Path)))
		if err != nil {
			continue
		}
		if ext := byDir[filepath.Clean(dir)]; ext != nil {
			byProject[project.ID] = ext
		}
	}
	return byProject
}

// checkoutBase writes the files diffBase holds into a fresh directory and
// returns the workspace root in it, with the function that removes it. It
// reads raw blobs (putnamigit.WriteFilesAtCommit): no hook, filter or
// repository code runs. The whole work tree is written, so a local module
// replacement outside the workspace is there too; a workspace that is a
// subfolder of its repository sits at the same subfolder of the copy.
func checkoutBase(root, diffBase string) (string, func(), error) {
	prefix, err := workTreePrefix(root)
	if err != nil {
		return "", nil, err
	}
	parent, err := os.MkdirTemp("", "putnami-base-runtime-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(parent) }
	dir := filepath.Join(parent, "tree")
	if err := putnamigit.WriteFilesAtCommit(root, diffBase, []string{"."}, dir); err != nil {
		cleanup()
		return "", nil, err
	}
	return filepath.Join(dir, prefix), cleanup, nil
}

// workTreePrefix is the path of root below the root of the Git work tree that
// holds it: "." when root is that root.
func workTreePrefix(root string) (string, error) {
	top, err := putnamigit.WorkTreeRoot(root)
	if err != nil {
		return "", fmt.Errorf("locate %s in its repository: %w", root, err)
	}
	if resolved, err := dirlink.Resolve(top); err == nil {
		top = resolved
	}
	if resolved, err := dirlink.Resolve(root); err == nil {
		root = resolved
	}
	prefix, err := filepath.Rel(top, root)
	if err != nil || prefix == ".." || strings.HasPrefix(prefix, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("locate %s in its repository: it is not under the work tree %s", root, top)
	}
	return prefix, nil
}

// sameRuntimeContents reports whether two prepared runtime directories hold the
// same files, with the same executable bits and the same bytes.
func sameRuntimeContents(a, b string) (bool, error) {
	da, err := runtimeContentsDigest(a)
	if err != nil {
		return false, err
	}
	db, err := runtimeContentsDigest(b)
	if err != nil {
		return false, err
	}
	return da == db, nil
}

// runtimeContentsDigest hashes every regular file and symlink under dir, by
// relative path, executable bit and content, in sorted path order.
func runtimeContentsDigest(dir string) (string, error) {
	type entry struct {
		rel  string
		full string
		mode fs.FileMode
	}
	var entries []entry
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		entries = append(entries, entry{rel: filepath.ToSlash(rel), full: path, mode: info.Mode()})
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	h := sha256.New()
	for _, e := range entries {
		fmt.Fprintf(h, "%s\x00%o\x00", e.rel, e.mode&(fs.ModeType|0o111))
		if e.mode&fs.ModeSymlink != 0 {
			target, err := os.Readlink(e.full)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "%s\x00", target)
			continue
		}
		f, err := os.Open(e.full)
		if err != nil {
			return "", err
		}
		_, err = io.Copy(h, f)
		_ = f.Close()
		if err != nil {
			return "", err
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// PrepareReachedComparisonRuntimes is prepareComparisonRuntimes for the
// extensions a diff can reach: changed lists the paths
// the diff from diffBase changes, relative to the workspace root, as
// putnamigit.DiffWorkingTree lists them. The runtime input digest of an extension reads
// only files under its directory and under the directories of the local
// module replacements it reaches, with no link out of them, and the prepare
// toolchains its lock pins. An extension none of whose directories holds a
// changed path, while the workspace lock is unchanged, can differ from the
// base only through a file Git lists in neither side, such as an ignored one:
// it is skipped without reading either side, and the hosted comparison keeps
// its edge if its runtime did change. The base tree is written only when an
// extension remains.
//
// Skipping is safe whatever it skips: the hosted comparison computes both
// digests itself and keeps the edge of an extension whose runtime it does not
// find, so a runtime left out never makes an extension read unchanged.
func PrepareReachedComparisonRuntimes(
	ctx context.Context,
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	diffBase string,
	changed []string,
) ([]string, error) {
	if changed == nil {
		changed = []string{}
	}
	return prepareComparisonRuntimes(ctx, ws, extensions, diffBase, changed)
}

// prepareComparisonRuntimes admits into the artifact store, before a hosted
// run, the runtimes CompareExtensionRuntimes looks up in it: for each
// in-workspace extension that prepares its runtime from source and exists at
// diffBase, whose runtime inputs differ between this tree and the base, the
// runtime of this tree and the runtime of the base, each under the digest a
// hosted run computes from its own lock (sourceBuiltRuntimeDigest). An
// extension whose inputs are the same at the base needs nothing in the store:
// the hosted comparison answers it unchanged from the two digests alone.
//
// It is best effort and returns one note per extension it could not prepare:
// a runtime it leaves out only keeps that extension's edge in the hosted run.
// It runs repository code, the prepare commands of both trees, so it refuses
// to run under the run credential, as `putnami extensions prepare` does.
//
// A nil changed prepares every extension; a non-nil one skips the extensions
// the diff cannot reach (PrepareReachedComparisonRuntimes).
func prepareComparisonRuntimes(
	ctx context.Context,
	ws *workspacemodel.Workspace,
	extensions []*extensionmodel.ExtensionDescription,
	diffBase string,
	changed []string,
) ([]string, error) {
	if runcredential.Hosted() {
		return nil, fmt.Errorf("prepare comparison runtimes: a run that holds the run credential prepares no runtime")
	}
	if ws == nil || strings.TrimSpace(diffBase) == "" {
		return nil, nil
	}
	root, err := dirlink.Resolve(ws.Root)
	if err != nil {
		root = ws.Root
	}
	var candidates []*extensionmodel.ExtensionDescription
	for _, ext := range sourcePreparedExtensionsByProject(ws, extensions) {
		candidates = append(candidates, ext)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Name < candidates[j].Name })
	if changed != nil {
		candidates = reachedByDiff(root, candidates, changed)
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	baseRoot, cleanup, err := checkoutBase(root, diffBase)
	if err != nil {
		return nil, fmt.Errorf("check out the base %s: %w", diffBase, err)
	}
	defer cleanup()
	artifacts := artifactstore.New(store.ResolveArtifactStoreRoot(ws.Root))

	var notes []string
	var heads, bases []*extensionmodel.ExtensionDescription
	for _, ext := range candidates {
		resolved, err := dirlink.Resolve(ext.Path)
		if err != nil {
			resolved = ext.Path
		}
		rel, err := filepath.Rel(root, resolved)
		if err != nil {
			continue
		}
		head := *ext
		head.RuntimeExecutable, head.RuntimeDigest, head.RuntimeToolchains = "", "", nil
		base := head
		base.Path = filepath.Join(baseRoot, rel)
		if _, err := os.Stat(filepath.Join(base.Path, extensionmodel.ManifestFilename)); err != nil {
			continue
		}
		headDigest, headErr := sourceBuiltRuntimeDigest(root, &head)
		baseDigest, baseErr := sourceBuiltRuntimeDigest(baseRoot, &base)
		if headErr != nil || baseErr != nil {
			notes = append(notes, fmt.Sprintf("%s: digest the runtime inputs: %v", ext.Name, errors.Join(headErr, baseErr)))
			continue
		}
		if headDigest == baseDigest {
			continue
		}
		if !artifacts.Has(headDigest) {
			heads = append(heads, &head)
		}
		if !artifacts.Has(baseDigest) {
			bases = append(bases, &base)
		}
	}
	var jobs []lockedPreparation
	for _, ext := range heads {
		jobs = append(jobs, lockedPreparation{ws: &workspacemodel.Workspace{Root: root}, ext: ext})
	}
	for _, ext := range bases {
		jobs = append(jobs, lockedPreparation{ws: &workspacemodel.Workspace{Root: baseRoot}, ext: ext})
	}
	notes = append(notes, prepareLocked(ctx, jobs)...)
	return notes, nil
}

// lockedPreparation is one runtime prepareLocked prepares: an extension of the
// tree or of the base, in the workspace whose lock names its digest.
type lockedPreparation struct {
	ws  *workspacemodel.Workspace
	ext *extensionmodel.ExtensionDescription
}

// prepareLocked prepares each runtime of jobs on its own, so one failure
// leaves the others prepared, running as many at once as a runtime
// synchronization stage would (preparationWorkers), and returns, in the order
// of jobs, a note for each one it could not prepare under its locked digest.
// The runtimes of the tree and of the base are independent: each is admitted
// to the store under its own digest, as the stage admits concurrent runtimes.
func prepareLocked(ctx context.Context, jobs []lockedPreparation) []string {
	results := make([]string, len(jobs))
	prepare := func(i int) {
		job := jobs[i]
		if err := SynchronizeExtensionRuntimes(ctx, job.ws, []*extensionmodel.ExtensionDescription{job.ext}, nil); err != nil {
			results[i] = fmt.Sprintf("%s: prepare the runtime of %s: %v", job.ext.Name, job.ws.Root, err)
			return
		}
		locked, err := sourceBuiltRuntimeDigest(job.ws.Root, job.ext)
		if err != nil || locked != job.ext.RuntimeDigest {
			results[i] = fmt.Sprintf("%s: the runtime prepared from %s is not under the digest its lock records", job.ext.Name, job.ws.Root)
		}
	}
	workers := preparationWorkers(len(jobs), runtime.NumCPU(), machineprobe.TotalMemoryBytes())
	gate := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gate <- struct{}{}
			defer func() { <-gate }()
			prepare(i)
		}()
	}
	wg.Wait()
	var notes []string
	for _, note := range results {
		if note != "" {
			notes = append(notes, note)
		}
	}
	return notes
}

// workspaceLockFilename is the workspace lock at the workspace root, which
// pins the prepare toolchains of every runtime (internal/lockfile names it;
// the scheduler does not import that package).
const workspaceLockFilename = "putnami.lock.json"

// reachedByDiff keeps the extensions of candidates whose runtime input digest
// a change to one of changed, paths relative to root, can move: every
// extension when the workspace lock, which pins the prepare toolchains,
// changed; otherwise each extension with a changed path at or under its
// directory or a directory of the local module replacements it reaches.
// An extension whose replacements cannot be read is kept.
func reachedByDiff(root string, candidates []*extensionmodel.ExtensionDescription, changed []string) []*extensionmodel.ExtensionDescription {
	paths := make([]string, 0, len(changed))
	for _, rel := range changed {
		paths = append(paths, filepath.Join(root, filepath.FromSlash(rel)))
	}
	lock := filepath.Join(root, workspaceLockFilename)
	for _, path := range paths {
		if path == lock {
			return candidates
		}
	}
	var reached []*extensionmodel.ExtensionDescription
	for _, ext := range candidates {
		dir, err := dirlink.Resolve(ext.Path)
		if err != nil {
			dir = ext.Path
		}
		dirs := []string{dir}
		replacements, err := cachekey.RuntimeReplacementClosure(dir)
		if err != nil {
			reached = append(reached, ext)
			continue
		}
		for _, replacement := range replacements {
			dirs = append(dirs, replacement.Root)
		}
		if anyUnder(paths, dirs) {
			reached = append(reached, ext)
		}
	}
	return reached
}

// anyUnder reports whether one of paths is one of dirs or lies under it.
func anyUnder(paths, dirs []string) bool {
	for _, path := range paths {
		for _, dir := range dirs {
			if rel, err := filepath.Rel(dir, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}
