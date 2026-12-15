package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	diag "go.putnami.dev/protocol/diagnostic"
	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/infraagg"
	"go.putnami.dev/sdk/extension/releaseset"
)

// The v3 task contract makes this extension's manifest
// load-bearing: a declared output is what the cache captures and restores, and
// two tasks claiming one path is a correctness bug that surfaces in a
// consumer's workspace at plan time, far from here. These tests are the
// extension's own conformance harness — they run the SAME predicates the CLI
// and the extension SDK run (proto.FullValidateManifest, which calls
// ValidateTaskContracts and ValidateOutputOwnership), against the REAL
// manifest, so a declaration that would be rejected downstream is rejected in
// this project's own test run first.

// loadExtensionManifest parses the shipped putnami.extension.json exactly as
// `putnami extensions validate` and the package-time gate do.
func loadExtensionManifest(t *testing.T) *proto.Manifest {
	t.Helper()
	path := filepath.Join("..", "..", "putnami.extension.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}
	m, diags := proto.ParseManifest(data)
	if m == nil || diag.HasErrors(diags) {
		t.Fatalf("parse extension manifest: %s", formatDiagnostics(diags))
	}
	return m
}

func formatDiagnostics(diags []diag.Diagnostic) string {
	if len(diags) == 0 {
		return "<none>"
	}
	msgs := make([]string, 0, len(diags))
	for _, d := range diags {
		msgs = append(msgs, d.String())
	}
	return strings.Join(msgs, "\n  ")
}

// TestNoPackageTaskDeclaresARestoreMode pins that no packaging task carries the
// `restoreMode` opt-in: the field is still accepted by the protocol so
// manifests that spelled it keep loading, but it decides nothing:
// a task earns declared capture by declaring what it owns, in every command.
func TestNoPackageTaskDeclaresARestoreMode(t *testing.T) {
	// Read the manifest BYTES rather than the decoded policy: the field is
	// deprecated in the protocol type, and what this test pins is that the
	// document does not spell it, not what a decoder makes of it.
	assertNoTaskDeclaresARestoreMode(t, filepath.Join("..", "..", "putnami.extension.json"))
}

func assertNoTaskDeclaresARestoreMode(t *testing.T, manifestPath string) {
	t.Helper()
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read extension manifest: %v", err)
	}
	var document struct {
		// `cache` is a boolean OR an object in this contract, so it is decoded
		// as `any` and only the object form can carry the field.
		Tasks map[string]struct {
			Cache any `json:"cache"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("parse extension manifest: %v", err)
	}
	for name, task := range document.Tasks {
		policy, isObject := task.Cache.(map[string]any)
		if !isObject {
			continue
		}
		if mode, declared := policy["restoreMode"]; declared {
			t.Errorf("task %q declares restoreMode = %v; cache eligibility is the task's own declaration, "+
				"in every command, and the field decides nothing", name, mode)
		}
	}
}

// PackageDocker copies .gen/public after compile. Declaring the same project
// resource as its generator makes other commands' generators wait until that
// copy finishes; pipeline dependencies alone only order this command's writer.
func TestPackageDockerReadsGeneratorOwnedGenResource(t *testing.T) {
	m := loadExtensionManifest(t)
	for _, access := range []struct {
		name string
		refs []proto.ResourceRef
	}{
		{"build-generate writes", m.Tasks["build-generate"].Writes},
		{"package-docker reads", m.Tasks["package-docker"].Reads},
	} {
		if !slices.ContainsFunc(access.refs, func(ref proto.ResourceRef) bool {
			return ref.ID == "gen" && ref.EffectiveScope() == proto.ResourceScopeProject
		}) {
			t.Errorf("%s = %+v, want the shared project-scoped gen resource", access.name, access.refs)
		}
	}

	// Resource ordering attaches readers to their functional writer ancestor.
	// Keep docker -> compile -> generate so packaging consumes its own generation.
	steps := map[string]proto.PipelineStep{}
	for _, step := range m.Commands["package"].Run {
		steps[step.ID] = step
	}
	if steps["generate"].Task != "build-generate" {
		t.Errorf("package generate task = %q, want build-generate", steps["generate"].Task)
	}
	if steps["compile"].Task != "build-compile" || !slices.Contains(steps["compile"].DependsOn, "generate") {
		t.Errorf("package compile step = %+v, want build-compile depending on generate", steps["compile"])
	}
	if steps["docker"].Task != "package-docker" || !slices.Contains(steps["docker"].DependsOn, "compile") {
		t.Errorf("package docker step = %+v, want package-docker depending on compile", steps["docker"])
	}
}

// TestExtensionManifestPassesFullValidation is the `putnami extensions
// validate` gate as a unit test: the real manifest must produce ZERO
// diagnostics under the comprehensive protocol entry point, which includes the
// v3 task-contract harness (exactness, one owner per output, honest effects).
func TestExtensionManifestPassesFullValidation(t *testing.T) {
	spectest.Proves(t, "extension/manifest-contract", "every-first-party-manifest-conforms", "the-typescript-extension-manifest-passes-full-validation")
	m := loadExtensionManifest(t)
	if diags := proto.FullValidateManifest(m); len(diags) > 0 {
		t.Fatalf("manifest is not conformant:\n  %s", formatDiagnostics(diags))
	}
}

// TestManifestExercisesTheV3TaskContract keeps the migration from silently
// regressing to v2: a manifest whose tasks lose their `declares` blocks would
// still validate (v3 is additive), so the version itself is asserted.
func TestManifestExercisesTheV3TaskContract(t *testing.T) {
	m := loadExtensionManifest(t)
	if got := proto.ManifestProtocolVersion(m); got != proto.ProtocolVersionV3 {
		t.Fatalf("manifest protocol version = %d, want %d (v3 task declarations)", got, proto.ProtocolVersionV3)
	}
}

func TestReleaseSetPlanIsTransportedToNpmPackageAndPublishTasks(t *testing.T) {
	m := loadExtensionManifest(t)
	for _, taskName := range []string{"package-npm", "publish-npm"} {
		port, ok := m.Tasks[taskName].Inputs[releaseset.ContextParamName]
		if !ok || port.From != "params" {
			t.Errorf("task %q release-set input = %+v, present=%v; want from=params", taskName, port, ok)
		}
	}
}

func TestImagePackagePathSkipsCompilerAndOrdersGraphBase(t *testing.T) {
	m := loadExtensionManifest(t)
	steps := map[string]proto.PipelineStep{}
	for _, step := range m.Commands["package"].Run {
		steps[step.ID] = step
	}
	image := steps["image"]
	if image.Task != "package-docker" || image.If != "params.image" || !slices.Contains(image.DependsOn, "^image") {
		t.Fatalf("image package step = %+v, want shared package task depending on upstream image", image)
	}
	docker := steps["docker"]
	if !slices.Contains(docker.DependsOn, "^image") || !strings.Contains(docker.If, "!params.image") {
		t.Fatalf("workload docker step = %+v, want upstream image ordering and image-project exclusion", docker)
	}
	for _, id := range []string{"generate", "transpile", "types", "compile"} {
		if !strings.Contains(steps[id].If, "!params.image") {
			t.Errorf("compiler step %q is not excluded for image projects: %+v", id, steps[id])
		}
	}
	if got := m.Commands["publish"].DependsOn; len(got) != 1 || got[0] != "package" {
		t.Fatalf("publish dependencies = %v, want package only so image publish cannot enter build compilers", got)
	}
}

// ownerRow is one declared output and the task that owns it, in the form a
// reviewer reads the ownership decision in.
type ownerRow struct {
	task          string
	id            string
	kind          string
	root          string
	path          string
	optionalEmpty bool
	// emptied is whether the engine empties the output before the task
	// executes and on a restore of an entry that records it empty.
	emptied bool
	// drift is the declaration's drift policy.
	// The committed outputs build-generate writes carry it — the generated
	// client and the OpenAPI contract: this task is the first writer of both
	// in a session, so it is the only place the pre-write bytes can be
	// compared with.
	drift string
}

func (r ownerRow) String() string {
	return fmt.Sprintf("%s.%s = %s %s:%s optionalEmpty=%t emptied=%t drift=%q", r.task, r.id, r.kind, r.root, r.path, r.optionalEmpty, r.emptied, r.drift)
}

// TestDeclaredOutputOwnerTable pins the declared output ownership as a
// table. Every filesystem region this extension produces has exactly one owning
// task, and the table is what makes a change to that mapping a reviewed change
// rather than a silent one.
//
// The two collisions the TypeScript pipelines actually contain, and how they
// were resolved:
//
//   - Four build steps share ONE per-command output directory (the shared
//     directory baseline subtraction exists to disambiguate). Resolved by exact
//     disjoint subpaths: transpile owns lib/, types owns types/, compile owns
//     compile/, and package-npm/package-docker own npm/ and docker/. Each reads
//     its siblings' trees and writes only its own.
//   - `.gen/deployment.json`, `.gen/requirements.json` and
//     `.gen/infra/runtime.json` are written after generate by package-deployment
//     and build-infra. Resolved by CEDED SUBPATHS: build-generate excludes
//     those three files (cededGenSubpaths) and their writers declare them, so
//     a hit restores them and generate's restore never resurrects an earlier
//     run's copy. It also excludes `.gen/layers` and `.gen/site-content`,
//     which cloud-image-layers and cloud-site-content-generate of
//     @putnami/cloud declare.
//   - `.gen/config-schema.json` and its `.gen/config-schema.jsonschema.json`
//     companion are the config-extract fallback that only config-extract-exec
//     writes. build-generate cedes them too, and nobody declares them, so
//     neither an execution nor a restore of generate removes them. Its claim on
//     the committed schema/ files is unchanged.
//   - test-env-up's two rows are the only INVOCATION-scoped outputs here (an
//     earlier migration). They collide with nothing by construction: they live in
//     the orchestrator's private per-invocation tree, not in the project or the
//     command-output directory, and they are never captured or restored. The
//     `bindings` row is the extension's only `sensitive` output — the database
//     credential — and its `lease` sibling is deliberately NOT sensitive,
//     because the finalizer's whole job is to read a record that cannot carry
//     one.
func TestDeclaredOutputOwnerTable(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "committed-contracts", "the-generate-openapi-output-declares-fail-on-drift")
	spectest.Proves(t, "typescript/typescript-project-toolchain", "committed-contracts", "the-generate-http-routes-output-declares-fail-on-drift")
	m := loadExtensionManifest(t)

	want := []ownerRow{
		{task: "build-compile", id: "compile", kind: "directory", root: "command-output", path: "compile", optionalEmpty: true},
		// The emit manifest test-run folds.
		{task: "build-emit", id: "manifest", kind: "file", root: "command-output", path: "emit-manifest.json"},
		{task: "build-generate", id: "capabilities", kind: "file", root: "project", path: "schema/capabilities.json", optionalEmpty: true},
		{task: "build-generate", id: "gen", kind: "directory", root: "project", path: ".gen"},
		{task: "build-generate", id: "httpRoutes", kind: "file", root: "project", path: "schema/http-routes.json", optionalEmpty: true, drift: "fail"},
		{task: "build-generate", id: "openapi", kind: "file", root: "project", path: "schema/openapi.json", optionalEmpty: true, drift: "fail"},
		// The aggregated deployability manifest and its runtime defaults
		// sidecar, at the .gen/requirements.json and .gen/infra/runtime.json
		// build-generate cedes. Both are emptied, so a run that writes none
		// caches their absence and a hit removes an earlier run's.
		{task: "build-infra", id: "requirements", kind: "file", root: "project", path: ".gen/requirements.json", optionalEmpty: true, emptied: true},
		{task: "build-infra", id: "runtimeDefaults", kind: "file", root: "project", path: ".gen/infra/runtime.json", optionalEmpty: true, emptied: true},
		{task: "build-transpile", id: "lib", kind: "directory", root: "command-output", path: "lib", optionalEmpty: true},
		// The tsc build's outputs, at the paths its tsconfig names, which the
		// task reports on its data ports.
		{task: "build-tsc", id: "buildInfo", kind: "file", root: "project", path: "buildInfo", optionalEmpty: true},
		{task: "build-tsc", id: "declarationDir", kind: "directory", root: "project", path: "declarationDir", optionalEmpty: true},
		{task: "build-tsc", id: "outDir", kind: "directory", root: "project", path: "outDir", optionalEmpty: true},
		{task: "build-types", id: "types", kind: "directory", root: "command-output", path: "types", optionalEmpty: true},
		{task: "config-extract-exec", id: "jsonSchema", kind: "file", root: "project", path: "schema/config.jsonschema.json", optionalEmpty: true},
		{task: "config-extract-exec", id: "schema", kind: "file", root: "project", path: "schema/config.json", optionalEmpty: true},
		// The extension archive under each registry platform key, and the
		// publication manifest the archive uploader reads.
		{task: "package-archives", id: "archives", kind: "directory", root: "command-output", path: "archives", optionalEmpty: true},
		{task: "package-archives", id: "publication-manifest", kind: "file", root: "command-output", path: "metadata.json", optionalEmpty: true},
		// The deployment declaration, inside the .gen/deployment.json
		// build-generate cedes. Emptied, so a run that writes none caches its
		// absence.
		{task: "package-deployment", id: "deployment", kind: "file", root: "project", path: ".gen/deployment.json", optionalEmpty: true, emptied: true},
		{task: "package-docker", id: "docker", kind: "directory", root: "command-output", path: "docker", optionalEmpty: true},
		{task: "package-npm", id: "npm", kind: "directory", root: "command-output", path: "npm", optionalEmpty: true},
		{task: "publish-docker", id: "published-image", kind: "file", root: "command-output", path: "docker/published-image.json", optionalEmpty: true},
		{task: "test-env-up", id: "bindings", kind: "runtime-file", root: "invocation", path: "database/bindings.json", optionalEmpty: true},
		{task: "test-env-up", id: "lease", kind: "file", root: "invocation", path: "database/lease.json", optionalEmpty: true},
		{task: "test-run", id: "coverage", kind: "file", root: "command-output", path: "lcov.info", optionalEmpty: true},
		{task: "test-run", id: "featureVerification", kind: "file", root: "command-output", path: "putnami-feature-verification.json", optionalEmpty: true},
		{task: "test-run", id: "junit", kind: "file", root: "command-output", path: "results.junit.xml", optionalEmpty: true},
	}

	got := declaredOwnerRows(m)
	if len(got) != len(want) {
		t.Fatalf("declared output count = %d, want %d\n got: %s\nwant: %s",
			len(got), len(want), rowsString(got), rowsString(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("owner row %d = %s, want %s", i, got[i], want[i])
		}
	}

	// The manifest-local half of ONE OWNER PER OUTPUT, run exactly as the CLI
	// and the SDK run it.
	if diags := proto.ValidateOutputOwnership(m); len(diags) > 0 {
		t.Fatalf("declared outputs are not exclusively owned:\n  %s", formatDiagnostics(diags))
	}
}

func declaredOwnerRows(m *proto.Manifest) []ownerRow {
	var rows []ownerRow
	for name, task := range m.Tasks {
		if task.Declares == nil {
			continue
		}
		for id, output := range task.Declares.Outputs {
			rows = append(rows, ownerRow{
				task:          name,
				id:            id,
				kind:          output.Kind,
				root:          output.EffectiveRoot(),
				path:          output.Path + output.PathFrom,
				optionalEmpty: output.OptionalEmpty,
				emptied:       output.Emptied,
				drift:         output.Drift,
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].task != rows[j].task {
			return rows[i].task < rows[j].task
		}
		return rows[i].id < rows[j].id
	})
	return rows
}

func rowsString(rows []ownerRow) string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.String())
	}
	return "\n  " + strings.Join(out, "\n  ")
}

// TestPackageTasksWriteOnlyInsideTheDirectoriesTheyOwn pins the property that
// puts this extension's packaging under ordinary declared capture.
//
// `<command-output>/metadata.json` used to be a channel INDEX that package-npm
// and package-docker each read-merge-wrote and publish read back. Two producers
// of one file is what ONE OWNER PER OUTPUT forbids, so it stayed unclaimed by
// both — and the whole `package` command lost cache restore with it. Each task
// now records its channel inside the directory it already owns, and the index is
// derived over those records. The one file this extension writes at the
// package root is the archive publication manifest, metadata.json, which
// package-archives alone owns and states whole, as every archive packager does.
func TestPackageTasksWriteOnlyInsideTheDirectoriesTheyOwn(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-publication", "no-package-task-claims-a-path-outside-the-directory-it-owns")
	m := loadExtensionManifest(t)
	commands := commandsByTask(m)

	producers := []string{"package-archives", "package-docker", "package-npm"}
	owned := map[string][]string{
		"package-archives": {"archives", "metadata.json"},
		"package-docker":   {"docker"},
		"package-npm":      {"npm"},
	}
	for _, name := range producers {
		task, ok := m.Tasks[name]
		if !ok {
			t.Fatalf("manifest task %q is missing", name)
		}
		if task.Declares == nil {
			t.Fatalf("task %q lost its v3 declaration", name)
		}
		for id, output := range task.Declares.Outputs {
			if output.Root != proto.OutputRootCommandOutput {
				continue
			}
			if !slices.Contains(owned[name], output.Path) {
				t.Errorf("task %q declares command-output %q as %q; a TypeScript packager owns only %q, "+
					"and a second writer at the package root is a merge point this contract forbids",
					name, output.Path, id, owned[name])
			}
		}
	}
	// The two producers remain in one command, which is what made a shared file
	// at the package root a collision in the first place.
	if !sharesAnyCommand(commands["package-npm"], commands["package-docker"]) {
		t.Errorf("package-npm (%v) and package-docker (%v) no longer share a command",
			commands["package-npm"], commands["package-docker"])
	}
}

func sharesAnyCommand(a, b []string) bool {
	for _, left := range a {
		for _, right := range b {
			if left == right {
				return true
			}
		}
	}
	return false
}

// TestTaskEffectTable pins HONEST EFFECTS per task: what each task does beyond
// writing its declared outputs, and — for the effects a cache hit cannot
// reproduce — that the task is not cacheable. A task missing from the table
// declares no effects.
func TestTaskEffectTable(t *testing.T) {
	m := loadExtensionManifest(t)

	want := map[string][]string{
		// The cache commands mutate the ts-types scratch and Bun's
		// machine-global package cache — the toolchain-cache effect exactly —
		// and no cache hit could reproduce that, so both are uncacheable.
		"cache-clean-exec":    {"toolchain-cache"},
		"cache-gc-exec":       {"toolchain-cache"},
		"build-compile":       {"toolchain-cache"},
		"build-emit":          {"toolchain-cache"},
		"build-transpile":     {"toolchain-cache"},
		"build-types":         {"toolchain-cache"},
		"config-extract-exec": {"toolchain-cache"},
		"deps-edit-exec":      {"network", "toolchain-cache", "workspace-files"},
		"deps-upgrade-exec":   {"network", "toolchain-cache", "workspace-files"},
		"package-docker":      {"network", "toolchain-cache"},
		// The archive step bundles its entry points with bun, which reads and
		// writes Bun's machine-global cache, as build-compile does.
		"package-archives": {"toolchain-cache"},
		"publish-docker":   {"network", "registry"},
		"publish-npm":      {"network", "registry"},
		"run-app":          {"process"},
		"serve-app":        {"network", "process"},
		"test-run":         {"toolchain-cache"},
		// The test type-check keeps its incremental build info in the ts-types
		// scratch, as build-types does.
		"test-types": {"toolchain-cache"},
		// The database test environment runs a container (process) and may pull
		// its pinned image (network). Both are external effects a cache hit
		// could not reproduce, which is also why the pair is uncacheable — and
		// the producer must be, since a task with an invocation-scoped output
		// is never captured. The finalizer only removes containers, so it
		// declares `process` alone.
		"test-env-up":   {"network", "process"},
		"test-env-down": {"process"},
		// workspace-fetch shapes the manifests workspace-install shapes and
		// downloads into bun's machine-global cache.
		"workspace-fetch-exec":   {"network", "toolchain-cache", "workspace-files"},
		"workspace-install-exec": {"network", "toolchain-cache", "workspace-files"},
		// workspace-sync edits the root package.json workspaces array and each
		// member's package.json name. It touches no toolchain cache and no
		// network: the sync is a pure rewrite of manifests core already
		// resolved, so a `projects sync` on an offline machine still converges.
		"workspace-sync-exec": {"workspace-files"},
		"build-generate":      {"toolchain-cache"},
	}

	for name, task := range m.Tasks {
		got := []string(nil)
		if task.Declares != nil {
			got = append(got, task.Declares.Effects...)
		}
		sort.Strings(got)
		expected := want[name]
		if strings.Join(got, ",") != strings.Join(expected, ",") {
			t.Errorf("task %q effects = %v, want %v", name, got, expected)
		}
		for _, effect := range got {
			if proto.IsExternalTaskEffect(effect) && task.Cache.IsEnabled() {
				t.Errorf("task %q declares the external effect %q while caching is enabled", name, effect)
			}
		}
	}
}

// TestPublishChannelTable pins the publish channels each task serves. A
// publishing run counts a project's declared channel as served only by a
// planned task that declares it, so a publish task that drops its channel
// fails every run of a project that declares it. A task missing from the table
// serves no channel.
func TestPublishChannelTable(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "npm-publication", "the-typescript-extension-declares-its-publish-channels")
	m := loadExtensionManifest(t)

	want := map[string][]string{
		"publish-docker": {"docker"},
		"publish-npm":    {"npm"},
	}
	for name, task := range m.Tasks {
		var got []string
		if task.Declares != nil {
			got = task.Declares.PublishChannels
		}
		if !slices.Equal(got, want[name]) {
			t.Errorf("task %q publishChannels = %v, want %v", name, got, want[name])
		}
	}
}

