package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/catalog"
	"go.putnami.dev/typescript/extension/internal/pnpmworkspace"
)

// The @putnami/* packages a workspace uses come from one release set: init
// seeds them from one channel, and each member of a set depends on the exact
// versions of the others. Two things keep them together.
//
// deps add resolves a @putnami/* package it names without a version on the
// channel the workspace's other @putnami/* entries come from, read from the
// registry's dist-tags, rather than on latest.
//
// install, deps add and a failed build report a @putnami/* package installed
// at two versions: the type errors such a skew produces never name it.

// putnamiScope is the npm scope of the packages a release set publishes.
const putnamiScope = "@putnami/"

// putnamiAlignCommand is the command that moves every @putnami/* package of a
// workspace to one channel.
const putnamiAlignCommand = "putnami upgrade --deps --channel <channel>"

// putnamiChannelProbes bounds the registry reads the channel lookup makes: one
// per pinned entry, at most this many.
const putnamiChannelProbes = 4

// lookupDepsEditPackument reads the dist-tags and the published versions of a
// package on the registry the workspace declares for it. Tests replace it.
var lookupDepsEditPackument = func(ctx *pctx.Context, name string) (npmPackument, error) {
	declared, err := npmRegistriesFrom(ctx.Params)
	if err != nil {
		return npmPackument{}, err
	}
	packument, _, err := readPutnamiNPMPackument(context.Background(), ctx.WorkspaceRoot, declared, name, depsEditLatestTag)
	return packument, err
}

// putnamiPin is a @putnami/* entry the workspace pins to one version.
type putnamiPin struct {
	name string
	// spec is the entry as written, such as ^1.2.0 or 1.2.0.
	spec string
	// version is the version the spec pins, without its range operator.
	version string
}

// putnamiRelease is how a @putnami/* package named without a version joins
// the release set of the workspace's other @putnami/* entries.
type putnamiRelease struct {
	// tag is the dist-tag to resolve, "" when spec is set or nothing matched.
	tag string
	// spec is the spec to write as is, when no tag names the set any more.
	spec string
	// exact pins the resolved version exactly, as the entry the tag names is.
	exact bool
	// from is the entry the choice follows.
	from putnamiPin
}

// putnamiPins returns the @putnami/* entries of deps that pin one version,
// sorted by name, without except.
func putnamiPins(deps map[string]string, except string) []putnamiPin {
	var pins []putnamiPin
	for name, spec := range deps {
		if name == except || !strings.HasPrefix(name, putnamiScope) {
			continue
		}
		if version := pinnedNPMVersion(spec); version != "" {
			pins = append(pins, putnamiPin{name: name, spec: spec, version: version})
		}
	}
	sort.Slice(pins, func(i, j int) bool { return pins[i].name < pins[j].name })
	return pins
}

// pinnedNPMVersion is the version an exact, ^ or ~ spec pins, or "".
func pinnedNPMVersion(spec string) string {
	spec = strings.TrimSpace(spec)
	for _, operator := range []string{"^", "~", "="} {
		spec = strings.TrimPrefix(spec, operator)
	}
	return exactNPMVersion(spec)
}

// bestChannel returns the dist-tag that names the most pinned entries: latest
// on a tie it is part of, else the first in name order; "" when none does.
func bestChannel(counts map[string]int) string {
	best, bestCount := "", 0
	for _, tag := range slices.Sorted(maps.Keys(counts)) {
		if counts[tag] > bestCount {
			best, bestCount = tag, counts[tag]
		}
	}
	if bestCount > 0 && counts[depsEditLatestTag] == bestCount {
		return depsEditLatestTag
	}
	return best
}

// soleMaximum reports whether no tag but tag reaches its count.
func soleMaximum(counts map[string]int, tag string) bool {
	for other, count := range counts {
		if other != tag && count == counts[tag] {
			return false
		}
	}
	return true
}

// putnamiEntries returns the @putnami/* entries the workspace already holds:
// its catalogs when the package manager reads one, else the dependencies of
// the project manifest m.
func (s *depsEditState) putnamiEntries(m *manifestFile) map[string]string {
	entries := map[string]string{}
	merge := func(deps map[string]string) {
		for name, spec := range deps {
			if _, seen := entries[name]; !seen && strings.HasPrefix(name, putnamiScope) {
				entries[name] = spec
			}
		}
	}
	switch {
	case s.bunCatalog != nil:
		merge(s.bunCatalog.defaultCat)
		for _, named := range slices.Sorted(maps.Keys(s.bunCatalog.named)) {
			merge(s.bunCatalog.named[named])
		}
	case s.manager.Name == managerPNPM:
		cats, _ := pnpmworkspace.ReadCatalogs(s.pnpmText)
		merge(cats.Default)
		for _, named := range slices.Sorted(maps.Keys(cats.Named)) {
			merge(cats.Named[named])
		}
	}
	if len(entries) == 0 && m != nil {
		for _, field := range depsEditFields {
			merge(catalog.UnmarshalStringMap(m.pkg[field]))
		}
	}
	return entries
}

