package commandmeta

import (
	"slices"
	"sort"
	"strings"
)

// The command catalog is the single command vocabulary of the CLI.
// It owns paths and subcommands, categories and summaries, usage
// prose, typed flags, positionals, examples, related commands, structured-output
// capability, and workspace requirements — as data. Every command surface is
// derived from it: the categorized text help, the "Related Commands" block, the
// per-command structured help, and the man/Markdown references.
//
// A second hand-maintained table describing commands is a defect, not an
// addition: internal/cli/structural_baseline_test.go fails when one appears.
//
// What the catalog drives:
//
//   - Shell completion (Command.Path/Summary and the global-flag table), the
//     structured-output capability check (Command.StructuredOutput) and the
//     bare-root default subcommand (Command.DefaultSub).
//   - The argument parser. Flag.Type/Short drive arity and alias resolution,
//     Flag.Values is an ENFORCED enum (see Flag.Values), and ResolveFlags is the
//     lookup the parser uses to decide whether it may reject a flag at all.
//     Command.Positionals is display-only: the catalog spells the usage line,
//     the handlers consume their own positionals.
//   - The VOCABULARY. IsStructuredRoot answers "does this word take a
//     subcommand", and internal/cli.registerCommand panics on a name this
//     catalog does not declare, so the handler map cannot describe a command the
//     catalog has never heard of.
//
// The dispatcher does not consume Command.Workspace. The handlers call
// env.requireWorkspace() themselves, and
// internal/cli.TestCatalog_WorkspaceRequirementMatchesHandlers proves the
// catalog's declaration matches what they do.

// Kind classifies a catalog command. The catalog declares only structured
// commands: a job command, such as build, exists only where a loaded extension
// declares it, so no catalog entry names one.
type Kind int

const (
	// KindStructured is a built-in structured command ("projects list") with a
	// registered handler. The zero Kind is no kind, so an entry that omits it
	// fails the catalog checks.
	KindStructured Kind = iota + 1
)

// flagShape is the argument shape of a command flag.
type flagShape int

const (
	// FlagBool is a flag that takes no value ("--dry-run").
	FlagBool flagShape = iota
	// FlagValue is a flag that takes a value ("--project <selector>").
	FlagValue
)

// Flag is one command-specific flag.
type Flag struct {
	// Long is the "--name" spelling; every catalog flag has one.
	Long string
	// Short is the single-dash alias ("-g"), or "" when the flag has none.
	Short string
	// Type is the argument shape. FlagValue flags carry a ValueName.
	Type flagShape
	// ValueName is the metavariable shown in help ("<selector>"); empty for
	// FlagBool.
	ValueName string
	// Description is the one-line help text.
	Description string
	// Default is the value used when the flag is absent, or nil when the flag
	// has no documented default. No catalog flag documents one today; A1c
	// populates this from the parser.
	Default any
	// Values enumerates the accepted values of a FlagValue flag, or nil when the
	// value is unbounded (a path, a version, a project selector). A non-nil list
	// is ENFORCED by the parser (slice A1c), not merely offered as a hint, so an
	// incomplete list rejects a legitimate value — leave it nil unless the set is
	// genuinely closed. Mirrors GlobalFlag.Values.
	Values []string
}

