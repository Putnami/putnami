package cli

import (
	"io"
	"slices"
	"sort"
	"strings"
	"unicode"

	"go.putnami.dev/cli/model/extension"
	"go.putnami.dev/tooling/cli/internal/commandmeta"
	"go.putnami.dev/tooling/cli/internal/iox"
)

// The shared pieces of the one parse-and-validate pass.
//
// Phase 1 (syntax only) is splitInlineValues + the token predicates below: they
// answer "what SHAPE is this token" without knowing any command.
// takesNextAsValue is the one rule for which token a job flag takes as its
// value: buildCommandParams binds by it, and jobFlagTokens, the walk both
// job-arg validation passes share, skips by it, so a bound value is never
// judged as a flag.
// Phase 2 (catalog resolution) is commandmeta.CanonicalPath/ResolveFlags plus
// the extension manifest lookups the callers supply.
// Phase 3 (semantics) is parseGlobalFlags' binding pass in flags.go and the
// validation in this file.
//
// The strictness policy:
//
//   - A BUILT-IN structured command whose exact path the catalog knows is
//     authoritative about its own flags, so an undeclared flag is a hard usage
//     error. Nothing else can own that flag.
//   - A JOB command or an EXTENSION command group is authoritative through the
//     manifests that serve it: a flag that neither the CLI globals, the core
//     job flags nor a selected manifest declares is a hard usage error too,
//     reported before any task or extension process starts.
//   - Everything after a bare "--" is passthrough and is never validated on any
//     surface. No built-in structured command reads a passthrough, so a
//     built-in rejects the "--".
//
// What this file must never do is CHANGE which tokens survive into
// ParsedArgs.RawJobArgs for an invocation that still succeeds: that slice is
// what buildCommandParams hashes into every job cache key and every run marker
// (parse_key_stability_test.go pins it). Validation reads the tokens; it does
// not rewrite them.

// isFlagToken reports whether a raw argument is a flag rather than a positional.
// A bare "--", a lone "-", and a negative number ("-5", a legitimate positional
// value) are not flags.
func isFlagToken(arg string) bool {
	trimmed := strings.TrimLeft(arg, "-")
	if trimmed == "" || trimmed == arg {
		return false
	}
	first := rune(trimmed[0])
	return first == '_' || unicode.IsLetter(first)
}

// flagSpelling returns a flag token's canonical spelling, dropping any inline
// value ("--target=wasm" → "--target").
func flagSpelling(arg string) string {
	spelling, _, _ := strings.Cut(arg, "=")
	return spelling
}

// flagBaseName returns the declaration name a flag token refers to: leading
// dashes and any inline value removed, and the "no-" negation prefix stripped
// because buildCommandParams maps "--no-minify" onto the declared "minify" flag.
func flagBaseName(arg string) string {
	name := strings.TrimLeft(flagSpelling(arg), "-")
	return strings.TrimPrefix(name, "no-")
}

// passthroughCut returns the number of leading arguments that precede a bare
// "--" separator, or len(args) when there is none. Tokens at or after the cut
// are the user's passthrough payload and are never validated.
func passthroughCut(args []string) int {
	for i, arg := range args {
		if arg == "--" {
			return i
		}
	}
	return len(args)
}

// isFlagValue reports whether next, the token after a flag, is that flag's
// value rather than a flag of its own: it does not begin with a hyphen, or it
// contains whitespace. No flag spelling contains whitespace, so a multi-word
// token such as "--check --dry-run" is a value. A single word that begins with a
// hyphen is a flag.
func isFlagValue(next string) bool {
	return !strings.HasPrefix(next, "-") || strings.ContainsFunc(next, unicode.IsSpace)
}

// takesNextAsValue reports whether buildCommandParams binds args[i+1] as the
// value of args[i]: args[i] is a flag with neither an inline value nor the "no-"
// negation prefix, and args[i+1] is a value (isFlagValue). A flag directly
// before "--", or last, takes no value: "--" is not a value.
func takesNextAsValue(args []string, i int) bool {
	if i+1 >= len(args) || !strings.HasPrefix(args[i], "-") {
		return false
	}
	name := strings.TrimLeft(args[i], "-")
	return !strings.Contains(name, "=") && !strings.HasPrefix(name, "no-") && isFlagValue(args[i+1])
}

