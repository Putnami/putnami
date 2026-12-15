package extension

import (
	"fmt"
	"reflect"
	"sort"
)

// MergeCommandFlags returns the deterministic union of flags declared by the
// active job definitions for a command. Re-declaring the same flag is allowed
// when its behavioral definition matches; a differing Description is tolerated
// (see the compatibility check below) because independently-released extensions routinely
// word a shared flag slightly differently and that must not break the command.
func MergeCommandFlags(commandName string, jobs []*JobDefinition) (map[string]FlagDefinition, error) {
	if len(jobs) == 0 {
		return nil, nil
	}

	sorted := sortedJobDefinitions(jobs)

	merged := make(map[string]FlagDefinition)
	owners := make(map[string]string)
	for _, job := range sorted {
		flagNames := make([]string, 0, len(job.Flags))
		for name := range job.Flags {
			flagNames = append(flagNames, name)
		}
		sort.Strings(flagNames)

		for _, name := range flagNames {
			def := job.Flags[name]
			if existing, ok := merged[name]; ok {
				if !flagDefsCompatible(existing, def) {
					return nil, fmt.Errorf(
						"command %q flag --%s has incompatible definitions in %s and %s",
						commandName,
						name,
						owners[name],
						job.ExtensionName,
					)
				}
				continue
			}
			merged[name] = def
			owners[name] = job.ExtensionName
		}
	}

	if len(merged) == 0 {
		return nil, nil
	}
	return merged, nil
}

// flagDefsCompatible reports whether two declarations of the same flag can
// coexist behind one CLI token. Every behavioral field (type, short alias,
// default, required, choices) must match, but a differing Description is
// tolerated: it is human-facing help text, and requiring byte-identical
// descriptions across independently-versioned extensions made cosmetic wording
// drift on a shared flag (e.g. `publish --stable` in @putnami/cloud vs
// @putnami/go) fail the entire command. The first-declared description wins
// (MergeCommandFlags keeps the existing entry).
//
// MergeCommandFlags asks this question within one command, where the merged
// flag surface keeps a single declaration, so a differing default is a conflict
// there.
func flagDefsCompatible(a, b FlagDefinition) bool {
	a.Description = ""
	b.Description = ""
	return reflect.DeepEqual(a, b)
}

// FlagTokensCompatible reports whether one supplied token can carry its value
// to two declarations of the same flag. The person types one token with one
// value and each command of a comma-composed invocation applies that value
// under its own declaration, so two declarations agree when they parse the
// token alike: the same type, short alias and choices. A differing Description
// is help text; a differing Default or CIDefault only decides what each command
// does when the token is NOT supplied, and every command keeps its own
// (`putnami test,build --types` runs `test` with types=true by default and
// `build` with types=false by default, and the token sets both to true); a
// differing Required only decides whether leaving the token out is an error,
// which a supplied token has already answered.
//
// Exported for the CLI's parse pass, which asks this question ACROSS the tasks
// of a comma-composed invocation (`putnami build,publish --stable`).
func FlagTokensCompatible(a, b FlagDefinition) bool {
	a.Description, a.Default, a.CIDefault, a.Required = "", nil, nil, false
	b.Description, b.Default, b.CIDefault, b.Required = "", nil, nil, false
	return reflect.DeepEqual(a, b)
}

// CollectCommandFlags returns a deterministic, non-validating union of flags
// declared by job definitions for help and shell completion. Execution keeps
// using MergeCommandFlags so incompatible shared flags still fail before jobs
// run, but discovery surfaces the flag name instead of hiding the whole command
// surface.
func CollectCommandFlags(jobs []*JobDefinition) map[string]FlagDefinition {
	if len(jobs) == 0 {
		return nil
	}

	merged := make(map[string]FlagDefinition)
	for _, job := range sortedJobDefinitions(jobs) {
		flagNames := make([]string, 0, len(job.Flags))
		for name := range job.Flags {
			flagNames = append(flagNames, name)
		}
		sort.Strings(flagNames)

		for _, name := range flagNames {
			if _, exists := merged[name]; exists {
				continue
			}
			merged[name] = job.Flags[name]
		}
	}

	if len(merged) == 0 {
		return nil
	}
	return merged
}

// MergeFlagLayers merges flag layers in increasing order of precedence: a later
// layer overrides an earlier one on a name collision. Returns nil when every
// layer is empty. Resolves a group subcommand's effective flag surface — flat
// command target (base), group shared flags, then the subcommand's own flags.
func MergeFlagLayers(layers ...map[string]FlagDefinition) map[string]FlagDefinition {
	merged := make(map[string]FlagDefinition)
	for _, layer := range layers {
		for name, def := range layer {
			merged[name] = def
		}
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

// ValidateCommandFlags reports whether a command's active contributors can
// share one CLI flag surface.
func ValidateCommandFlags(commandName string, jobs []*JobDefinition) error {
	_, err := MergeCommandFlags(commandName, jobs)
	return err
}

func sortedJobDefinitions(jobs []*JobDefinition) []*JobDefinition {
	sorted := append([]*JobDefinition(nil), jobs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].ExtensionName != sorted[j].ExtensionName {
			return sorted[i].ExtensionName < sorted[j].ExtensionName
		}
		return sorted[i].Name < sorted[j].Name
	})
	return sorted
}
