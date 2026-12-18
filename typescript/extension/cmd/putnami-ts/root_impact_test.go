package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/rootimpact"
)

// baseBunLock is a text bun.lock of three workspaces: web depends on ui and
// on react, api on zod, and ui on nothing; react nests its own scheduler.
const baseBunLock = `{
  "lockfileVersion": 1,
  "workspaces": {
    "": {
      "name": "root",
      "devDependencies": {
        "typescript": "^6.0.2",
      },
    },
    "apps/api": {
      "name": "@app/api",
      "dependencies": {
        "zod": "^4.0.0",
      },
    },
    "apps/web": {
      "name": "@app/web",
      "dependencies": {
        "@app/ui": "workspace:*",
        "react": "^19.0.0",
      },
    },
    "libs/ui": {
      "name": "@app/ui",
    },
  },
  "packages": {
    "@app/api": ["@app/api@workspace:apps/api"],

    "@app/ui": ["@app/ui@workspace:libs/ui"],

    "@app/web": ["@app/web@workspace:apps/web"],

    "react": ["react@19.0.0", "", { "dependencies": { "scheduler": "^0.25.0" } }, "sha512-r"],

    "react/scheduler": ["scheduler@0.25.0", "", {}, "sha512-s"],

    "typescript": ["typescript@6.0.2", "", {}, "sha512-t"],

    "zod": ["zod@4.0.0", "", {}, "sha512-z"],
  }
}
`

var bunLockProjects = []string{"apps/api", "apps/web", "libs/ui"}

func bunLockChange(tree string) rootimpact.Change {
	return rootimpact.Change{Path: bunLockFile, Base: []byte(baseBunLock), BaseExists: true, Tree: []byte(tree), TreeExists: true, Projects: bunLockProjects}
}

func TestCompareBunLock_ReachesTheProjectsWhoseEntriesMoved(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-typescript-extension-answers-root-impact")
	cases := map[string]struct {
		tree         string
		reached      []string
		unattributed string
	}{
		"layout only": {tree: strings.ReplaceAll(baseBunLock, "\n\n", "\n")},
		"a dependency added to api": {
			tree: strings.Replace(strings.Replace(baseBunLock, `"zod": "^4.0.0",`, `"zod": "^4.0.0", "nanoid": "^5.0.0",`, 1),
				`"zod": ["zod@4.0.0"`, `"nanoid": ["nanoid@5.0.0", "", {}, "sha512-n"], "zod": ["zod@4.0.0"`, 1),
			reached: []string{"apps/api"},
		},
		"a nested package moved": {
			tree:    strings.Replace(baseBunLock, `"scheduler@0.25.0", "", {}, "sha512-s"`, `"scheduler@0.25.1", "", {}, "sha512-u"`, 1),
			reached: []string{"apps/web"},
		},
		"a workspace dependency's entry moved": {
			tree:    strings.Replace(baseBunLock, `"name": "@app/ui",`, `"name": "@app/ui", "version": "1.0.0",`, 1),
			reached: []string{"apps/web", "libs/ui"},
		},
		"a project added": {
			tree: strings.Replace(strings.Replace(baseBunLock, `"libs/ui": {`, `"libs/new": { "name": "@app/new", }, "libs/ui": {`, 1),
				`"@app/ui": ["@app/ui@workspace:libs/ui"],`, `"@app/new": ["@app/new@workspace:libs/new"], "@app/ui": ["@app/ui@workspace:libs/ui"],`, 1),
		},
		"a root dev dependency": {
			tree:    strings.Replace(baseBunLock, `"typescript": "^6.0.2",`, `"typescript": "^6.1.0",`, 1),
			reached: bunLockProjects,
		},
		"an override": {
			tree:    strings.Replace(baseBunLock, `"lockfileVersion": 1,`, `"lockfileVersion": 1, "overrides": { "zod": "4.0.1" },`, 1),
			reached: bunLockProjects,
		},
		"an unknown member": {
			tree:         strings.Replace(baseBunLock, `"lockfileVersion": 1,`, `"lockfileVersion": 1, "future": true,`, 1),
			unattributed: `bun.lock: "future" changed, and @putnami/typescript cannot tell which projects read it`,
		},
		"a parse failure": {tree: `{"lockfileVersion": `, unattributed: "bun.lock does not parse: unexpected end of JSON input"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			answer := compareBunLock(bunLockChange(tc.tree))
			if answer.Unattributed != tc.unattributed || !reflect.DeepEqual(answer.Projects, tc.reached) {
				t.Fatalf("answer = %+v, want projects %v, unattributed %q", answer, tc.reached, tc.unattributed)
			}
		})
	}
	added := bunLockChange(strings.Replace(baseBunLock, `"libs/ui": {`, `"libs/new": { "name": "@app/new", }, "libs/ui": {`, 1))
	added.Projects = append(added.Projects, "libs/new")
	if answer := compareBunLock(added); !reflect.DeepEqual(answer.Projects, []string{"libs/new"}) {
		t.Fatalf("an added workspace reached %v, want itself alone", answer.Projects)
	}
}