// TestOnlyTheBiomeFixTasksMutateSources pins the check/fix split. `lint-all` is
// the read-only pass (`biome check`, never writes) and must declare neither
// source mutation nor the write resource; the two writer phases the fix
// pipeline runs (`biome format --write`, `biome lint --write --unsafe`) must
// declare BOTH, because that write resource — not the flag — is what the
// planner serializes conflicting jobs on.
func TestOnlyTheBiomeFixTasksMutateSources(t *testing.T) {
	m := loadExtensionManifest(t)
	fixTasks := map[string]bool{"lint-format": true, "lint-check": true}

	for name, task := range m.Tasks {
		mutates := task.Declares != nil && task.Declares.MutatesSources
		if mutates != fixTasks[name] {
			t.Errorf("task %q mutatesSources = %t, want %t", name, mutates, fixTasks[name])
		}
		if mutates != declaresSourceWrite(task) {
			t.Errorf("task %q mutatesSources = %t but sources write resource = %t; the two must agree",
				name, mutates, declaresSourceWrite(task))
		}
		// Biome writes only under fix, the parameter the lint pipeline plans
		// both fix phases under.
		under := ""
		if task.Declares != nil {
			under = task.Declares.MutatesSourcesUnder
		}
		if want := map[bool]string{true: "fix"}[fixTasks[name]]; under != want {
			t.Errorf("task %q mutatesSourcesUnder = %q, want %q", name, under, want)
		}
	}

	lintAll, ok := m.Tasks["lint-all"]
	if !ok {
		t.Fatal("manifest task \"lint-all\" is missing")
	}
	if lintAll.Declares == nil {
		t.Error("lint-all must carry a v3 declaration stating it produces nothing and mutates nothing")
	}
}

