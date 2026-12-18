package bunlock

import (
	"slices"
	"testing"
)

func packageStrings(t *testing.T, file, text string) []string {
	t.Helper()
	pkgs, err := ForeignPackages(file, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(pkgs))
	for i, pkg := range pkgs {
		out[i] = pkg.String()
	}
	return out
}

func TestPNPMPackagesReadsEachLockfileVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"9": {`lockfileVersion: '9.0'

importers:

  .:
    dependencies:
      '@a/b':
        specifier: ^1.0.0
        version: 1.0.0

packages:

  '@a/b@1.0.0':
    resolution: {integrity: sha512-x}

  is-odd@3.0.0:
    resolution: {integrity: sha512-y}

snapshots:

  is-odd@3.0.0(peer@1.0.0): {}
`, []string{"@a/b@1.0.0", "is-odd@3.0.0"}},
		"6": {`lockfileVersion: '6.0'

packages:

  /@a/b@1.0.0(react@18.0.0):
    resolution: {integrity: sha512-x}
    dev: false

  /is-odd@3.0.0:
    resolution: {integrity: sha512-y}

  github.com/a/dep/abc:
    resolution: {tarball: https://codeload.github.com/a/dep/tar.gz/abc}
    name: dep
    version: 1.0.0
`, []string{"@a/b@1.0.0", "dep@github.com/a/dep/abc", "is-odd@3.0.0"}},
		"5": {`lockfileVersion: 5.4

packages:

  /@a/b/1.0.0_react@18.0.0:
    resolution: {integrity: sha512-x}

  /is-odd/3.0.0:
    resolution: {integrity: sha512-y}
`, []string{"@a/b@1.0.0", "is-odd@3.0.0"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := packageStrings(t, PNPMLock, tc.text); !slices.Equal(got, tc.want) {
				t.Fatalf("packages = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNPMPackagesReadsPackagesAndTheVersion1Tree(t *testing.T) {
	v3 := `{"lockfileVersion": 3, "packages": {
  "": {"name": "web"},
  "node_modules/is-odd": {"version": "3.0.0"},
  "node_modules/is-odd/node_modules/is-number": {"version": "6.0.0"},
  "node_modules/cjs": {"name": "string-width", "version": "4.2.3"},
  "node_modules/web-lib": {"resolved": "libs/web-lib", "link": true},
  "libs/web-lib": {"version": "1.0.0"}
}}`
	if got, want := packageStrings(t, NPMLock, v3), []string{"is-number@6.0.0", "is-odd@3.0.0", "string-width@4.2.3"}; !slices.Equal(got, want) {
		t.Fatalf("lockfile 3 packages = %v, want %v", got, want)
	}
	v1 := `{"lockfileVersion": 1, "dependencies": {
  "is-odd": {"version": "3.0.0", "dependencies": {"is-number": {"version": "6.0.0"}}},
  "cjs": {"version": "npm:@a/string-width@4.2.3"},
  "local": {"version": "file:../local"}
}}`
	if got, want := packageStrings(t, NPMShrinkwrap, v1), []string{"@a/string-width@4.2.3", "is-number@6.0.0", "is-odd@3.0.0"}; !slices.Equal(got, want) {
		t.Fatalf("lockfile 1 packages = %v, want %v", got, want)
	}
}

func TestYarnPackagesReadsYarn1AndBerry(t *testing.T) {
	classic := `# yarn lockfile v1


"@a/b@^1.0.0", "@a/b@^1.1.0":
  version "1.1.0"
  resolved "https://registry.yarnpkg.com/@a/b/-/b-1.1.0.tgz"

cjs@npm:string-width@^4.2.0:
  version "4.2.3"

is-odd@^3.0.0:
  version "3.0.0"
  dependencies:
    is-number "^6.0.0"
`
	if got, want := packageStrings(t, YarnLock, classic), []string{"@a/b@1.1.0", "is-odd@3.0.0", "string-width@4.2.3"}; !slices.Equal(got, want) {
		t.Fatalf("Yarn 1 packages = %v, want %v", got, want)
	}
	berry := `__metadata:
  version: 8
  cacheKey: 10c0

"@a/b@npm:^1.0.0":
  version: 1.1.0
  resolution: "@a/b@npm:1.1.0"

"web@workspace:.":
  version: 0.0.0-use.local
  resolution: "web@workspace:."

"lib@workspace:libs/lib":
  version: 0.0.0-use.local
`
	if got, want := packageStrings(t, YarnLock, berry), []string{"@a/b@1.1.0"}; !slices.Equal(got, want) {
		t.Fatalf("Yarn 2 packages = %v, want %v", got, want)
	}
}

func TestUnmappedListsWhatTheMigratedLockLacks(t *testing.T) {
	migrated, err := Parse([]byte(`{"workspaces": {"": {"name": "web"}}, "packages": {
  "is-odd": ["is-odd@3.0.0", "", {}, "sha"],
  "dep": ["dep@github:a/dep#abc", {}, "abc"],
}}`))
	if err != nil {
		t.Fatal(err)
	}
	foreign := []Package{
		{Name: "is-odd", Version: "3.0.0"},
		{Name: "is-number", Version: "6.0.0"},
		{Name: "dep", Version: "https://codeload.github.com/a/dep/tar.gz/abc"},
		{Name: "gone", Version: "git+ssh://x/gone.git"},
		// npm gives a Git dependency its manifest version.
		{Name: "dep", Version: "1.0.0"},
	}
	var got []string
	for _, pkg := range Unmapped(foreign, migrated) {
		got = append(got, pkg.String())
	}
	if want := []string{"is-number@6.0.0", "gone@git+ssh://x/gone.git"}; !slices.Equal(got, want) {
		t.Fatalf("Unmapped = %v, want %v", got, want)
	}
}
