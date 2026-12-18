package cli

import (
	"maps"
	"os"
	"slices"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/engine"
)

// printJobCommandHelpForWorkspace prints the help of a job command for
// `putnami <command> --help` and returns the exit code: the usage error of a
// run of that command when no loaded extension declares it, and outside a
// workspace the error of such a run.
func printJobCommandHelpForWorkspace(
	command string,
	wsRoot string,
	cfg *wsproto.Config,
	extensions []*extensionmodel.ExtensionDescription,
) int {
	if wsRoot == "" {
		return noWorkspaceFound(os.Stderr)
	}
	scope, discovered := discoverHelpScope(wsRoot, cfg)
	if extensions == nil {
		extensions = discovered
	}
	if err := printDeclaredJobCommandHelp(command, cfg, extensions, scope); err != nil {
		printCommandError(os.Stderr, err)
		return exitCodeForError(err)
	}
	return ExitSuccess
}

// printDeclaredJobCommandHelp prints the help of a job command a loaded
// extension of scope declares, with the flags extensions give it: those of a
// verb a supervisor runs are the flags its invocation reads, the supervisor's
// winning a shared name, so `putnami serve --help` describes --port as the
// supervisor reads it rather than as a member's serve job does. A command
// that none declares, an alias expansion of several commands included, has no
// help: it returns the usage error a run of it ends with
// (engine.UndeclaredCommandsError).
func printDeclaredJobCommandHelp(command string, cfg *wsproto.Config, extensions []*extensionmodel.ExtensionDescription, scope *helpScope) error {
	requested := strings.Split(command, ",")
	var undeclared []string
	for _, name := range requested {
		if !scope.declares(name) {
			undeclared = append(undeclared, name)
		}
	}
	if len(undeclared) > 0 {
		return engine.UndeclaredCommandsError(requested, undeclared, slices.Sorted(maps.Keys(extensionmodel.BuildJobMap(extensions))))
	}
	flags := jobCommandFlags(command, extensions)
	if supervisor := supervisorOf(&ParsedArgs{Commands: []string{command}}, cfg, extensions); supervisor != nil {
		if flags == nil {
			flags = map[string]extensionmodel.FlagDefinition{}
		}
		maps.Copy(flags, supervisor.job.Flags)
	}
	printCommandHelp(command, flags, scope)
	return nil
}

// jobCommandFlags is the flag surface of command across the extensions that
// declare it. When several extensions declare the command, the help says
// which of them reads each flag: a flag not all of them declare names the ones
// that do, and a flag they describe differently gives one line per extension,
// so no description is shown as true for an extension it does not hold for.
func jobCommandFlags(command string, extensions []*extensionmodel.ExtensionDescription) map[string]extensionmodel.FlagDefinition {
	if extensions == nil {
		return nil
	}
	jobs := extensionmodel.BuildJobMap(extensions)[command]
	merged := extensionmodel.CollectCommandFlags(jobs)
	// declarers lists, by flag, each extension that declares it with its
	// description, in extension order.
	declarers := map[string][]flagDeclarer{}
	contributors := map[string]bool{}
	for _, job := range jobs {
		contributors[job.ExtensionName] = true
		for name, flag := range job.Flags {
			if !slices.ContainsFunc(declarers[name], func(d flagDeclarer) bool { return d.extension == job.ExtensionName }) {
				declarers[name] = append(declarers[name], flagDeclarer{job.ExtensionName, flag.Description})
			}
		}
	}
	if len(contributors) < 2 {
		return merged
	}
	for name, flag := range merged {
		flag.Description = attributedFlagDescription(name, declarers[name], len(contributors))
		merged[name] = flag
	}
	return merged
}

// flagDeclarer is one extension that declares a flag of a command, with the
// description it gives the flag.
type flagDeclarer struct {
	extension   string
	description string
}

// attributedFlagDescription is the help description of the flag name that
// declarers declare, out of contributors extensions that declare its command.
// A description that holds for every declarer reads as written, prefixed with
// the declarers' names when not every contributor declares the flag; other
// descriptions give one "extension: description" line each.
func attributedFlagDescription(name string, declarers []flagDeclarer, contributors int) string {
	slices.SortFunc(declarers, func(a, b flagDeclarer) int { return strings.Compare(a.extension, b.extension) })
	describe := func(d flagDeclarer) string {
		if d.description == "" {
			return name
		}
		return d.description
	}
	same := !slices.ContainsFunc(declarers, func(d flagDeclarer) bool { return describe(d) != describe(declarers[0]) })
	if !same {
		lines := make([]string, len(declarers))
		for i, d := range declarers {
			lines[i] = d.extension + ": " + describe(d)
		}
		return strings.Join(lines, "\n")
	}
	if len(declarers) == contributors {
		return describe(declarers[0])
	}
	names := make([]string, len(declarers))
	for i, d := range declarers {
		names[i] = d.extension
	}
	return strings.Join(names, ", ") + ": " + describe(declarers[0])
}
