package test

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"go.putnami.dev/go/extension/internal/toolchain"
)

// listModulePackages names the packages of the module rooted at dir: the
// ones `go list ./...` owns there, run with env, sorted so every argument
// list built from it is deterministic. This is the one membership rule of a
// project's coverage. A pattern cannot express it: `-coverpkg=./...`
// matches by directory prefix against the test binary's build list, and a
// module-path pattern such as `example.com/a/...` matches the same way, so
// both instrument a module nested under dir that one of dir's tests imports
// and charge its statements to dir's module. The package enumeration stops
// at the module boundary.
//
// `-e` keeps the listing from failing on a pattern that matches nothing or
// on a directory Go ignores: what it prints for those carries .Error and the
// template drops it. A package with a syntax error is listed without an
// error, so `go test` still reports it as today.
//
// `-buildvcs=false` keeps the go command from stamping a main package with
// the module's version control state: the listing prints import paths alone,
// and the stamp starts two git processes per application module (git status
// and git log). When git cannot answer (a repository git refuses, such as one
// another user owns), the stamp also put an error on the main package, which
// the template dropped from the list: the package is now listed, covered and
// attributed like the others.
func listModulePackages(goBinary, dir string, env []string) ([]string, error) {
	args := []string{"list", "-e", "-buildvcs=false", "-f", "{{if not .Error}}{{.ImportPath}}{{end}}", "./..."}
	output, err := runGoCommand(goBinary, args, dir, env)
	if err != nil {
		message := fmt.Sprintf("go list ./... in %s: %v", dir, err)
		if said := strings.TrimSpace(string(output)); said != "" {
			message += "\n" + said
		}
		return nil, fmt.Errorf("%s", message)
	}
	var packages []string
	for _, line := range strings.Split(string(output), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			packages = append(packages, line)
		}
	}
	slices.Sort(packages)
	return packages, nil
}

// unionPackages merges the members' package lists into one sorted list
// without duplicates: the -coverpkg of a batch-scoped invocation.
func unionPackages(projects []*batchProject) []string {
	size := 0
	for _, project := range projects {
		size += len(project.packages)
	}
	union := make([]string, 0, size)
	for _, project := range projects {
		union = append(union, project.packages...)
	}
	slices.Sort(union)
	return slices.Compact(union)
}

// packageOwnership charges a package to the member that owns it.
type packageOwnership struct {
	// listed maps every package a member listed to that member: the members
	// under coverage, whose -coverpkg names the same list.
	listed map[string]string
	// modules maps the module path of every module of the members' Go
	// workspace to the member it is, or "" for a module of no member.
	modules map[string]string
}

// packageOwners returns the ownership of the members' packages. A member
// that listed its packages owns exactly them: instrumentation membership and
// attribution membership are the same lists, so a package is charged to the
// project that listed it and to no other, whatever prefix its import path
// shares with another member's module path. A member that lists none, in a
// run without coverage, owns the packages of its module: a package belongs to the
// workspace module whose path is the longest prefix of its import path, as Go
// resolves it, so a module nested under a member stays its own. That needs no
// listing: the module paths are read from go.work and the go.mod files.
func packageOwners(projects []*batchProject) packageOwnership {
	ownership := packageOwnership{listed: map[string]string{}, modules: map[string]string{}}
	roots := map[string]bool{}
	for _, project := range projects {
		for _, pkg := range project.packages {
			ownership.listed[pkg] = project.ref.ID
		}
		if !project.listed && project.groupRoot != "" && !roots[project.groupRoot] {
			roots[project.groupRoot] = true
			for _, module := range toolchain.WorkspaceGoModules(project.groupRoot) {
				if _, ok := ownership.modules[module]; !ok {
					ownership.modules[module] = ""
				}
			}
		}
	}
	for _, project := range projects {
		if !project.listed && project.modulePath != "" {
			ownership.modules[project.modulePath] = project.ref.ID
		}
	}
	return ownership
}

// of returns the member that owns the package at importPath, or "".
func (o packageOwnership) of(importPath string) string {
	if owner, ok := o.listed[importPath]; ok {
		return owner
	}
	for module := importPath; module != "." && module != "/" && module != ""; module = path.Dir(module) {
		if owner, ok := o.modules[module]; ok {
			return owner
		}
	}
	return ""
}

// coverageBlockPackage returns the import path of the package one profile
// block belongs to: the directory of the file the block names before its
// position.
func coverageBlockPackage(line string) string {
	file := strings.Fields(line)[0]
	if colon := strings.LastIndex(file, ":"); colon >= 0 {
		file = file[:colon]
	}
	return path.Dir(file)
}