// GlobalFlag is one CLI-wide flag, accepted alongside any command rather than
// declared by one. It is catalog data for the same reason command flags are:
// before A1b the same list was retyped in the parser, in help, and once more in
// each of the three completion generators, with a different wording every time.
//
// The parser (internal/cli/flags.go) stays the behavioral source of truth until
// slice A1c binds it to this table; this table is what every DISPLAY surface
// reads.
type GlobalFlag struct {
	// Long is the "--name" spelling; every global flag has one.
	Long string
	// Short is the single-dash alias ("-v"), or "" when there is none.
	Short string
	// Type is the argument shape. FlagValue flags carry a ValueName.
	Type flagShape
	// ValueName is the metavariable shown in help ("<format>"); empty for
	// FlagBool.
	ValueName string
	// Description is the one-line help text. It is the only wording: help
	// renders it, and so does every shell's completion menu.
	Description string
	// Category groups the flag in help's categorized flag listing. "" means the
	// flag is accepted and completed but deliberately not listed — today only
	// --version, which the version path prints rather than the flag catalog
	// (pinned by internal/cli's TestHelpCatalogCoversReservedGlobals).
	Category string
	// Values are the candidate values shell completion offers for a FlagValue
	// flag, or nil when the value is unbounded (a path, a project selector).
	Values []string
	// Providers are the reserved commands an extension declares to serve the
	// capability that gives the flag meaning. Help inside a workspace lists the
	// flag only when a loaded extension declares one of them; the parser,
	// completion and the command surface keep it. Empty means the core gives
	// the flag its meaning.
	Providers []string
	// JobOnly marks a flag that only extension commands read, the job commands
	// and the subcommands of command groups: no core command gives it an
	// effect. Help and shell completion list it only where a loaded extension
	// declares a job command or a command group, so a workspace with none, and
	// the space outside a workspace, show no such flag. A core command with a
	// known catalog path refuses it as a usage error unless the command's own
	// entry declares the flag in Flags; an uncataloged path and the commands of
	// extensions accept it. The full Markdown reference lists it always.
	// False means a core command reads the flag, or help must always list it.
	JobOnly bool
	// CoreDeclared marks a flag the job commands read and only some core
	// commands do, such as a project selection: a core command with a known
	// catalog path refuses it as a usage error unless its own entry declares
	// the flag in Flags, as it refuses a JobOnly flag. Unlike a JobOnly flag,
	// help and shell completion list it outside job commands too, because the
	// core commands that declare it read it.
	CoreDeclared bool
	// Delivery states which extension commands that declare a flag of the same
	// name receive the global flag from the core. The zero value, Undelivered,
	// means the parser takes the flag and no extension command receives it,
	// so `putnami extensions validate` refuses a manifest flag of its name.
	Delivery Delivery
}

// Delivery is the set of extension commands that receive a global flag they
// declare under its name (GlobalFlag.Delivery).
type Delivery int

const (
	// Undelivered: no extension command receives the flag.
	Undelivered Delivery = iota
	// DeliveredToEvery: every command receives it (internal/cli's
	// runExtensionStructuredCommand, engine.execute's overlay).
	DeliveredToEvery
	// DeliveredToResolvedFlags: a command receives it when the flags the CLI
	// resolves for it declare it, those of the command, its group and its
	// top-level subcommand; the core previews the plan of a planned command it
	// cannot hand the flag to and runs nothing (internal/cli's
	// buildExtensionCommandParams and applyPublishDryRun). A flag declared
	// only on a nested subcommand is not resolved.
	DeliveredToResolvedFlags
	// DeliveredToServeWorkload: a serve workload, which the core watches when
	// planned and whose `watch` flag reads --no-watch (internal/cli's
	// ownsWatchFlag, engine's forcesServeWatch). An interactive launch never
	// watches, so its `watch` flag must default to true for --watch to change
	// nothing.
	DeliveredToServeWorkload
	// DeliveredToInteractive: an interactive subcommand of a command group,
	// whose launch hands it the flags its resolved selection cannot carry
	// (internal/cli's runExtensionStructuredCommand).
	DeliveredToInteractive
)

// ExtensionInvocation is one way an extension command runs, as far as one
// manifest states it.
type ExtensionInvocation struct {
	// Interactive reports a command group's interactive subcommand.
	Interactive bool
	// Nested reports a flag declared on a nested subcommand, outside the
	// flags the CLI resolves for the invocation.
	Nested bool
	// Workload is the workload the command's own traits declare, or "" when
	// they declare none and the verb vocabulary may supply one.
	Workload string
}

// ExtensionFlag is the shape of an extension command's flag that decides
// whether a global flag of its name, or of its negation, reaches it.
type ExtensionFlag struct {
	// Boolean reports a boolean flag, which reads --no-<name>.
	Boolean bool
	// DefaultOn reports a boolean flag whose default is true.
	DefaultOn bool
}

// receives reports whether invocation receives a global of this delivery
// through flag. A planned command that declares no workload may take serve
// from its verb, so it receives a serve workload's flag.
func (d Delivery) receives(invocation ExtensionInvocation, flag ExtensionFlag) bool {
	switch d {
	case DeliveredToEvery:
		return true
	case DeliveredToResolvedFlags:
		return !invocation.Nested
	case DeliveredToServeWorkload:
		serve := invocation.Workload == "" || invocation.Workload == "serve"
		return serve && (!invocation.Interactive || flag.DefaultOn)
	case DeliveredToInteractive:
		return invocation.Interactive
	default:
		return false
	}
}