func declaresSourceWrite(task proto.TaskDefinition) bool {
	for _, ref := range task.Writes {
		if ref.ID == proto.ResourceIDSources && ref.EffectiveScope() == proto.ResourceScopeProject {
			return true
		}
	}
	return false
}

// The former TestMultiCommandTasksDeclareNoProjectScopedOutputs guard is
// deleted: the plan-time owner check now counts ONE manifest task scheduled by
// several commands as one owner (sameManifestTask exemption in
// tooling/cli/internal/jobs/planner/plan_contract.go, pinned there by
// TestPlanContract_OneTaskScheduledBySeveralCommandsIsOneOwner), which is what
// makes build-generate's project-rooted .gen ownership plannable under
// multi-command invocations.

// commandsByTask maps each task to the sorted set of commands whose pipeline
// references it.
func commandsByTask(m *proto.Manifest) map[string][]string {
	byTask := map[string]map[string]bool{}
	for cmdName, cmd := range m.Commands {
		for _, step := range cmd.Run {
			if step.Task == "" {
				continue
			}
			if byTask[step.Task] == nil {
				byTask[step.Task] = map[string]bool{}
			}
			byTask[step.Task][cmdName] = true
		}
	}
	out := make(map[string][]string, len(byTask))
	for task, set := range byTask {
		names := make([]string, 0, len(set))
		for name := range set {
			names = append(names, name)
		}
		sort.Strings(names)
		out[task] = names
	}
	return out
}

// typeScriptFeatureEvidencePath is where the @putnami/application pre-build
// hook writes the project's feature evidence. No committed copy exists.
const typeScriptFeatureEvidencePath = ".gen/schema/feature-evidence/typescript-framework.json"

// TestGenerateIsSourceBound pins the cache policy of the task that writes the
// TypeScript feature evidence. The evidence names the project's source
// binding, which covers every project file, while the task's key reads
// source and hook implementations, the public/ folders of its dependency
// closure and package configuration.
// The policy declares sourceBound: the CLI stores and looks up the entry at a
// key that also binds the binding, and an entry serves only at the binding its
// evidence names. The evidence lives inside the .gen output this task owns and
// does not cede, so a hit restores the evidence of the binding it was stored
// at.
func TestGenerateIsSourceBound(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "the-generate-cache-policy-is-source-bound")
	m := loadExtensionManifest(t)
	generate, ok := m.Tasks["build-generate"]
	if !ok {
		t.Fatal("manifest task \"build-generate\" is missing")
	}
	if generate.Cache == nil || !generate.Cache.IsEnabled() || !generate.Cache.Deterministic || !generate.Cache.SourceBound {
		t.Fatalf("build-generate cache = %+v, want an enabled, deterministic, source-bound policy", generate.Cache)
	}
	if generate.Declares == nil {
		t.Fatal("build-generate lost its v3 declaration")
	}
	gen, ok := generate.Declares.Outputs["gen"]
	if !ok || gen.Path != ".gen" || gen.EffectiveRoot() != proto.OutputRootProject {
		t.Fatalf("gen ownership = %+v, want the project-rooted .gen directory", gen)
	}
	for _, ceded := range gen.Excludes {
		if typeScriptFeatureEvidencePath == ceded || strings.HasPrefix(typeScriptFeatureEvidencePath, ceded+"/") {
			t.Errorf("build-generate cedes %s, so a hit would not restore the evidence %s", ceded, typeScriptFeatureEvidencePath)
		}
	}
	if got := proto.RequiredCLIContract(m); got > m.CLIContract {
		t.Errorf("the manifest is stamped %d and requires %d", m.CLIContract, got)
	}
}

func TestGenerateKeysHookImplementationAndPropagatesIt(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "the-generate-key-covers-hook-implementation")
	m := loadExtensionManifest(t)
	generate, ok := m.Tasks["build-generate"]
	if !ok {
		t.Fatal("manifest task \"build-generate\" is missing")
	}
	key := proto.DeriveTaskCacheKey(generate.Inputs)
	for _, pattern := range []string{"bin/**", "putnami.extension.json"} {
		if !slices.Contains(key.Files, pattern) {
			t.Errorf("generate key files = %v, want %q so hook edits move the producer key", key.Files, pattern)
		}
	}
	pipelines := 0
	for name, command := range m.Commands {
		for _, step := range command.Run {
			if step.Task != "build-generate" {
				continue
			}
			pipelines++
			if !slices.Contains(step.DependsOn, "^generate") {
				t.Errorf("%s step %s dependencies = %v, want ^generate to propagate hook implementation changes", name, step.ID, step.DependsOn)
			}
		}
	}
	if pipelines == 0 {
		t.Fatal("no pipeline runs build-generate")
	}
}

