package versionpins

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
)

const versionPinsFeature = "tooling/development-verbs"

// pinWorkspace writes each file under a fresh root and returns the root.
func pinWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rel, contents := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func buildPins(t *testing.T, root string) (VersionPinsReport, error) {
	t.Helper()
	return Check(nil, root)
}

// wantOneConflict asserts the step failed on exactly one pin, of kind and
// name, naming every place and version of want.
func wantOneConflict(t *testing.T, report VersionPinsReport, err error, kind, name string, want []VersionPin) {
	t.Helper()
	if err == nil {
		t.Fatalf("disagreeing pins passed: %+v", report)
	}
	if !errors.Is(err, protocolcli.ErrInvalidConfig) {
		t.Errorf("error class = %v, want invalid config", err)
	}
	if len(report.Conflicts) != 1 {
		t.Fatalf("conflicts = %+v, want one", report.Conflicts)
	}
	got := report.Conflicts[0]
	if got.Kind != kind || got.Name != name || !reflect.DeepEqual(got.Sites, want) {
		t.Errorf("conflict = %+v, want %s %s at %+v", got, kind, name, want)
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != ErrorCodeVersionPinsDisagree {
		t.Errorf("diagnostics = %+v, want one %s", report.Diagnostics, ErrorCodeVersionPinsDisagree)
	}
	for _, site := range want {
		if !strings.Contains(err.Error(), site.place()+" pins "+site.Version) {
			t.Errorf("failure %q does not name %s pins %s", err, site.place(), site.Version)
		}
	}
}

func TestAnExtensionPinThatDiffersFromTheLockFails(t *testing.T) {
	spectest.Proves(t, versionPinsFeature, "version-pins-agree", "an-extension-pin-that-differs-from-the-lock-fails")
	root := pinWorkspace(t, map[string]string{
		"putnami.workspace.json": `{"name":"w","extensions":{"@putnami/go":"0.6.3-20261211102706-996340e23","@putnami/sdd":"0.7.0-20261211132857-01acf1003","@putnami/cloud":"latest","/local/ext":""},` +
			`"templates":["@putnami/go-library:1.2.0","@putnami/web-app"]}`,
		"putnami.lock.json": `{"version":5,"extensions":{"@putnami/go":{"version":"0.6.3-20261209155402-4bc47363c"},"@putnami/sdd":{"version":"0.7.0-20261211132857-01acf1003"},"@putnami/cloud":{"version":"0.6.3-1"}},` +
			`"templates":{"@putnami/go-library":{"version":"1.2.0"}}}`,
	})
	report, err := buildPins(t, root)
	wantOneConflict(t, report, err, VersionPinExtension, "@putnami/go", []VersionPin{
		{File: "putnami.lock.json", Where: "extensions", Version: "0.6.3-20261209155402-4bc47363c"},
		{File: "putnami.workspace.json", Where: "extensions", Version: "0.6.3-20261211102706-996340e23"},
	})
}

func TestATemplatePinThatDiffersFromTheLockFails(t *testing.T) {
	spectest.Proves(t, versionPinsFeature, "version-pins-agree", "an-extension-pin-that-differs-from-the-lock-fails")
	root := pinWorkspace(t, map[string]string{
		"putnami.workspace.json": `{"name":"w","templates":["@putnami/go-library:1.2.0"]}`,
		"putnami.lock.json":      `{"version":5,"extensions":{},"templates":{"@putnami/go-library":{"version":"1.3.0"}}}`,
	})
	report, err := buildPins(t, root)
	wantOneConflict(t, report, err, VersionPinTemplate, "@putnami/go-library", []VersionPin{
		{File: "putnami.lock.json", Where: "templates", Version: "1.3.0"},
		{File: "putnami.workspace.json", Where: "templates", Version: "1.2.0"},
	})
}

func TestAnNPMPackagePinnedTwiceFails(t *testing.T) {
	spectest.Proves(t, versionPinsFeature, "version-pins-agree", "an-npm-package-pinned-twice-fails")
	root := pinWorkspace(t, map[string]string{
		"package.json": `{"name":"root","workspaces":["apps/*"],"catalog":{"@putnami/client":"0.7.0-20261210143623-8894c6c70","@putnami/web":"0.7.0-20261210143623-8894c6c70","react":"19.0.0"},` +
			`"overrides":{"@putnami/client":"catalog:"},"devDependencies":{"@putnami/runtime":"^0.7.0"}}`,
		"apps/web/package.json":                  `{"dependencies":{"@putnami/client":"0.7.0-20261211102706-996340e23","@putnami/web":"catalog:","@putnami/ui":"workspace:*"}}`,
		"apps/web/node_modules/x/package.json":   `{"dependencies":{"@putnami/client":"0.1.0"}}`,
		"apps/web/testdata/fixture/package.json": `{"dependencies":{"@putnami/client":"0.2.0"}}`,
	})
	report, err := buildPins(t, root)
	wantOneConflict(t, report, err, VersionPinNPM, "@putnami/client", []VersionPin{
		{File: "apps/web/package.json", Where: "dependencies", Version: "0.7.0-20261211102706-996340e23"},
		{File: "package.json", Where: "catalog", Version: "0.7.0-20261210143623-8894c6c70"},
	})
}

func TestAGoModReplaceThatDiffersFromGoWorkFails(t *testing.T) {
	spectest.Proves(t, versionPinsFeature, "version-pins-agree", "a-go-mod-replace-that-differs-from-go-work-fails")
	root := pinWorkspace(t, map[string]string{
		"go.work": "go 1.26\n\nuse (\n\t./svc\n\t./lib // a library\n)\n\nreplace go.putnami.dev/app => go.putnami.dev/app v0.6.3-20261210141811-04ada4a6c\n\n" +
			"replace (\n\tgo.putnami.dev/http => go.putnami.dev/http v0.6.3-20261210141811-04ada4a6c\n\tgo.example.com/own => ./own\n)\n",
		"svc/go.mod": "module example.com/svc\n\ngo 1.26\n\nrequire go.putnami.dev/app v0.6.3-20261101000000-aaaaaaaaa\n\n" +
			"replace go.putnami.dev/app => go.putnami.dev/app v0.6.3-20261209155402-4bc47363c\n",
		"lib/go.mod": "module example.com/lib\n\ngo 1.26\n\nrequire go.putnami.dev/http v0.6.0\n\nreplace go.putnami.dev/http => ../http\n",
		// A module go.work does not use is not this workspace's pin.
		"tools/go.mod": "module example.com/tools\n\nreplace go.putnami.dev/http => go.putnami.dev/http v0.1.0\n",
	})
	report, err := buildPins(t, root)
	wantOneConflict(t, report, err, VersionPinGo, "go.putnami.dev/app", []VersionPin{
		{File: "go.work", Where: "replace", Version: "v0.6.3-20261210141811-04ada4a6c"},
		{File: "svc/go.mod", Where: "replace", Version: "v0.6.3-20261209155402-4bc47363c"},
	})
}

func TestAlignedAndSourcePinsPass(t *testing.T) {
	spectest.Proves(t, versionPinsFeature, "version-pins-agree", "aligned-and-source-pins-pass")
	for name, files := range map[string]map[string]string{
		"aligned": {
			"putnami.workspace.json": `{"name":"w","extensions":{"@putnami/go":"v0.6.3","@putnami/sdd":"0.7.0-20261211132857-01acf1003"},"templates":["@putnami/go-library:1.2"]}`,
			"putnami.lock.json":      `{"version":5,"extensions":{"@putnami/go":{"version":"0.6.3"},"@putnami/sdd":{"version":"0.7.0-20261211132857-01acf1003"}},"templates":{"@putnami/go-library":{"version":"1.2.0"}}}`,
			// Two packages at two builds: a channel resolves each on its own.
			"package.json":     `{"catalog":{"@putnami/client":"0.7.0-20261210143623-8894c6c70","@putnami/runtime":"0.7.0-20261210141811-04ada4a6c"}}`,
			"app/package.json": `{"dependencies":{"@putnami/client":"0.7.0-20261210143623-8894c6c70"}}`,
			"go.work":          "use ./svc\nreplace go.putnami.dev/app => go.putnami.dev/app v0.6.3-1\n",
			// A require that differs from the replace is not a pin.
			"svc/go.mod": "module example.com/svc\nrequire go.putnami.dev/app v0.6.0\nreplace go.putnami.dev/app => go.putnami.dev/app v0.6.3-1\n",
		},
		"source workspace": {
			"putnami.workspace.json":    `{"name":"w","extensions":["/go/extension","/tooling/sdd-extension"]}`,
			"putnami.lock.json":         `{"version":5,"cli":{"source":"workspace"},"extensions":{},"templates":{}}`,
			"package.json":              `{"workspaces":["typescript/*"],"dependencies":{"@putnami/runtime":"workspace:*"}}`,
			"typescript/a/package.json": `{"name":"@putnami/a","version":"0.7.0","dependencies":{"@putnami/runtime":"workspace:*"}}`,
			"go.work":                   "use ./go/app\n",
			"go/app/go.mod":             "module go.putnami.dev/app\nreplace go.putnami.dev/http => ../http\n",
		},
		// npm and Bun read a version with fewer than three parts as a range.
		"short npm versions are ranges": {
			"package.json":     `{"catalog":{"@putnami/web":"0.7"}}`,
			"app/package.json": `{"dependencies":{"@putnami/web":"0.7.3"}}`,
			"lib/package.json": `{"dependencies":{"@putnami/web":"1"}}`,
		},
		// The last entry for a template declares it: an unpinned one pins nothing.
		"a later unpinned template entry": {
			"putnami.workspace.json": `{"name":"w","templates":["@putnami/go-library:1.2.0","@putnami/go-library"]}`,
			"putnami.lock.json":      `{"version":5,"extensions":{},"templates":{"@putnami/go-library":{"version":"1.3.0"}}}`,
		},
		"pin the lock does not record yet": {
			"putnami.workspace.json": `{"name":"w","extensions":{"@putnami/go":"0.6.3"}}`,
		},
		"empty": {},
	} {
		t.Run(name, func(t *testing.T) {
			report, err := buildPins(t, pinWorkspace(t, files))
			if err != nil || len(report.Conflicts) != 0 || len(report.Diagnostics) != 0 {
				t.Fatalf("pins that agree failed: %v (%+v)", err, report)
			}
		})
	}
}

func TestTheFailureNamesPutnamiUpgrade(t *testing.T) {
	spectest.Proves(t, versionPinsFeature, "version-pins-agree", "the-failure-names-putnami-upgrade")
	root := pinWorkspace(t, map[string]string{
		"package.json":     `{"dependencies":{"@putnami/web":"1.0.0"}}`,
		"app/package.json": `{"dependencies":{"@putnami/web":"1.0.1"}}`,
	})
	report, err := buildPins(t, root)
	if err == nil {
		t.Fatal("disagreeing pins passed")
	}
	const rule = "Pins move only through `putnami upgrade`"
	const step = "reference @putnami/web with `catalog:` in the other manifests"
	for _, want := range []string{rule, step} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("failure %q does not say %q", err, want)
		}
		if len(report.Diagnostics) != 1 || !strings.Contains(report.Diagnostics[0].Message, want) {
			t.Errorf("diagnostics = %+v, want one that says %q", report.Diagnostics, want)
		}
	}
}

