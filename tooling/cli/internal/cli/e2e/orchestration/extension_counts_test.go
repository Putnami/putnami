package orchestration

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/internal/cli/clitest"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/repotest"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// extensionCase is the fixture of one extension built here: a workspace that
// loads it from this tree, with one small project it serves, and the ceilings
// of the counts that workspace holds.
type extensionCase struct {
	// name is the extension, as a subtest names it.
	name string
	// extensions are the extensions built here whose processes the case's
	// ledgers hold, by name.
	extensions []string
	// links are the directories of this tree the workspace links, by their
	// path in the workspace: the extensions it loads under .ext, which the
	// project scan never enters, and the packages an install would put in
	// node_modules.
	links map[string]string
	// copies are the files of this tree the workspace holds, by their path
	// in the workspace.
	copies map[string]string
	// tools are the programs the case runs that must be on PATH.
	tools []string
	// requires are the paths of this tree the case reads that an install
	// writes, such as a package's node_modules.
	requires []string
	// provisioned returns the executables of the tools the case's extensions
	// run that a run would otherwise download: on PATH or under the machine's
	// Putnami home. Their directories go first on the case's PATH.
	provisioned func(t *testing.T) []string
	// toolchains are the pins this repository's lock gives the workspace.
	toolchains []string
	// files are the workspace's files, putnami.workspace.json included.
	files map[string]string
	// setup are the CLI invocations that prepare the workspace before any run.
	setup [][]string
	// command is the gate the case runs, on one worker and from no task
	// history (clitest.ForgetTaskHistory), so its tasks run in the same order
	// from one run to the next.
	command []string
	// cold is the ceiling ledger of a run with --no-cache, every task
	// executed: each count of the run is at most its count here.
	cold string
	// plan is the ceiling ledger of planning the unchanged workspace, the
	// same command with --dry-run, which executes nothing, after that run in
	// a settled work tree (clitest.SettleWorkTree). A dry run keys its plan
	// to show what the cache serves, from the Git answers the run before it
	// kept in the input record while their witnesses hold.
	plan string
	// settles is whether the case holds that a run after a run of the
	// unchanged workspace executes no task but everyRun.
	settles bool
	// settings is how many settings commands the case's runtime toolchains
	// declare: each runs at most once per run, planning an unchanged workspace
	// included, as an engine process of kind other, and a witnessed one not
	// while the answer it recorded holds.
	settings int
	// everyRun are the keys of the tasks that execute on every run of the
	// unchanged workspace, each named with the reason it is never served from
	// the cache.
	everyRun []string
	// edits are the changes the case makes after its unchanged runs, in
	// order, each followed by a run that must pass.
	edits []caseEdit
	// proves are the spec checks the case proves, each as feature,
	// requirement and check.
	proves [][3]string
	// framework is whether a run of the case executes the TypeScript
	// framework's sources, which its links name: an extension of the framework
	// or a package of it the workspace installs. TestTheFrameworkExtensionCounts
	// holds such a case, keyed on those sources, and TestTheExtensionCounts the
	// others, so an edit of the framework runs only the cases it can reach.
	framework bool
}

// caseEdit is one change to an extension case's workspace or environment,
// and the keys of the tasks the run after it must execute.
type caseEdit struct {
	// files are written, by their path in the workspace.
	files map[string]string
	// env are set in the environment the runs inherit.
	env     map[string]string
	reKeyed []string
}

// registries are the registries of this repository's workspace, so a job
// resolves the credential of each host it reaches as it does here.
const registries = `{"npm": {"scopes": {"@putnami": "https://npm.putnami.dev"}},` +
	` "go": {"origin": "https://go.putnami.dev", "proxy": ["https://proxy.golang.org", "direct"]}}`

var goFiles = map[string]string{
	".gitignore": ".putnami\n.gen\n",
	// The workspace configures Go settings, which key the Go tasks: an
	// unchanged run still executes no task.
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/go", "/.ext/dev"], "includes": ["lib"],` +
		` "registries": ` + registries + `,` +
		` "options": {"@putnami/go": {"environment": {"GOFLAGS": "-tags=counts", "CGO_CFLAGS": "-O2"}}}}` + "\n",
	"lib/putnami.json": `{"name": "lib", "extensions": ["@putnami/go"]}` + "\n",
	"lib/go.mod":       "module example.com/lib\n\ngo 1.26\n",
	"lib/lib.go":       "// Package lib adds.\npackage lib\n\n// Add returns a plus b.\nfunc Add(a, b int) int { return a + b }\n",
	"lib/lib_test.go": "package lib\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n" +
		"\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"1 + 2 != 3\")\n\t}\n}\n",
}

var typescriptFiles = map[string]string{
	".gitignore":   ".putnami\n.gen\nnode_modules\ndist\n*.tsbuildinfo\n.env.local\n",
	"package.json": `{"name": "counts", "private": true, "packageManager": "bun@1.4.5", "workspaces": ["lib"]}` + "\n",
	// The workspace configures a setting of the extension, which the key of
	// every task that starts Bun or Node reads.
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/typescript", "/.ext/dev"], "includes": ["lib"],` +
		` "registries": ` + registries + `,` +
		` "options": {"@putnami/typescript": {"environment": {"ESLINT_USE_FLAT_CONFIG": "true"}}}}` + "\n",
	// The project's files are written as its lint formats them, so the first
	// run rewrites no source and the next run finds the tree it left.
	"lib/putnami.json": `{ "name": "lib", "extensions": ["@putnami/typescript"] }` + "\n",
	"lib/package.json": "{\n\t\"name\": \"lib\",\n\t\"type\": \"module\",\n\t\"main\": \"dist/index.js\",\n" +
		"\t\"types\": \"dist/index.d.ts\",\n\t\"scripts\": {\n\t\t\"build\": \"tsc -b\"\n\t}\n}\n",
	"lib/tsconfig.json": "{\n\t\"compilerOptions\": {\n\t\t\"composite\": true,\n\t\t\"rootDir\": \"src\",\n" +
		"\t\t\"outDir\": \"dist\",\n\t\t\"module\": \"nodenext\",\n\t\t\"target\": \"es2022\",\n" +
		"\t\t\"strict\": true,\n\t\t\"types\": []\n\t},\n\t\"include\": [\"src\"]\n}\n",
	"lib/src/index.ts": "export const add = (a: number, b: number): number => a + b;\n",
}

