package main

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/rootshare"
)

// baseGoWork is a go.work that uses app and core.
const baseGoWork = "go 1.26\n\nuse (\n\t./app\n\t./core\n)\n"

// goWorkProjects are the modules the go.work share tests ask: app and core,
// which baseGoWork uses, and tool, which it does not.
var goWorkProjects = []string{"app", "core", "tool"}

// goWorkShares answers the share of each project of goWorkProjects in the
// go.work content, failing on an unattributed answer.
func goWorkShares(t *testing.T, content string) map[string]string {
	t.Helper()
	answer := shareGoWork(rootshare.Share{Path: goWorkFile, Content: []byte(content), Projects: goWorkProjects})
	if answer.Unattributed != "" {
		t.Fatalf("go.work share unattributed: %s", answer.Unattributed)
	}
	digests := map[string]string{}
	for _, share := range answer.Shares {
		if share.Unattributed != "" || share.Digest == "" {
			t.Fatalf("share %+v, want a digest", share)
		}
		digests[share.Project] = share.Digest
	}
	if len(digests) != len(goWorkProjects) {
		t.Fatalf("shares = %v, want one per project of %v", digests, goWorkProjects)
	}
	return digests
}

// A module's share of go.work holds the go version, the toolchain, the
// godebug settings, the replaces, the uses outside the workspace root and its
// own use entry: an edit of one of them moves exactly the shares that hold it,
// and a use added or removed for another module of the workspace, a comment
// or the layout keeps the share.
func TestShareGoWork_HoldsTheSettingsTheReplacesAndTheModulesOwnUse(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "task-inputs", "a-go-work-share-holds-the-settings-the-replaces-and-the-modules-own-use")
	cases := map[string]struct {
		tree  string
		moved []string
	}{
		"layout and comments":    {tree: "// The workspace.\ngo 1.26\n\nuse ./core // the core\nuse ./app\n"},
		"a use for another":      {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t./other\n)\n"},
		"a use spelled bare":     {tree: "go 1.26\n\nuse (\n\tapp\n\tcore/\n)\n"},
		"a use for a module":     {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t./tool\n)\n", moved: []string{"tool"}},
		"a use removed":          {tree: "go 1.26\n\nuse ./app\n", moved: []string{"core"}},
		"the go version":         {tree: "go 1.27\n\nuse (\n\t./app\n\t./core\n)\n", moved: goWorkProjects},
		"a toolchain":            {tree: "go 1.26\n\ntoolchain go1.26.1\n\nuse (\n\t./app\n\t./core\n)\n", moved: goWorkProjects},
		"a godebug setting":      {tree: "go 1.26\n\ngodebug asynctimerchan=1\n\nuse (\n\t./app\n\t./core\n)\n", moved: goWorkProjects},
		"a replace":              {tree: baseGoWork + "\nreplace example.com/x => ./x\n", moved: goWorkProjects},
		"an absolute use":        {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t/elsewhere/tool\n)\n", moved: goWorkProjects},
		"a use outside the root": {tree: "go 1.26\n\nuse (\n\t./app\n\t./core\n\t../tool\n)\n", moved: goWorkProjects},
	}
	before := goWorkShares(t, baseGoWork)
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			after := goWorkShares(t, tc.tree)
			for _, project := range goWorkProjects {
				if moved := before[project] != after[project]; moved != slices.Contains(tc.moved, project) {
					t.Errorf("%s: share moved %t, want %t", project, moved, !moved)
				}
			}
		})
	}
	// A share reads its project alone: asked with other projects or by
	// itself, it is the same digest.
	alone := shareGoWork(rootshare.Share{Path: goWorkFile, Content: []byte(baseGoWork), Projects: []string{"core"}})
	if len(alone.Shares) != 1 || alone.Shares[0].Digest != before["core"] {
		t.Fatalf("core asked alone = %+v, want %s", alone, before["core"])
	}
}

// A go.work that does not parse, uses one directory twice or spells a
// backslash in a use keys
// every asked module on the whole file.
func TestShareGoWork_AFileThatDoesNotParseIsUnattributed(t *testing.T) {
	spectest.Proves(t, "go/go-project-toolchain", "task-inputs", "a-go-work-share-holds-the-settings-the-replaces-and-the-modules-own-use")
	for content, reason := range map[string]string{
		"go 1.26\nuse (\n":                          "go.work does not parse",
		"go 1.26\n\nuse (\n\t./app\n\tapp/\n)\n":    "go.work uses app twice",
		"go 1.26\n\nuse (\n\t.\\app\n\t./core\n)\n": "go.work uses .\\app",
	} {
		answer := shareGoWork(rootshare.Share{Path: goWorkFile, Content: []byte(content), Projects: goWorkProjects})
		if !strings.HasPrefix(answer.Unattributed, reason) || len(answer.Shares) != 0 {
			t.Errorf("%q: answer = %+v, want it unattributed: %s", content, answer, reason)
		}
	}
}

