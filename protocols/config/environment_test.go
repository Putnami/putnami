package config

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func TestCanonicalEnvironment(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "environment-names", "production-reads-as-prod")
	cases := map[string]string{
		"production":     ProdEnvironment,
		" Production ":   ProdEnvironment,
		"PRODUCTION":     ProdEnvironment,
		"prod":           ProdEnvironment,
		"Prod":           ProdEnvironment,
		"staging":        "staging",
		" Staging\t":     "staging",
		"preview-1":      "preview-1",
		"productions":    "productions",
		"pre-production": "pre-production",
		"":               "",
	}
	for name, want := range cases {
		if got := CanonicalEnvironment(name); got != want {
			t.Errorf("CanonicalEnvironment(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestEnvironmentAliasesIsACopy(t *testing.T) {
	spectest.Proves(t, "config/configuration-contract", "environment-names", "production-reads-as-prod")
	aliases := EnvironmentAliases()
	if len(aliases) != 1 || aliases["production"] != ProdEnvironment {
		t.Fatalf("EnvironmentAliases() = %v, want production -> prod", aliases)
	}
	aliases["production"] = "staging"
	if CanonicalEnvironment("production") != ProdEnvironment {
		t.Fatal("a change to the returned table changed the protocol's table")
	}
}