// TestGenerateKeysPublicAcrossTheDependencyClosure pins where the generate key
// reads the files a staticFiles scan stages. The @putnami/application hook
// copies a scan root into .gen/public/, and a library may hold that root, so
// the key reads public/ in every project of the dependency closure, the
// generated project included, not in the generated project alone. A
// library's other folders reach the key through no input, its sources and
// package.json aside (TestGenerateKeysTheSourcesAndManifestsOfTheClosure), so
// a static scan root elsewhere is refused by the plugin instead
// (typescript/http-services#static-scan-root).
func TestGenerateKeysPublicAcrossTheDependencyClosure(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "the-generate-key-reads-public-across-the-dependency-closure")
	m := loadExtensionManifest(t)
	generate, ok := m.Tasks["build-generate"]
	if !ok {
		t.Fatal("manifest task \"build-generate\" is missing")
	}
	const publicTree = "public/**/*"
	key := proto.DeriveTaskCacheKey(generate.Inputs)
	if !slices.Contains(key.ClosureFiles, publicTree) {
		t.Errorf("generate closure key files = %v, want %q so a library's public/ moves the key", key.ClosureFiles, publicTree)
	}
	if slices.Contains(key.Files, publicTree) {
		t.Errorf("generate key files = %v also name %q; the closure input already reads the project's own public/", key.Files, publicTree)
	}
	if got := proto.RequiredCLIContract(m); got > m.CLIContract {
		t.Errorf("the manifest is stamped %d and requires %d", m.CLIContract, got)
	}
}

// TestGenerateKeysTheSourcesAndManifestsOfTheClosure pins where the generate
// key reads the TypeScript sources and the package.json it generates loaders
// from. An api(), events() or pages scan root may live in a workspace library:
// the loader imports the library's files through its package name, which its
// package.json and exports map resolve. `putnami serve` and `putnami run` plan
// no generate job for a library, so no key of the library reaches the
// application's: the generate key reads the sources and the package.json of
// every project of the dependency closure, the generated project included.
// The e2e TestALibraryScanRootEditRunsTheAppGenerateAgain of the CLI runs it.
func TestGenerateKeysTheSourcesAndManifestsOfTheClosure(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "the-generate-key-reads-the-sources-and-manifests-of-the-closure")
	m := loadExtensionManifest(t)
	generate, ok := m.Tasks["build-generate"]
	if !ok {
		t.Fatal("manifest task \"build-generate\" is missing")
	}
	key := proto.DeriveTaskCacheKey(generate.Inputs)
	for _, pattern := range []string{"src/**/*.ts", "src/**/*.tsx", "package.json"} {
		if !slices.Contains(key.ClosureFiles, pattern) {
			t.Errorf("generate closure key files = %v, want %q so a library's scan root moves the key of every application that mounts it", key.ClosureFiles, pattern)
		}
	}
	// The project ports keep the project's own sources and package.json: a
	// batch of generate forms only over members that hold a file of them.
	for _, pattern := range []string{"src/**/*.ts", "package.json"} {
		if !slices.Contains(key.Files, pattern) {
			t.Errorf("generate key files = %v, want %q so a project with sources still batches its generate", key.Files, pattern)
		}
	}
}

// projectStylesheets is the glob of the stylesheets a project's modules import:
// CSS Modules and plain CSS, the only stylesheet format Bun bundles without a
// plugin.
const projectStylesheets = "src/**/*.css"

// TestTheBundlingKeysReadTheProjectStylesheets pins where a stylesheet edit
// reaches the keys of the tasks whose output holds it. Bun bundles the CSS a
// module imports: generate writes a web application's client bundle with the
// stylesheets of every library it imports, transpile writes a library's
// stylesheets beside its entries, and compile embeds the server bundle.
//
// The generate key reads the stylesheets of every project of the dependency
// closure, the project included, and not through ^generate: serve and run plan
// no job for a library, so under them a library's generate key reaches no
// dependent. Transpile and compile key the project's own stylesheets and run
// after the command's generate, whose key carries the closure's. A test reads
// them through the emit manifest, which holds every file of the closure Git
// does not ignore on its bytes. The type tasks read none: a stylesheet import
// has the type its ambient module declaration gives it, whatever the
// stylesheet holds.
func TestTheBundlingKeysReadTheProjectStylesheets(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "the-bundling-keys-read-the-project-stylesheets")
	m := loadExtensionManifest(t)
	task := func(name string) proto.TaskDefinition {
		t.Helper()
		definition, ok := m.Tasks[name]
		if !ok {
			t.Fatalf("manifest task %q is missing", name)
		}
		return definition
	}
	isStylesheet := func(pattern string) bool { return strings.HasSuffix(pattern, ".css") }

	generate := proto.DeriveTaskCacheKey(task("build-generate").Inputs)
	if !slices.Contains(generate.ClosureFiles, projectStylesheets) {
		t.Errorf("generate closure key files = %v, want %q so a library's stylesheet moves the key of every workload that bundles it, under serve and run too", generate.ClosureFiles, projectStylesheets)
	}
	if slices.ContainsFunc(generate.Files, isStylesheet) {
		t.Errorf("generate key files = %v also name a stylesheet; the closure input already reads the project's own", generate.Files)
	}
	for _, name := range []string{"build-transpile", "build-compile"} {
		key := proto.DeriveTaskCacheKey(task(name).Inputs)
		if !slices.Contains(key.Files, projectStylesheets) {
			t.Errorf("%s key files = %v, want %q so a stylesheet edit moves the key of the bundle that holds it", name, key.Files, projectStylesheets)
		}
	}

	steps := 0
	for commandName, command := range m.Commands {
		generateSteps := map[string]bool{}
		for _, step := range command.Run {
			if step.Task == "build-generate" {
				generateSteps[step.ID] = true
			}
		}
		for _, step := range command.Run {
			if step.Task != "build-transpile" && step.Task != "build-compile" {
				continue
			}
			steps++
			if !slices.ContainsFunc(step.DependsOn, func(dependency string) bool { return generateSteps[dependency] }) {
				t.Errorf("%s step %s dependencies = %v, want the command's generate step, whose key carries the closure's stylesheets", commandName, step.ID, step.DependsOn)
			}
		}
	}
	if steps == 0 {
		t.Fatal("no pipeline runs build-transpile or build-compile")
	}

	if port := task("test-run").Inputs["emitManifest"]; !port.FoldsArtifact() {
		t.Errorf("test-run emitManifest = %+v, want the folded emit manifest, which holds the stylesheets a test imports", port)
	}
	emit := proto.DeriveTaskCacheKey(task("build-emit").Inputs)
	if !slices.Contains(emit.Files, "git:**/*") || !slices.Contains(emit.ClosureFiles, "git:**/*") {
		t.Errorf("build-emit key files = %v, closure files = %v, want git:**/* in both so the manifest holds the closure's stylesheets", emit.Files, emit.ClosureFiles)
	}

	for _, name := range []string{"build-types", "test-types"} {
		key := proto.DeriveTaskCacheKey(task(name).Inputs)
		if slices.ContainsFunc(key.Files, isStylesheet) || slices.ContainsFunc(key.ClosureFiles, isStylesheet) {
			t.Errorf("%s key files = %v, closure files = %v read a stylesheet, which no type depends on", name, key.Files, key.ClosureFiles)
		}
	}
}

// TestGenerateKeysTheConfFiles pins that the generate key reads the conf
// files the bundled serve entry embeds, conf/.env.yaml and every
// conf/.env.<env>.yaml of the project, so an edit to one moves the generate
// key and the compile key that folds it.
func TestGenerateKeysTheConfFiles(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "the-generate-key-reads-the-conf-files")
	m := loadExtensionManifest(t)
	generate, ok := m.Tasks["build-generate"]
	if !ok {
		t.Fatal("manifest task \"build-generate\" is missing")
	}
	key := proto.DeriveTaskCacheKey(generate.Inputs)
	for _, file := range []string{"conf/.env.yaml", "conf/.env.*.yaml"} {
		if !slices.Contains(key.Files, file) {
			t.Errorf("generate key files = %v, want %q", key.Files, file)
		}
	}
	for _, file := range []string{"!conf/.env.local.yaml", "!conf/.env.prod.yaml"} {
		if !slices.Contains(key.Files, file) {
			t.Errorf("generate key files = %v, want %q: a machine-local override is never embedded", key.Files, file)
		}
	}
	if slices.ContainsFunc(key.Files, func(file string) bool { return strings.Contains(file, ".secrets") }) {
		t.Errorf("generate key files = %v read a secrets file the entry never embeds", key.Files)
	}
}

// configSchemaFallbackCompanionPath is the JSON Schema the TypeScript extractor
// writes next to the fallback manifest.
const configSchemaFallbackCompanionPath = ".gen/config-schema.jsonschema.json"