// promoteProjectSelector is the ONE positional-promotion implementation, shared
// by the job-command path (parseArgs) and the extension-alias path
// (runPlannedExtensionAlias). It moves a leading positional argument into the
// project selector and returns the remaining arguments.
//
// An explicit selector wins: --projects, --all, and --impacted all populate
// g.Projects before this runs, and a stray positional must not silently replace
// what the user asked for. Before A1c the job path overwrote it and the alias
// path did not; unifying on "explicit wins" cannot move a cache key, because
// only args[0] is ever promoted and buildCommandParams never turns a LEADING
// positional into a param either way.
func promoteProjectSelector(g *GlobalFlags, rawArgs []string) []string {
	if g.Projects != "" || len(rawArgs) == 0 {
		return rawArgs
	}
	first := rawArgs[0]
	if strings.HasPrefix(first, "-") || strings.Contains(first, "=") {
		return rawArgs
	}
	g.Projects = first
	return rawArgs[1:]
}

// commandFlagValues is one built-in command's parsed flag surface: which
// boolean flags were present, the value each FlagValue flag carried, and the
// positional arguments in order. The fields are deliberately typed rather than
// one untyped payload map: the catalog states each flag's shape, so nothing here
// has to be inferred from the token.
type commandFlagValues struct {
	present     map[string]bool
	values      map[string]string
	positionals []string
}

// has reports whether a boolean flag (or any spelling of it) was supplied.
func (v commandFlagValues) has(spellings ...string) bool {
	for _, spelling := range spellings {
		if v.present[spelling] {
			return true
		}
	}
	return false
}

// value returns the value supplied for a FlagValue flag, or "".
func (v commandFlagValues) value(long string) string { return v.values[long] }

// parseCatalogCommandFlags parses a built-in command's arguments against the
// flag surface the catalog declares for path. It replaces the per-command
// hand-rolled parsers (the upgrade one knew its own value-taking flags in a
// second table, `flagTakesValue`) with one pass driven by Flag.Type,
// Flag.Short, and Flag.Values.
//
// Errors: an unknown flag, a value flag with no value, and a value outside a
// closed Flag.Values enum. Everything at or after a bare "--" is returned in
// positionals untouched, never validated.
func parseCatalogCommandFlags(path string, args []string) (commandFlagValues, error) {
	parsed := commandFlagValues{present: map[string]bool{}, values: map[string]string{}}
	declared, known := commandmeta.ResolveFlags(path)
	if !known {
		return parsed, usageErrorf("no command catalog entry for %q", path)
	}

	bySpelling := make(map[string]commandmeta.Flag, 2*len(declared))
	for _, flag := range declared {
		bySpelling[flag.Long] = flag
		if flag.Short != "" {
			bySpelling[flag.Short] = flag
		}
	}

	cut := passthroughCut(args)
	for i := 0; i < cut; i++ {
		arg := args[i]
		if !isFlagToken(arg) {
			parsed.positionals = append(parsed.positionals, arg)
			continue
		}

		spelling, inline, hasInline := strings.Cut(arg, "=")
		flag, ok := bySpelling[spelling]
		if !ok {
			if isGlobalFlag(spelling) {
				continue
			}
			return parsed, usageErrorf("unknown flag %s for `putnami %s`%s\n  Run `putnami help %s` for the accepted flags.",
				spelling, path, acceptedFlagHint(declared), path)
		}
		parsed.present[spelling] = true
		if flag.Type != commandmeta.FlagValue {
			continue
		}

		value := inline
		if !hasInline {
			if i+1 >= cut {
				return parsed, usageErrorf("flag %s requires a value: %s %s", spelling, flag.Long, flag.ValueName)
			}
			i++
			value = args[i]
		}
		if err := checkFlagEnum(flag, value); err != nil {
			return parsed, err
		}
		parsed.values[flag.Long] = value
	}
	parsed.positionals = append(parsed.positionals, args[cut:]...)
	return parsed, nil
}

// checkFlagEnum rejects a value outside a flag's closed value set. A flag with
// no declared Values accepts anything.
func checkFlagEnum(flag commandmeta.Flag, value string) error {
	if len(flag.Values) == 0 {
		return nil
	}
	for _, accepted := range flag.Values {
		if value == accepted {
			return nil
		}
	}
	return usageErrorf("invalid %s value %q: expected one of %s", flag.Long, value, strings.Join(flag.Values, ", "))
}

