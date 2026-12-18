// putnami-ts is the Go-native TypeScript extension binary for Putnami.
// It provides subcommands for build, test, lint, serve, and package operations.
package main

import (
	"fmt"
	"os"

	"go.putnami.dev/sdk/extension/cli"
	"go.putnami.dev/sdk/extension/dbtestenv"
	"go.putnami.dev/sdk/extension/imageload"
	"go.putnami.dev/sdk/extension/runtimeinfo"
	"go.putnami.dev/typescript/extension/internal/apicheck"
	"go.putnami.dev/typescript/extension/internal/cachepolicy"
	"go.putnami.dev/typescript/extension/internal/importcheck"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

var commands = map[string]cli.JobFunc{
	"build":           runBuild,
	"build-generate":  runBuildGenerate,
	"build-emit":      runBuildEmit,
	"build-transpile": runBuildTranspile,
	"build-types":     runBuildTypes,
	"build-compile":   runBuildCompile,
	"build-tsc":       runBuildTsc,
	"build-infra":     buildInfra(),
	"config-extract":  runConfigExtract,
	// The database test environment is the SDK's shared task body: policy, closure discovery, the Postgres container and the
	// invocation-scoped sensitive binding are identical for every language, so
	// three copies of them would drift.
	"test-env-up":   dbtestenv.UpJob(),
	"test-env-down": dbtestenv.DownJob(),
	"test":          runTest,
	"test-types":    runTestTypes,
	"lint":          runLint,
	"lint-format":   runLintFormat,
	"lint-check":    runLintCheck,
	// The API check holds the breaking-change marker for a stable package.
	"validate-api": apicheck.Run,
	// The import check holds the boundaries between workspace projects.
	"validate-imports":  importcheck.Run,
	"serve":             runServe,
	"run":               runRun,
	"package-npm":       runPackageNpm,
	"package-archives":  runPackageArchives,
	"package-docker":    runPackageDocker,
	"publish-npm":       runPublishNpm,
	"publish-docker":    runPublishDocker,
	"workspace-fetch":   runWorkspaceFetch,
	"workspace-install": runWorkspaceInstall,
	"workspace-sync":    runWorkspaceSync,
	"deps-upgrade":      runDepsUpgrade,
	"deps-edit":         runDepsEdit,

	// The deployment declaration is build-infra's aggregate in canonical
	// bytes, under the same runtime compatibility hook.
	"package-deployment": packageDeployment(),

	// The load into the local Docker daemon is its own uncached step, so a
	// cache hit of package-docker still loads the image.
	"package-docker-load": imageload.Run,
}

func main() {
	// This extension owns its own Bun cache location since an earlier migration:
	// core no longer exports language cache variables into every job, so the
	// Putnami-side override has to be translated into the one bun reads here,
	// once, before anything spawns bun.
	toolchain.ApplyBunCacheEnv()
	// A bun that Putnami installed keeps its files under its install
	// directory, which the CLI names in BUN_INSTALL for the task.
	toolchain.ApplyManagedBunEnv()

	// The runtime carries no version of its own: it reports the version of the
	// manifest that declares it, so one build serves every version stamp.
	if handled, err := runtimeinfo.HandleFromManifest(os.Args[1:], os.Stdout, tsExtensionName); handled {
		if err != nil {
			os.Exit(1)
		}
		return
	}
	// The workspace probe is a reserved CONTROL call, not a job: core spawns it
	// with one request on stdin and expects one result document on stdout, with
	// no job context and no result file. It is handled beside the runtime
	// handshake, before cli.RunSubcommand, because that dispatcher would demand
	// a --putnamiContext the probe deliberately does not have. Failures print to
	// stderr and exit non-zero, so core sees "no result document" rather than a
	// partial answer it might merge.
	if handled, err := handleWorkspaceProbe(os.Args[1:]); handled {
		if err != nil {
			fmt.Fprintf(os.Stderr, "putnami-ts: workspace-probe: %v\n", err)
			os.Exit(1)
		}
		return
	}
	// The toolchain-resolve call is a control call of the same shape: one
	// request on stdin, one answer on stdout, and no answer at all on failure.
	if handled, err := handleToolchainResolve(os.Args[1:]); handled {
		if err != nil {
			fmt.Fprintf(os.Stderr, "putnami-ts: toolchain-resolve: %v\n", err)
			os.Exit(1)
		}
		return
	}
	// The root-impact call is a control call of the same shape.
	if handled, err := handleRootImpact(os.Args[1:], os.Stdin, os.Stdout); handled {
		if err != nil {
			fmt.Fprintf(os.Stderr, "putnami-ts: root-impact: %v\n", err)
			os.Exit(1)
		}
		return
	}
	// So is the root-share call.
	if handled, err := handleRootShare(os.Args[1:], os.Stdin, os.Stdout); handled {
		if err != nil {
			fmt.Fprintf(os.Stderr, "putnami-ts: root-share: %v\n", err)
			os.Exit(1)
		}
		return
	}
	// The reserved cache commands are workspace-level and consume the
	// environment (PUTNAMI_CACHE_ROOT, PUTNAMI_EXTENSION_CACHE_ROOT and the Bun
	// cache overrides) rather than the per-job --putnamiContext contract, so
	// they are handled before cli.RunSubcommand — which would demand a project
	// context a workspace-level command does not have.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case cachepolicy.PhaseClean, cachepolicy.PhaseGC:
			err := cachepolicy.Run(os.Args[1], os.Getenv("PUTNAMI_CACHE_ROOT"), os.Getenv, os.Stdout)
			if err != nil {
				os.Exit(1)
			}
			return
		}
	}
	cli.RunSubcommand(commands)
}