// cededGenSubpaths is every path build-generate cedes out of <project>/.gen,
// in the order the manifest normalizes it to: the config-extract fallback and
// its JSON Schema companion, which nobody declares, the files
// package-deployment and build-infra write after generate and declare as their
// outputs, and the .gen/layers and .gen/site-content directories
// cloud-image-layers and cloud-site-content-generate of @putnami/cloud
// declare.
var cededGenSubpaths = []string{configSchemaFallbackPath, configSchemaFallbackCompanionPath, infraagg.DeploymentFile, infraagg.RuntimeDefaultsFile, imageLayersDir, infraagg.AggregatedManifestFile, siteContentDir}

// imageLayersDir is the project directory cloud-image-layers of @putnami/cloud
// declares as its output.
const imageLayersDir = ".gen/layers"

// siteContentDir is the project directory cloud-site-content-generate of
// @putnami/cloud declares as its output: the generated sections of a site
// project.
const siteContentDir = ".gen/site-content"

// TestInfraAggregationIsWiredIntoBuild pins the properties that make
// extension-owned infra aggregation correct and cacheable.
//
// It replaced a CLI gate that ran unconditionally on every build, watched every
// generator step in the workload's dependency closure, and decided by tag
// matching that a TypeScript workload runs without HTTP/2. As a pipeline step
// it must therefore:
//
//   - ORDERED. Exist under `build` and nowhere else, because the aggregated
//     manifest is a build artifact, and run AFTER build-generate. The
//     dependency closure is covered transitively, because build-generate
//     depends on `^generate`, and build-generate's run clears the defaults
//     sidecar with the rest of .gen/infra.
//   - KEYED. Its key folds every file it reads: the closure's
//     infra/requirements.json, seed included, and the workload's
//     infra/runtime.json and infra/overrides.json. A requirements-only change
//     in a dependency moves the key. No param or environment input reaches it,
//     so no commit, ref or checkout path does either. The project type (the
//     library skip) is in the project metadata digest, and the runtime defaults
//     and the HTTP/2 compatibility hook are code, in the extension
//     implementation digest.
//   - DECLARED. It declares every file it writes, at paths build-generate
//     cedes: the manifest, absent for a library and a workload that declares
//     nothing (infraagg.Job reports SKIP), and the runtime defaults sidecar,
//     absent for a workload that authors infra/runtime.json. Both are
//     optionalEmpty and emptied, so a skip is cached as the
//     files' absence and a hit removes files an earlier run left; a failed
//     write fails the task and caches nothing. The paths are the SDK's, so a hit restores exactly what
//     infraagg.Aggregate writes (infraagg.TestAggregate_WritesOnlyTheDeclaredFiles).
//     Both files lie in the project's .gen, which the compile and the test
//     step read, so it also declares the gen write resource: the planner
//     orders it against every other task of the run that reads or writes .gen.
func TestInfraAggregationIsWiredIntoBuild(t *testing.T) {
	m := loadExtensionManifest(t)

	task, ok := m.Tasks["build-infra"]
	if !ok {
		t.Fatal("manifest task \"build-infra\" is missing")
	}
	if task.Cache == nil || !task.Cache.IsEnabled() || !task.Cache.Deterministic {
		t.Errorf("build-infra cache = %+v, want an enabled, deterministic cache", task.Cache)
	}
	key := proto.DeriveTaskCacheKey(task.Inputs)
	if !slices.Equal(key.ClosureFiles, []string{"infra/requirements.json"}) {
		t.Errorf("build-infra closure files = %v, want [infra/requirements.json]: the task merges every closure member's requirements", key.ClosureFiles)
	}
	if !slices.Equal(key.Files, []string{"infra/overrides.json", "infra/runtime.json"}) {
		t.Errorf("build-infra project files = %v, want the workload's runtime and overrides files", key.Files)
	}
	if len(key.WorkspaceFiles) != 0 || len(key.Params) != 0 || len(key.Env) != 0 {
		t.Errorf("build-infra keys on workspace files %v, params %v, env %v; it reads none of them",
			key.WorkspaceFiles, key.Params, key.Env)
	}
	if task.Declares == nil {
		t.Fatal("build-infra lost its v3 declaration")
	}
	if len(task.Declares.Effects) != 0 || task.Declares.MutatesSources {
		t.Errorf("build-infra declares effects %v (mutatesSources %t); it reads committed files and writes two generated ones",
			task.Declares.Effects, task.Declares.MutatesSources)
	}
	if len(task.Declares.Outputs) != 2 {
		t.Errorf("build-infra outputs = %+v, want the manifest and the runtime defaults sidecar", task.Declares.Outputs)
	}
	for id, path := range map[string]string{
		"requirements":    infraagg.AggregatedManifestFile,
		"runtimeDefaults": infraagg.RuntimeDefaultsFile,
	} {
		output, ok := task.Declares.Outputs[id]
		if !ok || output.Kind != proto.OutputKindFile || output.EffectiveRoot() != proto.OutputRootProject ||
			output.Path != path || !output.OptionalEmpty || !output.Emptied {
			t.Errorf("build-infra %s output = %+v, want the project-rooted file %s, optionalEmpty and emptied", id, output, path)
		}
	}
	writesGen := slices.ContainsFunc(task.Writes, func(ref proto.ResourceRef) bool {
		return ref.ID == "gen" && ref.EffectiveScope() == proto.ResourceScopeProject
	})
	if !writesGen {
		t.Errorf("build-infra writes = %+v, want the project's gen: it writes inside .gen, which the compile and the test step read", task.Writes)
	}
	gen := m.Tasks["build-generate"].Declares.Outputs["gen"]
	if !slices.Equal(gen.Excludes, cededGenSubpaths) {
		t.Errorf("build-generate gen excludes = %v, want %v: generate cedes the config-extract fallback and exactly the paths build-infra, package-deployment, cloud-image-layers and cloud-site-content-generate claim", gen.Excludes, cededGenSubpaths)
	}
	for path, task := range map[string]string{imageLayersDir: "cloud-image-layers", siteContentDir: "cloud-site-content-generate"} {
		cloud := proto.DeclaredOutput{Kind: proto.OutputKindDirectory, Root: proto.OutputRootProject, Path: path}
		if proto.OutputsOverlap(gen.Ref(), cloud.Ref()) {
			t.Errorf("build-generate gen output %+v overlaps the %s directory %s declares", gen.Ref(), path, task)
		}
	}

	if cmds := commandsByTask(m)["build-infra"]; len(cmds) != 1 || cmds[0] != "build" {
		t.Errorf("build-infra commands = %v, want only [build]", cmds)
	}

	build, ok := m.Commands["build"]
	if !ok {
		t.Fatal("manifest command \"build\" is missing")
	}
	var step *proto.PipelineStep
	for i := range build.Run {
		if build.Run[i].ID == "infra" {
			step = &build.Run[i]
		}
	}
	if step == nil {
		t.Fatal("build pipeline has no \"infra\" step; nothing emits the aggregated manifest")
	}
	if step.Task != "build-infra" {
		t.Errorf("infra step task = %q, want build-infra", step.Task)
	}
	if !slices.Contains(step.DependsOn, "generate") {
		t.Errorf("infra step dependsOn = %v, want it to include \"generate\" — the committed "+
			"requirements are only current once that step has run, and its run clears the sidecar", step.DependsOn)
	}
}

