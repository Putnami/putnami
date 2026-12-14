package completion

import (
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/commandmeta"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/template"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

type completionValue struct {
	Value       string
	Description string
}

// completionContext gathers dynamic workspace info for completion scripts.
//
// The built-in half — structured command names, their descriptions, their
// subcommands, their flags, and the global flags — is SEEDED FROM THE COMMAND
// CATALOG (internal/commandmeta) rather than retyped here, so every registered
// command completes and each flag description has one wording across the three
// generators.
//
// The maps stay mutable because the DYNAMIC half is layered on top: extension
// command groups add structured names and nested subcommand paths, and extension
// jobs add flags (gatherCompletionContext below).
type completionContext struct {
	commands             []string          // all known job command names
	commandDesc          map[string]string // job command descriptions
	projects             []string          // all project names
	projectIDs           []string          // all project IDs (e.g. "/typescript/frameworks/application")
	projectBasenames     []string          // project path basenames (e.g. "application", "http") — resolvable short-form targets
	aliases              []completionValue // project aliases and groups (bare words that resolve to projects)
	structured           []string          // structured command names
	structuredDesc       map[string]string
	subcommands          map[string][]string
	knownSubcommandPaths map[string]bool
	structuredFlags      map[string][]StructuredFlagInfo
	structuredFlagValues map[string][]completionValue
	globalFlags          []commandmeta.GlobalFlag // CLI-wide flags, from the catalog
	// projectPositionals are the command groups whose default takes a first
	// positional named project: the word after the group also completes the
	// project IDs (addPositionalDefaultCompletions).
	projectPositionals map[string]bool
	// coreAliases are the aliases whose target resolves to a core root.
	coreAliases []string
	// helpAliases are the aliases whose target resolves to help.
	helpAliases []string
}

// discoverCompletionExtensions returns the extensions that load at wsRoot, the
// commands they declare, and whether an extension did not load. An extension
// that did not load could provide any flag, so completion then hides no flag
// for a missing provider, as help does.
func discoverCompletionExtensions(wsRoot string, cfg *wsproto.Config, projectPaths []string) ([]*extensionmodel.ExtensionDescription, map[string]bool, bool) {
	declared := map[string]bool{}
	result, err := extension.DiscoverExtensionsDetailed(wsRoot, cfg, projectPaths)
	if err != nil {
		return nil, declared, false
	}
	for _, ext := range result.Extensions {
		for name := range ext.Commands {
			declared[name] = true
		}
	}
	return result.Extensions, declared, len(result.Skipped) > 0
}

// withoutAbsentProviders drops a flag that a provider gives meaning, such as
// --providers, unless a loaded extension declares that provider. Help lists
// the same flags (helpScope.listsFlag).
func withoutAbsentProviders(flags []commandmeta.GlobalFlag, declared map[string]bool) []commandmeta.GlobalFlag {
	return slices.DeleteFunc(flags, func(flag commandmeta.GlobalFlag) bool {
		return len(flag.Providers) > 0 && !slices.ContainsFunc(flag.Providers, func(provider string) bool { return declared[provider] })
	})
}

// gatherCompletionContext collects what the generated scripts embed. The
// warnings workspace.Load recorded go to warnings (nil reports none): the
// project names embedded in a script come from authored config alone until the
// workspace index exists.
func gatherCompletionContext(wsRoot string, cfg *wsproto.Config, warnings *workspace.WarningReport) completionContext {
	ctx := completionContext{
		structuredDesc:       map[string]string{},
		subcommands:          map[string][]string{},
		knownSubcommandPaths: map[string]bool{},
		structuredFlags:      map[string][]StructuredFlagInfo{},
		projectPositionals:   map[string]bool{},
		structuredFlagValues: map[string][]completionValue{},
		globalFlags:          commandmeta.GlobalFlags(),
		commandDesc:          map[string]string{},
	}
	addCatalogCompletions(&ctx)

	// Add the job commands and aliases, which only the loaded extensions
	// declare: the core declares none.
	var vocabulary extensionmodel.Vocabulary
	var workspaceAliases map[string]string
	declaresCommands := false
	declared := map[string]bool{}
	declaresAll := false
	if cfg != nil {
		workspaceAliases = cfg.Aliases
	}
	if wsRoot != "" {
		projectPaths := []string{}
		ws, _ := workspace.Load(wsRoot)
		warnings.Report(ws)
		if ws != nil {
			for _, p := range ws.Projects {
				ctx.projects = append(ctx.projects, p.Name)
				ctx.projectIDs = append(ctx.projectIDs, p.ID)
			}

			projectPaths = make([]string, len(ws.Projects))
			for i, p := range ws.Projects {
				projectPaths[i] = p.Path
			}

			// Collect project aliases and groups from workspace config.
			if ws.Config != nil {
				for alias, target := range ws.Config.ProjectAliases {
					ctx.aliases = append(ctx.aliases, completionValue{Value: alias, Description: target})
				}
				for group, pattern := range ws.Config.Groups {
					ctx.aliases = append(ctx.aliases, completionValue{Value: group, Description: pattern})
				}
			}

			// Collect project path basenames as short-form targets (e.g.
			// "http", "application"). ResolveTarget resolves these via
			// filepath.Base(Path), but they appear in neither the names nor
			// the IDs list, so completion must offer them explicitly. Dedup
			// against names and aliases so the combined target list has no
			// duplicate entries.
			seen := make(map[string]bool, len(ctx.projects)+len(ctx.aliases))
			for _, name := range ctx.projects {
				seen[name] = true
			}
			for _, a := range ctx.aliases {
				seen[a.Value] = true
			}
			for _, p := range ws.Projects {
				base := filepath.Base(p.Path)
				if base == "" || base == "." || base == string(filepath.Separator) || seen[base] {
					continue
				}
				seen[base] = true
				ctx.projectBasenames = append(ctx.projectBasenames, base)
			}
		}

		var extensions []*extensionmodel.ExtensionDescription
		extensions, declared, declaresAll = discoverCompletionExtensions(wsRoot, cfg, projectPaths)
		// The loaded vocabulary describes its verbs ahead of the commands that
		// serve them. The CLI's own alias tables reserve the same names: a
		// vocabulary alias never takes a catalog command, and a workspace alias
		// of the same name hides it.
		vocabulary = extensionmodel.MergeVocabulary(extensions, func(name string) bool {
			return commandmeta.ReservesVocabularyAlias(name, workspaceAliases)
		})
		for _, verb := range vocabulary.Verbs {
			declaresCommands = true
			addCompletionCommand(&ctx, verb.Name, "")
			if verb.Description != "" {
				ctx.commandDesc[verb.Name] = verb.Description
			}
		}
		carried := map[string]bool{}
		for _, ext := range extensions {
			maps.Copy(carried, extension.GroupCarriedCommands(ext.CommandGroups))
		}
		for _, ext := range extensions {
			providers := extension.ProviderCommands(ext)
			for name, description := range ext.Commands {
				if ext.CommandVisibility[name] == "internal" || carried[name] {
					continue
				}
				if _, core := commandmeta.Lookup(name); !core && !slices.Contains(providers, name) {
					declaresCommands = true
				}
				addCompletionCommand(&ctx, name, description)
			}
		}
		jobMap := extensionmodel.BuildJobMap(extensions)
		for name, jobs := range jobMap {
			publicJobs := publicCompletionJobs(jobs)
			if len(publicJobs) == 0 {
				continue
			}
			if flags := extensionmodel.CollectCommandFlags(publicJobs); len(flags) > 0 {
				ctx.structuredFlags[name] = mergeStructuredCompletionFlags(
					ctx.structuredFlags[name],
					manifestFlagsToStructured(flags),
				)
				ctx.addManifestFlagValues(name, flags)
			}
		}
		addExtensionCommandGroupCompletions(&ctx, extensions)
		addPositionalDefaultCompletions(&ctx, extensions)
		declaresCommands = declaresCommands || declaresReachableGroup(extensions)
		templates, _ := template.DiscoverTemplates(wsRoot, projectPaths)
		for _, tpl := range templates {
			ctx.structuredFlagValues["projects create --template"] = appendUniqueCompletionValue(
				ctx.structuredFlagValues["projects create --template"],
				completionValue{Value: tpl.Name, Description: tpl.Description},
			)
		}
	}

	// The core declares no job command, so a flag only extension commands read
	// is offered where a loaded extension declares one: a verb of the
	// vocabulary, a command that is neither a core path nor a provider command,
	// or a command group that no core root shadows. Help lists the same flags
	// (helpScope.listsFlag).
	if !declaresCommands {
		ctx.globalFlags = slices.DeleteFunc(ctx.globalFlags, func(flag commandmeta.GlobalFlag) bool { return flag.JobOnly })
	}
	if !declaresAll {
		ctx.globalFlags = withoutAbsentProviders(ctx.globalFlags, declared)
	}

	finalizeCompletionContext(&ctx)
	addCommandAliasCompletions(&ctx, vocabulary.Aliases, workspaceAliases)

	sort.Strings(ctx.commands)
	sort.Strings(ctx.projects)
	sort.Strings(ctx.projectIDs)
	sort.Strings(ctx.projectBasenames)
	sort.Slice(ctx.aliases, func(i, j int) bool {
		return ctx.aliases[i].Value < ctx.aliases[j].Value
	})
	for key := range ctx.structuredFlagValues {
		sort.Slice(ctx.structuredFlagValues[key], func(i, j int) bool {
			return ctx.structuredFlagValues[key][i].Value < ctx.structuredFlagValues[key][j].Value
		})
	}

	return ctx
}

// addCatalogCompletions seeds the built-in structured vocabulary from the
// command catalog: every structured root becomes a first-word candidate
// described by its Summary, every deeper path becomes a subcommand of its
// parent, and every path that declares flags gets them offered. Nothing here is
// filtered — a registered command absent from completion is the defect A1b
// removed, so the projection is total by construction.
func addCatalogCompletions(ctx *completionContext) {
	for _, root := range commandmeta.StructuredRoots() {
		ctx.structured = shared.AppendUnique(ctx.structured, root.Path)
		if root.Summary != "" {
			ctx.structuredDesc[root.Path] = root.Summary
		}
	}
	for _, command := range commandmeta.StructuredCommands() {
		for _, sub := range commandmeta.Subcommands(command.Path) {
			ctx.subcommands[command.Path] = shared.AppendUnique(ctx.subcommands[command.Path], sub)
		}
		// Detail, not command.Flags: an alternate spelling inherits the flags of
		// the path it shares help with ("init" ≡ "workspace init"), so completion
		// and `putnami help <path>` offer the same set.
		if detail, ok := commandmeta.Detail(command.Path); ok && len(detail.Flags) > 0 {
			ctx.structuredFlags[command.Path] = mergeStructuredCompletionFlags(
				ctx.structuredFlags[command.Path],
				structuredFlagInfos(detail.Flags),
			)
			for _, flag := range detail.Flags {
				key := command.Path + " " + flag.Long
				for _, value := range flag.Values {
					ctx.structuredFlagValues[key] = appendUniqueCompletionValue(ctx.structuredFlagValues[key], completionValue{Value: value})
				}
			}
		}
	}
}

func publicCompletionJobs(jobs []*extensionmodel.JobDefinition) []*extensionmodel.JobDefinition {
	if len(jobs) == 0 {
		return nil
	}
	publicJobs := make([]*extensionmodel.JobDefinition, 0, len(jobs))
	for _, job := range jobs {
		if job == nil || job.Visibility == "internal" {
			continue
		}
		publicJobs = append(publicJobs, job)
	}
	return publicJobs
}

func addCompletionCommand(ctx *completionContext, name, description string) {
	if name == "" {
		return
	}
	ctx.commands = shared.AppendUnique(ctx.commands, name)
	if ctx.commandDesc == nil {
		ctx.commandDesc = map[string]string{}
	}
	if description != "" && ctx.commandDesc[name] == "" {
		ctx.commandDesc[name] = description
	}
}

// addCommandAliasCompletions offers every alias: those of the loaded
// vocabulary, then the workspace's that name no catalog command, in name
// order. The core declares no alias.
func addCommandAliasCompletions(ctx *completionContext, vocabulary []extensionmodel.VerbAlias, workspace map[string]string) {
	aliases := make([]commandmeta.Alias, 0, len(vocabulary)+len(workspace))
	for _, alias := range vocabulary {
		aliases = append(aliases, commandmeta.Alias{Name: alias.Name, Command: alias.Verb})
	}
	for _, name := range slices.Sorted(maps.Keys(workspace)) {
		if _, catalog := commandmeta.Lookup(name); !catalog {
			aliases = append(aliases, commandmeta.Alias{Name: name, Command: workspace[name]})
		}
	}
	coreRoots := commandmeta.StructuredRoots()
	for _, alias := range aliases {
		addCompletionCommand(ctx, alias.Name, "Alias for "+alias.Command)
		if root := coreRootOf(alias.Command, workspace, coreRoots); root != "" {
			ctx.coreAliases = shared.AppendUnique(ctx.coreAliases, alias.Name)
			if root == "help" {
				ctx.helpAliases = shared.AppendUnique(ctx.helpAliases, alias.Name)
			}
		}
		if flags := ctx.structuredFlags[alias.Command]; len(flags) > 0 {
			ctx.structuredFlags[alias.Name] = mergeStructuredCompletionFlags(ctx.structuredFlags[alias.Name], flags)
			ctx.copyFlagValues(alias.Command, alias.Name)
		}
		if ctx.knownSubcommandPaths[alias.Command] {
			ctx.knownSubcommandPaths[alias.Name] = true
		}
	}
}

// coreRootOf returns the core root that command names, followed through the
// workspace aliases the way the parser resolves an alias chain, or "" when it
// names none.
func coreRootOf(command string, workspace map[string]string, roots []commandmeta.Command) string {
	for range len(workspace) + 1 {
		if slices.ContainsFunc(roots, func(root commandmeta.Command) bool { return root.Path == command }) {
			return command
		}
		next, ok := workspace[command]
		if !ok {
			return ""
		}
		command = next
	}
	return ""
}

// declaresReachableGroup reports whether a loaded extension declares a command
// group that dispatch reaches. A group named like a core structured root is
// unreachable, because the core answers that name first.
func declaresReachableGroup(extensions []*extensionmodel.ExtensionDescription) bool {
	return slices.ContainsFunc(extensions, func(ext *extensionmodel.ExtensionDescription) bool {
		for name := range ext.CommandGroups {
			if !commandmeta.IsStructuredRoot(name) {
				return true
			}
		}
		return false
	})
}

func addExtensionCommandGroupCompletions(ctx *completionContext, extensions []*extensionmodel.ExtensionDescription) {
	for _, ext := range extensions {
		for groupName, group := range ext.CommandGroups {
			ctx.structured = shared.AppendUnique(ctx.structured, groupName)
			if group.Description != "" && ctx.structuredDesc[groupName] == "" {
				ctx.structuredDesc[groupName] = group.Description
			}
			// Seed the inherited-flags layer with the group's shared flags so
			// they cascade to every (including nested) subcommand's completion.
			// The recursive merge yields command < group < subcommand precedence,
			// matching help rendering and the runtime param path.
			addExtensionSubcommandCompletions(ctx, ext, groupName, group.Subcommands, "", group.Flags)
		}
	}
}

// addPositionalDefaultCompletions completes `putnami <group> <word>` for a
// group whose default declares positionals, which runs the default for a word
// that names no subcommand (extension.ResolveGroupInvocation). The word also
// completes the project IDs when the first positional is named project: an ID
// starts with a slash, so it never names a subcommand. The group word offers
// the default's flags, as `putnami <group> --flag` runs the default.
func addPositionalDefaultCompletions(ctx *completionContext, extensions []*extensionmodel.ExtensionDescription) {
	for group := range extension.CommandGroupNames(extensions) {
		def := extension.GroupPositionalDefault(extensions, group)
		if def == nil {
			continue
		}
		if def.Subdef.Positionals[0].Name == "project" {
			ctx.projectPositionals[group] = true
		}
		if flags := ctx.structuredFlags[group+" "+def.Subcommand]; len(flags) > 0 {
			ctx.structuredFlags[group] = mergeStructuredCompletionFlags(ctx.structuredFlags[group], flags)
			ctx.copyFlagValues(group+" "+def.Subcommand, group)
		}
	}
}

// projectPositionalGroups returns the projectPositionals in name order.
func (c completionContext) projectPositionalGroups() []string {
	return slices.Sorted(maps.Keys(c.projectPositionals))
}

func addExtensionSubcommandCompletions(
	ctx *completionContext,
	ext *extensionmodel.ExtensionDescription,
	parentPath string,
	subcommands map[string]extensionmodel.SubcommandDefinition,
	inheritedCommand string,
	inheritedFlags map[string]extensionmodel.FlagDefinition,
) {
	for name, sub := range subcommands {
		childPath := parentPath + " " + name
		ctx.subcommands[parentPath] = shared.AppendUnique(ctx.subcommands[parentPath], name)

		commandName := inheritedCommand
		if sub.Command != "" {
			commandName = sub.Command
		}

		localFlags := mergeManifestFlags(inheritedFlags, sub.Flags)
		effectiveFlags := mergeManifestFlags(commandFlags(ext, commandName), localFlags)
		if len(effectiveFlags) > 0 {
			ctx.structuredFlags[childPath] = mergeStructuredCompletionFlags(
				ctx.structuredFlags[childPath],
				manifestFlagsToStructured(effectiveFlags),
			)
			ctx.addManifestFlagValues(childPath, effectiveFlags)
		}

		if len(sub.Subcommands) > 0 {
			addExtensionSubcommandCompletions(ctx, ext, childPath, sub.Subcommands, commandName, localFlags)
		}
	}
}

func commandFlags(ext *extensionmodel.ExtensionDescription, commandName string) map[string]extensionmodel.FlagDefinition {
	if ext == nil || commandName == "" {
		return nil
	}
	job := ext.Jobs[commandName]
	if job == nil {
		return nil
	}
	return job.Flags
}

func mergeManifestFlags(
	first map[string]extensionmodel.FlagDefinition,
	second map[string]extensionmodel.FlagDefinition,
) map[string]extensionmodel.FlagDefinition {
	if len(first) == 0 && len(second) == 0 {
		return nil
	}
	merged := make(map[string]extensionmodel.FlagDefinition, len(first)+len(second))
	for name, flag := range first {
		merged[name] = flag
	}
	for name, flag := range second {
		merged[name] = flag
	}
	return merged
}

func manifestFlagsToStructured(flags map[string]extensionmodel.FlagDefinition) []StructuredFlagInfo {
	if len(flags) == 0 {
		return nil
	}
	names := make([]string, 0, len(flags))
	for name := range flags {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]StructuredFlagInfo, 0, len(names))
	for _, name := range names {
		flag := flags[name]
		info := StructuredFlagInfo{
			Long:        "--" + name,
			Short:       manifestShort(flag.Short),
			Description: flag.Description,
		}
		if flag.Type != "" && flag.Type != "boolean" {
			info.ValueName = "<value>"
		}
		out = append(out, info)
	}
	return out
}

