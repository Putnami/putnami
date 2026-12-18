package bunlock

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Foreign lockfiles a project brings, in the order they are looked for.
const (
	PNPMLock        = "pnpm-lock.yaml"
	NPMLock         = "package-lock.json"
	NPMShrinkwrap   = "npm-shrinkwrap.json"
	YarnLock        = "yarn.lock"
	BinaryBunLock   = "bun.lockb"
	workspaceSource = "workspace:"
)

// ForeignLockfiles are the lockfiles of pnpm, npm and Yarn that Bun migrates,
// in the order Bun prefers them.
var ForeignLockfiles = []string{NPMLock, NPMShrinkwrap, YarnLock, PNPMLock}

// Package is one package a lockfile resolves: its name and its version, or
// for a package resolved from elsewhere than a registry, its source.
type Package struct {
	Name    string
	Version string
}

// String writes the package as name@version.
func (p Package) String() string { return p.Name + "@" + p.Version }

// Registry reports whether the version is a registry version, as opposed to
// a Git repository, a tarball or a path.
func (p Package) Registry() bool {
	if p.Version == "" {
		return false
	}
	c := p.Version[0]
	return c >= '0' && c <= '9'
}

// ForeignPackages lists the packages a pnpm, npm or Yarn lockfile resolves,
// once each, sorted. file is the lockfile's base name. The project's own
// workspace packages and linked paths are left out.
func ForeignPackages(file string, data []byte) ([]Package, error) {
	var pkgs []Package
	var err error
	switch file {
	case NPMLock, NPMShrinkwrap:
		pkgs, err = npmPackages(data)
	case PNPMLock:
		pkgs = pnpmPackages(data)
	case YarnLock:
		pkgs = yarnPackages(data)
	default:
		return nil, fmt.Errorf("%s is not a pnpm, npm or Yarn lockfile", file)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	seen := map[string]bool{}
	out := pkgs[:0]
	for _, pkg := range pkgs {
		if pkg.Name == "" || pkg.Version == "" || seen[pkg.String()] {
			continue
		}
		seen[pkg.String()] = true
		out = append(out, pkg)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}

// Unmapped returns the packages of a foreign lockfile the migrated lock does
// not resolve: a registry package whose name@version it lacks, unless the
// migrated lock resolves that name from a Git repository, a tarball or a path
// (a foreign lockfile may give such a package its manifest version), and
// another package whose name it lacks. A name the foreign lockfile resolves
// both from a registry and from elsewhere counts as carried once the
// migrated lock resolves it from elsewhere.
func Unmapped(foreign []Package, migrated *Lock) []Package {
	versions, names, elsewhere := migrated.Resolved()
	var out []Package
	for _, pkg := range foreign {
		if pkg.Registry() {
			if !versions[pkg.String()] && !elsewhere[pkg.Name] {
				out = append(out, pkg)
			}
			continue
		}
		if !names[pkg.Name] {
			out = append(out, pkg)
		}
	}
	return out
}

// npmPackages reads the packages of a package-lock.json or
// npm-shrinkwrap.json of lockfile version 2 or 3, else its version 1
// dependencies tree.
func npmPackages(data []byte) ([]Package, error) {
	var lock struct {
		Packages map[string]struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Link    bool   `json:"link"`
		} `json:"packages"`
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	var out []Package
	if len(lock.Packages) > 0 {
		for path, entry := range lock.Packages {
			at := strings.LastIndex(path, "node_modules/")
			if at < 0 || entry.Link {
				continue
			}
			name := entry.Name
			if name == "" {
				name = path[at+len("node_modules/"):]
			}
			out = append(out, Package{Name: name, Version: entry.Version})
		}
		return out, nil
	}
	var walk func(deps map[string]json.RawMessage)
	walk = func(deps map[string]json.RawMessage) {
		for name, raw := range deps {
			var dep struct {
				Version      string                     `json:"version"`
				Dependencies map[string]json.RawMessage `json:"dependencies"`
			}
			if json.Unmarshal(raw, &dep) != nil {
				continue
			}
			if real, ok := strings.CutPrefix(dep.Version, "npm:"); ok {
				name, version := SplitSpec(real)
				out = append(out, Package{Name: name, Version: version})
			} else if !strings.HasPrefix(dep.Version, "file:") {
				out = append(out, Package{Name: name, Version: dep.Version})
			}
			walk(dep.Dependencies)
		}
	}
	walk(lock.Dependencies)
	return out, nil
}

// pnpmPackages reads the keys of the top-level packages mapping of a
// pnpm-lock.yaml, in its three key forms: name@version (lockfile 9),
// /name@version(peers) (lockfile 6) and /name/version_peers (lockfile 5). A
// key of another form, such as github.com/owner/repo/sha for a Git
// dependency, takes its name from the entry's name field, else the key, and
// the key as its source.
func pnpmPackages(data []byte) []Package {
	var out []Package
	var pending *Package
	flush := func() {
		if pending != nil {
			out = append(out, *pending)
			pending = nil
		}
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	inPackages := false
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			flush()
			inPackages = strings.TrimSpace(line) == "packages:"
			continue
		}
		if !inPackages {
			continue
		}
		if strings.HasPrefix(line, "   ") {
			if field, ok := strings.CutPrefix(strings.TrimSpace(line), "name: "); ok && pending != nil && strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "     ") {
				pending.Name = strings.Trim(field, `'"`)
			}
			continue
		}
		if !strings.HasSuffix(line, ":") {
			continue
		}
		flush()
		key := strings.Trim(strings.TrimSuffix(strings.TrimSpace(line), ":"), `'"`)
		if pkg, ok := pnpmKey(key); ok {
			out = append(out, pkg)
		} else if pnpmForeignSource(key) {
			pending = &Package{Name: key, Version: key}
		}
	}
	flush()
	return out
}

