package config

import "strings"

// ProdEnvironment is the canonical name of the production environment: the
// dimension the config server stores, the environment the deploy control
// plane reads and the one Config member every project with a Config
// namespace publishes.
const ProdEnvironment = "prod"

// environmentAliases maps each accepted alias of an environment name to its
// canonical name. It is the one source of the table: a reader that compares
// environment names through CanonicalEnvironment cannot drift from another
// that does.
var environmentAliases = map[string]string{
	"production": ProdEnvironment,
}

// CanonicalEnvironment returns the canonical form of an environment name:
// trimmed, lowercased and mapped through the alias table, so production is
// prod. Every reader of an environment name compares canonical forms.
func CanonicalEnvironment(environment string) string {
	name := strings.ToLower(strings.TrimSpace(environment))
	if canonical, ok := environmentAliases[name]; ok {
		return canonical
	}
	return name
}

// EnvironmentAliases returns a copy of the alias table: each alias with its
// canonical name.
func EnvironmentAliases() map[string]string {
	aliases := make(map[string]string, len(environmentAliases))
	for alias, canonical := range environmentAliases {
		aliases[alias] = canonical
	}
	return aliases
}