// manifestShort returns the short spelling of a manifest flag with its dash: a
// manifest may write it as "m" or "-m", and the parser reads both as "-m".
func manifestShort(short string) string {
	if short == "" || strings.HasPrefix(short, "-") {
		return short
	}
	return "-" + short
}

func mergeStructuredCompletionFlags(first, second []StructuredFlagInfo) []StructuredFlagInfo {
	if len(first) == 0 {
		return second
	}
	if len(second) == 0 {
		return first
	}
	byName := make(map[string]StructuredFlagInfo, len(first)+len(second))
	for _, flag := range first {
		byName[flag.Long] = flag
	}
	for _, flag := range second {
		byName[flag.Long] = flag
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]StructuredFlagInfo, 0, len(names))
	for _, name := range names {
		out = append(out, byName[name])
	}
	return out
}

func finalizeCompletionContext(ctx *completionContext) {
	for path, subs := range ctx.subcommands {
		if path != "" {
			ctx.knownSubcommandPaths[path] = true
		}
		sort.Strings(subs)
		ctx.subcommands[path] = subs
		for _, sub := range subs {
			ctx.knownSubcommandPaths[path+" "+sub] = true
		}
	}
	for path, flags := range ctx.structuredFlags {
		if path != "" {
			ctx.knownSubcommandPaths[path] = true
		}
		sort.Slice(flags, func(i, j int) bool {
			return flags[i].Long < flags[j].Long
		})
		ctx.structuredFlags[path] = flags
	}
	sort.Strings(ctx.structured)
}