// TestDeploymentDeclarationIsAGatedCachedPackageStep pins the manifest half of
// the workload's deployment declaration, the payload of a release-set member of
// kind deployment whose selection fingerprint is this step's task key.
//
//   - GATED. The step runs only under the deployment channel and never for an
//     image project, so every package plan that does not ask for it is
//     unchanged.
//   - ORDERED. It reads the closure's committed infra/requirements.json, which
//     generate writes, so it depends on generate, as build-infra does.
//   - KEYED. Its key folds the closure's infra/requirements.json and the
//     workload's runtime and overrides files. A requirements-only change in a
//     dependency moves the key, so the member is republished.
//   - OWNED. build-generate cedes the declaration path, and the declaration
//     is a required output, so a run that writes no declaration caches
//     nothing and generate's restore never resurrects one.
//   - SERIALIZED. The declaration lies in the project's .gen, which other
//     steps of a run read and write, so the task declares the gen write
//     resource and the planner orders it against them.
func TestDeploymentDeclarationIsAGatedCachedPackageStep(t *testing.T) {
	m := loadExtensionManifest(t)

	task, ok := m.Tasks["package-deployment"]
	if !ok {
		t.Fatal("manifest task \"package-deployment\" is missing")
	}
	if task.Cache == nil || !task.Cache.IsEnabled() || !task.Cache.Deterministic {
		t.Errorf("package-deployment cache = %+v, want an enabled, deterministic cache: its key is the member's selection fingerprint", task.Cache)
	}
	key := proto.DeriveTaskCacheKey(task.Inputs)
	if !slices.Equal(key.ClosureFiles, []string{"infra/requirements.json"}) {
		t.Errorf("package-deployment closure files = %v, want [infra/requirements.json]", key.ClosureFiles)
	}
	if !slices.Equal(key.Files, []string{"infra/overrides.json", "infra/runtime.json"}) {
		t.Errorf("package-deployment project files = %v, want the workload's runtime and overrides files", key.Files)
	}
	if task.Declares == nil || len(task.Declares.Outputs) != 1 {
		t.Fatalf("package-deployment declarations = %+v, want exactly one output", task.Declares)
	}
	if len(task.Declares.Effects) != 0 || task.Declares.MutatesSources {
		t.Errorf("package-deployment declares effects %v (mutatesSources %t); it reads committed files and writes one",
			task.Declares.Effects, task.Declares.MutatesSources)
	}
	writesGen := slices.ContainsFunc(task.Writes, func(ref proto.ResourceRef) bool {
		return ref.ID == "gen" && ref.EffectiveScope() == proto.ResourceScopeProject
	})
	if !writesGen {
		t.Errorf("package-deployment writes = %+v, want the project's gen: it writes %s inside .gen", task.Writes, infraagg.DeploymentFile)
	}
	output, ok := task.Declares.Outputs["deployment"]
	if !ok || output.Kind != proto.OutputKindFile || output.EffectiveRoot() != proto.OutputRootProject ||
		output.Path != infraagg.DeploymentFile || !output.OptionalEmpty || !output.Emptied {
		t.Errorf("package-deployment deployment output = %+v, want the project-rooted file %s, optionalEmpty and emptied", output, infraagg.DeploymentFile)
	}
	gen := m.Tasks["build-generate"].Declares.Outputs["gen"]
	if !slices.Contains(gen.Excludes, infraagg.DeploymentFile) {
		t.Errorf("build-generate gen excludes = %v, want them to cede %s, the path package-deployment claims", gen.Excludes, infraagg.DeploymentFile)
	}

	var commands []string
	for name, cmd := range m.Commands {
		for _, step := range cmd.Run {
			if step.Task == "package-deployment" {
				commands = append(commands, name)
			}
		}
	}
	if len(commands) != 1 || commands[0] != "package" {
		t.Errorf("package-deployment commands = %v, want only [package]", commands)
	}
	var step *proto.PipelineStep
	for i := range m.Commands["package"].Run {
		if m.Commands["package"].Run[i].Task == "package-deployment" {
			step = &m.Commands["package"].Run[i]
		}
	}
	if step == nil || step.ID != "deployment" {
		t.Fatalf("package step for package-deployment = %+v, want id deployment: the id is the member's package step", step)
	}
	if step.If != "params.deployment && !params.image" {
		t.Errorf("deployment step if = %q, want it gated on the deployment channel and excluded for image projects", step.If)
	}
	if !slices.Contains(step.DependsOn, "generate") {
		t.Errorf("deployment step dependsOn = %v, want it to include \"generate\": the committed requirements are only current once that step has run",
			step.DependsOn)
	}
	flag, ok := m.Commands["package"].Flags["deployment"]
	if !ok || flag.Type != "boolean" || flag.Default != false {
		t.Errorf("package flag deployment = %+v, present=%t; want a boolean channel that defaults to off", flag, ok)
	}
}

// TestTestEnvironmentIsGatedAndKeyedOnTheDependencyClosure pins the manifest
// half of the C9 repairs for the database test environment.
//
// The runtime walks the CLOSURE — dbtestenv.ClosureDatabases reads every
// member's committed infra/requirements.json, exactly as the infra-aggregation
// task does — so both the plan-time gate and the cache key must ask the same
// question:
//
//   - ACTIVATION. A project whose only database requirement is transitive got no
//     `test-env` node at all under a project-local `files` gate, silently losing
//     its provisioning; `closureFiles` gates on what the task actually reads.
//   - CACHE KEY. The test task folds the PRODUCING ACTION's digest, so the
//     producer's declared inputs are the test verdict's identity. A `project`
//     port covered only this project's manifest, leaving a requirements-only
//     change in a dependency invisible to the key and serving a stored verdict
//     against a different provisioned environment.
func TestTestEnvironmentIsGatedAndKeyedOnTheDependencyClosure(t *testing.T) {
	m := loadExtensionManifest(t)

	const manifestPath = "infra/requirements.json"

	test, ok := m.Commands["test"]
	if !ok {
		t.Fatal("manifest command \"test\" is missing")
	}
	gated := 0
	for _, step := range test.Run {
		if step.Task != "test-env-up" && step.Task != "test-env-down" {
			continue
		}
		gated++
		if step.Activation == nil {
			t.Fatalf("step %q lost its activation gate", step.ID)
		}
		// The closure alternative of the gate: the other one, the database
		// package, is TestTestEnvironmentFollowsTheGeneratedDeclaration's.
		closure := testEnvClosureGate(step.Activation)
		if closure == nil {
			t.Fatalf("step %q has no closureFiles alternative", step.ID)
		}
		if len(closure.Files) != 0 || len(step.Activation.Files) != 0 {
			t.Errorf("step %q gates on its OWN files; a transitive-only requirement would lose provisioning", step.ID)
		}
		if len(closure.ClosureFiles) != 1 || closure.ClosureFiles[0] != manifestPath {
			t.Errorf("step %q closureFiles = %v, want [%s] — the set the runtime reads",
				step.ID, closure.ClosureFiles, manifestPath)
		}
		if step.Task == "test-env-down" {
			if step.Finalizes == nil {
				t.Fatalf("step %q lost its finalizes relation", step.ID)
			}
			if got, want := step.Finalizes.PruneIf, "!params.infra-down"; got != want {
				t.Errorf("step %q finalizes.pruneIf = %q, want %q; an explicit teardown must keep the lifecycle",
					step.ID, got, want)
			}
		}
	}
	if gated != 2 {
		t.Fatalf("gated %d test-environment steps, want the producer and its finalizer", gated)
	}

	up, ok := m.Tasks["test-env-up"]
	if !ok {
		t.Fatal("manifest task \"test-env-up\" is missing")
	}
	port, ok := up.Inputs["requirements"]
	if !ok {
		t.Fatal("test-env-up lost its requirements input port")
	}
	if port.From != proto.TaskInputFromClosure {
		t.Errorf("requirements port from = %q, want %q; a project port leaves the consumer's key blind "+
			"to a dependency's committed requirements", port.From, proto.TaskInputFromClosure)
	}
	if len(port.Files) != 1 || port.Files[0] != manifestPath {
		t.Errorf("requirements port files = %v, want [%s]", port.Files, manifestPath)
	}
	key := proto.DeriveTaskCacheKey(up.Inputs)
	if len(key.ClosureFiles) != 1 || key.ClosureFiles[0] != manifestPath {
		t.Errorf("derived cache key closureFiles = %v, want [%s]", key.ClosureFiles, manifestPath)
	}
	// The manifest must not ALSO declare it as a `project` port: the closure
	// contains the seed, so a second declaration states the same fact twice and
	// invites the two to drift.
	for _, own := range key.Files {
		if own == manifestPath {
			t.Error("the requirements manifest is declared as a project port as well; " +
				"the closure already covers the seed project")
		}
	}
}

// TestPackageDockerBindsTheCompileTarget pins channel scoping on the
// manifest side: the compile step the `package` pipeline schedules exists ONLY
// to feed the image, and the platform set it produces must be decided by keyed,
// plan-time parameters.
//
// The image `platform` is the sharp one. It selects the single bun target the
// compile builds, so if it did not reach the cache key a linux/amd64 entry could
// be restored for a linux/arm64 request and the assembled image would carry an
// executable for the wrong architecture — a failure that only appears when the
// container runs.
func TestPackageDockerBindsTheCompileTarget(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "compile", "the-host-platform-keys-the-compile")
	m := loadExtensionManifest(t)

	pkg, ok := m.Commands["package"]
	if !ok {
		t.Fatal("manifest command \"package\" is missing")
	}
	var compileStep *proto.PipelineStep
	for i, step := range pkg.Run {
		if step.Task == "build-compile" {
			compileStep = &pkg.Run[i]
		}
	}
	if compileStep == nil {
		t.Fatal("the package pipeline no longer schedules a compile step")
	}
	// The binding's premise: under `package`, a compile happens for the docker
	// channel and nothing else. If this gate ever widens, the compile serves a
	// second consumer and scoping it to the image's target would starve it.
	// (`!params.image` narrows further: a first-class image project derives its
	// artifact from a published digest and compiles no bun binary at all.)
	if got, want := compileStep.If, "params.docker && !params.image"; got != want {
		t.Errorf("package compile step if = %q, want %q; the docker channel is the only reason this compile "+
			"exists, and that is what lets it build one target", got, want)
	}
	// The task's params do not carry the publish channels the `if` resolves: a
	// project that declares docker in `publish` alone reaches the compile with
	// docker unset, so the step binds it, or the compile builds the host's
	// target and the image finds no executable for its platform.
	if binding, ok := compileStep.With["docker"]; !ok || !binding.HasValue || binding.Value != true {
		t.Errorf("package compile step with.docker = %+v, present=%t; want the literal true, so a project "+
			"that declares docker in publish alone compiles the image's target", binding, ok)
	}

	compile, ok := m.Tasks["build-compile"]
	if !ok {
		t.Fatal("manifest task \"build-compile\" is missing")
	}
	for _, name := range []string{"compile-target", "docker", "platform"} {
		input, ok := compile.Inputs[name]
		if !ok || input.From != proto.TaskInputFromParams {
			t.Errorf("build-compile input %q = %+v, present=%t; the resolved bun target set must come from "+
				"plan-time cache-key parameters", name, input, ok)
		}
	}
	derived := proto.DeriveTaskCacheKey(compile.Inputs)
	for _, name := range []string{"compile-target", "docker", "platform"} {
		if !slices.Contains(derived.Params, name) {
			t.Errorf("derived cache key params = %v, missing %q; a target set the key cannot see lets a "+
				"four-target entry answer a one-target request", derived.Params, name)
		}
	}
	// An unbound compile builds the host's target: the host is in the key, or
	// an executable compiled on darwin would answer a compile on linux.
	if !slices.Contains(derived.Runtime, "hostPlatform") {
		t.Errorf("derived cache key runtime inputs = %v, missing \"hostPlatform\"; build --compile compiles "+
			"for the host, so an entry from another platform must never answer it", derived.Runtime)
	}

	// The parameter must be nameable where the image is: `--platform` is a flag
	// of the `package` command, and the compile step reads the same resolved value
	// the docker step assembles with.
	if _, ok := pkg.Flags["platform"]; !ok {
		t.Error("the `package` command declares no `platform` flag; the compile could not be bound to the image")
	}
}

