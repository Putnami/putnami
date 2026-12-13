// Declared dependencies, parameter-gated source mutation and file rewrites.
//
// Three members of the v3 task contract (`declares`) that state what a task
// reads and writes beyond its sources, so a cache keyed on its declaration
// sees every input and every write it has:
//
//   - `dependencies`: the packages the task reads or fetches whose content a
//     lockfile verifies. Go modules come from a module cache or a proxy, and a
//     TypeScript step reads an installed node_modules tree; neither is a file
//     of the task's inputs, but the lockfile that pins them is. A declaration
//     names the input port that keys the lockfile, so the declaration adds no
//     key material: the lockfile already moves the key, and it moves exactly
//     the keys of the tasks that declare it.
//   - `mutatesSourcesUnder`: the boolean parameter under which a task that
//     declares mutatesSources rewrites its sources, such as a formatter that
//     writes only under `fix`.
//   - `rewrites`: the files of its own project a task rewrites in place, the
//     narrow form of mutatesSources, such as the go.mod and go.sum a
//     `go mod tidy` rewrites. Declaring mutatesSources instead would order
//     every reader of the project's sources against the task.
//
// All three are named by CLI contract 39 and raise no floor: a reader below
// it drops them, keys the same lockfile through the same port, treats a task
// that declares mutatesSources as a source rewriter on every run, and runs a
// task that declares rewrites as it did before the declaration.

package extension

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
)

// DeclaredDependency is one set of packages a task reads whose content a
// lockfile among its inputs verifies.
type DeclaredDependency struct {
	// Ecosystem names the package ecosystem the lockfile pins, as the
	// identifier of an ecosystem profile is written (EcosystemIDPattern):
	// `go` for the modules go.sum pins, `npm` for the packages bun.lock pins.
	// It tells a reader how the verified packages are fetched or installed;
	// the CLI does not interpret it.
	Ecosystem string `json:"ecosystem"`
	// Input names an input port of the task that reads files (`from`
	// project, workspace or closure) and lists Lockfile among its patterns.
	Input string `json:"input"`
	// Lockfile is the lockfile's path, relative to the root the port reads:
	// a literal, glob-free path the port lists as one of its patterns.
	Lockfile string `json:"lockfile"`
}

// validateDeclaredDependencies checks each declared dependency against the
// task's own input ports: the port reads files, and it lists the lockfile as
// a literal pattern no exclusion of the port matches, so the task's key holds
// the lockfile's bytes.
func validateDeclaredDependencies(base string, task TaskDefinition, dependencies []DeclaredDependency) []diag.Diagnostic {
	if dependencies == nil {
		return nil
	}
	field := base + ".dependencies"
	if len(dependencies) == 0 {
		return []diag.Diagnostic{diag.Errorf("invalid-dependency", field,
			"dependencies is empty; omit the member when the task reads no lockfile-verified package")}
	}
	var diags []diag.Diagnostic
	seen := make(map[string]bool, len(dependencies))
	for i, dependency := range dependencies {
		entry := fmt.Sprintf("%s[%d]", field, i)
		if !ecosystemID.MatchString(dependency.Ecosystem) {
			diags = append(diags, diag.Errorf("invalid-dependency", entry+".ecosystem",
				"ecosystem %q must match %s", dependency.Ecosystem, EcosystemIDPattern))
		}
		lockfile, err := NormalizeOutputPath(dependency.Lockfile)
		switch {
		case err != nil:
			diags = append(diags, diag.Errorf("invalid-dependency", entry+".lockfile",
				"lockfile %q: %v", dependency.Lockfile, err))
		case lockfile != dependency.Lockfile:
			diags = append(diags, diag.Errorf("invalid-dependency", entry+".lockfile",
				"lockfile %q is not canonical; write %q", dependency.Lockfile, lockfile))
		case strings.ContainsAny(lockfile, "*?[{!:"):
			diags = append(diags, diag.Errorf("invalid-dependency", entry+".lockfile",
				"lockfile %q must be a literal path, not a pattern or a selector", dependency.Lockfile))
		}
		key := dependency.Input + "\x00" + dependency.Lockfile
		if seen[key] {
			diags = append(diags, diag.Errorf("invalid-dependency", entry,
				"dependency on lockfile %q through input %q is declared twice", dependency.Lockfile, dependency.Input))
		}
		seen[key] = true

		port, ok := task.Inputs[dependency.Input]
		if !ok {
			diags = append(diags, diag.Errorf("invalid-dependency", entry+".input",
				"input %q is not an input of the task; a dependency names the input port that keys its lockfile", dependency.Input))
			continue
		}
		switch port.From {
		case TaskInputFromProject, TaskInputFromWorkspace, TaskInputFromClosure:
		default:
			diags = append(diags, diag.Errorf("invalid-dependency", entry+".input",
				"input %q reads from %q; a lockfile is keyed by a project, workspace or closure input", dependency.Input, port.From))
			continue
		}
		if !portKeysLiteral(port.Files, dependency.Lockfile) {
			diags = append(diags, diag.Errorf("invalid-dependency", entry+".lockfile",
				"input %q does not list %q as a pattern, so the task's key would not hold the lockfile it declares", dependency.Input, dependency.Lockfile))
		}
	}
	return diags
}