// putnamiReleaseFor chooses how name, named without a version, joins the
// release set of the workspace's other @putnami/* entries. First the dist-tag
// that names the versions of the most of them: a channel moves on, but while
// it names the workspace's entries it is the set they came from. Else, once
// the channel moved past them, the version they pin when name publishes it.
// Else it warns, naming a registry it could not read, and name resolves
// latest. A workspace with no other pinned @putnami/* entry reads nothing.
func (s *depsEditState) putnamiReleaseFor(m *manifestFile, name string) putnamiRelease {
	pins := putnamiPins(s.putnamiEntries(m), name)
	// Ranges follow latest: only exact pins come from a channel.
	if !slices.ContainsFunc(pins, func(p putnamiPin) bool { return p.spec == p.version }) {
		return putnamiRelease{}
	}
	s.refreshCredential()
	counts := map[string]int{}
	first := map[string]putnamiPin{}
	var failures []string
	for i, pin := range pins {
		if i == putnamiChannelProbes {
			break
		}
		packument, err := lookupDepsEditPackument(s.ctx, pin.name)
		if err != nil {
			failures = append(failures, err.Error())
			continue
		}
		for tag, version := range packument.DistTags {
			if version != pin.version {
				continue
			}
			counts[tag]++
			if _, seen := first[tag]; !seen {
				first[tag] = pin
			}
		}
		// A tag that names every entry probed so far settles the channel.
		if tag := bestChannel(counts); tag != "" && counts[tag] == i+1 && i+1 >= 2 && soleMaximum(counts, tag) {
			break
		}
	}
	if tag := bestChannel(counts); tag != "" {
		from := first[tag]
		return putnamiRelease{tag: tag, exact: from.spec == from.version, from: from}
	}
	packument, err := lookupDepsEditPackument(s.ctx, name)
	if err != nil {
		failures = append(failures, err.Error())
	} else {
		// The version the most entries share, the first entry's on a tie.
		shared := map[string]int{}
		for _, pin := range pins {
			shared[pin.version]++
		}
		var chosen *putnamiPin
		for i, pin := range pins {
			if packument.Versions[pin.version] && (chosen == nil || shared[pin.version] > shared[chosen.version]) {
				chosen = &pins[i]
			}
		}
		if chosen != nil {
			return putnamiRelease{spec: chosen.spec, from: *chosen}
		}
	}
	switch {
	case len(failures) > 0:
		s.emit.Diagnostic("warning", fmt.Sprintf("%s resolves %s: the registry did not answer which release set %s come from: %s",
			name, depsEditLatestTag, describePins(pins), strings.Join(failures, "; ")), "", 0)
	default:
		s.emit.Diagnostic("warning", fmt.Sprintf("%s resolves %s: no dist-tag names %s any more, and %s publishes none of their versions; `%s` aligns every @putnami/* package on one channel",
			name, depsEditLatestTag, describePins(pins), name, putnamiAlignCommand), "", 0)
	}
	return putnamiRelease{}
}

// describePins names pins as name version, joined.
func describePins(pins []putnamiPin) string {
	parts := make([]string, 0, len(pins))
	for _, pin := range pins {
		parts = append(parts, pin.name+" "+pin.spec)
	}
	return strings.Join(parts, ", ")
}

// installedPutnami is one @putnami/* package installed from a registry.
type installedPutnami struct {
	name    string
	version string
	deps    map[string]string
}