var sddFiles = map[string]string{
	".gitignore":             ".putnami\n.gen\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/sdd"], "includes": ["lib"]}` + "\n",
	"lib/putnami.json":       `{"name": "lib", "extensions": ["@putnami/sdd"]}` + "\n",
	"lib/putnami.features.json": `{"protocolVersion": 2, "namespace": "counts", "features": [{"id": "counts/add",` +
		` "type": "feature", "name": "Add", "outcome": "Two numbers add", "owner": "counts", "target": "coded",` +
		` "requirements": [{"id": "adds", "stage": "coded", "evidenceKinds": ["attestation"]}]}]}` + "\n",
}

var rustFiles = map[string]string{
	".gitignore":               ".putnami\ntarget\n",
	"putnami.workspace.json":   `{"name": "counts", "extensions": ["/.ext/rust", "/.ext/dev"], "includes": ["lib"]}` + "\n",
	"lib/putnami.json":         `{"name": "lib", "extensions": ["@putnami/rust"]}` + "\n",
	"lib/.config/nextest.toml": "[profile.ci.junit]\npath = \"junit.xml\"\n",
	"lib/Cargo.toml":           "[package]\nname = \"lib\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
	"lib/Cargo.lock":           "# This file is automatically @generated by Cargo.\n# It is not intended for manual editing.\nversion = 4\n\n[[package]]\nname = \"lib\"\nversion = \"0.1.0\"\n",
	"lib/src/lib.rs": "/// Returns a plus b.\npub fn add(a: i64, b: i64) -> i64 {\n    a + b\n}\n\n#[cfg(test)]\nmod tests {\n" +
		"    #[test]\n    fn adds() {\n        assert_eq!(super::add(1, 2), 3);\n    }\n}\n",
}

// rubyFiles is a gem with no dependency whose lint is Ruby's syntax check and
// which has no test, so a run needs no gem from the network. Its frozen
// bundle keeps Bundler from rewriting the lockfile.
var rubyFiles = map[string]string{
	".gitignore":             ".putnami\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/ruby", "/.ext/dev"], "includes": ["lib"]}` + "\n",
	"lib/putnami.json": `{"name": "lib", "extensions": ["@putnami/ruby"],` +
		` "options": {"@putnami/ruby": {"tasks": {"lint": {"steps": [["ruby", "-wc", "lib/greet.rb"]]}}}}}` + "\n",
	"lib/.bundle/config": "---\nBUNDLE_FROZEN: \"true\"\n",
	"lib/Gemfile":        "source \"https://rubygems.org\"\n",
	"lib/Gemfile.lock":   "GEM\n  remote: https://rubygems.org/\n  specs:\n\nPLATFORMS\n  ruby\n\nDEPENDENCIES\n",
	"lib/lib/greet.rb":   "# Greets a name.\ndef greet(name)\n  \"hello #{name}\"\nend\n",
}

// phpFiles is a package with no dependency whose lint is PHP's syntax check
// and which has no test, so a run needs no package from the network.
var phpFiles = map[string]string{
	".gitignore":             ".putnami\nvendor\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/php", "/.ext/dev"], "includes": ["lib"]}` + "\n",
	"lib/putnami.json": `{"name": "lib", "extensions": ["@putnami/php"],` +
		` "options": {"@putnami/php": {"tasks": {"lint": {"steps": [["php", "-l", "src/Greet.php"]]}, "test": null}}}}` + "\n",
	"lib/composer.json": `{"name": "counts/lib", "require": {}}` + "\n",
	"lib/composer.lock": `{"content-hash": "", "packages": [], "packages-dev": []}` + "\n",
	"lib/src/Greet.php": "<?php\n\nfunction greet(string $name): string\n{\n    return \"hello $name\";\n}\n",
}

// clientgenFiles is a provider whose OpenAPI contract generates a TypeScript
// client, as in the client generation cache test.
var clientgenFiles = map[string]string{
	".gitignore":             "node_modules\n.putnami\n.gen\nclients/ts/src\n",
	"biome.json":             `{"root": true, "formatter": {"indentStyle": "space", "indentWidth": 2, "lineWidth": 120}}` + "\n",
	"package.json":           `{"name": "counts", "private": true, "packageManager": "bun@1.4.5", "workspaces": ["clients/ts"]}` + "\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/typescript", "/.ext/dev", "/.ext/clientgen"], "includes": ["provider", "clients/ts"]}` + "\n",
	"provider/putnami.json":  `{"name": "provider", "extensions": ["@putnami/typescript", "@putnami/clientgen"]}` + "\n",
	"provider/package.json":  `{"name": "provider", "private": true}` + "\n",
	"clients/ts/putnami.json": `{"name": "client", "type": "library", "extensions": ["@putnami/typescript", "@putnami/clientgen"],` +
		` "generatedFrom": {"service": "catalog.items", "language": "ts"}}` + "\n",
	"clients/ts/package.json": `{"name": "@example/items-client", "version": "0.0.0", "main": "src/index.ts",` +
		` "exports": {".": "./src/index.ts"}, "dependencies": {"@putnami/client": "workspace:*"}}` + "\n",
}

