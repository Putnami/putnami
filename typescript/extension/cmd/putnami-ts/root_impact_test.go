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

// bunLockShares digests the share of each asked project in a lock, failing
// the test when the answer, or a project's share, is unattributed.
func bunLockShares(t *testing.T, lock string, projects []string) map[string]string {
	t.Helper()
	answer := shareBunLock(rootimpact.Share{Path: bunLockFile, Content: []byte(lock), Projects: projects})
	if answer.Unattributed != "" {
		t.Fatalf("shares unattributed: %s", answer.Unattributed)
	}
	digests := map[string]string{}
	for _, share := range answer.Shares {
		if share.Unattributed != "" {
			t.Fatalf("%s share unattributed: %s", share.Project, share.Unattributed)
		}
		digests[share.Project] = share.Digest
	}
	if len(digests) != len(projects) {
		t.Fatalf("shares = %+v, want one per project of %v", answer.Shares, projects)
	}
	return digests
}

// A project's share of bun.lock moves exactly when the root-impact comparison
// reaches it: an edit of its own entries, of an entry its closure installs, of
// the root workspace or of a member every package installs under moves it,
// and an edit of another project's entries or of a package nobody installs
// keeps it.
func TestShareBunLock_MovesExactlyWhenRootImpactReachesTheProject(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-bun-lock-share-moves-exactly-when-root-impact-reaches-the-project")
	edits := map[string]string{
		"layout only": strings.ReplaceAll(baseBunLock, "\n\n", "\n"),
		"a dependency added to api": strings.Replace(strings.Replace(baseBunLock, `"zod": "^4.0.0",`, `"zod": "^4.0.0", "nanoid": "^5.0.0",`, 1),
			`"zod": ["zod@4.0.0"`, `"nanoid": ["nanoid@5.0.0", "", {}, "sha512-n"], "zod": ["zod@4.0.0"`, 1),
		"an installed package moved":     strings.Replace(baseBunLock, `"sha512-z"`, `"sha512-y"`, 1),
		"a nested package moved":         strings.Replace(baseBunLock, `"scheduler@0.25.0", "", {}, "sha512-s"`, `"scheduler@0.25.1", "", {}, "sha512-u"`, 1),
		"a workspace dependency's entry": strings.Replace(baseBunLock, `"name": "@app/ui",`, `"name": "@app/ui", "version": "1.0.0",`, 1),
		"a package nobody installs":      strings.Replace(baseBunLock, `"typescript": ["typescript@6.0.2"`, `"left-pad": ["left-pad@1.3.0", "", {}, "sha512-l"], "typescript": ["typescript@6.0.2"`, 1),
		"a project added": strings.Replace(strings.Replace(baseBunLock, `"libs/ui": {`, `"libs/new": { "name": "@app/new", }, "libs/ui": {`, 1),
			`"@app/ui": ["@app/ui@workspace:libs/ui"],`, `"@app/new": ["@app/new@workspace:libs/new"], "@app/ui": ["@app/ui@workspace:libs/ui"],`, 1),
		"a root dev dependency": strings.Replace(baseBunLock, `"typescript": "^6.0.2",`, `"typescript": "^6.1.0",`, 1),
		"an override":           strings.Replace(baseBunLock, `"lockfileVersion": 1,`, `"lockfileVersion": 1, "overrides": { "zod": "4.0.1" },`, 1),
		"the lockfile version":  strings.Replace(baseBunLock, `"lockfileVersion": 1,`, `"lockfileVersion": 2,`, 1),
	}
	before := bunLockShares(t, baseBunLock, bunLockProjects)
	moved, kept := 0, 0
	for name, tree := range edits {
		t.Run(name, func(t *testing.T) {
			impact := compareBunLock(bunLockChange(tree))
			if impact.Unattributed != "" {
				t.Fatalf("root impact unattributed: %s", impact.Unattributed)
			}
			after := bunLockShares(t, tree, bunLockProjects)
			for _, project := range bunLockProjects {
				reached := slices.Contains(impact.Projects, project)
				if shareMoved := before[project] != after[project]; shareMoved != reached {
					t.Errorf("%s: share moved %t, root impact reaches it %t", project, shareMoved, reached)
				}
				if reached {
					moved++
				} else {
					kept++
				}
			}
		})
	}
	if moved == 0 || kept == 0 {
		t.Fatalf("the edits moved %d shares and kept %d; they must exercise both", moved, kept)
	}
}

