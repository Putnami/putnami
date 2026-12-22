package pnpmworkspace

import (
	"reflect"
	"strings"
	"testing"
)

func TestPackagesReadsTheBlockAndFlowForms(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"block", "packages:\n  - apps/*\n  - 'packages/*' # libraries\n  - \"tools/cli\"\n", []string{"apps/*", "packages/*", "tools/cli"}},
		{"unindented block", "packages:\n- apps/api\n- packages/pricing\nonlyBuiltDependencies:\n  - esbuild\n", []string{"apps/api", "packages/pricing"}},
		{"flow", "packages: ['apps/*', \"packages/*\"] # members\n", []string{"apps/*", "packages/*"}},
		{"empty flow", "packages: []\n", []string{}},
		{"comments between items", "# workspace\npackages:\n  # apps\n  - apps/api\n\n  # libs\n  - packages/pricing\n", []string{"apps/api", "packages/pricing"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, found, err := Packages(tc.text)
			if err != nil || !found {
				t.Fatalf("Packages = %v, %v, %v", got, found, err)
			}
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Packages = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestPackagesReportsAMissingKeyAndRefusesAnotherShape(t *testing.T) {
	if _, found, err := Packages("catalog:\n  react: ^19\n"); found || err != nil {
		t.Fatalf("a file without packages: found=%v err=%v", found, err)
	}
	for _, text := range []string{"packages: apps/*\n", "packages:\n  apps: api\n", "packages: [a, [b]]\n"} {
		if _, _, err := Packages(text); err == nil {
			t.Errorf("Packages(%q) succeeded; want an error", text)
		}
	}
}

func TestSetPackagesReplacesOnlyTheList(t *testing.T) {
	text := "# the workspace\npackages:\n    - 'apps/*'\n    - packages/* # libs\n\n# settings\nonlyBuiltDependencies:\n  - esbuild\ncatalog:\n  react: ^19.0.0\n"
	got := mustSetPackages(t, text, []string{"apps/api", "packages/pricing"})
	want := "# the workspace\npackages:\n    - apps/api\n    - packages/pricing\n\n# settings\nonlyBuiltDependencies:\n  - esbuild\ncatalog:\n  react: ^19.0.0\n"
	if got != want {
		t.Fatalf("SetPackages =\n%s\nwant\n%s", got, want)
	}
	if list, _, err := Packages(got); err != nil || !reflect.DeepEqual(list, []string{"apps/api", "packages/pricing"}) {
		t.Fatalf("read back %v, %v", list, err)
	}
}

func TestSetPackagesWritesAFlowListAsABlockAndAddsAMissingKey(t *testing.T) {
	if got, want := mustSetPackages(t, "packages: ['apps/*'] # members\nlinkWorkspacePackages: true\n", []string{"apps/api"}),
		"packages:\n  - apps/api\nlinkWorkspacePackages: true\n"; got != want {
		t.Fatalf("flow list:\n%s\nwant\n%s", got, want)
	}
	if got, want := mustSetPackages(t, "catalog:\n  react: ^19\n", []string{"apps/api", "@scope/odd dir"}),
		"packages:\n  - apps/api\n  - '@scope/odd dir'\ncatalog:\n  react: ^19\n"; got != want {
		t.Fatalf("missing key:\n%s\nwant\n%s", got, want)
	}
	if got, want := mustSetPackages(t, "", []string{"apps/api"}), "packages:\n  - apps/api\n"; got != want {
		t.Fatalf("empty file:\n%q\nwant\n%q", got, want)
	}
	if got, want := mustSetPackages(t, "packages:\n  - apps/api\n", nil), "packages: []\n"; got != want {
		t.Fatalf("no member:\n%q\nwant\n%q", got, want)
	}
}

func TestSetPackagesKeepsCRLFLineEndings(t *testing.T) {
	got := mustSetPackages(t, "packages:\r\n  - a\r\nx: 1\r\n", []string{"b"})
	if want := "packages:\r\n  - b\r\nx: 1\r\n"; got != want {
		t.Fatalf("SetPackages = %q, want %q", got, want)
	}
}

func TestReadCatalogsReadsTheDefaultAndNamedCatalogs(t *testing.T) {
	text := "packages:\n  - apps/*\ncatalog:\n  react: ^19.0.0 # ui\n  '@putnami/web': 1.2.3\ncatalogs:\n  framework:\n    \"@putnami/application\": latest\n  legacy: {react: ^18.0.0, '@types/node': 20.0.0}\n"
	got, err := ReadCatalogs(text)
	if err != nil {
		t.Fatal(err)
	}
	want := Catalogs{
		Default: map[string]string{"react": "^19.0.0", "@putnami/web": "1.2.3"},
		Named: map[string]map[string]string{
			"framework": {"@putnami/application": "latest"},
			"legacy":    {"react": "^18.0.0", "@types/node": "20.0.0"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadCatalogs = %#v, want %#v", got, want)
	}
	if got, err := ReadCatalogs("packages: []\n"); err != nil || got.Default != nil || got.Named != nil {
		t.Fatalf("no catalog: %#v, %v", got, err)
	}
}

func TestAddCatalogEntriesAddsAfterTheLastEntryAndKeepsTheRest(t *testing.T) {
	text := "packages:\n  - apps/*\ncatalog:\n    react: ^19.0.0\n    '@putnami/web': 1.2.3 # pinned\n\n# overrides\noverrides:\n  foo: 1.0.0\n"
	got, err := AddCatalogEntries(text, []Seed{
		{Name: "@putnami/application", Version: "latest"},
		{Name: "@putnami/web", Version: "latest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "packages:\n  - apps/*\ncatalog:\n    react: ^19.0.0\n    '@putnami/web': 1.2.3 # pinned\n    '@putnami/application': latest\n\n# overrides\noverrides:\n  foo: 1.0.0\n"
	if got != want {
		t.Fatalf("AddCatalogEntries =\n%s\nwant\n%s", got, want)
	}
}

func TestAddCatalogEntriesCreatesMissingCatalogs(t *testing.T) {
	got, err := AddCatalogEntries("packages:\n  - apps/*", []Seed{
		{Name: "@putnami/web", Version: "latest"},
		{Catalog: "framework", Name: "@putnami/application", Version: "1.0.0"},
		{Catalog: "framework", Name: "@putnami/runtime", Version: "1.0.0"},
		{Catalog: "tools", Name: "@putnami/cli", Version: "latest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "packages:\n  - apps/*\ncatalog:\n  '@putnami/web': latest\ncatalogs:\n  framework:\n    '@putnami/application': 1.0.0\n    '@putnami/runtime': 1.0.0\n  tools:\n    '@putnami/cli': latest\n"
	if got != want {
		t.Fatalf("AddCatalogEntries =\n%s\nwant\n%s", got, want)
	}
	cats, err := ReadCatalogs(got)
	if err != nil {
		t.Fatal(err)
	}
	if cats.Named["framework"]["@putnami/runtime"] != "1.0.0" || cats.Default["@putnami/web"] != "latest" {
		t.Fatalf("read back %#v", cats)
	}
}

// A file that keeps its default catalog under catalogs.default gains a
// default entry there, never a second default catalog at the top level, which
// pnpm refuses.
func TestAddCatalogEntriesWritesTheDefaultCatalogWhereTheFileKeepsIt(t *testing.T) {
	text := "packages:\n  - apps/*\ncatalogs:\n  default:\n    react: ^19.0.0\n  tools:\n    vitest: ^3.0.0\n"
	got, err := AddCatalogEntries(text, []Seed{
		{Name: "@putnami/web", Version: "latest"},
		{Catalog: "default", Name: "@putnami/runtime", Version: "latest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "packages:\n  - apps/*\ncatalogs:\n  default:\n    react: ^19.0.0\n    '@putnami/web': latest\n    '@putnami/runtime': latest\n  tools:\n    vitest: ^3.0.0\n"
	if got != want {
		t.Fatalf("AddCatalogEntries =\n%s\nwant\n%s", got, want)
	}

	// An empty top-level catalog beside catalogs.default holds no entry: the
	// seed goes where the entries are.
	emptyTop := "catalog:\ncatalogs:\n  default:\n    react: ^19.0.0\n"
	got, err = AddCatalogEntries(emptyTop, []Seed{{Name: "@putnami/web", Version: "latest"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "catalog:\ncatalogs:\n  default:\n    react: ^19.0.0\n    '@putnami/web': latest\n"; got != want {
		t.Fatalf("AddCatalogEntries with an empty top-level catalog =\n%s\nwant\n%s", got, want)
	}

	top := "catalog:\n  react: ^19.0.0\n"
	got, err = AddCatalogEntries(top, []Seed{{Catalog: "default", Name: "@putnami/web", Version: "latest"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "catalog:\n  react: ^19.0.0\n  '@putnami/web': latest\n"; got != want {
		t.Fatalf("AddCatalogEntries with a top-level catalog =\n%s\nwant\n%s", got, want)
	}
}

func TestAddCatalogEntriesFillsAnEmptyFlowMappingAndRefusesAFullOne(t *testing.T) {
	got, err := AddCatalogEntries("catalog: {}\ncatalogs: {}\n", []Seed{{Name: "@putnami/web", Version: "latest"}, {Catalog: "f", Name: "x", Version: "1.0.0"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "catalog:\n  '@putnami/web': latest\ncatalogs:\n  f:\n    x: 1.0.0\n"; got != want {
		t.Fatalf("AddCatalogEntries =\n%s\nwant\n%s", got, want)
	}
	if _, err := AddCatalogEntries("catalog: {react: ^19}\n", []Seed{{Name: "@putnami/web", Version: "latest"}}); err == nil || !strings.Contains(err.Error(), "block mapping") {
		t.Fatalf("a full flow mapping: err = %v", err)
	}
}

func TestRenderScalarQuotesWhatYAMLWouldReadOtherwise(t *testing.T) {
	for in, want := range map[string]string{
		"apps/api":     "apps/api",
		"latest":       "latest",
		"^1.2.3":       "^1.2.3",
		"1.2.3":        "1.2.3",
		"1.2":          "'1.2'",
		"true":         "'true'",
		">=1.0.0":      "'>=1.0.0'",
		"@putnami/web": "'@putnami/web'",
		"it's":         "'it''s'",
		"a: b":         "'a: b'",
	} {
		if got := renderScalar(in); got != want {
			t.Errorf("renderScalar(%q) = %s, want %s", in, got, want)
		}
	}
}

func mustSetPackages(t *testing.T, text string, desired []string) string {
	t.Helper()
	got, err := SetPackages(text, desired)
	if err != nil {
		t.Fatalf("SetPackages(%q): %v", text, err)
	}
	return got
}

func TestSetPackagesKeepsTheCommentsOfTheListAndRefusesAShapeItCannotRead(t *testing.T) {
	got := mustSetPackages(t, "packages:\n  # apps\n  - apps/api\n  # libs\n  - packages/pricing\nonlyBuiltDependencies:\n  - esbuild\n", []string{"apps/api"})
	if want := "packages:\n  # apps\n  # libs\n  - apps/api\nonlyBuiltDependencies:\n  - esbuild\n"; got != want {
		t.Fatalf("SetPackages =\n%s\nwant\n%s", got, want)
	}
	for _, text := range []string{"packages: [\n  \"apps/*\",\n  \"packages/*\"\n]\ncatalog:\n  react: ^19\n", "packages: apps/*\n"} {
		if _, err := SetPackages(text, []string{"apps/web"}); err == nil {
			t.Errorf("SetPackages(%q) succeeded; want an error", text)
		}
	}
}

func TestSetCatalogEntryChangesTheVersionInPlace(t *testing.T) {
	text := "catalog:\n  react: ^19.0.0\n  \"@putnami/web\": latest # seeded\ncatalogs:\n  framework:\n    '@putnami/application': 1.0.0\n"
	got, found, err := SetCatalogEntry(text, "", "@putnami/web", "1.4.2")
	if err != nil || !found {
		t.Fatalf("SetCatalogEntry = %v, %v", found, err)
	}
	got, found, err = SetCatalogEntry(got, "framework", "@putnami/application", "1.4.2")
	if err != nil || !found {
		t.Fatalf("SetCatalogEntry named = %v, %v", found, err)
	}
	want := "catalog:\n  react: ^19.0.0\n  \"@putnami/web\": 1.4.2 # seeded\ncatalogs:\n  framework:\n    '@putnami/application': 1.4.2\n"
	if got != want {
		t.Fatalf("SetCatalogEntry =\n%s\nwant\n%s", got, want)
	}
	if same, found, err := SetCatalogEntry(got, "", "@putnami/missing", "1.0.0"); err != nil || found || same != got {
		t.Fatalf("a missing entry: %v, %v", found, err)
	}
	if _, _, err := SetCatalogEntry("catalog: {react: ^19}\n", "", "react", "^20"); err == nil {
		t.Fatal("a flow mapping was changed")
	}
}

func TestRemoveCatalogEntryDropsOnlyItsLine(t *testing.T) {
	text := "catalog:\n  react: ^19.0.0 # ui\n  zod: ^3.0.0\ncatalogs:\n  framework:\n    '@putnami/application': 1.0.0\n    '@putnami/web': 1.0.0\n"
	got, found, err := RemoveCatalogEntry(text, "", "react")
	if err != nil || !found {
		t.Fatalf("RemoveCatalogEntry = %v, %v", found, err)
	}
	got, found, err = RemoveCatalogEntry(got, "framework", "@putnami/web")
	if err != nil || !found {
		t.Fatalf("RemoveCatalogEntry named = %v, %v", found, err)
	}
	want := "catalog:\n  zod: ^3.0.0\ncatalogs:\n  framework:\n    '@putnami/application': 1.0.0\n"
	if got != want {
		t.Fatalf("RemoveCatalogEntry =\n%s\nwant\n%s", got, want)
	}
	if same, found, err := RemoveCatalogEntry(got, "", "missing"); err != nil || found || same != got {
		t.Fatalf("a missing entry: %v, %v", found, err)
	}
	if same, found, err := RemoveCatalogEntry(got, "other", "zod"); err != nil || found || same != got {
		t.Fatalf("a missing catalog: %v, %v", found, err)
	}
	if _, _, err := RemoveCatalogEntry("catalog: {react: ^19}\n", "", "react"); err == nil {
		t.Fatal("a flow mapping was changed")
	}
	if got, _, _ := RemoveCatalogEntry("packages:\n  - apps/*\ncatalog:\n  zod: ^3\n", "", "zod"); got != "packages:\n  - apps/*\n" {
		t.Fatalf("the last entry left its key:\n%s", got)
	}
	if got, _, _ := RemoveCatalogEntry("catalogs:\n  tools:\n    zod: ^3\nother: 1\n", "tools", "zod"); got != "other: 1\n" {
		t.Fatalf("the last named catalog left its keys:\n%s", got)
	}
}

func TestAddMappingEntry(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
		added          bool
	}{
		{"missing key", "packages:\n  - web\n", "packages:\n  - web\nallowBuilds:\n  bun: false\n", true},
		{"after the last entry", "allowBuilds:\n    esbuild: true # native\nx: 1\n", "allowBuilds:\n    esbuild: true # native\n    bun: false\nx: 1\n", true},
		{"empty flow", "allowBuilds: {}\n", "allowBuilds:\n  bun: false\n", true},
		{"kept", "allowBuilds:\n  bun: true\n", "allowBuilds:\n  bun: true\n", false},
	} {
		got, added, err := AddMappingEntry(tc.in, "allowBuilds", "bun", "false")
		if err != nil || got != tc.want || added != tc.added {
			t.Errorf("%s: AddMappingEntry = %q, %v, %v; want %q, %v", tc.name, got, added, err, tc.want, tc.added)
		}
	}
	if got, added, err := AddMappingEntry("allowBuilds: { esbuild: true } # native\n", "allowBuilds", "bun", "false"); err != nil || !added || got != "allowBuilds: { esbuild: true, bun: false } # native\n" {
		t.Errorf("flow mapping: AddMappingEntry = %q, %v, %v", got, added, err)
	}
	if got, _, err := AddMappingEntry("allowBuilds: { esbuild: true, }\n", "allowBuilds", "bun", "false"); err != nil || got != "allowBuilds: { esbuild: true, bun: false }\n" {
		t.Errorf("trailing comma: AddMappingEntry = %q, %v", got, err)
	}
	if got, err := List("onlyBuiltDependencies:\n  - esbuild\nignoredBuiltDependencies: [bun]\n", "ignoredBuiltDependencies"); err != nil || len(got) != 1 || got[0] != "bun" {
		t.Errorf("List = %v, %v; want [bun]", got, err)
	}
}

func TestAddListItemAppendsToTheListAndKeepsTheRest(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"block", "minimumReleaseAgeExclude:\n    - '@umami/react-zen'\n    - cn@0.2.6\n\noverrides:\n  a: 1.0.0\n",
			"minimumReleaseAgeExclude:\n    - '@umami/react-zen'\n    - cn@0.2.6\n    - '@putnami/*'\n\noverrides:\n  a: 1.0.0\n"},
		{"flow", "minimumReleaseAgeExclude: [cn@0.2.6]\n", "minimumReleaseAgeExclude: [cn@0.2.6, '@putnami/*']\n"},
		{"empty flow", "minimumReleaseAgeExclude: []\n", "minimumReleaseAgeExclude: ['@putnami/*']\n"},
		{"missing", "packages:\n  - apps/*\n", "packages:\n  - apps/*\nminimumReleaseAgeExclude:\n  - '@putnami/*'\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, added, err := AddListItem(tc.text, "minimumReleaseAgeExclude", "@putnami/*")
			if err != nil || !added || got != tc.want {
				t.Fatalf("AddListItem = %q, %v, %v; want %q", got, added, err, tc.want)
			}
			again, added, err := AddListItem(got, "minimumReleaseAgeExclude", "@putnami/*")
			if err != nil || added || again != got {
				t.Fatalf("a second AddListItem = %q, %v, %v; want it unchanged", again, added, err)
			}
		})
	}
}