// suppliedFlag reports whether any of the given spellings appears before the
// passthrough separator. It is the one membership test the built-in handlers
// share (`--global`/`-g`), replacing the per-file containsFlag copies.
func suppliedFlag(args []string, spellings ...string) bool {
	for _, arg := range args[:passthroughCut(args)] {
		for _, spelling := range spellings {
			if arg == spelling {
				return true
			}
		}
	}
	return false
}

// withoutFlag returns args without each occurrence of the boolean flag
// spelling before the passthrough separator, and whether it held one.
func withoutFlag(args []string, spelling string) ([]string, bool) {
	cut := passthroughCut(args)
	rest := make([]string, 0, len(args))
	found := false
	for i, arg := range args {
		if i < cut && arg == spelling {
			found = true
			continue
		}
		rest = append(rest, arg)
	}
	return rest, found
}

// firstPositionalArg returns the first non-flag argument, or "" if there is
// none (e.g. the <name> in `cli use <name>`).
func firstPositionalArg(args []string) string {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			return arg
		}
	}
	return ""
}

// validateStructuredFlags is the hard-rejection half of the strictness policy:
// a built-in structured command whose exact catalog path is known accepts only
// its declared flags plus the CLI-wide globals, and refuses a global that
// requires a declaration (commandmeta.GlobalFlag.RequiresDeclaration) when its
// own entry does not declare it: accepting it would do nothing. supplied holds the long
// spelling of each global flag the global pass bound, which rawArgs no longer
// carries. An unknown path stays lenient — see commandmeta.ResolveFlags for
// why. Any built-in path, known or not, rejects a bare "--": a payload it does
// not read must not reach a handler that would take a token for its own flag.
func validateStructuredFlags(root, sub string, rawArgs, supplied []string) error {
	path := commandmeta.CanonicalPath(root, sub)
	if passthroughCut(rawArgs) < len(rawArgs) {
		return usageErrorf("`putnami %s` takes no arguments after --", strings.TrimSpace(root+" "+sub))
	}
	declared, known := commandmeta.ResolveFlags(path)
	if !known {
		return nil
	}

	accepted := make(map[string]bool, 2*len(declared))
	for _, flag := range declared {
		accepted[flag.Long] = true
		if flag.Short != "" {
			accepted[flag.Short] = true
		}
	}

	for _, arg := range rawArgs {
		if !isFlagToken(arg) {
			continue
		}
		spelling := flagSpelling(arg)
		if accepted[spelling] || isGlobalFlag(spelling) {
			continue
		}
		return usageErrorf("unknown flag %s for `putnami %s`%s\n  Run `putnami help %s` for the accepted flags.",
			spelling, path, acceptedFlagHint(declared), path)
	}

	// A bare root with no default subcommand runs nothing: its handler fails
	// with the subcommand list, which answers `putnami cache --all` better than
	// refusing a selection flag one of those subcommands takes. A job-only
	// flag, which no core command reads, is refused there too.
	bareRoot := sub == "" && path == root && len(commandmeta.Subcommands(root)) > 0
	for _, long := range supplied {
		if !commandmeta.RefusesGlobalFlag(path, long) {
			continue
		}
		if bareRoot && !commandmeta.IsJobOnlyFlag(long) {
			continue
		}
		return usageErrorf("`putnami %s` does not take %s: job commands, and the core commands whose help lists it, read it%s\n  Run `putnami help %s` for the accepted flags.",
			path, long, acceptedFlagHint(declared), path)
	}
	return nil
}

// refuseSwitchValues refuses a value written inline on a switch a built-in
// structured command declares, such as `deps add --dev=true`: the switch
// takes no value, and the split of rawArgs, which are the arguments before
// splitInlineValues, would hand the value to the command as a positional.
func refuseSwitchValues(root, sub string, rawArgs []string) error {
	path := commandmeta.CanonicalPath(root, sub)
	declared, known := commandmeta.ResolveFlags(path)
	if !known {
		return nil
	}
	for _, arg := range rawArgs[:passthroughCut(rawArgs)] {
		spelling, _, inline := strings.Cut(arg, "=")
		if !inline || !isFlagToken(spelling) || isGlobalFlag(spelling) {
			continue
		}
		for _, flag := range declared {
			if flag.Type == commandmeta.FlagBool && (flag.Long == spelling || flag.Short == spelling) {
				return usageErrorf("%s takes no value: write %s alone, not %s", spelling, spelling, arg)
			}
		}
	}
	return nil
}