// ExtensionFlagShadow returns the global flag the parser takes in place of an
// extension command's flag called name in invocation, so that the command
// never receives it, and `putnami extensions validate` refuses the
// declaration. It checks the long name against the global and help render
// flags, a one-letter name against the global short aliases, and, for a
// boolean flag, its --no-<name> negation against a value-taking global.
func ExtensionFlagShadow(name string, flag ExtensionFlag, invocation ExtensionInvocation) (GlobalFlag, bool) {
	for _, global := range append(GlobalFlags(), HelpRenderFlags()...) {
		switch {
		case global.Long == "--"+name && !global.Delivery.receives(invocation, flag),
			len(name) == 1 && global.Short == "-"+name,
			flag.Boolean && global.Long == "--no-"+name && global.Type == FlagValue:
			return global, true
		}
	}
	return GlobalFlag{}, false
}

// ExtensionShortShadow returns the global flag the parser takes in place of
// the short alias, written with or without its dash, of an extension command's
// flag called name: a global flag with that alias and another long name.
func ExtensionShortShadow(name, short string) (GlobalFlag, bool) {
	if short == "" {
		return GlobalFlag{}, false
	}
	if !strings.HasPrefix(short, "-") {
		short = "-" + short
	}
	for _, flag := range GlobalFlags() {
		if flag.Short == short && flag.Long != "--"+name {
			return flag, true
		}
	}
	return GlobalFlag{}, false
}

// GlobalFlagCategory is one group of help's categorized global-flag listing.
type GlobalFlagCategory struct {
	Name  string
	Flags []GlobalFlag
}

// Positional is one positional argument of a command.
type Positional struct {
	// Name is the metavariable as spelled in Usage, without brackets
	// ("name", "bash|zsh|fish").
	Name string
	// Required reports whether Usage spells it <name> rather than [name].
	Required bool
	// Description is optional prose; the text surfaces render Usage instead.
	Description string
}

// WorkspaceNeed states whether a command needs a workspace root, and under which
// flags today's handler skips the check.
//
// This codifies the CLI's current, deliberately non-uniform behavior rather than
// normalizing it: `cache clean --all` and `cache gc` act on the machine-global
// store, `cli list|use --global` and `upgrade --global` manage the installed
// CLI binaries in ~/.putnami/bin, and `init`/`migrate` exist to bootstrap a
// workspace that does not exist yet.
type WorkspaceNeed struct {
	// Required reports whether the command needs a workspace by default.
	Required bool
	// ExemptFlags drop the requirement when any one of them is present.
	ExemptFlags []string
	// OverrideFlags reinstate the requirement even when an ExemptFlag is
	// present ("upgrade --from-source --global" still needs the source tree).
	OverrideFlags []string
	// Note records why a command is not unconditionally required. Every entry
	// whose requirement is anything other than a plain Required must carry one
	// (asserted by catalog_test.go).
	Note string
}

// RequiresWorkspace reports whether an invocation carrying args needs a
// workspace root. OverrideFlags win over ExemptFlags.
func (n WorkspaceNeed) RequiresWorkspace(args []string) bool {
	if !n.Required {
		return false
	}
	for _, flag := range n.OverrideFlags {
		if containsArg(args, flag) {
			return true
		}
	}
	for _, flag := range n.ExemptFlags {
		if containsArg(args, flag) {
			return false
		}
	}
	return true
}

// Conditional reports whether the requirement depends on the invocation's flags.
func (n WorkspaceNeed) Conditional() bool {
	return n.Required && len(n.ExemptFlags) > 0
}

func containsArg(args []string, flag string) bool {
	for _, arg := range args {
		if arg == flag {
			return true
		}
	}
	return false
}