// The engine reads the index and the work tree in-process: the one config
// call of a cold ceiling reads Git's configuration for it, and the listings it
// replaced leave ls-files.
var extensionCases = []extensionCase{
	{
		name:        "go",
		extensions:  []string{"@putnami/go"},
		provisioned: goLintTools,
		links:       map[string]string{".ext/go": "go/extension", ".ext/dev": "tooling/dev"},
		tools:       []string{"go"},
		toolchains:  []string{"go"},
		files:       goFiles,
		setup:       [][]string{{"projects", "sync"}},
		command:     []string{"lint,test,build", "--all", "--max-parallel", "1"},
		// ls-files 2: each run lists the directories Git ignores itself; no memo of an earlier invocation answers it.
		// other 1: at most the Go toolchain's settings command, go env, in a run that holds no answer of it; 0 once the first run recorded the answer under the witness putnami-go names. TestTheGoSettingsAnswerIsHeldUntilItsWitnessMoves proves the 0.
		cold:     "engine job 9 · cli 1 · git 14 · other 1 | engine git config 1 · for-each-ref 1 · ls-files 2 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:     "engine other 1 | engine git none | jobs none | jobs git none",
		settles:  true,
		settings: 1,
	},
	{
		name:        "typescript",
		extensions:  []string{"@putnami/typescript"},
		provisioned: pinnedBun,
		links: map[string]string{
			".ext/typescript": "typescript/extension", ".ext/dev": "tooling/dev",
			"node_modules/typescript": "node_modules/typescript", "node_modules/@biomejs/biome": "node_modules/@biomejs/biome",
		},
		toolchains: []string{"bun", "go"},
		files:      typescriptFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"lint,test,build", "--all", "--max-parallel", "1"},
		// ls-files 2: each run lists the directories Git ignores itself; no memo of an earlier invocation answers it.
		cold:    "engine job 8 · control 1 · git 14 | engine git config 1 · for-each-ref 1 · ls-files 2 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine git 1 | engine git status 1 | jobs none | jobs git none",
		settles: true,
		edits: []caseEdit{
			// Bun loads the project's .env files, ignored ones included.
			{files: map[string]string{"lib/.env.local": "GREETING=hello\n"}, reKeyed: []string{"/lib:build~generate"}},
			// NODE_OPTIONS is a machine value: another one re-keys the
			// extension's tasks and never stops the plan.
			{env: map[string]string{"NODE_OPTIONS": "--max-old-space-size=1536"}, reKeyed: []string{"/lib:build~generate"}},
		},
		proves: [][3]string{
			{"cli/task-environment", "an-unchanged-typescript-workspace-with-settings-executes-no-task", "an-unchanged-typescript-run-with-a-setting-executes-no-task"},
		},
	},
	{
		name:       "sdd",
		extensions: []string{"@putnami/sdd"},
		links:      map[string]string{".ext/sdd": "tooling/sdd-extension"},
		toolchains: []string{"go"},
		files:      sddFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		cold:       "engine job 13 · git 14 | engine git check-ignore 1 · config 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:       "engine none | engine git none | jobs none | jobs git none",
		// The checks of the squash message and the coverage ratchet are
		// served from the cache: their keys hold the message, the workspace
		// option and the change history they read.
		settles: true,
	},
	{
		name:        "clientgen",
		extensions:  []string{"@putnami/clientgen"},
		provisioned: pinnedBun,
		links: map[string]string{
			".ext/typescript": "typescript/extension", ".ext/dev": "tooling/dev", ".ext/clientgen": "tooling/clientgen-extension",
			"clients/ts/node_modules/@putnami/client":              "typescript/framework/client",
			"clients/ts/node_modules/.bin/putnami-client-generate": "typescript/framework/client/bin/generate.ts",
		},
		requires:   []string{"typescript/framework/client/node_modules"},
		copies:     map[string]string{"provider/schema/openapi.json": "typescript/samples/10-service-to-service/schema/openapi.json"},
		toolchains: []string{"bun", "go"},
		files:      clientgenFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"client-generate", "--projects", "client", "--max-parallel", "1"},
		framework:  true,
		cold:       "engine job 1 · control 1 · git 15 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 2 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:       "engine git 2 | engine git diff 1 · status 1 | jobs none | jobs git none",
		settles:    true,
	},
	{
		name:        "rust",
		extensions:  []string{"@putnami/rust"},
		provisioned: rustTestTools,
		links:       map[string]string{".ext/rust": "rust/extension", ".ext/dev": "tooling/dev"},
		tools:       []string{"cargo"},
		toolchains:  []string{"go"},
		files:       rustFiles,
		setup:       [][]string{{"projects", "sync"}},
		command:     []string{"lint,test,build", "--all", "--max-parallel", "1"},
		// The config call reads Git's configuration for the in-process
		// listings; the ls-files they replace are not measured here
		// (cargo-nextest absent), so their count keeps its ceiling.
		cold:    "engine job 4 · git 18 | engine git check-ignore 1 · config 1 · diff 1 · for-each-ref 1 · ls-files 4 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine git 9 | engine git diff 1 · for-each-ref 1 · rev-parse 3 · show 1 · status 1 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		settles: true,
	},
	{
		name:       "ruby",
		extensions: []string{"@putnami/ruby"},
		links:      map[string]string{".ext/ruby": "ruby/extension", ".ext/dev": "tooling/dev"},
		tools:      []string{"ruby", "bundle"},
		toolchains: []string{"go"},
		files:      rubyFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"lint,test", "--all", "--max-parallel", "1"},
		// other 1: the probe of the optional Ruby runtime toolchain, which a
		// Ruby that is not the pinned one may answer on a run.
		cold:     "engine job 4 · git 14 · other 1 | engine git diff 1 · for-each-ref 1 · ls-files 2 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:     "engine git 2 · other 1 | engine git diff 1 · status 1 | jobs none | jobs git none",
		settings: 1,
		settles:  true,
		// The install step of each command checks the bundle on every run:
		// it is uncached, since what it checks is outside the workspace.
		everyRun: []string{"/lib:lint~install", "/lib:test~install"},
	},
	{
		name:        "php",
		extensions:  []string{"@putnami/php"},
		provisioned: pinnedComposer,
		links:       map[string]string{".ext/php": "php/extension", ".ext/dev": "tooling/dev"},
		tools:       []string{"php"},
		toolchains:  []string{"go"},
		files:       phpFiles,
		setup:       [][]string{{"projects", "sync"}},
		command:     []string{"lint,test", "--all", "--max-parallel", "1"},
		cold:        "engine job 0",
		plan:        "engine job 0",
		settles:     true,
	},
	{
		name:       "java",
		extensions: []string{"@putnami/java"},
		links:      map[string]string{".ext/java": "java/extension", ".ext/dev": "tooling/dev"},
		tools:      []string{"javac", "mvn"},
		toolchains: []string{"go"},
		files:      javaFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"lint,test,build", "--all", "--max-parallel", "1"},
		cold:       "engine job 3 · git 13 | engine git diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:       "engine git 2 | engine git diff 1 · status 1 | jobs none | jobs git none",
		settles:    true,
	},
	{
		name:       "shell",
		extensions: []string{"sample/shell-extension"},
		links:      map[string]string{".ext/shell": "tooling/samples/shell-extension"},
		tools:      []string{"bash", "make", "jq"},
		files:      shellFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"test", "--all", "--max-parallel", "1"},
		cold:       "engine job 2 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:       "engine git 2 | engine git diff 1 · status 1 | jobs none | jobs git none",
	},
	{
		name:        "web",
		extensions:  []string{"@putnami/application", "@putnami/web"},
		provisioned: pinnedBun,
		links: map[string]string{
			".ext/typescript": "typescript/extension", ".ext/dev": "tooling/dev",
			".ext/application": "typescript/framework/application", ".ext/web": "typescript/framework/web",
			"node_modules/typescript": "node_modules/typescript", "node_modules/@biomejs/biome": "node_modules/@biomejs/biome",
		},
		requires:   []string{"typescript/framework/application/node_modules", "typescript/framework/web/node_modules"},
		toolchains: []string{"bun", "go"},
		files:      webFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"build", "--all", "--max-parallel", "1"},
		framework:  true,
		// ls-files 2: each run lists the directories Git ignores itself; no memo of an earlier invocation answers it.
		cold: "engine job 5 · control 1 · git 14 | engine git config 1 · for-each-ref 1 · ls-files 2 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan: "engine git 1 | engine git status 1 | jobs none | jobs git none",
	},
	{
		name:       "cloud",
		extensions: []string{"@putnami/cloud"},
		links:      map[string]string{".ext/cloud": "cloud/extension"},
		toolchains: []string{"go"},
		files:      cloudFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		cold:       "engine job 1 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:       "engine git 2 | engine git diff 1 · status 1 | jobs none | jobs git none",
	},
	{
		name:       "bazel",
		extensions: []string{"@putnami/bazel"},
		links:      map[string]string{".ext/bazel": "integrations/bazel", ".ext/dev": "tooling/dev"},
		toolchains: []string{"go"},
		files:      bazelFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// job 2: the graph check and the version pin check of @putnami/dev.
		cold:    "engine job 2 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
		// The graph check is planned, since the root holds the tool's files,
		// and uncached by verdict (uncachedByVerdict).
		everyRun: []string{"counts:validate~@putnami/bazel~bazel-graph-check"},
	},
	{
		name:       "pants",
		extensions: []string{"@putnami/pants"},
		links:      map[string]string{".ext/pants": "integrations/pants", ".ext/dev": "tooling/dev"},
		toolchains: []string{"go"},
		files:      pantsFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// job 2: the graph check and the version pin check of @putnami/dev.
		cold:    "engine job 2 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
		// The graph check is planned, since the root holds the tool's files,
		// and uncached by verdict (uncachedByVerdict).
		everyRun: []string{"counts:validate~@putnami/pants~pants-graph-check"},
	},
	{
		name:       "moon",
		extensions: []string{"@putnami/moon"},
		links:      map[string]string{".ext/moon": "integrations/moon", ".ext/dev": "tooling/dev"},
		toolchains: []string{"go"},
		files:      moonFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// ls-files 2: each run lists the directories Git ignores itself; no memo of an earlier invocation answers it.
		// job 2: the graph check and the version pin check of @putnami/dev.
		cold:    "engine job 2 · git 15 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 2 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
		// The graph check is planned, since the root holds the tool's files,
		// and uncached by verdict (uncachedByVerdict).
		everyRun: []string{"counts:validate~@putnami/moon~moon-graph-check"},
	},
	{
		name:       "turbo",
		extensions: []string{"@putnami/turbo"},
		links:      map[string]string{".ext/turbo": "integrations/turbo", ".ext/dev": "tooling/dev"},
		toolchains: []string{"go"},
		files:      turboFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// job 2: the graph check and the version pin check of @putnami/dev.
		cold:    "engine job 2 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
		// The graph check is planned, since the root holds the tool's files,
		// and uncached by verdict (uncachedByVerdict).
		everyRun: []string{"counts:validate~@putnami/turbo~turbo-graph-check"},
	},
	{
		name:       "next",
		extensions: []string{"@putnami/next"},
		links:      map[string]string{".ext/next": "integrations/next", ".ext/dev": "tooling/dev"},
		toolchains: []string{"go"},
		files:      nextFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// job 2: the check of the apps' putnami.json and the version pin check of @putnami/dev.
		cold:    "engine job 2 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
		// The check is planned, since the workspace holds a Next.js config,
		// and uncached by verdict (uncachedByVerdict).
		everyRun: []string{"counts:validate~@putnami/next~next-graph-check"},
	},
	{
		name:       "nx",
		extensions: []string{"@putnami/nx"},
		links:      map[string]string{".ext/nx": "integrations/nx", ".ext/dev": "tooling/dev"},
		toolchains: []string{"go"},
		files:      nxFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// job 2: the graph check and the version pin check of @putnami/dev.
		cold:    "engine job 2 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
		// The graph check is planned, since the root holds the tool's files,
		// and uncached by verdict (uncachedByVerdict).
		everyRun: []string{"counts:validate~@putnami/nx~nx-graph-check"},
	},
	{
		name:       "rush",
		extensions: []string{"@putnami/rush"},
		links:      map[string]string{".ext/rush": "integrations/rush", ".ext/dev": "tooling/dev"},
		toolchains: []string{"go"},
		files:      rushFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// job 2: the graph check and the version pin check of @putnami/dev.
		cold:    "engine job 2 · git 14 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 1 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
		// The graph check is planned, since the root holds the tool's files,
		// and uncached by verdict (uncachedByVerdict).
		everyRun: []string{"counts:validate~@putnami/rush~rush-graph-check"},
	},
	{
		// The six delegated tools loaded in a workspace that holds none of
		// their root files, where no tool's sync finds a graph: no graph check
		// is planned, and the run, which has nothing to do, succeeds and starts
		// nothing.
		name: "delegated tools absent",
		links: map[string]string{
			".ext/bazel": "integrations/bazel", ".ext/pants": "integrations/pants", ".ext/nx": "integrations/nx",
			".ext/moon": "integrations/moon", ".ext/turbo": "integrations/turbo", ".ext/rush": "integrations/rush",
			".ext/dev": "tooling/dev",
		},
		toolchains: []string{"go"},
		files:      delegatedToolsAbsentFiles,
		setup:      [][]string{{"projects", "sync"}},
		command:    []string{"validate", "--all", "--max-parallel", "1"},
		// config 1: the witness of the Git answers the run keeps reads the
		// configuration, which no other read of this run opens.
		// ls-files 2: each run lists the directories Git ignores itself; no memo of an earlier invocation answers it.
		// job 1: the version pin check of @putnami/dev, the one step planned.
		cold:    "engine job 1 · git 15 | engine git config 1 · diff 1 · for-each-ref 1 · ls-files 2 · rev-parse 5 · show 1 · status 2 · symbolic-ref 1 · tag 1 | jobs none | jobs git none",
		plan:    "engine none | engine git none | jobs none | jobs git none",
		settles: true,
	},
}

