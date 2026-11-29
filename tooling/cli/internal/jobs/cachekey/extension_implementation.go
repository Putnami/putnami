package cachekey

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	jobmodel "go.putnami.dev/cli/model/jobs"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/dirlink"
	"go.putnami.dev/tooling/cli/internal/artifactstore"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey/framing"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// installedTreeDigestSchema tags the installed-tree digest preimage. Changing
// what the digest reads changes this tag.
const installedTreeDigestSchema = "putnami-installed-extension-tree-v1"

// installedRecordSchema tags the artifact-store record of an installed tree:
// the tree digest without the runtime's executables, and the SHA-256 of each
// of them (CLI ADR 0139). A record of another derivation is never read as this
// one.
const installedRecordSchema = "putnami-installed-extension-v2"

// installedEntryDigestSchema tags the implementation digest of a task of an
// installed extension: the tree without the runtime's executables and the
// executables the task runs.
const installedEntryDigestSchema = "putnami-installed-extension-entry-v1"

// implementationRecordLockWait bounds how long a key computation waits for the
// artifact store's shared lock before it derives an installed digest without
// recording it.
const implementationRecordLockWait = 2 * time.Second

// extensionImplementationDigest returns CacheKey.ExtensionImplementationDigest
// for the extension that runs job: the identity of the code every task of that
// extension runs, carried by each of them because a runtime-backed preBuild
// hook can affect a task whose own command does not reference
// {extensionRuntime}. When it is non-empty the key does not carry the
// extension version.
//
//   - A workspace-local extension with a declared prepared runtime yields its
//     runtime input digest, the value synchronization computed, or, when the
//     runtime declares compiledInputs, the digest of the runtime entry the task
//     runs (runtimeEntryDigest).
//   - Any other local source yields "": a local extension without a prepared
//     runtime, or one outside the workspace, keeps its version as its
//     identity.
//   - An installed extension yields the content digest of its installed tree
//     without version metadata and without its runtime's executables, and the
//     SHA-256 of the executable the task runs (installedEntryDigest, CLI ADR
//     0139), so two builds that differ only in the version they stamp share
//     their entries, a build that changes another runtime entry keeps the
//     task's entries, and a build whose executable, configuration or any other
//     file differs does not.
func extensionImplementationDigest(
	ws *workspace.Workspace,
	job *jobmodel.ScheduledJob,
	cache *store.CacheManager,
) (string, error) {
	if job == nil || job.Extension == nil {
		return "", nil
	}
	if !job.Extension.LocalSource {
		workspaceRoot := ""
		if ws != nil {
			workspaceRoot = ws.Root
		}
		return installedEntryDigest(workspaceRoot, job, cache)
	}
	if !isLocalDevExtensionSource(ws, job) {
		return "", nil
	}
	if job.Extension.Runtime == nil || job.Extension.Runtime.Prepare == nil {
		return "", nil
	}
	if len(job.Extension.Runtime.CompiledInputs) > 0 {
		digest, ok, err := runtimeEntryDigest(job, cache)
		if err != nil || ok {
			return digest, err
		}
	}
	if job.Extension.RuntimeDigest != "" {
		return job.Extension.RuntimeDigest, nil
	}
	// Focused callers assembled outside the engine synchronization lifecycle
	// still fail closed on stale cache reuse by hashing the declared runtime.
	return ExtensionRuntimeDigest(job.Extension)
}

// installedEntryDigest returns the implementation digest of job, whose
// extension is installed: the installed tree without the runtime's
// executables, and the SHA-256 of the executable the task runs, its
// runtimeEntry or the main executable, with the main executable too when a
// lifecycle hook of the extension runs it (CLI ADR 0139). When the runtime
// declares compiledInputs, its tasks run their own executable and no other
// (CLI ADR 0133), so another entry's executable stays out of the key; without
// that declaration every executable stays in. Every other file of the tree,
// which the task can read from {extensionRoot}, stays in, its version
// metadata aside.
//
// An extension without a runtime has no executable to set apart, and one whose
// executable is missing from its tree keys on every executable it holds, so
// either keys on its whole tree. An extension whose installed directory does
// not exist yields "" and keeps its version as its identity.
func installedEntryDigest(
	workspaceRoot string,
	job *jobmodel.ScheduledJob,
	cache *store.CacheManager,
) (string, error) {
	ext := job.Extension
	tree, err := installedExtensionDigests(workspaceRoot, ext, cache)
	if err != nil || tree == nil {
		return "", err
	}
	entry := ""
	if job.JobDef != nil {
		entry = job.JobDef.RuntimeEntry
	}
	return installedEntryDigestOf(tree, ext, entry), nil
}