// Command is one entry in the catalog, keyed by its invocation path.
type Command struct {
	// Path is the space-separated invocation path ("projects list", "doctor").
	// It is the key every derived table uses, so it must be what the dispatcher
	// resolves — not a display spelling.
	Path string
	// Kind is KindStructured for every entry.
	Kind Kind
	// Category names the group this command heads in the categorized help
	// listing, or "" when the command is reachable but not its own listing row
	// (a bare group root, or a subcommand collapsed into a sibling's row).
	Category string
	// Label overrides Path in the categorized listing, for rows that collapse
	// several paths ("cli list|use") or name an argument
	// ("completion <shell>"). Display only.
	Label string
	// Summary is the one-line listing description. It is deliberately shorter
	// than Description: the listing renders it in a 28-column table, while
	// Description is the full prose `putnami help <command>` prints.
	Summary string
	// Description is the full prose for per-command help. Empty means the
	// command has no help entry of its own (see DetailFrom).
	Description string
	// Usage is the single usage line.
	Usage string
	// Flags are the command-specific flags, in display order.
	Flags []Flag
	// Positionals are the positional arguments, in order.
	Positionals []Positional
	// Examples are runnable invocations, each starting with "putnami ".
	Examples []string
	// Related are invocation paths suggested under "Related Commands:".
	Related []string
	// DefaultSub names the subcommand a bare `putnami <root>` runs, for the
	// roots whose handler treats an empty subcommand as an alias for one of its
	// subcommands (the `case "list", "":` arms in registry_commands.go). Every
	// surface that keys a path must expand a bare root through it, or the bare
	// spelling silently loses the metadata its expansion carries — which is
	// exactly how `putnami scopes --json` came to exit 2 while
	// `putnami scopes list --json` worked.
	//
	// Empty means the bare root is NOT an alias: it either has behavior of its
	// own or is a usage error (`putnami contracts`). internal/cli's TestCatalog_DefaultSubMatchesHandlers
	// reads registry_commands.go and fails when this field and the handlers
	// disagree in either direction.
	DefaultSub string
	// DetailFrom names another catalog path whose Description, Usage, Flags,
	// Positionals, and Examples this path reuses verbatim, because the two are
	// the same command under two spellings ("scopes" ≡ "scopes list",
	// "init" ≡ "workspace init"). Both spellings get a help entry; the
	// reference documentation renders the canonical one only.
	DetailFrom string
	// StructuredOutput reports whether this exact path emits --output=json|jsonl.
	StructuredOutput bool
	// OwnsPositional marks a root whose first bare argument is its own
	// positional although it emits no structured output: `putnami init webapp`
	// names the project. See PositionalLeaf.
	OwnsPositional bool
	// Workspace states when the command needs a workspace root.
	Workspace WorkspaceNeed
	// Recovery marks a command that must stay reachable when the workspace
	// probe fails.
	//
	// A failed metadata probe leaves core with a half-known project graph, and
	// every command that plans or executes over that graph must fail loudly
	// rather than build the wrong thing. That rule is only safe because a
	// declared minority of commands survives it: the ones that can REPAIR the
	// situation (install the missing extension, re-scan the tree) or that never
	// needed the graph at all (help, version). Without them a broken provider
	// would be an unrecoverable workspace — the user could not even install the
	// fix.
	//
	// It lives on the catalog rather than in a second allowlist table because
	// the catalog is the CLI's single command vocabulary: a
	// separate list would be a second description of the same commands, which
	// internal/cli/structural_baseline_test.go exists to prevent.
	Recovery bool
}

// DisplayName returns the spelling used in the categorized listing.
func (c Command) DisplayName() string {
	if c.Label != "" {
		return c.Label
	}
	return c.Path
}

// Root returns the first segment of Path ("projects" for "projects list").
func (c Command) Root() string {
	root, _, _ := strings.Cut(c.Path, " ")
	return root
}

// Documented reports whether this path has per-command help of its own or
// inherits it from another path.
func (c Command) Documented() bool {
	return c.Description != "" || c.DetailFrom != ""
}

// Category is one group of the categorized help listing.
type Category struct {
	Name     string
	Commands []Command
}

// Commands returns the whole catalog in declaration order.
func Commands() []Command {
	return append([]Command(nil), catalog...)
}

// StructuredCommands returns the built-in structured commands in declaration
// order.
func StructuredCommands() []Command {
	out := make([]Command, 0, len(catalog))
	for _, command := range catalog {
		if command.Kind == KindStructured {
			out = append(out, command)
		}
	}
	return out
}

// StructuredRoots returns, in declaration order, the bare-root entry of every
// built-in structured command ("projects", not "projects list"). Shell
// completion offers exactly this set as its first-word vocabulary.
func StructuredRoots() []Command {
	out := make([]Command, 0, len(catalog))
	for _, command := range catalog {
		if command.Kind == KindStructured && command.Path == command.Root() {
			out = append(out, command)
		}
	}
	return out
}

// IsStructuredRoot reports whether name is the bare root of a built-in
// structured command ("projects", not an extension's job command and not the
// child path "projects list").
//
// This is the CLI's answer to "does this word take a subcommand", asked on the
// argument-parsing path. The catalog is the only vocabulary and the
// handler registry is only dispatch. It scans rather than caching
// a set: the catalog is a few dozen entries, and a package-level set built from
// it would be a second copy of the vocabulary — precisely what §1 forbids.
func IsStructuredRoot(name string) bool {
	if name == "" {
		return false
	}
	for _, command := range catalog {
		if command.Kind == KindStructured && command.Path == name {
			return true
		}
	}
	return false
}