// acceptedFlagHint renders a command's declared flags for an error message, or
// "" when it declares none (in which case only globals are accepted and the
// message stays short).
func acceptedFlagHint(declared []commandmeta.Flag) string {
	if len(declared) == 0 {
		return ""
	}
	names := make([]string, 0, len(declared))
	for _, flag := range declared {
		names = append(names, flag.Long)
	}
	return "\n  Accepted: " + strings.Join(names, ", ")
}

// coreJobFlags are the flags the CORE reads from a job-running command rather
// than an extension manifest: the release-set channels, the channel a first
// publish measures against without advancing it, the channel a stacked
// publication inherits from without advancing it, the channel whose published
// members a publication may release instead of building them and the commit
// whose records alone it may release from that channel, the visibility a
// publication confers, the version line a tagged publish releases, and the
// releaseSetFlags. They are not global flags — they mean nothing outside a
// publication or a release-set consumer — and the core reads them without a
// manifest declaring them, because the coordinator that reads them is the CLI
// itself. Without this exemption every release-set publish would be refused
// for the exact flag it requires.
//
// `baseline-channel` is deliberately its own name: the global `--baseline` is
// the git ref `--impacted` resolves against, and a release-set publish never
// measures against git (D16), so the two could not share a spelling.
var coreJobFlags = map[string]bool{
	"channel": true, "baseline-channel": true, "inherit-channel": true, "reuse-channel": true, "reuse-source-revision": true,
	"visibility": true, "scope": true, "release": true, "env": true,
}

// releaseSetFlags are the core job flags only a command whose traits declare
// consumesReleaseSet reads: the environment it synchronizes and the immutable
// release it names. A run of no such command refuses them as undeclared, as it
// refuses any flag nothing reads, unless one of its tasks declares the flag.
var releaseSetFlags = map[string]bool{"env": true, "release": true}

// undeclaredFlags returns the supplied flags that neither the CLI globals, the
// core job flags nor the manifest-declared surface knows, once each and in the
// order they first appear. consumesReleaseSet reports a run of a command whose
// traits declare consumesReleaseSet, the only one that reads the
// releaseSetFlags.
func undeclaredFlags(rawArgs []string, declared map[string]extension.FlagDefinition, consumesReleaseSet bool) []string {
	var (
		seen     = map[string]bool{}
		reported []string
	)
	for _, arg := range jobFlagTokens(rawArgs) {
		spelling, base := flagSpelling(arg), flagBaseName(arg)
		coreFlag := coreJobFlags[base] && (consumesReleaseSet || !releaseSetFlags[base])
		if isGlobalFlag(spelling) || coreFlag || seen[spelling] {
			continue
		}
		if isDeclaredExtensionFlag(arg, declared) {
			continue
		}
		seen[spelling] = true
		reported = append(reported, spelling)
	}
	return reported
}

// rejectUndeclaredFlags returns the usage error for the first supplied flag
// undeclaredFlags reports, naming the command (scope, such as "build" or
// "cloud deploy") and the flags it declares, or nil when every flag is known.
func rejectUndeclaredFlags(scope string, rawArgs []string, declared map[string]extension.FlagDefinition, consumesReleaseSet bool) error {
	unknown := undeclaredFlags(rawArgs, declared, consumesReleaseSet)
	if len(unknown) == 0 {
		return nil
	}
	return usageErrorf("flag %s is not declared by `%s`%s", unknown[0], scope, acceptedExtensionFlagHint(declared))
}

// acceptedExtensionFlagHint renders the manifest-declared flags for an error
// message, sorted, or "" when none is declared.
func acceptedExtensionFlagHint(declared map[string]extension.FlagDefinition) string {
	if len(declared) == 0 {
		return ""
	}
	names := make([]string, 0, len(declared))
	for name := range declared {
		names = append(names, "--"+name)
	}
	sort.Strings(names)
	return "\n  Accepted: " + strings.Join(names, ", ")
}