// globalFlagNames returns the "--long" spellings of every global flag, in
// catalog order, for the shells that offer names without descriptions.
func (c completionContext) globalFlagNames() []string {
	names := make([]string, 0, len(c.globalFlags))
	for _, flag := range c.globalFlags {
		names = append(names, flag.Long)
	}
	return names
}

// sharedGlobalFlagNames returns the "--long" spellings of the global flags every
// command takes: those a core command takes without declaring them.
func (c completionContext) sharedGlobalFlagNames() []string {
	var names []string
	for _, flag := range c.globalFlags {
		if !flag.RequiresDeclaration() {
			names = append(names, flag.Long)
		}
	}
	return names
}

// jobGlobalFlagNames returns the "--long" spellings of the global flags the
// scope offers that a core command takes only by declaring them: the job-only
// ones and the core-declared ones. A core command refuses them unless its own
// entry declares them (commandmeta.RefusesGlobalFlag), and a declared one is
// already offered with the command's own flags, so the scripts offer this list
// on a job command and a command group only.
func (c completionContext) jobGlobalFlagNames() []string {
	var names []string
	for _, flag := range c.globalFlags {
		if flag.RequiresDeclaration() {
			names = append(names, flag.Long)
		}
	}
	return names
}

// coreRoots returns the roots of the core commands and the aliases that
// resolve to one, which the scripts offer no job-only global flag after.
func (c completionContext) coreRoots() []string {
	roots := commandmeta.StructuredRoots()
	names := make([]string, 0, len(roots)+len(c.coreAliases))
	for _, root := range roots {
		names = append(names, root.Path)
	}
	names = append(names, c.coreAliases...)
	sort.Strings(names)
	return names
}