// TestTheExtensionCounts holds, for each extension built here, what a small
// workspace it serves starts under the case's ceilings: the job and control
// processes of the engine, the git calls of the engine and of the jobs, and
// the CLI starts of the jobs, in a run that executes every task, and in
// planning the unchanged workspace.
//
// It holds the cases that execute no source of the TypeScript framework;
// TestTheFrameworkExtensionCounts holds the others.
func TestTheExtensionCounts(t *testing.T) {
	repotest.Require(t)
	clitest.RequireShell(t)
	held, unwritten, settled, goSettled := holdExtensionCounts(t, false)
	// Each extension's plan holds its git calls alone: the handshakes, the
	// toolchain probes and the workspace probe are read from what the runs
	// before recorded. The proof needs a case that ran.
	if held > 0 {
		spectest.Proves(t, "cli/job-planning-execution", "the-cache-provider-owns-its-configuration",
			"planning-an-unchanged-workspace-starts-only-git")
	}
	// A settling case whose unchanged runs wrote nothing, before and after a
	// commit, proves the rule.
	if unwritten > 0 {
		spectest.Proves(t, "cli/job-planning-execution", "executed-directory-output-starts-empty",
			"an-unchanged-run-writes-no-file-in-the-work-tree")
	}
	// A stack extension that declares its environment catalog settles: its
	// keys read the catalog's machine values and files, and none moves
	// between two runs of one machine.
	if settled > 0 {
		spectest.Proves(t, "cli/task-environment", "a-key-reads-the-environment-its-catalog-names",
			"an-unchanged-stack-workspace-with-a-catalog-executes-no-task")
	}
	// The go case's workspace configures Go settings and a module proxy.
	if goSettled {
		spectest.Proves(t, "cli/task-environment", "an-unchanged-go-workspace-with-settings-executes-no-task",
			"the-go-case-with-settings-settles")
	}
}

// catalogCases are the cases of a stack extension that declares an
// environment catalog.
var catalogCases = []string{"go", "php", "ruby", "rust"}

// TestTheFrameworkExtensionCounts is TestTheExtensionCounts for the cases that
// execute the TypeScript framework's sources. @putnami/cli-repository-framework
// runs it, keyed on those sources, so an edit of the framework does not run the
// other cases.
func TestTheFrameworkExtensionCounts(t *testing.T) {
	repotest.RequireFramework(t)
	clitest.RequireShell(t)
	_, _, _, _ = holdExtensionCounts(t, true)
}