// TestProbeSourceWitnessCoversTheImportScan pins the manifest's workspace
// inputs to the files the import scan reads.
//
// The probe's DependencySources answer is derived from source imports
// (scanPackageImports), and core decides whether to reuse a recorded answer by
// re-hashing exactly the patterns declared here. A source extension the scan
// reads and this list does not witness makes that answer survive the edit that
// changed it: an import added to a package that already links the target keeps
// the edge attributed `declared`, and `putnami deps prune` then removes a
// dependency the sources read.
func TestProbeSourceWitnessCoversTheImportScan(t *testing.T) {
	manifest := loadExtensionManifest(t)
	if manifest.Workspace == nil {
		t.Fatal("manifest declares no workspace adapter")
	}
	declared := make(map[string]bool, len(manifest.Workspace.Inputs))
	for _, pattern := range manifest.Workspace.Inputs {
		declared[pattern] = true
	}
	missing := make([]string, 0, len(packageSourceExtensions))
	for extension := range packageSourceExtensions {
		if !declared["**/*"+extension] {
			missing = append(missing, extension)
		}
	}
	// The scan reads every tsconfig file for its `extends`.
	if !declared["**/tsconfig*.json"] {
		missing = append(missing, "**/tsconfig*.json")
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("scanned source extensions with no workspace input witness: %v", missing)
	}
}

// The probe attributes every edge it reports (DependencySources), and core
// asks for the attribution only from an adapter that declares it. A probe that
// computes it without the declaration answers nothing: ServeProbe strips it
// from every answer that was not asked, and the declared-edge and visibility
// checks then report the whole ecosystem as unattributed.
func TestWorkspaceAdapterDeclaresEdgeAttribution(t *testing.T) {
	manifest := loadExtensionManifest(t)
	if manifest.Workspace == nil || !manifest.Workspace.DependencySources {
		t.Fatal("the workspace adapter must declare dependencySources: the probe attributes its edges")
	}
}

// The workspace adapter names the lockfile of every package manager the
// workspace install runs, and pnpm-workspace.yaml, as the root files whose
// change makes the installed tree stale. biome.json and the tsconfig files
// change what a project resolves to and install nothing, so they stay out.
// The adapter claims TypeScript projects, under the language id "typescript".
func TestWorkspaceAdapterDeclaresInstallInputsAndLanguage(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "every-lockfile-is-an-install-input")
	manifest := loadExtensionManifest(t)
	if manifest.Workspace == nil {
		t.Fatal("manifest declares no workspace adapter")
	}
	want := []string{"bun.lock", "bun.lockb", "npm-shrinkwrap.json", "package-lock.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "yarn.lock"}
	if got := manifest.Workspace.InstallInputs; !slices.Equal(got, want) {
		t.Errorf("workspace.installInputs = %v, want %v", got, want)
	}
	for _, manager := range []packageManager{{Name: managerBun}, {Name: managerNPM}, {Name: managerPNPM}, {Name: managerYarn}} {
		for _, lock := range manager.lockfiles() {
			if !slices.Contains(want, lock) {
				t.Errorf("the %s lockfile %s is no install input", manager.Name, lock)
			}
		}
	}
	if got := manifest.Workspace.Language; got != "typescript" {
		t.Errorf("workspace.language = %q, want %q", got, "typescript")
	}
}

// Every input that keys a task on the bun lockfile keys it on the lockfile of
// every other manager and on pnpm-workspace.yaml too, and so do the workspace
// adapter's inputs and each batch's configuration candidates: the key follows
// the lockfile in use, whichever manager installs.
func TestEveryLockfileKeysTheTasksThatReadTheBunLock(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "task-keys", "every-lockfile-is-a-workspace-input")
	manifest := loadExtensionManifest(t)
	lockfiles := []string{"npm-shrinkwrap.json", "package-lock.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "yarn.lock"}
	for _, file := range lockfiles {
		if !slices.Contains(manifest.Workspace.Inputs, file) {
			t.Errorf("workspace.inputs misses %s", file)
		}
	}
	keyed := 0
	for name, task := range manifest.Tasks {
		for port, input := range task.Inputs {
			if input.From != "workspace" || !slices.Contains(input.Files, "bun.lock") {
				continue
			}
			keyed++
			for _, file := range lockfiles {
				if !slices.Contains(input.Files, file) {
					t.Errorf("task %s input %s reads bun.lock and not %s", name, port, file)
				}
			}
		}
		if task.Batchable != nil && slices.Contains(task.Batchable.ConfigFiles, "{workspaceRoot}/bun.lock") {
			for _, file := range []string{"pnpm-lock.yaml", "yarn.lock", "package-lock.json", "npm-shrinkwrap.json"} {
				if !slices.Contains(task.Batchable.ConfigFiles, "{workspaceRoot}/"+file) {
					t.Errorf("task %s batch configFiles name bun.lock and not %s", name, file)
				}
			}
		}
	}
	if keyed == 0 {
		t.Fatal("no task input reads bun.lock from the workspace")
	}
}

// TestLintRunsNoDocumentationLinkCheck holds the language extension to the
// owner's decision that it keeps no link check: the workspace's check is
// @putnami/sdd's docs-links-validate, keyed on the documents it reads.
func TestLintRunsNoDocumentationLinkCheck(t *testing.T) {
	manifest := loadExtensionManifest(t)
	if _, ok := manifest.Tasks["lint-docs"]; ok {
		t.Error("the manifest declares a lint-docs task")
	}
	if _, ok := manifest.Commands["lint"].Flags["docs-links"]; ok {
		t.Error("lint declares a docs-links flag")
	}
	for _, step := range manifest.Commands["lint"].Run {
		if step.Task == "lint-docs" {
			t.Errorf("the lint pipeline runs %+v", step)
		}
	}
}

// TestCommandsDeclareTheTraitsOfTheirVerb pins the traits each command named
// after serve, run, package, publish or deploy declares itself. The expected
// values are written here, not read from the core's verb table, so the plan and
// its cache keys keep them when that table no longer gives these verbs
// defaults. Declared traits replace the verb's wholesale, so serve and run
// also declare the workload the vocabulary gives them. A command named after
// another verb is not checked.
func TestCommandsDeclareTheTraitsOfTheirVerb(t *testing.T) {
	verbTraits := map[string]proto.CommandTraits{
		"serve":   {RequiresRunnable: true, Workload: proto.WorkloadServe},
		"run":     {RequiresRunnable: true, Workload: proto.WorkloadOnce},
		"package": {InjectPublishChannels: true},
		"publish": {InjectPublishChannels: true, SideEffects: proto.SideEffectsRegistry},
		"deploy":  {SideEffects: proto.SideEffectsCloud},
	}
	m := loadExtensionManifest(t)
	for _, verb := range []string{"serve", "run", "package", "publish"} {
		if _, ok := m.Commands[verb]; !ok {
			t.Errorf("the manifest declares no %s command", verb)
		}
	}
	for name, cmd := range m.Commands {
		want, ok := verbTraits[proto.BaseCommandName(name)]
		switch {
		case !ok:
		case cmd.Traits == nil:
			t.Errorf("command %q declares no traits, so it depends on the core's verb table; declare %+v", name, want)
		case *cmd.Traits != want:
			t.Errorf("command %q declares traits %+v, want %+v", name, *cmd.Traits, want)
		}
	}
}

// TestLifecycleCommandsWaitForClientGenerate pins that every command that
// reads a project's sources runs after that project's client-generate, so a
// generated client's src/ exists before anything builds, tests, lints, serves
// or packages it (tooling/clientgen-extension ADR a-generated-client-is-built-not-committed). A project without the
// command plans nothing more.
func TestLifecycleCommandsWaitForClientGenerate(t *testing.T) {
	m := loadExtensionManifest(t)
	for _, name := range []string{"build", "test", "lint", "serve", "package"} {
		command, ok := m.Commands[name]
		if !ok {
			t.Fatalf("manifest command %q is missing", name)
		}
		if !slices.Contains(command.DependsOn, "client-generate") {
			t.Errorf("command %q dependsOn = %v, want it to hold client-generate", name, command.DependsOn)
		}
	}
}

// TestTheTestTypeCheckRunsUnlessTypesIsOff checks that the test command's
// types step is planned only while the types flag is on: an import turns it
// off for a test script that type-checked nothing.
func TestTheTestTypeCheckRunsUnlessTypesIsOff(t *testing.T) {
	m := loadExtensionManifest(t)
	flag, ok := m.Commands["test"].Flags["types"]
	if !ok || flag.Type != "boolean" || flag.Default != true {
		t.Fatalf("test types flag = %+v (present %v), want a boolean on by default", flag, ok)
	}
	for _, step := range m.Commands["test"].Run {
		if step.ID == "types" && step.If != "params.types" {
			t.Errorf("test types step if = %q, want params.types", step.If)
		}
	}
}

