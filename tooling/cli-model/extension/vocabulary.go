package extension

import (
	"fmt"
	"sort"

	proto "go.putnami.dev/protocol/extension"
)

// Vocabulary is the verb vocabulary of a set of loaded extensions. Their
// vocabularies merge in extension-name order, each in its declared order, and
// the first declaration of a verb wins whole: its description, aliases,
// default traits and related commands.
type Vocabulary struct {
	// Verbs are the merged verbs, in merge order.
	Verbs []VerbDefinition
	// Aliases are the aliases that apply, in merge order. Each resolves to a
	// verb of Verbs.
	Aliases []VerbAlias
	// Warnings name, in merge order, each declaration the merge set aside: a
	// verb another vocabulary declared first.
	Warnings []string
	// owners maps each merged verb to the extension whose vocabulary declared
	// it first: its declarer.
	owners map[string]string
}

// VerbAlias is one alias of a merged vocabulary.
type VerbAlias struct {
	Name string
	Verb string
	// Extension is the extension whose vocabulary declares the alias.
	Extension string
}

// MergeVocabulary merges the verb vocabularies of extensions.
//
//   - A verb that an earlier vocabulary declared is set aside, with a warning
//     naming both extensions.
//   - A verb's default traits are the ones its vocabulary declares, side
//     effects included: the core gives no verb a trait of its own.
//   - An alias applies when no earlier alias claimed its name and it names no
//     verb, no command or command group of a loaded extension, and no name
//     reserved reports: the caller's own commands and aliases. reserved may be
//     nil.
func MergeVocabulary(extensions []*ExtensionDescription, reserved func(string) bool) Vocabulary {
	ordered := make([]*ExtensionDescription, 0, len(extensions))
	for _, ext := range extensions {
		if ext != nil {
			ordered = append(ordered, ext)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].Name < ordered[j].Name })

	owners := make(map[string]string)
	vocabulary := Vocabulary{owners: owners}
	for _, ext := range ordered {
		for _, verb := range ext.Verbs {
			if verb.Name == "" {
				continue
			}
			if owner, seen := owners[verb.Name]; seen {
				if owner != ext.Name {
					vocabulary.Warnings = append(vocabulary.Warnings, fmt.Sprintf(
						"the vocabularies of %s and %s both declare the verb %q; the declaration of %s applies",
						owner, ext.Name, verb.Name, owner))
				}
				continue
			}
			owners[verb.Name] = ext.Name
			vocabulary.Verbs = append(vocabulary.Verbs, verb)
		}
	}

	taken := func(name string) bool {
		if _, verb := owners[name]; verb || (reserved != nil && reserved(name)) {
			return true
		}
		for _, ext := range ordered {
			_, command := ext.Commands[name]
			_, group := ext.CommandGroups[name]
			if command || group {
				return true
			}
		}
		return false
	}
	claimed := make(map[string]bool)
	for _, verb := range vocabulary.Verbs {
		for _, alias := range verb.Aliases {
			if alias == "" || claimed[alias] || taken(alias) {
				continue
			}
			claimed[alias] = true
			vocabulary.Aliases = append(vocabulary.Aliases, VerbAlias{Name: alias, Verb: verb.Name, Extension: owners[verb.Name]})
		}
	}
	return vocabulary
}

// Verb returns the merged verb named name.
func (v Vocabulary) Verb(name string) (VerbDefinition, bool) {
	for _, verb := range v.Verbs {
		if verb.Name == name {
			return verb, true
		}
	}
	return VerbDefinition{}, false
}

// Supervisor returns the supervisor of the merged verb named name: the
// extension that declares the verb and the command of that extension the verb
// names to run its invocation (extension protocol ADR 0023). ok is false when
// no vocabulary declares the verb or its declaration names no supervisor: a
// later vocabulary's supervisor for the same verb never applies.
func (v Vocabulary) Supervisor(name string) (extension, command string, ok bool) {
	verb, found := v.Verb(name)
	if !found || verb.Supervisor == "" {
		return "", "", false
	}
	return v.owners[name], verb.Supervisor, true
}

// VerbNames returns the names of the merged verbs, in merge order, or nil when
// the vocabulary has none.
func (v Vocabulary) VerbNames() []string {
	var names []string
	for _, verb := range v.Verbs {
		names = append(names, verb.Name)
	}
	return names
}

// AliasMap returns the aliases as a map from alias to verb, or nil when the
// vocabulary has none.
func (v Vocabulary) AliasMap() map[string]string {
	if len(v.Aliases) == 0 {
		return nil
	}
	aliases := make(map[string]string, len(v.Aliases))
	for _, alias := range v.Aliases {
		aliases[alias.Name] = alias.Verb
	}
	return aliases
}

// defaultTraits returns the traits a job of command takes when its manifest
// declares none: the default traits of its verb in the vocabulary, or no trait
// when the vocabulary does not name the verb or gives it none.
func (v Vocabulary) defaultTraits(command string) CommandTraits {
	if verb, ok := v.Verb(proto.BaseCommandName(command)); ok && verb.Traits != nil {
		return *verb.Traits
	}
	return CommandTraits{}
}

// ApplyVocabularyTraits gives every job of extensions whose manifest declared
// no traits the default traits of its verb in their merged vocabulary, and
// returns the merge's warnings for the caller to report. Resolve sees one
// manifest at a time, so this pass runs once discovery has loaded them all.
// Without a vocabulary it changes nothing.
func ApplyVocabularyTraits(extensions []*ExtensionDescription) []string {
	vocabulary := MergeVocabulary(extensions, nil)
	if len(vocabulary.Verbs) == 0 {
		return nil
	}
	for _, ext := range extensions {
		if ext == nil {
			continue
		}
		for _, job := range ext.Jobs {
			if job != nil && !job.TraitsDeclared {
				job.Traits = vocabulary.defaultTraits(job.Name)
			}
		}
	}
	return vocabulary.Warnings
}
