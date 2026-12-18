package store

import (
	"path/filepath"
	"slices"
	"strings"
)

// A workspace-root file an extension lists in its workspace adapter's
// rootShares, such as bun.lock, keys a task of that extension on its
// project's share instead of its bytes: the digest the extension answers,
// through the workspace protocol's root-share call, for the part of the file
// the project installs. The extension owns the format; the key reads only the
// answer. A root file no answer covers keys whole, as every other file does.

// rootShareTag opens the digest a task folds for its project's share of a
// root file, so it never equals the raw SHA-256 of any file: the raw digest
// hashes the file's bytes, this one a tagged share digest.
const rootShareTag = "root-share\x00v1\x00"

// RootShareQuery asks for the digest of one project's share of one
// workspace-root file.
type RootShareQuery struct {
	// Extension is the name of the extension that declares the task and
	// lists Path in its workspace adapter's rootShares.
	Extension string
	// Root is the absolute workspace root.
	Root string
	// Path is the file's name at the workspace root: one path segment.
	Path string
	// Project is the task's project directory relative to Root, a clean
	// slash path, never the root itself.
	Project string
}

// RootShareResolver answers the digest of a project's share of a root file
// through the extension that lists the file. A run's CacheManager carries one
// (SetRootShareResolver).
type RootShareResolver interface {
	// ShareRootFile returns the lowercase hex SHA-256 of query.Project's
	// share of the file whose bytes have the SHA-256 raw, or "" when the task
	// keys the whole file: the extension cannot say, or did not answer.
	ShareRootFile(query RootShareQuery, raw []byte) string
	// PrimeRootShares names the queries a plan's keys will ask, so the first
	// one asks the extension for all of them at once. It asks nothing itself.
	PrimeRootShares(queries []RootShareQuery)
}

// RootShareScope is what one task's workspace-file digest reads of the root
// files its extension shares out. The zero value reads every file whole.
type RootShareScope struct {
	// Extension is the name of the extension that declares the task.
	Extension string
	// Project is the task's project directory relative to the workspace root,
	// a clean slash path, never the root itself.
	Project string
	// Files are the root files the extension lists in rootShares that the
	// task's workspace patterns can select, sorted.
	Files []string
	// Resolver answers each share.
	Resolver RootShareResolver
}

// Active reports whether the scope reads a share of some file.
func (s RootShareScope) Active() bool {
	return s.Resolver != nil && s.Extension != "" && len(s.Files) > 0 && s.Project != "" && s.Project != "."
}

// SetRootShareResolver attaches the resolver the run's keys read root-file
// shares with. A manager without one keys every root file whole.
func (cm *CacheManager) SetRootShareResolver(resolver RootShareResolver) {
	if cm == nil {
		return
	}
	cm.rootSharesMu.Lock()
	defer cm.rootSharesMu.Unlock()
	cm.rootShares = resolver
}

// RootShareResolver returns the resolver SetRootShareResolver attached, or
// nil.
func (cm *CacheManager) RootShareResolver() RootShareResolver {
	if cm == nil {
		return nil
	}
	cm.rootSharesMu.Lock()
	defer cm.rootSharesMu.Unlock()
	return cm.rootShares
}

// rootShareReading is one collection's reading of the files an active scope
// shares out, under the directory the collection read. A nil reading reads
// none.
type rootShareReading struct {
	scope RootShareScope
	dir   string
}

// digest returns what the key folds for the file at path, and whether the
// scope shares it out: a file directly under the collection directory whose
// name the scope lists. Such a file folds the tagged share digest the
// resolver answers for the scope's project, or the raw SHA-256 of its bytes
// when the resolver answers none; it folds nil when it cannot be read, as any
// other file does.
func (r *rootShareReading) digest(path string, buf []byte) ([]byte, bool) {
	if r == nil {
		return nil, false
	}
	name, err := filepath.Rel(r.dir, path)
	if err != nil || strings.ContainsRune(name, filepath.Separator) || !slices.Contains(r.scope.Files, name) {
		return nil, false
	}
	raw := indexedDigest(path, rawContentVariant, func() []byte {
		return rawContentDigest(path, buf)
	})
	if raw == nil {
		return nil, true
	}
	share := r.scope.Resolver.ShareRootFile(RootShareQuery{
		Extension: r.scope.Extension,
		Root:      r.dir,
		Path:      name,
		Project:   r.scope.Project,
	}, raw)
	if share == "" {
		return raw, true
	}
	return sum256([]byte(rootShareTag + share)), true
}