// portKeysLiteral reports whether patterns list path literally and no
// exclusion matches it, so the port keys the file's bytes. An exclusion drops
// a file whatever its position or form, glob included, as the cache key's
// collector reads the patterns (wsproto.SplitFilePatterns).
func portKeysLiteral(patterns []string, path string) bool {
	includes, excludes := wsproto.SplitFilePatterns(patterns)
	return slices.Contains(includes, path) && !wsproto.MatchesAnyFilePattern(path, excludes)
}

// validateMutatesSourcesUnder checks that a parameter-gated mutation qualifies
// a declared mutation and names a parameter input of the task.
func validateMutatesSourcesUnder(base string, task TaskDefinition, declaration *TaskDeclaration) []diag.Diagnostic {
	name := declaration.MutatesSourcesUnder
	if name == "" {
		return nil
	}
	field := base + ".mutatesSourcesUnder"
	var diags []diag.Diagnostic
	if !declaration.MutatesSources {
		diags = append(diags, diag.Errorf("effect-conflict", field,
			"mutatesSourcesUnder qualifies mutatesSources, which the task does not declare"))
	}
	port, ok := task.Inputs[name]
	if !ok || port.From != TaskInputFromParams {
		diags = append(diags, diag.Errorf("invalid-mutation-param", field,
			"parameter %q is not a `from: \"params\"` input of the task; the parameter a mutation depends on must be in the task's key", name))
	}
	return diags
}

// validateRewrites checks that each rewritten file is a literal path of the
// task's project that a project input of the task keys, so the key holds the
// bytes the task may rewrite, and that the task does not also declare the
// broad source mutation.
func validateRewrites(base string, task TaskDefinition, declaration *TaskDeclaration) []diag.Diagnostic {
	if declaration.Rewrites == nil {
		return nil
	}
	field := base + ".rewrites"
	if len(declaration.Rewrites) == 0 {
		return []diag.Diagnostic{diag.Errorf("invalid-rewrite", field,
			"rewrites is empty; omit the member when the task rewrites no file")}
	}
	var diags []diag.Diagnostic
	if declaration.MutatesSources {
		diags = append(diags, diag.Errorf("effect-conflict", field,
			"rewrites is the narrow form of mutatesSources; declare one or the other"))
	}
	seen := make(map[string]bool, len(declaration.Rewrites))
	for i, file := range declaration.Rewrites {
		entry := fmt.Sprintf("%s[%d]", field, i)
		normalized, err := NormalizeOutputPath(file)
		switch {
		case err != nil:
			diags = append(diags, diag.Errorf("invalid-rewrite", entry, "rewritten file %q: %v", file, err))
			continue
		case normalized != file:
			diags = append(diags, diag.Errorf("invalid-rewrite", entry, "rewritten file %q is not canonical; write %q", file, normalized))
			continue
		case strings.ContainsAny(file, "*?[{!:"):
			diags = append(diags, diag.Errorf("invalid-rewrite", entry, "rewritten file %q must be a literal path, not a pattern or a selector", file))
			continue
		}
		if seen[file] {
			diags = append(diags, diag.Errorf("invalid-rewrite", entry, "rewritten file %q is declared twice", file))
		}
		seen[file] = true
		keyed := false
		for _, port := range task.Inputs {
			if port.From == TaskInputFromProject && portKeysLiteral(port.Files, file) {
				keyed = true
				break
			}
		}
		if !keyed {
			diags = append(diags, diag.Errorf("invalid-rewrite", entry,
				"no project input of the task lists %q, so the task's key would not hold the file it rewrites", file))
		}
	}
	return diags
}

// DeclaredRewrites returns the project-relative files the task declares it
// rewrites in place, nil when it declares none.
func (t TaskDefinition) DeclaredRewrites() []string {
	if t.Declares == nil {
		return nil
	}
	return t.Declares.Rewrites
}

// normalizeDeclaredDependencies sorts declared dependencies by input, then
// lockfile, then ecosystem, so a digest does not depend on authoring order.
// Duplicates are left for validation to report.
func normalizeDeclaredDependencies(dependencies []DeclaredDependency) {
	if len(dependencies) < 2 {
		return
	}
	sort.SliceStable(dependencies, func(i, j int) bool {
		a, b := dependencies[i], dependencies[j]
		return slices.Compare([]string{a.Input, a.Lockfile, a.Ecosystem}, []string{b.Input, b.Lockfile, b.Ecosystem}) < 0
	})
}

// DeclaresDependencies reports whether the task declares lockfile-verified
// dependencies.
func (t TaskDefinition) DeclaresDependencies() bool {
	return t.Declares != nil && len(t.Declares.Dependencies) > 0
}