// holdExtensionCounts runs each extension case whose framework field is
// framework as a subtest, and returns how many cases planned the unchanged
// workspace with git calls alone, how many settling cases wrote nothing, and
// how many settling cases of a catalogCases extension executed no task. It
// also reports whether the go case, whose workspace configures Go settings,
// executed no task in its unchanged run.
func holdExtensionCounts(t *testing.T, framework bool) (held, unwritten, settled int, goSettled bool) {
	t.Helper()
	// The cases share one Putnami home, so its copies are made once. They run
	// one after another: each sets the process environment of its runs with
	// t.Setenv, and each run swaps the process streams and the working
	// directory.
	home := t.TempDir()
	ran := 0
	for _, tc := range extensionCases {
		if tc.framework != framework {
			continue
		}
		ran++
		t.Run(tc.name, func(t *testing.T) {
			for _, proof := range tc.proves {
				spectest.Proves(t, proof[0], proof[1], proof[2])
			}
			root := prepareExtensionCase(t, home, tc)
			// The first run prepares the extension runtimes, so the runs counted
			// build none. It runs on every worker, in the order its tasks take
			// there.
			if code, out := clitest.RunGateArgs(t, root, everyWorker(tc.command)...); code != 0 {
				t.Fatalf("putnami %v exit %d:\n%s", tc.command, code, out)
			}
			clitest.ForgetTaskHistory(t, root)
			// The counted runs follow a workspace left as the first run left
			// it, and keep in the input record what they read from it.
			clitest.SettleWorkTree(t, root)
			cold := clitest.RunCounts(t, root, append(tc.command, "--no-cache")...)
			clitest.ForgetTaskHistory(t, root)
			plan := clitest.PlanCounts(t, root, tc.command...)
			t.Logf("cold %d tasks: %s", cold.Tasks, cold.Ledger())
			t.Logf("plan: %s", plan.Ledger())
			// A run of the unchanged workspace after those is served from the
			// cache the first run filled on every worker: it executes no task
			// but those that run every time. It comes last, so the ledgers above
			// count what they counted before it.
			if tc.settles {
				trace, stop := scheduler.TraceKeys()
				defer stop()
				executed, ended := clitest.ExecutedTasks(t, root, tc.command...)
				stop()
				holdPrecomputedKeys(t, trace)
				if ended != cold.Tasks {
					t.Errorf("a run after a run of the unchanged workspace ended %d tasks, want the %d it selects", ended, cold.Tasks)
				}
				if !slices.Equal(sorted(executed), sorted(tc.everyRun)) {
					t.Errorf("a run after a run of the unchanged workspace executed %v, want only %v", executed, tc.everyRun)
				} else {
					if slices.Contains(catalogCases, tc.name) && cold.Tasks > 0 {
						settled++
					}
					if tc.name == "go" {
						goSettled = true
					}
				}
				if unchangedRunWritesNothing(t, root, tc.command) {
					unwritten++
				}
			}
			for _, edit := range tc.edits {
				for rel, content := range edit.files {
					if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				for name, value := range edit.env {
					t.Setenv(name, value)
				}
				executed, _ := clitest.ExecutedTasks(t, root, tc.command...)
				for _, key := range edit.reKeyed {
					if !slices.Contains(executed, key) {
						t.Errorf("after the edit of %v and %v, the run executed %v, not %s",
							slices.Sorted(maps.Keys(edit.files)), slices.Sorted(maps.Keys(edit.env)), executed, key)
					}
				}
			}
			holdCeiling(t, "a run with every task executed", cold.Ledger(), tc.cold)
			holdCeiling(t, "planning the unchanged workspace", plan.Ledger(), tc.plan)
			if startsOnlyGit(t, plan.Ledger(), tc.settings) {
				held++
			}
			if tc.name == "go" {
				unchangedRunReadsNoSource(t, root, tc.command)
			}
		})
	}
	if ran == 0 {
		t.Fatalf("no extension case has framework %v", framework)
	}
	return held, unwritten, settled, goSettled
}

// startsOnlyGit reports whether a plan's ledger names no process but the
// engine's git calls and the settings commands the case declares, whatever its
// ceiling allows.
func startsOnlyGit(t *testing.T, ledger string, settings int) bool {
	t.Helper()
	counts, err := parseLedger(ledger)
	if err != nil {
		t.Errorf("planning the unchanged workspace: %v", err)
		return false
	}
	for kind, n := range counts.engine {
		if kind == "other" && n <= settings {
			continue
		}
		if kind != "git" {
			t.Errorf("planning the unchanged workspace started engine %s processes, want git and %d settings commands alone: %s", kind, settings, ledger)
			return false
		}
	}
	if len(counts.jobs) > 0 || len(counts.jobsGit) > 0 {
		t.Errorf("planning the unchanged workspace started job processes, want git alone: %s", ledger)
		return false
	}
	return true
}

// prepareExtensionCase writes the case's workspace, with the case's pinned
// tools first on PATH and its own store, runs its setup and returns its root.
// home is the Putnami home the cases share.
func prepareExtensionCase(t *testing.T, home string, tc extensionCase) string {
	t.Helper()
	for name, value := range clitest.OuterRunEnvironment {
		t.Setenv(name, value)
	}
	clitest.UnsetHostRunEnvironment(t)
	tools := requireOffline(t, tc)
	t.Setenv("PUTNAMI_NO_AUTO_INSTALL", "1")
	// The engine probes each candidate of a pinned toolchain until one
	// answers with the pinned release: the pinned Go through GOROOT and
	// the case's pinned tools first on PATH make the first candidate
	// answer, whatever else the host's PATH holds. They stay where the
	// machine keeps them, outside the cases' Putnami home: each names its
	// own executable through its probe's self, so it answers from a
	// record once probed.
	goroot := goRoot(t)
	requireRecordable(t, filepath.Join(goroot, "bin", "go"))
	for _, tool := range tools {
		if filepath.Base(tool) == "bun" {
			requireRecordable(t, tool)
		}
	}
	putnamiHome(t, home)
	t.Setenv("GOROOT", goroot)
	dirs := []string{filepath.Join(goroot, "bin")}
	for _, tool := range tools {
		dirs = append(dirs, filepath.Dir(tool))
	}
	t.Setenv("PATH", strings.Join(append(dirs, os.Getenv("PATH")), string(os.PathListSeparator)))
	t.Setenv("PUTNAMI_STORE_DIR", t.TempDir())
	root := extensionWorkspace(t, tc)
	// Dated before the runs that prepare the case, the repository's state is
	// settled by the time the counted runs start.
	clitest.AntedateGitState(t, root)
	for _, args := range tc.setup {
		if code, out := clitest.RunGateArgs(t, root, args...); code != 0 {
			t.Fatalf("putnami %v exit %d:\n%s", args, code, out)
		}
	}
	// An install writes the lock again, without the pins of the
	// runtimes the workspace compiles from this tree.
	clitest.PinToolchains(t, repoRoot, root, tc.toolchains...)
	return root
}

// everyWorker is command without its --max-parallel limit.
func everyWorker(command []string) []string {
	out := make([]string, 0, len(command))
	for i := 0; i < len(command); i++ {
		if command[i] == "--max-parallel" {
			i++
			continue
		}
		out = append(out, command[i])
	}
	return out
}

// sorted is a sorted copy of keys.
func sorted(keys []string) []string {
	out := slices.Clone(keys)
	slices.Sort(out)
	return out
}

// unchangedRunWritesNothing holds that a run of the unchanged workspace writes
// no file in the work tree: it creates, removes, replaces or modifies none.
// A file is the same when its inode, size and modification time are. The
// run's own records under .putnami and Git's under .git are not the work tree.
// Neither a cache hit whose outputs the tree already holds, nor a task that
// executes on every run, rewrites a generated tree or a build stamp.
//
// It holds the same after a commit that changes no file: the first run after it
// writes each build stamp the new commit names, and the cache entries, keyed
// on the tree, still serve the generated trees that carry the earlier commit's
// stamp. A run after that one writes nothing either.
func unchangedRunWritesNothing(t *testing.T, root string, command []string) bool {
	t.Helper()
	// The probe records a witness only of paths older than the file index's
	// margin, and writes its witness file when it records one. A run past the
	// margin records every witness of the unchanged tree; the runs below
	// then hold them and write nothing.
	time.Sleep(fileindex.Margin + 100*time.Millisecond)
	clitest.RunCounts(t, root, command...)
	if !runWritesNothing(t, root, command) {
		return false
	}
	clitest.RunGit(t, root, "commit", "--allow-empty", "-m", "unchanged")
	for _, path := range writtenBy(t, root, command) {
		if !strings.HasSuffix("/"+path, "/.gen/version.json") {
			t.Errorf("the first run after a commit that changes no file wrote %s, want only the build stamps the commit names", path)
		}
	}
	return runWritesNothing(t, root, command)
}

// runWritesNothing runs command once in root and reports whether the run wrote
// no file in the work tree, failing t when it did.
func runWritesNothing(t *testing.T, root string, command []string) bool {
	t.Helper()
	witness := filepath.Join(root, ".putnami", workspace.GlobWitnessFilename)
	before, _ := os.ReadFile(witness)
	if written := writtenBy(t, root, command); len(written) > 0 {
		t.Errorf("a run of the unchanged workspace wrote %d files, want none: %v", len(written), written)
		if slices.Contains(written, ".putnami/"+workspace.GlobWitnessFilename) {
			after, _ := os.ReadFile(witness)
			// One error a line: the hosted report keeps the lines that carry
			// their test file's location, and only the first of them.
			for _, change := range witnessChanges(before, after) {
				t.Errorf("the run recorded its witnesses again: %s", change)
			}
		}
		return false
	}
	return true
}

// witnessFile is the probe's witness file (workspace.GlobWitnessFilename), as
// far as witnessChanges compares two of them.
type witnessFile struct {
	Version int    `json:"version"`
	Program string `json:"program"`
	Stamp   int64  `json:"stamp"`
	Ignored string `json:"ignored"`
	Paths   []struct {
		Path string                 `json:"p"`
		Stat map[string]json.Number `json:"s"`
	} `json:"paths"`
	Inputs []struct {
		Pattern string `json:"pattern"`
		Digest  string `json:"digest"`
	} `json:"inputs"`
}

// programChange names the parts of a program identity that moved: its build
// digest, its executable path and its file stat, which
// fileindex.ExecutableIdentity separates by a NUL byte. A link to the
// executable moves its stat although no byte of it changed.
func programChange(was, now string) string {
	names := []string{"build", "path", "stat"}
	before, after := strings.Split(was, "\x00"), strings.Split(now, "\x00")
	if len(before) != len(names) || len(after) != len(names) {
		return fmt.Sprintf("program %q, was %q", now, was)
	}
	var moved []string
	for i, name := range names {
		if before[i] != after[i] {
			moved = append(moved, fmt.Sprintf("%s %q, was %q", name, after[i], before[i]))
		}
	}
	return "program " + strings.Join(moved, "; ")
}

// maxWitnessChanges bounds the paths witnessChanges names one by one: a hard
// link that moves the status-change time of every output would fill the
// report otherwise.
const maxWitnessChanges = 5

// witnessChanges names what differs between two witness files, before nil
// when there was none: the format, the program and the ignored set, each
// input added, removed or whose digest moved, and each path added, removed or
// whose stat moved, with the fields that moved. A witness records a path's
// status-change time, which a hard link to the file moves although the run
// wrote nothing, so the fields name which time moved. A file recorded again
// with nothing moved says so: the run did not read or did not hold the file
// before.
func witnessChanges(before, after []byte) []string {
	var was, now witnessFile
	if err := json.Unmarshal(after, &now); err != nil {
		return []string{fmt.Sprintf("the file after the run does not parse: %v", err)}
	}
	if before == nil {
		return []string{fmt.Sprintf("no file before the run; %d inputs and %d paths after it", len(now.Inputs), len(now.Paths))}
	}
	if err := json.Unmarshal(before, &was); err != nil {
		return []string{fmt.Sprintf("the file before the run does not parse: %v", err)}
	}
	var changes []string
	if was.Version != now.Version {
		changes = append(changes, fmt.Sprintf("version %d, was %d", now.Version, was.Version))
	}
	if was.Program != now.Program {
		changes = append(changes, programChange(was.Program, now.Program))
	}
	if was.Ignored != now.Ignored {
		changes = append(changes, fmt.Sprintf("ignored set %q, was %q", now.Ignored, was.Ignored))
	}
	digests := map[string]string{}
	for _, input := range was.Inputs {
		digests[input.Pattern] = input.Digest
	}
	for _, input := range now.Inputs {
		digest, held := digests[input.Pattern]
		switch {
		case !held:
			changes = append(changes, "input "+input.Pattern+" added")
		case digest != input.Digest:
			changes = append(changes, "input "+input.Pattern+" digest moved")
		}
		delete(digests, input.Pattern)
	}
	for _, pattern := range slices.Sorted(maps.Keys(digests)) {
		changes = append(changes, "input "+pattern+" removed")
	}
	stats := map[string]map[string]json.Number{}
	for _, path := range was.Paths {
		stats[path.Path] = path.Stat
	}
	var paths []string
	for _, path := range now.Paths {
		stat, held := stats[path.Path]
		delete(stats, path.Path)
		if !held {
			paths = append(paths, "path "+path.Path+" added")
			continue
		}
		var moved []string
		for _, field := range slices.Sorted(maps.Keys(path.Stat)) {
			if stat[field] != path.Stat[field] {
				moved = append(moved, fmt.Sprintf("%s %s, was %s", field, path.Stat[field], stat[field]))
			}
		}
		if len(moved) > 0 {
			paths = append(paths, "path "+path.Path+": "+strings.Join(moved, "; "))
		}
	}
	for _, path := range slices.Sorted(maps.Keys(stats)) {
		paths = append(paths, "path "+path+" removed")
	}
	if len(paths) > maxWitnessChanges {
		paths = append(paths[:maxWitnessChanges], fmt.Sprintf("and %d more paths", len(paths)-maxWitnessChanges))
	}
	changes = append(changes, paths...)
	if len(changes) == 0 {
		changes = append(changes, "no input, path or stat moved: the run did not read or did not hold the file before")
	}
	return append(changes, fmt.Sprintf("written %dns after the file before, stamped %d", now.Stamp-was.Stamp, was.Stamp))
}

// writtenBy runs command once in root and returns, sorted, the work tree files
// the run created, removed, replaced or modified.
func writtenBy(t *testing.T, root string, command []string) []string {
	t.Helper()
	before := workTreeFiles(t, root)
	clitest.RunCounts(t, root, command...)
	after := workTreeFiles(t, root)
	var written []string
	for path, file := range after {
		if was, ok := before[path]; !ok || was != file {
			written = append(written, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			written = append(written, path)
		}
	}
	slices.Sort(written)
	return written
}

// workTreeFile is what tells two states of one work tree file apart. A
// status-change time or a link count moves when the store links a file it
// captures, which writes nothing in the tree, so neither is part of it.
type workTreeFile struct {
	inode    uint64
	size     int64
	modified int64
}

// workTreeFiles reads every file of the work tree at root, outside the .git
// and .putnami directories at its root, by its slash path relative to root.
// It reads the probe's witness file under .putnami too: a run whose witnesses
// held writes it no more than the tree.
func workTreeFiles(t *testing.T, root string) map[string]workTreeFile {
	t.Helper()
	files := map[string]workTreeFile{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); filepath.Dir(path) == root && (name == ".git" || name == ".putnami") {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file := workTreeFile{size: info.Size(), modified: info.ModTime().UnixNano()}
		if identity, ok := store.FileIdentityOf(info); ok {
			file.inode = identity.Inode
		}
		files[filepath.ToSlash(rel)] = file
		return nil
	})
	if err != nil {
		t.Fatalf("reading the work tree: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(root, ".putnami", workspace.GlobWitnessFilename)); err == nil {
		file := workTreeFile{size: info.Size(), modified: info.ModTime().UnixNano()}
		if identity, ok := store.FileIdentityOf(info); ok {
			file.inode = identity.Inode
		}
		files[".putnami/"+workspace.GlobWitnessFilename] = file
	}
	return files
}

// unchangedRunReadsNoSource holds that a run of the unchanged workspace reads
// no source file: every digest of one, the basis digests of the go-embed
// answers it reads from its records included, the sources of the extension
// runtime digest and the configuration files the run parses are answered from
// the file index. The files the runs before wrote are recorded once they are
// older than the index's margin. What it reads is a build stamp each run
// writes again. The extension sources lie in this tree, outside the fixture:
// on another filesystem than the fixture's index, the index never trusts
// them, and they are read again.
func unchangedRunReadsNoSource(t *testing.T, root string, command []string) {
	t.Helper()
	time.Sleep(fileindex.Margin + 100*time.Millisecond)
	clitest.RunCounts(t, root, command...)
	time.Sleep(fileindex.Margin + 100*time.Millisecond)
	var mu sync.Mutex
	var read []string
	restore := fileindex.ObserveReads(func(path, _ string) {
		mu.Lock()
		defer mu.Unlock()
		read = append(read, path)
	})
	clitest.RunCounts(t, root, command...)
	restore()
	rootStat, _ := fileindex.Lstat(filepath.Join(root, "putnami.workspace.json"))
	for _, path := range read {
		rel, err := filepath.Rel(root, path)
		if outside := err != nil || strings.HasPrefix(rel, ".."); outside {
			if st, ok := fileindex.Lstat(path); ok && st.Dev != rootStat.Dev {
				continue
			}
			t.Errorf("a run of the unchanged workspace read %s, want no file but the build stamps it writes again\n%s", path, countsHint)
			continue
		}
		if !strings.Contains(filepath.ToSlash(rel), ".gen/") {
			t.Errorf("a run of the unchanged workspace read %s, want no file but the build stamps it writes again\n%s", path, countsHint)
		}
	}
}

// requireOffline skips the case when a tool it runs is not on PATH, when a
// path of this tree it reads is not installed, or when a tool its extensions
// provision is not on the machine yet: provisioning it would download it, and
// these tests start nothing that leaves the host.
func requireOffline(t *testing.T, tc extensionCase) (tools []string) {
	t.Helper()
	for _, tool := range append([]string{"git"}, tc.tools...) {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("the %s case runs %s, which is not on PATH: %v", tc.name, tool, err)
		}
	}
	for _, rel := range tc.requires {
		if _, err := os.Stat(filepath.Join(repoRoot, rel)); err != nil {
			t.Skipf("the %s case reads %s, which is not installed in this tree: %v", tc.name, rel, err)
		}
	}
	if tc.provisioned == nil {
		return nil
	}
	tools = tc.provisioned(t)
	for _, path := range tools {
		if _, err := os.Stat(path); err != nil {
			t.Skipf("the %s case runs %s, which is not on this machine; provisioning it would download it: %v", tc.name, path, err)
		}
	}
	return tools
}

// requireRecordable skips the case unless the toolchain executable at path is
// one the engine records once it named itself: a native file with one link.
// A host whose Go or Bun is a script or a hard link probes it on each run, so
// the counts held here do not describe it.
func requireRecordable(t *testing.T, path string) {
	t.Helper()
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Skipf("the case's toolchain %s does not resolve: %v", path, err)
	}
	identity, ok := store.StatFileIdentity(real)
	if !ok || identity.Links != 1 {
		t.Skipf("the case's toolchain %s has no file identity or several links, so it is probed on each run", real)
	}
	file, err := os.Open(real)
	if err != nil {
		t.Skip(err)
	}
	defer func() { _ = file.Close() }()
	head := make([]byte, 2)
	if _, err := file.Read(head); err == nil && string(head) == "#!" {
		t.Skipf("the case's toolchain %s is a script, so it is probed on each run", real)
	}
}

