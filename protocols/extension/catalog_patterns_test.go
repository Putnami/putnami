package extension

import (
	"testing"
)

func patternCatalog() *EnvironmentCatalog {
	return &EnvironmentCatalog{Variables: map[string]EnvironmentVariable{
		"GOFLAGS":   {Class: EnvironmentClassSetting},
		"GO*":       {Class: EnvironmentClassMachine},
		"GOPROXY*":  {Class: EnvironmentClassSource, Evidence: "go.sum"},
		"GOPRIVAT*": {Class: EnvironmentClassSetting},
		"*_CACHE":   {Class: EnvironmentClassLocation, Evidence: "content-addressed"},
		"GO_CACHE*": {Class: EnvironmentClassCredential},
	}}
}

// Class lists a catalog's patterns once: a catalog queried again classes
// every name as before and allocates nothing.
func TestEnvironmentCatalogClass_ListsItsPatternsOnce(t *testing.T) {
	c := patternCatalog()
	cases := map[string]string{
		"GOFLAGS":     EnvironmentClassSetting,
		"GOROOT":      EnvironmentClassMachine,
		"GOPROXY":     EnvironmentClassSource,
		"GOPRIVATE":   EnvironmentClassSetting,
		"NODE_CACHE":  EnvironmentClassLocation,
		"GO_CACHE":    EnvironmentClassCredential,
		"UNCATALOGED": "",
	}
	for range 2 {
		for name, want := range cases {
			got, ok := c.Class(name)
			if ok != (want != "") || got.Class != want {
				t.Errorf("Class(%s) = %q, %v; want %q", name, got.Class, ok, want)
			}
		}
	}
	if allocs := testing.AllocsPerRun(100, func() { c.Class("UNCATALOGED") }); allocs != 0 {
		t.Errorf("Class of a catalog already queried allocates %v objects, want 0", allocs)
	}
}

// A catalog whose variables were replaced or resized since its patterns were
// listed lists them again, and a copy of a catalog has its own list.
func TestEnvironmentCatalogClass_ListsAChangedCatalogAgain(t *testing.T) {
	c := patternCatalog()
	if _, ok := c.Class("NPM_CONFIG_REGISTRY"); ok {
		t.Fatal("NPM_CONFIG_REGISTRY classed before a pattern names it")
	}
	c.Variables["NPM_CONFIG_*"] = EnvironmentVariable{Class: EnvironmentClassSetting}
	if got, ok := c.Class("NPM_CONFIG_REGISTRY"); !ok || got.Class != EnvironmentClassSetting {
		t.Errorf("a pattern added to the catalog is not read: %q, %v", got.Class, ok)
	}
	c.Variables = map[string]EnvironmentVariable{"PIP_*": {Class: EnvironmentClassSource, Evidence: "hashes"}}
	if _, ok := c.Class("NPM_CONFIG_REGISTRY"); ok {
		t.Error("a pattern of replaced variables still classes a name")
	}
	copied := *patternCatalog()
	if got, ok := copied.Class("GOROOT"); !ok || got.Class != EnvironmentClassMachine {
		t.Errorf("a copied catalog classes GOROOT %q, %v", got.Class, ok)
	}
}