// PositionalLeaf reports whether root is a structured command whose first bare
// argument is its own positional rather than a subcommand: it declares
// positionals (its own or those of the entry it shares help with), emits
// structured output or says it owns that argument, and no catalog path
// extends it.
//
// The parser otherwise moves that argument into the subcommand slot, and the
// invocation path becomes "<root> <argument>" — a path no catalog entry has — so
// the --output gate would refuse a mode the command supports, flag validation
// would skip the command, and the result envelope would name the argument as
// part of the command. Commands that do not emit structured output (pin, help)
// keep reading that argument as their subcommand, as their handlers expect.
func PositionalLeaf(root string) bool {
	command, ok := Lookup(root)
	if !ok || command.Kind != KindStructured || !(command.StructuredOutput || command.OwnsPositional) {
		return false
	}
	if detail, ok := Detail(root); !ok || len(detail.Positionals) == 0 {
		return false
	}
	for _, other := range catalog {
		if strings.HasPrefix(other.Path, root+" ") {
			return false
		}
	}
	return true
}

// IsRecoveryCommand reports whether an invocation path survives a probe
// failure. A bare structured root is expanded through DefaultSub first, so
// `putnami extensions` is answered the same way as the `extensions install` it
// dispatches to — the gap between the two spellings is exactly how
// `putnami scopes --json` once came to behave differently from
// `putnami scopes list --json`.
func IsRecoveryCommand(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	for _, command := range catalog {
		if command.Path != path {
			continue
		}
		if command.Recovery {
			return true
		}
		if command.DefaultSub != "" {
			return IsRecoveryCommand(command.Path + " " + command.DefaultSub)
		}
		return false
	}
	return false
}

// Subcommands returns the immediate children of path in declaration order:
// Subcommands("projects") is [list create describe sync tag], and
// Subcommands("projects list") is empty. A path with no catalog entry has no
// children.
func Subcommands(path string) []string {
	prefix := path + " "
	var out []string
	for _, command := range catalog {
		child, found := strings.CutPrefix(command.Path, prefix)
		if !found || child == "" || strings.Contains(child, " ") {
			continue
		}
		out = append(out, child)
	}
	return out
}

// CanonicalPath expands a command root and subcommand into the catalog path
// every derived table keys. A bare root resolves through DefaultSub, so the two
// spellings a handler treats identically ("scopes" and "scopes list") also look
// up identical metadata. A root the catalog does not know — an extension
// command, say — is returned unchanged.
func CanonicalPath(root, sub string) string {
	if sub == "" {
		if command, ok := Lookup(root); ok {
			sub = command.DefaultSub
		}
	}
	if sub == "" {
		return root
	}
	return root + " " + sub
}

// EmitsStructuredOutput reports whether an exact invocation path supports
// --output=json|jsonl. Callers pass a CanonicalPath result so a bare root is
// judged by the subcommand it actually runs.
func EmitsStructuredOutput(path string) bool {
	command, ok := Lookup(path)
	return ok && command.StructuredOutput
}

// StructuredOutputPaths returns every path that supports --output=json|jsonl,
// sorted, for the "structured-output commands: …" hint the CLI prints when the
// flag is rejected.
func StructuredOutputPaths() []string {
	out := make([]string, 0, len(catalog))
	for _, command := range catalog {
		if command.StructuredOutput {
			out = append(out, command.Path)
		}
	}
	sort.Strings(out)
	return out
}

// GlobalFlags returns the CLI-wide flag vocabulary in declaration order.
func GlobalFlags() []GlobalFlag {
	return append([]GlobalFlag(nil), globalFlags...)
}

// GlobalFlagCategories returns the categorized global-flag listing help renders:
// every global flag that declares a Category, grouped in first-appearance order
// of the category. Flags with no Category are accepted and completed but not
// listed (see GlobalFlag.Category).
func GlobalFlagCategories() []GlobalFlagCategory {
	var out []GlobalFlagCategory
	index := map[string]int{}
	for _, flag := range globalFlags {
		if flag.Category == "" {
			continue
		}
		position, seen := index[flag.Category]
		if !seen {
			position = len(out)
			index[flag.Category] = position
			out = append(out, GlobalFlagCategory{Name: flag.Category})
		}
		out[position].Flags = append(out[position].Flags, flag)
	}
	return out
}