// TestArchivesStepActivatesOnlyOnATypeScriptProject pins the gate that keeps
// this extension's archive packager off a project another language extension
// packages. The CLI gives a command with injected publish channels to the
// project that bears the extension's own name, so without the gate the
// @putnami/typescript project, a Go project whose archives @putnami/go
// writes, planned both packagers on the same declared outputs.
func TestArchivesStepActivatesOnlyOnATypeScriptProject(t *testing.T) {
	m := loadExtensionManifest(t)
	command, ok := m.Commands["package"]
	if !ok {
		t.Fatal("manifest command package is missing")
	}
	for _, step := range command.Run {
		if step.Task != "package-archives" {
			continue
		}
		if step.Activation == nil || !slices.Contains(step.Activation.Files, "package.json") {
			t.Fatalf("package step %q must activate on package.json only, got %+v", step.ID, step.Activation)
		}
		return
	}
	t.Fatal("package command has no package-archives step")
}

// TestThePortConfigKeysTheImageThroughTheCompileStep pins where the image
// port's conf files enter the docker step's key. package-docker keeps the
// default project-tree hash, which skips hidden files, so the two conf files
// are config inputs of build-compile, whose key the docker step folds. A files
// list on package-docker would replace that tree hash for the image step of an
// image project and make every git-ignored file it selects a required input.
func TestThePortConfigKeysTheImageThroughTheCompileStep(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "images", "the-image-port-is-the-project-port")
	m := loadExtensionManifest(t)
	docker := m.Tasks["package-docker"]
	if docker.Cache != nil && docker.Cache.Key != nil && len(docker.Cache.Key.Files) > 0 {
		t.Errorf("package-docker cache key files = %v, want none: the default project-tree hash", docker.Cache.Key.Files)
	}
	var dockerStep *proto.PipelineStep
	for i, step := range m.Commands["package"].Run {
		if step.ID == "docker" {
			dockerStep = &m.Commands["package"].Run[i]
		}
	}
	if dockerStep == nil || dockerStep.Task != "package-docker" || !slices.Contains(dockerStep.DependsOn, "compile") {
		t.Fatalf("package's docker step = %+v, want package-docker after compile, whose key holds the port config", dockerStep)
	}
	config, ok := m.Tasks["build-compile"].Inputs["config"]
	if !ok {
		t.Fatal("build-compile declares no config input")
	}
	for _, want := range []string{"conf/.env.yaml", "conf/.env.production.yaml"} {
		if !slices.Contains(config.Files, want) {
			t.Errorf("build-compile config input files = %v, want %q among them", config.Files, want)
		}
	}
}

// TestTasksDeclareTheTreeFactsTheyRead pins the tree facts each task reads
// from its job context: a fact a task reads and does not declare would answer
// from git, and one it declares and does not read moves its key for nothing.
// The lint tasks declare none: the skip guard reads the files their key holds.
// build-tsc reads its outputs' tracked and unignored paths from the candidate
// cut. build-emit lists its own project's files from the same cut.
// validate-api keeps the release
// baseline: releaseBaselineFiles adds nothing to a
// key, and candidateFiles adds the working tree's candidate cut.
func TestTasksDeclareTheTreeFactsTheyRead(t *testing.T) {
	facts := map[string]bool{
		proto.RuntimeInputTrackedFiles: true, proto.RuntimeInputIgnoredDirectories: true,
		proto.RuntimeInputRepository: true, proto.RuntimeInputReleaseBaseline: true,
		proto.RuntimeInputReleaseBaselineFiles: true, proto.RuntimeInputCandidateFiles: true,
		proto.RuntimeInputWorkspaceCandidateFiles: true,
	}
	want := map[string][]string{
		"build-emit":   {proto.RuntimeInputCandidateFiles},
		"build-tsc":    {proto.RuntimeInputCandidateFiles},
		"validate-api": {proto.RuntimeInputCandidateFiles, proto.RuntimeInputReleaseBaseline, proto.RuntimeInputReleaseBaselineFiles},
	}
	m := loadExtensionManifest(t)
	// validate-api keeps every other input of its key.
	var inputs []string
	for input := range m.Tasks["validate-api"].Inputs {
		inputs = append(inputs, input)
	}
	slices.Sort(inputs)
	if want := []string{"candidateFiles", "parser", "releaseBaseline", "releaseBaselineFiles", "sources", "support-catalog"}; !slices.Equal(inputs, want) {
		t.Errorf("validate-api declares the inputs %v, want %v", inputs, want)
	}
	for name, task := range m.Tasks {
		var got []string
		for input, port := range task.Inputs {
			if port.From == proto.TaskInputFromRuntime && facts[input] {
				got = append(got, input)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s declares the tree facts %v, want %v", name, got, want[name])
		}
	}
}

// With CI set, the flag defaults pick the read-only step: lint plans no task
// that writes sources. Without CI, lint keeps the steps that fix, and
// --fix=false picks the read-only step there too. The flag keys only the tasks
// that read it, so CI and local runs share the entries of the others.
func TestWithCISetLintSchedulesNoStepThatWritesSources(t *testing.T) {
	spectest.Proves(t, lintFeature, "lint", "with-ci-set-lint-schedules-no-step-that-writes-sources")
	m := loadExtensionManifest(t)
	command := m.Commands["lint"]
	if flag := command.Flags["fix"]; flag.DefaultFor(false) != true || flag.DefaultFor(true) != false {
		t.Errorf("lint --fix defaults = %v locally, %v with CI; want true and false", flag.DefaultFor(false), flag.DefaultFor(true))
	}
	// scheduled returns the tasks of the lint steps whose condition holds on
	// the flag defaults, with overrides set.
	scheduled := func(ci bool, overrides proto.ParamMap) []string {
		params := proto.ParamMap{}
		for name, flag := range command.Flags {
			if value := flag.DefaultFor(ci); value != nil {
				params[name] = value
			}
		}
		maps.Copy(params, overrides)
		var tasks []string
		for _, step := range command.Run {
			active, valid := proto.EvaluateExpressionChecked(step.If, &proto.WhenContext{Params: params})
			if !valid {
				t.Fatalf("lint step %s: condition %q does not resolve on %v", step.ID, step.If, params)
			}
			if active {
				tasks = append(tasks, step.Task)
			}
		}
		slices.Sort(tasks)
		return tasks
	}
	writesSources := func(name string) bool {
		task := m.Tasks[name]
		return slices.ContainsFunc(task.Writes, func(ref proto.ResourceRef) bool { return ref.ID == "sources" }) ||
			(task.Declares != nil && task.Declares.MutatesSources)
	}
	for _, run := range []struct {
		name      string
		ci        bool
		overrides proto.ParamMap
		want      []string
	}{
		{"with CI set", true, nil, []string{"lint-all"}},
		{"--fix=false", false, proto.ParamMap{"fix": false}, []string{"lint-all"}},
		{"without CI", false, nil, []string{"lint-check", "lint-format"}},
		{"the named remedy --fix with CI set", true, proto.ParamMap{"fix": true}, []string{"lint-check", "lint-format"}},
	} {
		got := scheduled(run.ci, run.overrides)
		if !slices.Equal(got, run.want) {
			t.Errorf("%s: lint schedules %v, want %v", run.name, got, run.want)
		}
		if slices.Contains(run.want, "lint-all") {
			for _, task := range got {
				if writesSources(task) {
					t.Errorf("%s: lint schedules %s, which writes sources", run.name, task)
				}
			}
		}
	}
	for name, task := range m.Tasks {
		_, keyed := task.Inputs["fix"]
		if want := writesSources(name); keyed != want {
			t.Errorf("%s keys on --fix = %t, want %t: only the tasks that write read the flag", name, keyed, want)
		}
	}
}

// TestATaskKeysALockfileOnlyWhenItDeclaresWhatTheLockfileVerifies pins the
// declared dependencies: every task that keys a package manager's lockfile
// declares the packages that lockfile verifies, through the port that keys
// it, so a changed lockfile re-keys exactly the tasks that declare it, and
// every cached task that keys bun.lock declares it.
func TestATaskKeysALockfileOnlyWhenItDeclaresWhatTheLockfileVerifies(t *testing.T) {
	m := loadExtensionManifest(t)
	lockfiles := []string{"bun.lock", "bun.lockb", "npm-shrinkwrap.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock"}
	declaring := 0
	for name, task := range m.Tasks {
		declared := map[string]bool{}
		if task.Declares != nil {
			for _, dependency := range task.Declares.Dependencies {
				if dependency.Ecosystem != "npm" {
					t.Errorf("task %q declares a dependency of ecosystem %q, want npm", name, dependency.Ecosystem)
				}
				declared[dependency.Input+" "+dependency.Lockfile] = true
			}
		}
		if len(declared) > 0 {
			declaring++
		}
		for portName, port := range task.Inputs {
			if port.From != proto.TaskInputFromProject && port.From != proto.TaskInputFromWorkspace && port.From != proto.TaskInputFromClosure {
				continue
			}
			for _, lockfile := range lockfiles {
				if slices.Contains(port.Files, lockfile) && !declared[portName+" "+lockfile] {
					t.Errorf("task %q keys %s through input %q but does not declare the packages it verifies", name, lockfile, portName)
				}
			}
		}
	}
	if declaring == 0 {
		t.Fatal("no task declares a lockfile-verified dependency")
	}
}