// A share is a function of the lock's content: the order of its members, of
// its workspaces and packages, of the keys of a member's value, its layout and
// its trailing commas leave every digest as it is, run after run.
func TestShareBunLock_IsDeterministic(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-bun-lock-share-moves-exactly-when-root-impact-reaches-the-project")
	const withOverrides = `{"lockfileVersion": 1, "overrides": {"a": "1", "b": "2"},` + "\n"
	base := strings.Replace(baseBunLock, `{
  "lockfileVersion": 1,`, withOverrides, 1)
	reordered := `{
  "packages": {
    "zod": ["zod@4.0.0", "", {}, "sha512-z"],
    "typescript": ["typescript@6.0.2", "", {}, "sha512-t"],
    "react/scheduler": ["scheduler@0.25.0", "", {}, "sha512-s"],
    "react": ["react@19.0.0", "", { "dependencies": { "scheduler": "^0.25.0" } }, "sha512-r"],
    "@app/web": ["@app/web@workspace:apps/web"],
    "@app/ui": ["@app/ui@workspace:libs/ui"],
    "@app/api": ["@app/api@workspace:apps/api"]
  },
  "workspaces": {
    "libs/ui": { "name": "@app/ui" },
    "apps/web": { "name": "@app/web", "dependencies": { "@app/ui": "workspace:*", "react": "^19.0.0" } },
    "apps/api": { "name": "@app/api", "dependencies": { "zod": "^4.0.0" } },
    "": { "name": "root", "devDependencies": { "typescript": "^6.0.2" } }
  },
  "overrides": {"b": "2", "a": "1"},
  "lockfileVersion": 1
}`
	want := bunLockShares(t, base, bunLockProjects)
	for range 5 {
		if got := bunLockShares(t, base, bunLockProjects); !reflect.DeepEqual(got, want) {
			t.Fatalf("shares moved between runs: %v, then %v", want, got)
		}
	}
	if got := bunLockShares(t, reordered, bunLockProjects); !reflect.DeepEqual(got, want) {
		t.Fatalf("a reordered lock moved the shares: %v, want %v", got, want)
	}
	// A share reads nothing of the other asked projects: a project asked
	// alone gets the digest it gets among the others.
	for _, project := range bunLockProjects {
		if got := bunLockShares(t, base, []string{project}); got[project] != want[project] {
			t.Errorf("%s asked alone = %s, among the others %s", project, got[project], want[project])
		}
	}
	for project, digest := range want {
		for other, otherDigest := range want {
			if project != other && digest == otherDigest {
				t.Errorf("%s and %s share the digest %s although they install different entries", project, other, digest)
			}
		}
	}
}