// putnamiHome sets PUTNAMI_HOME to home, a Putnami home whose tools are the
// machine's and whose toolchains are empty, and points the artifact store, and
// the records a run keeps there, at home too. A home a case already filled is
// reused.
func putnamiHome(t *testing.T, home string) {
	t.Helper()
	if machineTools := toolsRoot(t); machineTools != "" {
		if _, err := os.Stat(machineTools); err == nil {
			linkOnce(t, machineTools, filepath.Join(home, "tools"))
		}
	}
	t.Setenv("PUTNAMI_HOME", home)
	t.Setenv("PUTNAMI_ARTIFACT_DIR", filepath.Join(home, "artifacts"))
	// The Go caches and the artifact store live under the home unless the run
	// of the suite shares the machine's (repotest.SharedGoCacheEnv): the tests
	// then compile a package and build an extension runtime once, or reuse
	// what the run that started the suite built. A test that needs the Go
	// caches cold sets its own.
	if sharedGoCache != "" {
		t.Setenv("PUTNAMI_GO_CACHE_DIR", sharedGoCache)
	}
	if sharedArtifacts != "" {
		t.Setenv("PUTNAMI_ARTIFACT_DIR", sharedArtifacts)
	}
}

// linkOnce links path to target unless path exists.
func linkOnce(t *testing.T, target, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// toolsRoot is the root of the tools extensions provision on this machine.
func toolsRoot(t *testing.T) string {
	t.Helper()
	if home := os.Getenv("PUTNAMI_HOME"); home != "" {
		return filepath.Join(home, "tools")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	return filepath.Join(home, ".putnami", "tools")
}

// pinnedBun is the bun executable of the release this repository pins: the
// bun on PATH when it is that release, or the one provisioned under the
// machine's Putnami home.
func pinnedBun(t *testing.T) []string {
	t.Helper()
	var lock struct {
		Toolchains map[string]struct {
			Version  string
			Archives map[string]struct{ Executable string }
		} `json:"toolchains"`
	}
	readJSON(t, "putnami.lock.json", &lock)
	bun := lock.Toolchains["bun"]
	if path, err := exec.LookPath("bun"); err == nil {
		if out, err := exec.Command(path, "--version").Output(); err == nil && strings.TrimSpace(string(out)) == bun.Version {
			return []string{path}
		}
	}
	archive, ok := bun.Archives[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		t.Skipf("this repository pins no Bun for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	return []string{filepath.Join(filepath.Dir(toolsRoot(t)), "toolchains", "bun", "bun-"+bun.Version, archive.Executable)}
}

// goLintTools are the lint tools @putnami/go builds with the Go release this
// repository pins, at the versions go/extension/tools/versions.json names.
func goLintTools(t *testing.T) []string {
	t.Helper()
	var versions struct {
		Tools map[string]struct{ Version string } `json:"tools"`
	}
	var lock struct {
		Toolchains map[string]struct{ Version string } `json:"toolchains"`
	}
	readJSON(t, "go/extension/tools/versions.json", &versions)
	readJSON(t, "putnami.lock.json", &lock)
	minor := lock.Toolchains["go"].Version
	if parts := strings.SplitN(minor, ".", 3); len(parts) == 3 {
		minor = parts[0] + "." + parts[1]
	}
	var paths []string
	for name, tool := range versions.Tools {
		paths = append(paths, filepath.Join(toolsRoot(t), "go", name, tool.Version, "go"+minor,
			runtime.GOOS+"-"+runtime.GOARCH, name))
	}
	return paths
}

// rustTestTools are the test tools of @putnami/rust: those on PATH, which it
// prefers, or those it provisions at the versions rust/extension/provide.go
// pins.
func rustTestTools(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "rust/extension/provide.go"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, tool := range []struct{ name, constant string }{{"cargo-nextest", "nextestVersion"}, {"cargo-llvm-cov", "llvmCovVersion"}} {
		if path, err := exec.LookPath(tool.name); err == nil {
			paths = append(paths, path)
			continue
		}
		m := regexp.MustCompile(tool.constant + `\s*=\s*"([^"]+)"`).FindSubmatch(data)
		if m == nil {
			t.Fatalf("rust/extension/provide.go declares no %s", tool.constant)
		}
		paths = append(paths, filepath.Join(toolsRoot(t), "rust", tool.name+"-"+string(m[1]), tool.name))
	}
	return paths
}

// pinnedComposer is the composer.phar @putnami/php pins, provisioned under
// the machine's Putnami home at the version php/extension/install.go pins.
func pinnedComposer(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, "php/extension/install.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`composerVersion\s*=\s*"([^"]+)"`).FindSubmatch(data)
	if m == nil {
		t.Fatal("php/extension/install.go declares no composerVersion")
	}
	return []string{filepath.Join(toolsRoot(t), "php", "composer-"+string(m[1]), "composer.phar")}
}

func readJSON(t *testing.T, rel string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, rel))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
}

// goRoot is the root of the Go toolchain this repository builds with.
func goRoot(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("go", "env", "GOROOT")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("go env GOROOT: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// extensionWorkspace writes the case's files under a new Git work tree, links
// its extensions from this tree and pins its toolchains.
func extensionWorkspace(t *testing.T, tc extensionCase) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rel, content := range tc.files {
		clitest.WriteFile(t, filepath.Join(root, rel), content)
	}
	for rel, source := range tc.copies {
		data, err := os.ReadFile(filepath.Join(repoRoot, source))
		if err != nil {
			t.Fatal(err)
		}
		clitest.WriteFile(t, filepath.Join(root, rel), string(data))
	}
	for link, rel := range tc.links {
		target, err := filepath.EvalSymlinks(filepath.Join(repoRoot, rel))
		if err != nil {
			t.Skipf("%s is not installed in this tree: %v", rel, err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	clitest.PinToolchains(t, repoRoot, root, tc.toolchains...)
	clitest.InitGitRepo(t, root)
	return root
}

// A witness file recorded again names what moved: here the status-change time
// of one path, as a hard link to the file moves it, in the last digit of a
// time in nanoseconds, an input added and a path removed.
func TestAWitnessRecordedAgainNamesWhatMoved(t *testing.T) {
	before := `{"version": 2, "program": "p", "stamp": 10, "ignored": ".putnami",` +
		` "inputs": [{"pattern": "**/*.ts", "digest": "sha256:a"}],` +
		` "paths": [{"p": "lib", "s": {"ModNano": 1, "ChangeNano": 1}},` +
		` {"p": "lib/a.ts", "s": {"ModNano": 2, "ChangeNano": 1764547200123456789}},` +
		` {"p": "lib/b.ts", "s": {"ModNano": 3, "ChangeNano": 3}}]}`
	after := `{"version": 2, "program": "p", "stamp": 25, "ignored": ".putnami",` +
		` "inputs": [{"pattern": "**/*.ts", "digest": "sha256:a"}, {"pattern": "**/*.js", "digest": "sha256:b"}],` +
		` "paths": [{"p": "lib", "s": {"ModNano": 1, "ChangeNano": 1}},` +
		` {"p": "lib/a.ts", "s": {"ModNano": 2, "ChangeNano": 1764547200123456790}}]}`
	want := []string{
		"input **/*.js added",
		"path lib/a.ts: ChangeNano 1764547200123456790, was 1764547200123456789",
		"path lib/b.ts removed",
		"written 15ns after the file before, stamped 10",
	}
	if got := witnessChanges([]byte(before), []byte(after)); !slices.Equal(got, want) {
		t.Errorf("witnessChanges =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := witnessChanges([]byte(before), []byte(before)); got[0] != "no input, path or stat moved: the run did not read or did not hold the file before" {
		t.Errorf("witnessChanges of an unchanged file = %q, want that nothing moved", got)
	}
	if got, want := programChange("h\x00/bin/putnami\x001:2:3:4:5", "h\x00/bin/putnami\x001:2:3:4:6"),
		`program stat "1:2:3:4:6", was "1:2:3:4:5"`; got != want {
		t.Errorf("programChange = %q, want %q", got, want)
	}
	if got, want := programChange("a", "b"), `program "b", was "a"`; got != want {
		t.Errorf("programChange of an identity of another shape = %q, want %q", got, want)
	}
	if got := witnessChanges(nil, []byte(after)); got[0] != "no file before the run; 2 inputs and 2 paths after it" {
		t.Errorf("witnessChanges with no file before = %q, want that there was none", got)
	}
}