// The reserved call answers through the protocol from the bytes the request
// carries, and the manifest lists exactly the files the extension shares out.
func TestHandleRootShare_AnswersTheReservedCall(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-go-extension-answers-root-share")
	manifest := loadExtensionManifest(t)
	if got, want := manifest.Workspace.RootShares, slices.Sorted(maps.Keys(goRootSharers)); !slices.Equal(got, want) {
		t.Fatalf("workspace.rootShares = %v, want the shared files %v", got, want)
	}
	t.Chdir(t.TempDir())
	var request bytes.Buffer
	if err := wsproto.EncodeRootShareRequest(&request, wsproto.RootShareRequest{Extension: goExtensionName, Files: []wsproto.RootShareQuery{
		{Path: goWorkFile, Content: []byte(baseGoWork), Projects: goWorkProjects},
		{Path: "go.work.sum", Content: []byte("example.com/x v1.0.0 h1:x=\n"), Projects: goWorkProjects},
	}}); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	handled, err := handleRootShare(wsproto.RootShareControlArgs(), &request, &stdout)
	if !handled || err != nil {
		t.Fatalf("handleRootShare = (%v, %v)", handled, err)
	}
	result, diags := wsproto.ParseAndValidateRootShareResult(stdout.Bytes())
	if len(diags) != 0 || result.Extension != goExtensionName || len(result.Files) != 2 {
		t.Fatalf("result = %+v %v", result, diags)
	}
	want := goWorkShares(t, baseGoWork)
	for _, share := range result.Files[0].Shares {
		if want[share.Project] != share.Digest {
			t.Errorf("%s share = %s, want %s", share.Project, share.Digest, want[share.Project])
		}
	}
	if !strings.Contains(result.Files[1].Unattributed, "does not share out go.work.sum") {
		t.Errorf("go.work.sum answer = %+v, want it unattributed", result.Files[1])
	}
	if handled, err := handleRootShare(wsproto.ProbeControlArgs(), strings.NewReader(""), &stdout); handled || err != nil {
		t.Fatalf("handleRootShare claimed the probe call: (%v, %v)", handled, err)
	}
}

// The reserved call answers each project's share of putnami.workspace.json
// through the protocol: an include added for one module moves its share
// alone.
func TestHandleRootShare_SharesTheWorkspaceDocument(t *testing.T) {
	spectest.Proves(t, "workspace/workspace-contract", "first-party-extensions-answer-the-reserved-calls", "the-go-extension-answers-root-share")
	projects := []string{"app", "core", "tool"}
	shares := func(document string) map[string]string {
		t.Helper()
		var request bytes.Buffer
		if err := wsproto.EncodeRootShareRequest(&request, wsproto.RootShareRequest{Extension: goExtensionName, Files: []wsproto.RootShareQuery{
			{Path: goWorkspaceConfigFile, Content: []byte(document), Projects: projects},
		}}); err != nil {
			t.Fatal(err)
		}
		var stdout bytes.Buffer
		handled, err := handleRootShare(wsproto.RootShareControlArgs(), &request, &stdout)
		if !handled || err != nil {
			t.Fatalf("handleRootShare = (%v, %v)", handled, err)
		}
		result, diags := wsproto.ParseAndValidateRootShareResult(stdout.Bytes())
		if len(diags) != 0 || result.Extension != goExtensionName || len(result.Files) != 1 || len(result.Files[0].Shares) != len(projects) {
			t.Fatalf("result = %+v %v", result, diags)
		}
		out := map[string]string{}
		for _, share := range result.Files[0].Shares {
			out[share.Project] = share.Digest
		}
		return out
	}
	before := shares(`{"name":"w","includes":["app","core"]}`)
	after := shares(`{"name":"w","includes":["app","core","tool"]}`)
	for _, project := range projects {
		if moved := before[project] != after[project]; moved != (project == "tool") {
			t.Errorf("%s share moved %t, want only tool's to move", project, moved)
		}
	}
}