// A lock that does not parse, or a member every package may not install
// under, keys every asked project on the whole file.
func TestShareBunLock_UnattributedKeysTheWholeFile(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-bun-lock-share-moves-exactly-when-root-impact-reaches-the-project")
	cases := map[string]struct {
		lock     string
		projects []string
		reason   string
	}{
		"a parse failure":   {lock: `{"lockfileVersion": `, projects: bunLockProjects, reason: "bun.lock does not parse: unexpected end of JSON input"},
		"an unknown member": {lock: strings.Replace(baseBunLock, `"lockfileVersion": 1,`, `"lockfileVersion": 1, "future": true,`, 1), projects: bunLockProjects, reason: `bun.lock: @putnami/typescript cannot tell which projects read "future"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			answer := shareBunLock(rootimpact.Share{Path: bunLockFile, Content: []byte(tc.lock), Projects: tc.projects})
			if answer.Path != bunLockFile || answer.Unattributed != tc.reason || len(answer.Shares) != 0 {
				t.Fatalf("answer = %+v, want unattributed %q and no share", answer, tc.reason)
			}
		})
	}
}

// An asked project the lock does not list as a workspace, the root project
// among them, keys itself alone on the whole file: every other asked project
// keeps the share it has when it is asked alone.
func TestShareBunLock_AnUnlistedProjectIsUnattributedAlone(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-bun-lock-share-moves-exactly-when-root-impact-reaches-the-project")
	alone := bunLockShares(t, baseBunLock, []string{"apps/api"})
	cases := map[string]struct {
		projects []string
		reason   string
	}{
		"an unlisted project": {projects: []string{"apps/api", "libs/gone"}, reason: "bun.lock lists no workspace at libs/gone"},
		"the root project":    {projects: []string{".", "apps/api"}, reason: "bun.lock lists no workspace at ."},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			answer := shareBunLock(rootimpact.Share{Path: bunLockFile, Content: []byte(baseBunLock), Projects: tc.projects})
			if answer.Unattributed != "" || len(answer.Shares) != 2 {
				t.Fatalf("answer = %+v, want one share per asked project", answer)
			}
			for _, share := range answer.Shares {
				switch share.Project {
				case "apps/api":
					if share.Digest != alone["apps/api"] || share.Unattributed != "" {
						t.Errorf("api share = %+v, want the digest %s it has alone", share, alone["apps/api"])
					}
				default:
					if share.Digest != "" || share.Unattributed != tc.reason {
						t.Errorf("%s share = %+v, want unattributed %q", share.Project, share, tc.reason)
					}
				}
			}
		})
	}
}

// layoutProjects are the projects of layoutBunLock.
var layoutProjects = []string{"apps/api", "apps/web"}

// layoutBunLock is a text bun.lock where web depends on local-lib, whose
// package entry is localLib, local-lib on lodash at the version lodash, and
// api on zod alone.
func layoutBunLock(localLib, lodash string) string {
	return `{
  "lockfileVersion": 1,
  "workspaces": {
    "": { "name": "root" },
    "apps/api": { "name": "@app/api", "dependencies": { "zod": "^4.0.0" } },
    "apps/web": { "name": "@app/web", "dependencies": { "local-lib": "^1.0.0" } },
  },
  "packages": {
    "@app/api": ["@app/api@workspace:apps/api"],
    "@app/web": ["@app/web@workspace:apps/web"],
    "local-lib": ` + localLib + `,
    "lodash": ["lodash@` + lodash + `", "", {}, "sha512-` + lodash + `"],
    "zod": ["zod@4.0.0", "", {}, "sha512-z"],
  }
}`
}

// localLibInfo is the info object of local-lib: it depends on lodash.
const localLibInfo = `{ "dependencies": { "lodash": "^4.17.0" } }`

// bunPackageLayouts are local-lib's entry in each layout Bun writes for a
// package that is not a workspace.
var bunPackageLayouts = map[string]string{
	"registry":        `["local-lib@1.0.0", "", ` + localLibInfo + `, "sha512-l"]`,
	"custom registry": `["local-lib@1.0.0", "https://registry.example.com/local-lib/-/local-lib-1.0.0.tgz", ` + localLibInfo + `, "sha512-l"]`,
	"file":            `["local-lib@file:../vendor/local-lib", ` + localLibInfo + `]`,
	"link":            `["local-lib@link:local-lib", ` + localLibInfo + `]`,
	"root":            `["local-lib@root:", ` + localLibInfo + `]`,
	"remote tarball":  `["local-lib@https://example.com/local-lib-1.0.0.tgz", ` + localLibInfo + `]`,
	"local tarball":   `["local-lib@../vendor/local-lib-1.0.0.tgz", ` + localLibInfo + `]`,
	"github":          `["local-lib@github:acme/local-lib#abc", ` + localLibInfo + `, "acme-local-lib-abc"]`,
	"git":             `["local-lib@git+ssh://git@github.com/acme/local-lib.git#4f2a", ` + localLibInfo + `, "4f2a"]`,
}

// A dependency of a package of any layout Bun writes is in the closure of
// the projects that install the package: a change of its entry reaches them,
// and them alone.
func TestCompareBunLock_FollowsEveryPackageLayout(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-typescript-extension-answers-root-impact")
	for name, entry := range bunPackageLayouts {
		t.Run(name, func(t *testing.T) {
			answer := compareBunLock(rootimpact.Change{
				Path: bunLockFile, Base: []byte(layoutBunLock(entry, "4.17.20")), BaseExists: true,
				Tree: []byte(layoutBunLock(entry, "4.17.21")), TreeExists: true, Projects: layoutProjects,
			})
			if answer.Unattributed != "" || !reflect.DeepEqual(answer.Projects, []string{"apps/web"}) {
				t.Fatalf("a dependency of local-lib moved: answer = %+v, want web alone", answer)
			}
		})
	}
}

// The share of a project moves when a dependency of a package of any layout
// Bun writes moves under it, as root impact reaches it, and the share of a
// project that does not install the package stays.
func TestShareBunLock_FollowsEveryPackageLayout(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-bun-lock-share-moves-exactly-when-root-impact-reaches-the-project")
	for name, entry := range bunPackageLayouts {
		t.Run(name, func(t *testing.T) {
			before := bunLockShares(t, layoutBunLock(entry, "4.17.20"), layoutProjects)
			after := bunLockShares(t, layoutBunLock(entry, "4.17.21"), layoutProjects)
			if before["apps/web"] == after["apps/web"] {
				t.Errorf("a dependency of local-lib moved and web's share did not")
			}
			if before["apps/api"] != after["apps/api"] {
				t.Errorf("a dependency of local-lib moved api's share, which does not install it")
			}
		})
	}
}

// unreadBunLocks are locks, at a lodash version, where web installs an entry
// whose layout the closure does not read.
var unreadBunLocks = map[string]func(lodash string) string{
	"five elements": func(lodash string) string {
		return layoutBunLock(`["local-lib@1.0.0", "", "", `+localLibInfo+`, "sha512-l"]`, lodash)
	},
	"a registry entry without its integrity": func(lodash string) string {
		return layoutBunLock(`["local-lib@1.0.0", "", `+localLibInfo+`]`, lodash)
	},
	"an ident alone": func(lodash string) string { return layoutBunLock(`["local-lib@file:../vendor/local-lib"]`, lodash) },
	"no ident":       func(lodash string) string { return layoutBunLock(`[1, `+localLibInfo+`]`, lodash) },
	"no array":       func(lodash string) string { return layoutBunLock(`{ "local-lib": "1.0.0" }`, lodash) },
	"an info object that does not decode": func(lodash string) string {
		return layoutBunLock(`["local-lib@file:../vendor/local-lib", { "dependencies": ["lodash"] }]`, lodash)
	},
	"a workspace package the lock lists no workspace for": func(lodash string) string {
		return layoutBunLock(`["local-lib@workspace:libs/gone"]`, lodash)
	},
	"a workspace package of two elements": func(lodash string) string {
		return layoutBunLock(`["local-lib@workspace:apps/api", {}]`, lodash)
	},
	"a workspace entry that does not decode": func(lodash string) string {
		return strings.Replace(layoutBunLock(`["local-lib@1.0.0", "", `+localLibInfo+`, "sha512-l"]`, lodash),
			`"dependencies": { "local-lib": "^1.0.0" }`, `"dependencies": ["local-lib"]`, 1)
	},
}

// An entry whose layout the closure does not read leaves its project
// unattributed, so it keys the whole file, and every change of the lock
// reaches it; a project that does not install the entry keeps its share and
// is reached as before.
func TestBunLock_AnEntryItCannotReadErrsWide(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "a-bun-lock-share-moves-exactly-when-root-impact-reaches-the-project")
	registry := layoutBunLock(bunPackageLayouts["registry"], "4.17.20")
	api := bunLockShares(t, registry, []string{"apps/api"})["apps/api"]
	for name, lock := range unreadBunLocks {
		t.Run(name, func(t *testing.T) {
			answer := shareBunLock(rootimpact.Share{Path: bunLockFile, Content: []byte(lock("4.17.20")), Projects: layoutProjects})
			if answer.Unattributed != "" || len(answer.Shares) != 2 {
				t.Fatalf("answer = %+v, want one share per asked project", answer)
			}
			if share := answer.Shares[0]; share.Project != "apps/api" || share.Digest != api {
				t.Errorf("api share = %+v, want the digest %s it has beside a readable local-lib", share, api)
			}
			if share := answer.Shares[1]; share.Project != "apps/web" || share.Digest != "" || share.Unattributed == "" {
				t.Errorf("web share = %+v, want it unattributed", share)
			}
			zodMoved := strings.Replace(lock("4.17.20"), `"zod@4.0.0", "", {}, "sha512-z"`, `"zod@4.0.1", "", {}, "sha512-y"`, 1)
			impact := compareBunLock(rootimpact.Change{
				Path: bunLockFile, Base: []byte(lock("4.17.20")), BaseExists: true, Tree: []byte(zodMoved), TreeExists: true, Projects: layoutProjects,
			})
			if impact.Unattributed != "" || !reflect.DeepEqual(impact.Projects, layoutProjects) {
				t.Errorf("api's zod moved: root impact = %+v, want api and web, whose closure it cannot read", impact)
			}
		})
	}
	reason := func() string {
		answer := shareBunLock(rootimpact.Share{Path: bunLockFile, Content: []byte(unreadBunLocks["five elements"]("4.17.20")), Projects: layoutProjects})
		return answer.Shares[1].Unattributed
	}
	if first := reason(); !strings.Contains(first, `"local-lib"`) || first != reason() {
		t.Errorf("web's reason = %q, want one that names local-lib, the same on each answer", first)
	}
}

// The reserved call answers through the protocol from the bytes the request
// carries, and the manifest lists exactly the files the extension shares out.
func TestHandleRootShare_AnswersTheReservedCall(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-typescript-extension-answers-root-share")
	m := loadExtensionManifest(t)
	if got, want := m.Workspace.RootShares, slices.Sorted(maps.Keys(typeScriptRootSharers)); !slices.Equal(got, want) {
		t.Fatalf("workspace.rootShares = %v, want the shared files %v", got, want)
	}
	t.Chdir(t.TempDir())
	var request bytes.Buffer
	asked := []string{"apps/api", "apps/web", "libs/gone", "libs/ui"}
	if err := wsproto.EncodeRootShareRequest(&request, wsproto.RootShareRequest{Extension: tsExtensionName, Files: []wsproto.RootShareQuery{
		{Path: bunLockFile, Content: []byte(baseBunLock), Projects: asked},
		{Path: "package.json", Content: []byte(`{"name":"root"}`), Projects: bunLockProjects},
	}}); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	handled, err := handleRootShare(wsproto.RootShareControlArgs(), &request, &stdout)
	if !handled || err != nil {
		t.Fatalf("handleRootShare = (%v, %v)", handled, err)
	}
	result, diags := wsproto.ParseAndValidateRootShareResult(stdout.Bytes())
	if len(diags) != 0 || result.Extension != tsExtensionName || len(result.Files) != 2 {
		t.Fatalf("result = %+v %v", result, diags)
	}
	want := bunLockShares(t, baseBunLock, bunLockProjects)
	for _, share := range result.Files[0].Shares {
		if share.Project == "libs/gone" {
			if share.Digest != "" || share.Unattributed != "bun.lock lists no workspace at libs/gone" {
				t.Errorf("unlisted share = %+v, want it unattributed", share)
			}
			continue
		}
		if want[share.Project] != share.Digest {
			t.Errorf("%s share = %s, want %s", share.Project, share.Digest, want[share.Project])
		}
	}
	if !strings.Contains(result.Files[1].Unattributed, "does not share out package.json") {
		t.Errorf("package.json answer = %+v, want it unattributed", result.Files[1])
	}
	if handled, err := handleRootShare(wsproto.RootImpactControlArgs(), strings.NewReader(""), &stdout); handled || err != nil {
		t.Fatalf("handleRootShare claimed the root-impact call: (%v, %v)", handled, err)
	}
	if handled, err := handleRootImpact(wsproto.RootShareControlArgs(), strings.NewReader(""), &stdout); handled || err != nil {
		t.Fatalf("handleRootImpact claimed the root-share call: (%v, %v)", handled, err)
	}
}
