package cachekey

import (
	"reflect"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
)

const (
	emptyingFeature = "cli/job-planning-execution"
)

const (
	emptyingRequirement = "executed-directory-output-starts-empty"
)

// emptyingShapesJob declares one output of every shape: a required directory
// at each of the three durable roots and at the default root, an optional
// directory under the command-output root, and an optional project and
// workspace directory that declare emptied, which are emptied, and the shapes
// that are not.
func emptyingShapesJob() *jobmodel.ScheduledJob {
	return declaredJob("build~emit", "emit", &extensionmodel.TaskDeclaration{
		Outputs: map[string]extensionmodel.DeclaredOutput{
			"lib": dirDeclaration(extensionmodel.OutputRootCommandOutput, "lib", false),
			"gen": {
				Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: ".gen",
				Excludes: []string{".gen/migration-bundle"}, Preserves: []string{"handwritten"},
			},
			"shared":  dirDeclaration(extensionmodel.OutputRootWorkspace, "dist/shared", false),
			"default": {Kind: extensionmodel.OutputKindDirectory, Path: "generated"},
			"archives": {
				Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootCommandOutput, Path: "archives",
				OptionalEmpty: true, Excludes: []string{"archives/ceded"}, Preserves: []string{"kept"},
			},
			"optional":       dirDeclaration(extensionmodel.OutputRootProject, "described", true),
			"optionalShared": dirDeclaration(extensionmodel.OutputRootWorkspace, "dist/optional", true),
			"emptiedOptional": {
				Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: "contract",
				OptionalEmpty: true, Emptied: true, Excludes: []string{"contract/ceded"}, Preserves: []string{"kept"},
			},
			"emptiedShared": {
				Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootWorkspace, Path: "dist/contracts",
				OptionalEmpty: true, Emptied: true,
			},
			"emptiedFile": {
				Kind: extensionmodel.OutputKindFile, Root: extensionmodel.OutputRootProject, Path: ".gen/requirements.json",
				OptionalEmpty: true, Emptied: true,
			},
			// A file the protocol refuses the flag on is never removed, should
			// a declaration skip validation: a required one, and one under the
			// command-output root.
			"requiredFile": {Kind: extensionmodel.OutputKindFile, Root: extensionmodel.OutputRootProject, Path: "dist/app.js", Emptied: true},
			"commandFile":  {Kind: extensionmodel.OutputKindFile, Root: extensionmodel.OutputRootCommandOutput, Path: "bin/flagged", OptionalEmpty: true, Emptied: true},
			"tool":         fileDeclaration(extensionmodel.OutputRootCommandOutput, "bin/tool", true),
			"client":       {Kind: extensionmodel.OutputKindDirectory, PathFrom: "clientOutput", OptionalEmpty: true},
			"scratch":      {Kind: extensionmodel.OutputKindDirectory, Scope: extensionproto.OutputScopeInvocation, Path: "scratch", OptionalEmpty: true},
			"socket":       {Kind: extensionproto.OutputKindRuntimeFile, Scope: extensionproto.OutputScopeInvocation, Path: "socket", OptionalEmpty: true},
			"escape":       {Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: "../outside", OptionalEmpty: true},
			"root":         {Kind: extensionmodel.OutputKindDirectory, Root: extensionmodel.OutputRootProject, Path: ".", OptionalEmpty: true},
			"unknown":      {Kind: extensionmodel.OutputKindDirectory, Root: "elsewhere", Path: "out", OptionalEmpty: true},
		},
	})
}

// The emptied set is every durable directory output whose path the
// declaration states and that is required, lives under the command-output
// root, or declares emptied, and every optionalEmpty project or workspace file
// that declares emptied, in id order. An optionalEmpty directory
// under the project or the workspace root that does not declare emptied, any
// other file, a
// pathFrom output, an invocation-scoped output, a path that escapes or names
// its root, and an unknown root are left out. The key carries the ids of
// exactly that set.
func TestEmptiedOutputsAreRequiredCommandOutputOrFlaggedDirectoriesWithAStatedPath(t *testing.T) {
	spectest.Proves(t, emptyingFeature, emptyingRequirement, "a-path-from-output-is-left-as-it-stands")
	spectest.Proves(t, emptyingFeature, emptyingRequirement, "an-optional-project-or-workspace-output-is-left-as-it-stands")
	spectest.Proves(t, emptyingFeature, emptyingRequirement, "an-optional-command-output-directory-is-emptied")
	spectest.Proves(t, emptyingFeature, emptyingRequirement, "an-emptied-optional-project-or-workspace-output-is-emptied")
	spectest.Proves(t, emptyingFeature, emptyingRequirement, "an-emptied-file-output-is-removed-on-execution-and-on-an-absent-restore")
	job := emptyingShapesJob()

	want := []string{"archives", "default", "emptiedFile", "emptiedOptional", "emptiedShared", "gen", "lib", "shared"}
	if got := EmptiedOutputIDs(job); !reflect.DeepEqual(got, want) {
		t.Fatalf("EmptiedOutputIDs = %v, want %v", got, want)
	}
	rels := map[string]string{}
	for _, declared := range EmptiedOutputDeclarations(job) {
		rels[declared.ID] = declared.Rel
	}
	if want := map[string]string{
		"archives": "archives", "default": "generated", "emptiedFile": ".gen/requirements.json",
		"emptiedOptional": "contract", "emptiedShared": "dist/contracts",
		"gen": ".gen", "lib": "lib", "shared": "dist/shared",
	}; !reflect.DeepEqual(rels, want) {
		t.Fatalf("emptied paths = %v, want %v", rels, want)
	}

	undeclared := &jobmodel.ScheduledJob{
		Project:   &workspacemodel.Project{ID: "/p", Name: "p", Path: "p"},
		Extension: &extensionmodel.ExtensionDescription{Name: "@test/ext"},
		JobDef:    &extensionmodel.JobDefinition{Name: "lint"},
	}
	if got := EmptiedOutputIDs(undeclared); got != nil {
		t.Fatalf("a task with no declaration empties %v", got)
	}
}