// isDeclaredExtensionFlag reports whether arg names a manifest-declared flag.
// Flag maps are keyed by the long name, while manifests may spell their short
// alias with or without its leading dash.
func isDeclaredExtensionFlag(arg string, declared map[string]extension.FlagDefinition) bool {
	if _, ok := declared[flagBaseName(arg)]; ok {
		return true
	}
	spelling := flagSpelling(arg)
	for _, def := range declared {
		short := def.Short
		if short == "" {
			continue
		}
		if !strings.HasPrefix(short, "-") {
			short = "-" + short
		}
		if spelling == short {
			return true
		}
	}
	return false
}

// declaredTaskFlags returns the union of the flags the selected tasks declare,
// which is the surface an invocation of those tasks may legitimately carry.
func declaredTaskFlags(commands []string, jobMap map[string][]*extension.JobDefinition) map[string]extension.FlagDefinition {
	declared := make(map[string]extension.FlagDefinition)
	for _, command := range commands {
		for name, def := range extension.CollectCommandFlags(jobMap[command]) {
			if _, seen := declared[name]; !seen {
				declared[name] = def
			}
		}
	}
	return declared
}

// jobFlagTokens returns, in order, the flag tokens before the passthrough
// separator, leaving out each token buildCommandParams binds as a flag's value
// (takesNextAsValue). It is the one walk undeclaredFlags, shortAliasRenames and
// conflictingTaskFlags share.
func jobFlagTokens(rawArgs []string) []string {
	args := rawArgs[:passthroughCut(rawArgs)]
	var flags []string
	for i := 0; i < len(args); i++ {
		if isFlagToken(args[i]) {
			flags = append(flags, args[i])
		}
		if takesNextAsValue(args, i) {
			i++
		}
	}
	return flags
}

// conflictingTaskFlags rejects a comma-composed invocation in which two of the
// selected tasks declare the SAME supplied flag with different behavior, naming
// the conflicting tasks and the commands to run apart. One token cannot carry
// two meanings, and extension.MergeCommandFlags only compares declarations
// within a single command. The token carries one value and each task applies it
// under its own declaration, so declarations that differ only by default (or
// description or requirement) do not conflict (extension.FlagTokensCompatible): an unsupplied
// flag keeps each task's own default, as MergeParamLayers layers it per job.
func conflictingTaskFlags(commands []string, jobMap map[string][]*extension.JobDefinition, rawArgs []string) error {
	if len(commands) < 2 {
		return nil
	}
	declaredBy := make(map[string][]string)
	definitions := make(map[string]extension.FlagDefinition)

	for _, command := range commands {
		for name, def := range extension.CollectCommandFlags(jobMap[command]) {
			if previous, seen := definitions[name]; seen {
				if !extension.FlagTokensCompatible(previous, def) {
					declaredBy[name] = append(declaredBy[name], command)
				}
				continue
			}
			definitions[name] = def
			declaredBy[name] = []string{command}
		}
	}

	for _, arg := range jobFlagTokens(rawArgs) {
		tasks := declaredBy[flagBaseName(arg)]
		if len(tasks) < 2 {
			continue
		}
		// tasks holds the first declarer, then the commands whose declaration
		// differs from it, in the order typed. The first run keeps every other
		// command of the list; each differing command runs on its own.
		runs := []string{"`putnami " + strings.Join(slices.DeleteFunc(slices.Clone(commands), func(command string) bool {
			return slices.Contains(tasks[1:], command)
		}), ",") + " <args>`"}
		for _, task := range tasks[1:] {
			runs = append(runs, "`putnami "+task+" <args>`")
		}
		return usageErrorf("flag %s means different things to `%s`\n  Run them separately: %s, or drop the flag.",
			flagSpelling(arg), strings.Join(tasks, "` and `"), strings.Join(runs, " then "))
	}
	return nil
}

// printParseWarnings writes the parse pass's advisory notices to stderr, so
// a structured stdout stream stays machine-clean. Quiet suppresses them like
// every other advisory line.
func printParseWarnings(w io.Writer, g GlobalFlags, warnings []string) {
	if g.Quiet {
		return
	}
	for _, warning := range warnings {
		iox.Fprintf(w, "putnami: %s\n", warning)
	}
}