// installedPutnamiPackages lists the @putnami/* packages installed from a
// registry that the workspace root and dirs reach: their own
// node_modules/@putnami entries, then, from each package once its links
// resolve, the @putnami/* packages it resolves in turn, beside it (a Bun or
// pnpm store entry, or a hoisted tree) and under its own node_modules. A store
// entry nothing reaches, as an upgrade leaves the old one behind, is not
// installed. A package linked from a workspace directory is not installed
// from a registry: it is left out and not followed.
func installedPutnamiPackages(wsRoot string, dirs ...string) []installedPutnami {
	var queue []string
	for _, dir := range append([]string{wsRoot}, dirs...) {
		matches, _ := filepath.Glob(filepath.Join(dir, "node_modules", "@putnami", "*"))
		queue = append(queue, matches...)
	}
	visited := map[string]bool{}
	seen := map[[2]string]bool{}
	var out []installedPutnami
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		real, err := filepath.EvalSymlinks(path)
		if err != nil || visited[real] {
			continue
		}
		visited[real] = true
		if !slices.Contains(strings.Split(filepath.ToSlash(real), "/"), "node_modules") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(real, "package.json"))
		if err != nil {
			continue
		}
		var pkg struct {
			Name         string            `json:"name"`
			Version      string            `json:"version"`
			Dependencies map[string]string `json:"dependencies"`
		}
		if json.Unmarshal(data, &pkg) != nil || !strings.HasPrefix(pkg.Name, putnamiScope) || pkg.Version == "" {
			continue
		}
		if key := [2]string{pkg.Name, pkg.Version}; !seen[key] {
			seen[key] = true
			out = append(out, installedPutnami{name: pkg.Name, version: pkg.Version, deps: pkg.Dependencies})
		}
		beside, _ := filepath.Glob(filepath.Join(filepath.Dir(real), "*"))
		nested, _ := filepath.Glob(filepath.Join(real, "node_modules", "@putnami", "*"))
		queue = append(append(queue, beside...), nested...)
	}
	return out
}

// workspacePutnamiCatalog returns the @putnami/* entries of the workspace's
// catalogs: the root package.json's, else pnpm-workspace.yaml's.
func workspacePutnamiCatalog(wsRoot string) map[string]string {
	entries := map[string]string{}
	merge := func(deps map[string]string) {
		for name, spec := range deps {
			if _, seen := entries[name]; !seen && strings.HasPrefix(name, putnamiScope) {
				entries[name] = spec
			}
		}
	}
	if pkg, _, err := readRootManifest(filepath.Join(wsRoot, "package.json")); err == nil && pkg != nil {
		c := catalog.Parse(pkg)
		merge(c.Default)
		for _, named := range slices.Sorted(maps.Keys(c.Named)) {
			merge(c.Named[named])
		}
	}
	if data, err := os.ReadFile(pnpmWorkspaceFile(wsRoot)); err == nil {
		if cats, err := pnpmworkspace.ReadCatalogs(string(data)); err == nil {
			merge(cats.Default)
			for _, named := range slices.Sorted(maps.Keys(cats.Named)) {
				merge(cats.Named[named])
			}
		}
	}
	return entries
}

// putnamiReleaseSkew names the @putnami/* packages installed at more than one
// version under the workspace root and dirs, which packages require each
// version, and the catalog's @putnami/* entries; "" when every @putnami/*
// package is installed once.
func putnamiReleaseSkew(wsRoot string, dirs ...string) string {
	// An isolated install links each member's packages under the member, not
	// under the root: start from every member too.
	installed := installedPutnamiPackages(wsRoot, append(dirs, workspaceMemberDirs(wsRoot)...)...)
	versions := map[string][]string{}
	for _, pkg := range installed {
		versions[pkg.name] = append(versions[pkg.name], pkg.version)
	}
	var skewed []string
	for _, name := range slices.Sorted(maps.Keys(versions)) {
		if len(versions[name]) < 2 {
			continue
		}
		vs := versions[name]
		slices.Sort(vs)
		parts := make([]string, 0, len(vs))
		for _, version := range vs {
			var requirers []string
			for _, pkg := range installed {
				if pinnedNPMVersion(pkg.deps[name]) == version {
					requirers = append(requirers, pkg.name+" "+pkg.version)
				}
			}
			slices.Sort(requirers)
			part := version
			if len(requirers) > 0 {
				part += " (required by " + strings.Join(requirers, ", ") + ")"
			}
			parts = append(parts, part)
		}
		skewed = append(skewed, name+" at "+strings.Join(parts, " and "))
	}
	if len(skewed) == 0 {
		return ""
	}
	message := "@putnami/* packages of more than one release set are installed side by side, and the type errors that follow do not name it: " +
		strings.Join(skewed, "; ")
	if pins := putnamiPins(workspacePutnamiCatalog(wsRoot), ""); len(pins) > 0 {
		message += ". The catalog holds " + describePins(pins)
	}
	return message + ". `" + putnamiAlignCommand + "` moves every @putnami/* package to one release set"
}

// reportPutnamiReleaseSkew warns about a release-set skew under the workspace
// root and the project directory, after a type check failed.
func reportPutnamiReleaseSkew(emit *jsonl.Emitter, wsRoot, projectPath string) {
	if skew := putnamiReleaseSkew(wsRoot, projectPath); skew != "" {
		emit.Diagnostic("warning", skew, "", 0)
	}
}