// installedEntryDigestOf is the implementation digest of a task of ext that
// runs entry ("" for the main executable), derived from tree, the installed
// digests of an archive whose runtime ext declares (installedEntryDigest).
func installedEntryDigestOf(tree *installedDigests, ext *extension.ExtensionDescription, entry string) string {
	h := sha256.New()
	framing.HashField(h, "schema", []byte(installedEntryDigestSchema))
	framing.HashField(h, "tree", []byte(tree.Tree))
	if len(tree.Executables) == 0 {
		return hex.EncodeToString(h.Sum(nil))
	}
	names := []string{entry}
	if entry != "" && extensionHookRunsRuntime(ext) {
		names = append(names, "")
	}
	paths := make([]string, 0, len(names))
	if len(ext.Runtime.CompiledInputs) == 0 {
		// Only a runtime that declares compiledInputs states that its tasks
		// run their own executable and no other (CLI ADR 0133): any other
		// task can run another entry's executable by path, so it keys on
		// every executable.
		names = nil
		paths = sortedKeys(tree.Executables)
	}
	for _, name := range names {
		rel, ok := installedExecutablePath(ext, name)
		if !ok || tree.Executables[rel] == "" {
			// The executable the task runs is not where the manifest puts it:
			// key on every executable the tree holds.
			paths = sortedKeys(tree.Executables)
			break
		}
		paths = append(paths, rel)
	}
	for _, rel := range paths {
		framing.HashField(h, "executable", []byte(rel))
		framing.HashField(h, "sha256", []byte(tree.Executables[rel]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// installedExecutablePath returns the slash path, relative to the installed
// tree, of the executable ext's runtime runs for entry: the main executable
// for an empty entry, the entry's executable otherwise, each with the
// executable suffix of the platform the CLI runs on.
func installedExecutablePath(ext *extension.ExtensionDescription, entry string) (string, bool) {
	if ext.Runtime == nil || ext.Runtime.Executable == "" {
		return "", false
	}
	declared := ext.Runtime.Executable
	if entry != "" {
		e, ok := ext.Runtime.Entries[entry]
		if !ok || e.Executable == "" {
			return "", false
		}
		declared = e.Executable
	}
	// An installed tree holds the executable under the platform's suffix, as
	// the packagers write it (".exe" on Windows).
	if goruntime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(declared), ".exe") {
		declared += ".exe"
	}
	rel := path.Clean(strings.ReplaceAll(declared, `\`, "/"))
	if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// installedExecutablePaths returns the slash paths of every executable ext's
// runtime declares: the main executable and each entry's.
func installedExecutablePaths(ext *extension.ExtensionDescription) map[string]bool {
	paths := map[string]bool{}
	if ext.Runtime == nil {
		return paths
	}
	if rel, ok := installedExecutablePath(ext, ""); ok {
		paths[rel] = true
	}
	for name := range ext.Runtime.Entries {
		if rel, ok := installedExecutablePath(ext, name); ok {
			paths[rel] = true
		}
	}
	return paths
}

// installedDigests is the identity of an installed tree: the digest of every
// file but the runtime's executables, and the SHA-256 of each of those
// executables the tree holds, by slash path.
type installedDigests struct {
	Tree        string            `json:"tree"`
	Executables map[string]string `json:"executables"`
}

// installedExtensionDigests returns the installed digests of ext, memoized for
// the cache manager's run, or nil when its installed directory does not exist.
//
// A tree inside the artifact store is immutable: its digests are recorded
// beside it, per archive digest, and later runs read that record. Every other
// tree, such as a per-worktree install, can change between runs, so each run
// digests it again and nothing records it. A tree laid out as an entry of
// another store, such as one an install under another artifact directory
// linked, is digested the same way, without the bookkeeping that store writes
// at its root and without reading any record there.
func installedExtensionDigests(
	workspaceRoot string,
	ext *extension.ExtensionDescription,
	cache *store.CacheManager,
) (*installedDigests, error) {
	if ext.Path == "" {
		return nil, nil
	}
	executables := installedExecutablePaths(ext)
	record, err := cache.Digest("installed-extension:"+ext.Path, func() (string, error) {
		root, err := dirlink.Resolve(ext.Path)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("resolve installed extension %q: %w", ext.Name, err)
		}
		return installedTreeRecord(workspaceRoot, ext.Name, root, executables)
	})
	if err != nil || record == "" {
		return nil, err
	}
	digests, ok := parseInstalledRecord(record)
	if !ok {
		return nil, fmt.Errorf("digest installed extension %q: malformed record", ext.Name)
	}
	return digests, nil
}

// installedTreeRecord returns the record of the installed tree at root, a
// resolved directory: the one the artifact store recorded for its entry, or
// the tree digested again when it lies outside the store.
func installedTreeRecord(workspaceRoot, name, root string, executables map[string]bool) (string, error) {
	artifacts := artifactstore.New(store.ResolveArtifactStoreRoot(workspaceRoot))
	entry, inStore := artifacts.Entry(root)
	if !inStore {
		record, err := installedRecord(root, artifactstore.HasEntryLayout(root), executables)
		if err != nil {
			return "", fmt.Errorf("digest installed extension %q: %w", name, err)
		}
		return record, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), implementationRecordLockWait)
	defer cancel()
	record, err := artifacts.Implementation(ctx, entry,
		func(record string) bool { return isInstalledRecord(record, executables) },
		func(dir string) (string, error) { return installedRecord(dir, true, executables) })
	if err != nil {
		return "", fmt.Errorf("digest installed extension %q: %w", name, err)
	}
	return record, nil
}

// installedRecord digests the tree at root, setting the executables apart, and
// returns its schema-tagged record.
func installedRecord(root string, storeEntry bool, executables map[string]bool) (string, error) {
	tree, hashed, err := digestInstalledTree(root, storeEntry, executables)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(installedDigests{Tree: tree, Executables: hashed})
	if err != nil {
		return "", err
	}
	return installedRecordSchema + " " + string(data), nil
}

// parseInstalledRecord decodes a record installedRecord wrote. It reports
// false for any other text: another schema, a digest that is not a lowercase
// hex SHA-256, or trailing data.
func parseInstalledRecord(record string) (*installedDigests, bool) {
	data, ok := strings.CutPrefix(record, installedRecordSchema+" ")
	if !ok {
		return nil, false
	}
	decoder := json.NewDecoder(strings.NewReader(data))
	decoder.DisallowUnknownFields()
	var digests installedDigests
	if decoder.Decode(&digests) != nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	if !isHexSHA256(digests.Tree) {
		return nil, false
	}
	for _, digest := range digests.Executables {
		if !isHexSHA256(digest) {
			return nil, false
		}
	}
	return &digests, true
}

// isInstalledRecord reports whether record is a record of the current schema
// that sets apart exactly the executables the runtime declares: each one it
// holds is declared, so a record derived for another declaration is derived
// again.
func isInstalledRecord(record string, executables map[string]bool) bool {
	digests, ok := parseInstalledRecord(record)
	if !ok {
		return false
	}
	for rel := range digests.Executables {
		if !executables[rel] {
			return false
		}
	}
	return true
}

func isHexSHA256(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}
	for _, c := range digest {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// installedTreeDigest returns the lowercase hex SHA-256 of an installed
// extension tree: the schema tag, then, in lexical walk order, every regular
// file as its slash path, executable bit and bytes, every symbolic link as its
// slash path and target, and every other file, such as a named pipe, as its
// slash path and file type, never its content. Directories contribute only
// through what they hold.
//
// The version an extension build stamps is not part of the tree's identity,
// so two files are read without it (versionMetadata): the root
// putnami.extension.json without its top-level version and without the
// agentContent.manifestSha256 that binds the agent-content manifest's bytes,
// and that agent-content manifest without its version. Each is re-encoded
// canonically; a file that is not one valid JSON object is hashed raw. Every
// other file, whatever version it carries, is hashed as bytes.
//
// storeEntry skips the artifact store's bookkeeping files at the root of the
// tree, which a store writes into every entry and which are not part of the
// archive.
func installedTreeDigest(root string, storeEntry bool) (string, error) {
	digest, _, err := digestInstalledTree(root, storeEntry, nil)
	return digest, err
}

// digestInstalledTree is installedTreeDigest without the regular files at the
// slash paths executables names: each of those it hashes apart, as the
// lowercase hex SHA-256 of its bytes, by path. A named executable that is not
// a regular file stays in the tree digest.
func digestInstalledTree(root string, storeEntry bool, executables map[string]bool) (string, map[string]string, error) {
	versionless := versionMetadata(root)
	hashed := map[string]string{}
	h := sha256.New()
	framing.HashField(h, "schema", []byte(installedTreeDigestSchema))
	err := filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if storeEntry && !strings.Contains(rel, "/") && artifactstore.IsBookkeeping(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(full)
			if err != nil {
				return err
			}
			framing.HashField(h, "symlink", []byte(rel))
			framing.HashField(h, "target", []byte(filepath.ToSlash(target)))
			return nil
		case info.Mode().IsRegular() && executables[rel]:
			digest, err := fileSHA256(full)
			if err != nil {
				return err
			}
			hashed[rel] = digest
			return nil
		case info.Mode().IsRegular():
			framing.HashField(h, "file", []byte(rel))
			executable := "-"
			if info.Mode()&0o111 != 0 {
				executable = "x"
			}
			framing.HashField(h, "executable", []byte(executable))
			if drop, ok := versionless[rel]; ok {
				return hashVersionlessJSON(h, full, drop)
			}
			return hashFileBytes(h, full, info.Size())
		default:
			framing.HashField(h, "special", []byte(rel))
			framing.HashField(h, "type", []byte(info.Mode().Type().String()))
			return nil
		}
	})
	if err != nil {
		return "", nil, err
	}
	return hex.EncodeToString(h.Sum(nil)), hashed, nil
}

// versionMetadata returns the slash paths, relative to root, of the files that
// carry an extension build's version, each with the JSON members that carry
// it: the top-level version of the extension manifest and of the agent-content
// manifest the extension manifest names, and the extension manifest's
// agentContent.manifestSha256, the digest of that agent-content manifest's
// bytes, version included. The agent-content manifest is named only when
// agentContent.path is a relative path inside the tree. Both files are defined
// by the extension protocol; a version in any other file is the extension's own
// content.
func versionMetadata(root string) map[string][][]string {
	files := map[string][][]string{
		extension.ManifestFilename: {{"version"}, {"agentContent", "manifestSha256"}},
	}
	data, err := os.ReadFile(filepath.Join(root, extension.ManifestFilename))
	if err != nil {
		return files
	}
	var manifest struct {
		AgentContent *struct {
			Path string `json:"path"`
		} `json:"agentContent"`
	}
	if json.Unmarshal(data, &manifest) != nil || manifest.AgentContent == nil {
		return files
	}
	dir := path.Clean(strings.ReplaceAll(manifest.AgentContent.Path, `\`, "/"))
	if manifest.AgentContent.Path == "" || path.IsAbs(dir) || dir == ".." || strings.HasPrefix(dir, "../") ||
		filepath.VolumeName(filepath.FromSlash(dir)) != "" {
		return files
	}
	agentManifest := path.Join(dir, wsproto.AgentArtifactManifestFilename)
	if _, named := files[agentManifest]; !named {
		files[agentManifest] = [][]string{{"version"}}
	}
	return files
}

// hashVersionlessJSON hashes the JSON object in full without the members drop
// names, re-encoded canonically (sorted keys, numbers as written, no
// insignificant whitespace). Bytes that are not valid UTF-8 holding exactly one
// JSON object are hashed raw, under a distinct label, so no raw file reads as
// the canonical form of another.
func hashVersionlessJSON(h hash.Hash, full string, drop [][]string) error {
	data, err := os.ReadFile(full)
	if err != nil {
		return err
	}
	if canonical, ok := withoutMembers(data, drop); ok {
		framing.HashField(h, "versionless-json", canonical)
		return nil
	}
	framing.HashField(h, "raw", data)
	return nil
}

// withoutMembers decodes data as one JSON object, deletes each member path in
// drop, and re-encodes it canonically. It reports false for anything else.
func withoutMembers(data []byte, drop [][]string) ([]byte, bool) {
	if !utf8.Valid(data) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil || document == nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	for _, member := range drop {
		deleteMember(document, member)
	}
	canonical, err := json.Marshal(document)
	if err != nil {
		return nil, false
	}
	return canonical, true
}

// deleteMember removes the member at the object path member from document,
// when every object on the path exists.
func deleteMember(document map[string]any, member []string) {
	for len(member) > 1 {
		next, ok := document[member[0]].(map[string]any)
		if !ok {
			return
		}
		document, member = next, member[1:]
	}
	delete(document, member[0])
}

// hashFileBytes hashes the size bytes of the regular file at full, and fails
// when the file holds a different number of bytes by the time it is read.
func hashFileBytes(h hash.Hash, full string, size int64) error {
	file, err := os.Open(full)
	if err != nil {
		return err
	}
	defer file.Close()
	counted := &countingReader{reader: io.LimitReader(file, size+1)}
	if err := framing.HashStream(h, "bytes", size, counted); err != nil {
		return err
	}
	if counted.n != size {
		return fmt.Errorf("%s changed while it was hashed", full)
	}
	return nil
}

type countingReader struct {
	reader io.Reader
	n      int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	r.n += int64(n)
	return n, err
}