// helpNames returns help and the aliases that resolve to it: the words whose
// next two words name the command help describes.
func (c completionContext) helpNames() []string {
	return append([]string{"help"}, c.helpAliases...)
}

// offersGlobalFlag reports whether the script offers the global flag long, so
// a shell writes no value branch for a flag it hides.
func (c completionContext) offersGlobalFlag(long string) bool {
	return slices.ContainsFunc(c.globalFlags, func(flag commandmeta.GlobalFlag) bool { return flag.Long == long })
}

// valueSlot is the word after a flag of a command that takes a value: Key is
// "path --flag", or "path -f" for the flag's short spelling, and Values are the
// words the slot offers, none when the value is free.
type valueSlot struct {
	Key    string
	Values []completionValue
}

// commandValueSlots returns the value slots of the flags of a command, sorted
// by key. The values of a flag are in structuredFlagValues under its long
// spelling, which its short spelling shares. A global flag that a core command
// declares, such as --projects on `deps add`, gets no slot of its own unless
// the command lists values for it: the global branch completes it, with the
// project targets for --projects.
func (c completionContext) commandValueSlots() []valueSlot {
	slots := map[string][]completionValue{}
	for path, flags := range c.structuredFlags {
		for _, flag := range flags {
			if flag.ValueName == "" {
				continue
			}
			values := c.structuredFlagValues[path+" "+flag.Long]
			if len(values) == 0 && c.offersGlobalFlag(flag.Long) {
				continue
			}
			slots[path+" "+flag.Long] = values
			if flag.Short != "" {
				slots[path+" "+flag.Short] = values
			}
		}
	}
	for key, values := range c.structuredFlagValues {
		slots[key] = values
	}
	out := make([]valueSlot, 0, len(slots))
	for key, values := range slots {
		out = append(out, valueSlot{Key: key, Values: values})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// copyFlagValues gives the command to the flag values of the command from, so
// an alias or a group default completes the values of its target.
func (c completionContext) copyFlagValues(from, to string) {
	copied := map[string][]completionValue{}
	for key, values := range c.structuredFlagValues {
		if flag, ok := strings.CutPrefix(key, from+" -"); ok {
			copied[to+" -"+flag] = slices.Clone(values)
		}
	}
	maps.Copy(c.structuredFlagValues, copied)
}

// addManifestFlagValues records the choices an extension lists for the flags
// of the command path.
func (c completionContext) addManifestFlagValues(path string, flags map[string]extensionmodel.FlagDefinition) {
	for name, flag := range flags {
		for _, choice := range flag.Choices {
			key := path + " --" + name
			c.structuredFlagValues[key] = appendUniqueCompletionValue(c.structuredFlagValues[key], completionValue{Value: choice})
		}
	}
}

// valueGlobalFlags returns the global flags that take a value and complete
// neither project targets (--projects) nor project names (--exclude): each
// completes the values the catalog lists for it, or none.
func (c completionContext) valueGlobalFlags() []commandmeta.GlobalFlag {
	var flags []commandmeta.GlobalFlag
	for _, flag := range c.globalFlags {
		if flag.Type == commandmeta.FlagValue && flag.Long != "--projects" && flag.Long != "--exclude" {
			flags = append(flags, flag)
		}
	}
	return flags
}

// plainWord reports whether bash, zsh and fish all read value as itself and as
// one word without quotes. A script writes such a value bare and quotes any
// other: a workspace name can hold a space, a "$", a "(" or an apostrophe.
func plainWord(value string) bool {
	if value == "" {
		return false
	}
	for _, c := range value {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./@:,+-", c) {
			return false
		}
	}
	return true
}

func aliasNames(aliases []completionValue) []string {
	names := make([]string, len(aliases))
	for i, a := range aliases {
		names[i] = a.Value
	}
	return names
}

func appendUniqueCompletionValue(values []completionValue, value completionValue) []completionValue {
	for i, existing := range values {
		if existing.Value != value.Value {
			continue
		}
		if values[i].Description == "" {
			values[i].Description = value.Description
		}
		return values
	}
	return append(values, value)
}