// GlobalFlagValues returns the candidate values completion offers for a global
// flag ("--output" → text json jsonl cloud-logging), or nil when the flag takes
// no value or its values are not enumerable.
func GlobalFlagValues(long string) []string {
	for _, flag := range globalFlags {
		if flag.Long == long {
			return append([]string(nil), flag.Values...)
		}
	}
	return nil
}

// ResolveFlags returns the flag surface an invocation path accepts, following
// DetailFrom so a path that shares another path's documentation also shares its
// flags ("init" ≡ "workspace init"). The second result reports whether the
// catalog knows the path at all.
//
// The parser binds this: a KNOWN path's flag list is authoritative, so a flag it
// does not declare is a usage error. An UNKNOWN path — an extension group, or a
// spelling whose subcommand is really a positional (`upgrade 1.2.3`) — leaves
// the parser lenient, because the catalog cannot prove such a flag wrong.
func ResolveFlags(path string) ([]Flag, bool) {
	command, ok := Lookup(path)
	if !ok {
		return nil, false
	}
	if command.DetailFrom == "" {
		return command.Flags, true
	}
	source, ok := Lookup(command.DetailFrom)
	if !ok {
		return command.Flags, true
	}
	return source.Flags, true
}

// RequiresDeclaration reports whether a core command with a known catalog path
// takes the flag only when its own entry declares it: a JobOnly or a
// CoreDeclared flag.
func (f GlobalFlag) RequiresDeclaration() bool {
	return f.JobOnly || f.CoreDeclared
}

// IsJobOnlyFlag reports whether the global flag long is job-only
// (GlobalFlag.JobOnly).
func IsJobOnlyFlag(long string) bool {
	return slices.ContainsFunc(globalFlags, func(flag GlobalFlag) bool { return flag.Long == long && flag.JobOnly })
}

// RefusesGlobalFlag reports whether the core command at path refuses the global
// flag long: path is cataloged, the flag requires a declaration
// (GlobalFlag.RequiresDeclaration), and the command's own entry does not
// declare it. An uncataloged path refuses nothing.
func RefusesGlobalFlag(path, long string) bool {
	declared, known := ResolveFlags(path)
	if !known {
		return false
	}
	var spec GlobalFlag
	for _, flag := range globalFlags {
		if flag.Long == long {
			spec = flag
			break
		}
	}
	if !spec.RequiresDeclaration() {
		return false
	}
	return !slices.ContainsFunc(declared, func(flag Flag) bool { return flag.Long == long })
}

// Lookup returns the catalog entry for an exact invocation path.
func Lookup(path string) (Command, bool) {
	for _, command := range catalog {
		if command.Path == path {
			return command, true
		}
	}
	return Command{}, false
}

// Detail returns the entry carrying path's per-command help, following
// DetailFrom for paths that share another path's documentation. The returned
// Command keeps the requested Path so callers can render it under its own name.
func Detail(path string) (Command, bool) {
	command, ok := Lookup(path)
	if !ok {
		return Command{}, false
	}
	if command.DetailFrom == "" {
		return command, command.Description != ""
	}
	source, ok := Lookup(command.DetailFrom)
	if !ok || source.Description == "" {
		return Command{}, false
	}
	command.Description = source.Description
	command.Usage = source.Usage
	command.Flags = source.Flags
	command.Positionals = source.Positionals
	command.Examples = source.Examples
	return command, true
}

// ReferenceCommands returns, in declaration order, the commands whose full help
// the man page and Markdown reference render: every documented path except the
// alternate spellings, which would otherwise print the same section twice.
func ReferenceCommands() []Command {
	out := make([]Command, 0, len(catalog))
	for _, command := range catalog {
		if command.Kind != KindStructured || command.DetailFrom != "" || command.Description == "" {
			continue
		}
		out = append(out, command)
	}
	return out
}

// Categories returns the categorized command listing: every catalog entry that
// declares a Category, grouped in first-appearance order of the category and, in
// each group, in catalog order.
func Categories() []Category {
	var out []Category
	index := map[string]int{}
	for _, command := range catalog {
		if command.Category == "" {
			continue
		}
		position, seen := index[command.Category]
		if !seen {
			position = len(out)
			index[command.Category] = position
			out = append(out, Category{Name: command.Category})
		}
		out[position].Commands = append(out[position].Commands, command)
	}
	return out
}