func TestCompareRootPackageJSON_AttributesEachMember(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-typescript-extension-answers-root-impact")
	base := `{"name":"root","private":true,"workspaces":["apps/*","libs/ui"],"devDependencies":{"typescript":"^6.0.2"}}`
	cases := map[string]struct {
		tree         string
		reached      []string
		unattributed string
	}{
		"metadata":           {tree: `{"name":"root2","private":true,"workspaces":["apps/*","libs/ui"],"devDependencies":{"typescript":"^6.0.2"}}`},
		"a workspace added":  {tree: `{"name":"root","private":true,"workspaces":["apps/*","libs/ui","libs/new"],"devDependencies":{"typescript":"^6.0.2"}}`, reached: []string{"libs/new"}},
		"a pattern removed":  {tree: `{"name":"root","private":true,"workspaces":["libs/ui"],"devDependencies":{"typescript":"^6.0.2"}}`, reached: []string{"apps/api", "apps/web", "libs/new", "libs/ui"}},
		"a spanning pattern": {tree: `{"name":"root","private":true,"workspaces":["apps/*","libs/ui","tools/**"],"devDependencies":{"typescript":"^6.0.2"}}`, reached: []string{"apps/api", "apps/web", "libs/new", "libs/ui"}},
		"a dev dependency":   {tree: `{"name":"root","private":true,"workspaces":["apps/*","libs/ui"],"devDependencies":{"typescript":"^6.1.0"}}`, reached: []string{"apps/api", "apps/web", "libs/new", "libs/ui"}},
		"an unknown member":  {tree: `{"name":"root","private":true,"workspaces":["apps/*","libs/ui"],"devDependencies":{"typescript":"^6.0.2"},"pnpm":{}}`, unattributed: `package.json: "pnpm" changed, and @putnami/typescript cannot tell which projects read it`},
		"a parse failure":    {tree: `{`, unattributed: "package.json does not parse: unexpected end of JSON input"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			answer := compareRootPackageJSON(rootimpact.Change{
				Path: "package.json", Base: []byte(base), BaseExists: true, Tree: []byte(tc.tree), TreeExists: true,
				Projects: []string{"apps/api", "apps/web", "libs/new", "libs/ui"},
			})
			if answer.Unattributed != tc.unattributed || !reflect.DeepEqual(answer.Projects, tc.reached) {
				t.Fatalf("answer = %+v, want projects %v, unattributed %q", answer, tc.reached, tc.unattributed)
			}
		})
	}
	root := compareRootPackageJSON(rootimpact.Change{
		Path: "package.json", Base: []byte(`{"name":"a"}`), BaseExists: true, Tree: []byte(`{"name":"b"}`), TreeExists: true, Projects: []string{"."},
	})
	if !reflect.DeepEqual(root.Projects, []string{"."}) {
		t.Fatalf("the root project's own manifest changed and it was not reached: %+v", root)
	}
}

// The reserved call answers through the protocol, reading each file from the
// working directory, and the manifest lists exactly the files it compares.
func TestHandleRootImpact_AnswersTheReservedCall(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-typescript-extension-answers-root-impact")
	m := loadExtensionManifest(t)
	if got, want := m.Workspace.RootImpact, slices.Sorted(maps.Keys(typeScriptRootComparers)); !slices.Equal(got, want) {
		t.Fatalf("workspace.rootImpact = %v, want the compared files %v", got, want)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, bunLockFile), []byte(strings.Replace(baseBunLock, `"sha512-z"`, `"sha512-y"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	var request bytes.Buffer
	if err := wsproto.EncodeRootImpactRequest(&request, wsproto.RootImpactRequest{Extension: tsExtensionName, Files: []wsproto.RootImpactQuery{
		{Path: bunLockFile, Base: []byte(baseBunLock), Projects: bunLockProjects},
	}}); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	handled, err := handleRootImpact(wsproto.RootImpactControlArgs(), &request, &stdout)
	if !handled || err != nil {
		t.Fatalf("handleRootImpact = (%v, %v)", handled, err)
	}
	result, diags := wsproto.ParseAndValidateRootImpactResult(stdout.Bytes())
	if len(diags) != 0 || !reflect.DeepEqual(result.Files[0].Projects, []string{"apps/api"}) {
		t.Fatalf("result = %+v %v, want api alone", result, diags)
	}
	if handled, err := handleRootImpact(wsproto.ProbeControlArgs(), strings.NewReader(""), &stdout); handled || err != nil {
		t.Fatalf("handleRootImpact claimed the probe call: (%v, %v)", handled, err)
	}
}