// pnpmForeignSource reports whether a packages key names a source outside
// the registry, such as github.com/owner/repo/sha or a tarball URL.
func pnpmForeignSource(key string) bool {
	host, _, _ := strings.Cut(strings.TrimPrefix(key, "/"), "/")
	return strings.Contains(host, ".") || strings.Contains(key, "://")
}

func pnpmKey(key string) (Package, bool) {
	if paren := strings.Index(key, "("); paren > 0 {
		key = key[:paren]
	}
	if strings.HasPrefix(key, "/") {
		key = key[1:]
		nameSlashes := 0
		if strings.HasPrefix(key, "@") {
			nameSlashes = 1
		}
		if strings.Count(key, "/") > nameSlashes {
			// Lockfile 5: /name/version_peers, where the peers write a scope's
			// slash as +.
			slash := strings.LastIndex(key, "/")
			name, version := key[:slash], key[slash+1:]
			if under := strings.Index(version, "_"); under > 0 {
				version = version[:under]
			}
			return Package{Name: name, Version: version}, true
		}
		name, version := SplitSpec(key)
		return Package{Name: name, Version: version}, version != ""
	}
	name, version := SplitSpec(key)
	if version == "" || strings.HasPrefix(version, workspaceSource) || strings.HasPrefix(version, "link:") || strings.HasPrefix(version, "file:") {
		return Package{}, false
	}
	return Package{Name: name, Version: version}, true
}

// yarnPackages reads the entries of a yarn.lock: the name from the first
// descriptor of each entry, and the version from its version line, in the
// format of Yarn 1 and of Yarn 2 and later.
func yarnPackages(data []byte) []Package {
	var out []Package
	var name string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			name = ""
			if strings.HasSuffix(line, ":") && !strings.HasPrefix(line, "__metadata") {
				name = yarnDescriptorName(line)
			}
			continue
		}
		if name == "" {
			continue
		}
		field := strings.TrimSpace(line)
		var version string
		switch {
		case strings.HasPrefix(field, "version "):
			version = strings.Trim(strings.TrimPrefix(field, "version "), `"`)
		case strings.HasPrefix(field, "version: "):
			version = strings.Trim(strings.TrimPrefix(field, "version: "), `"`)
		default:
			continue
		}
		if version == "0.0.0-use.local" {
			name = ""
			continue
		}
		out = append(out, Package{Name: name, Version: version})
		name = ""
	}
	return out
}

// yarnDescriptorName returns the package name of an entry header such as
// `"@a/b@^1.0.0", "@a/b@^1.1.0":` or `alias@npm:real@^1:`, "" for a
// workspace or a linked path.
func yarnDescriptorName(header string) string {
	first, _, _ := strings.Cut(strings.TrimSuffix(header, ":"), ",")
	first = strings.Trim(strings.TrimSpace(first), `"`)
	name, rangeSpec := SplitSpec(first)
	if real, ok := strings.CutPrefix(rangeSpec, "npm:"); ok && !startsWithVersion(real) {
		name, _ = SplitSpec(real)
	}
	for _, local := range []string{workspaceSource, "link:", "file:", "portal:"} {
		if strings.HasPrefix(rangeSpec, local) {
			return ""
		}
	}
	return name
}

func startsWithVersion(s string) bool {
	return s == "" || strings.ContainsAny(s[:1], "0123456789^~<>=*")
}