// Each kind of pin names the step that aligns it: upgrade moves only the
// workspace file with the lock, the root package.json and go.work.
func TestEachKindOfPinNamesTheStepThatAlignsIt(t *testing.T) {
	spectest.Proves(t, versionPinsFeature, "version-pins-agree", "the-failure-names-putnami-upgrade")
	for kind, want := range map[string]string{
		VersionPinExtension: "putnami extensions install @putnami/go@<version>",
		VersionPinTemplate:  "putnami templates update",
		VersionPinNPM:       "with `catalog:`",
		VersionPinGo:        "drop the replace of @putnami/go from each go.mod",
	} {
		if got := versionPinRemedy(kind, "@putnami/go"); !strings.HasPrefix(got, VersionPinsRule) || !strings.Contains(got, want) {
			t.Errorf("remedy of %s = %q, want the rule then %q", kind, got, want)
		}
	}
}

// A manifest that names a package of the scope and does not parse fails
// naming it, without the upgrade rule: no pin disagrees. One that names none
// holds no pin and passes.
func TestAnUnparsableManifestFailsOnlyWhenItHoldsAPin(t *testing.T) {
	root := pinWorkspace(t, map[string]string{
		"app/package.json":     `{"dependencies":{"@putnami/web":"1.0.0"`,
		"fixture/package.json": `{"dependencies":`,
	})
	report, err := buildPins(t, root)
	if err == nil || len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != ErrorCodeVersionPinsUnreadable ||
		report.Diagnostics[0].Field != "app/package.json" {
		t.Fatalf("an unparsable manifest: err = %v, diagnostics = %+v, want one %s on app/package.json", err, report.Diagnostics, ErrorCodeVersionPinsUnreadable)
	}
	if strings.Contains(err.Error(), VersionPinsRule) {
		t.Errorf("failure %q names the upgrade rule, but no pin disagrees", err)
	}
}

func TestParseGoDirectivesReadsBothForms(t *testing.T) {
	uses, replaces := parseGoDirectives("use ./a\nuse (\n  ./b\n  \"./c\"\n)\nreplace x v1 => y v2\nreplace (\n x => ./x\n z => z v3 // pinned\n)\n")
	if want := []string{"./a", "./b", "./c"}; !reflect.DeepEqual(uses, want) {
		t.Errorf("uses = %v, want %v", uses, want)
	}
	if want := []goReplace{{"x", "v2"}, {"z", "v3"}}; !reflect.DeepEqual(replaces, want) {
		t.Errorf("replaces = %v, want %v", replaces, want)
	}
}
