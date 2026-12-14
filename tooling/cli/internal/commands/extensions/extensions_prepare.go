package extensions

import (
	"context"
	"fmt"
	"io"
	"os"

	extensionmodel "go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	protocolcli "go.putnami.dev/protocol/cli"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// errHostedPrepare refuses `putnami extensions prepare` on a hosted run
// (runcredential.Flag). The command prepares the runtimes a hosted run starts,
// and a hosted run prepares none: it only loads them from the artifact store.
var errHostedPrepare = cmderr.Classify(
	fmt.Errorf("putnami extensions prepare does not accept %s: it prepares the runtimes a hosted run starts, so run it without the run credential, as ./putnamiw --print-engine does",
		runcredential.Flag),
	cmderr.ErrUsage)

// preparedRuntimeEntry is one record of the `extensions prepare` structured
// result: a runtime the command prepared, or found already prepared, in the
// artifact store.
type preparedRuntimeEntry struct {
	Kind       string `json:"kind"` // "extension-runtime"
	Name       string `json:"name"`
	Digest     string `json:"digest"`
	Executable string `json:"executable"`
}

// ExtensionsPrepare prepares, into the artifact store, the runtime of every
// extension of wsRoot that the source build prepares
// (extension.PreparedBySourceBuild), with its prepare toolchains resolved
// strictly (scheduler.PrepareSourceBuiltRuntimes). `./putnamiw --print-engine` runs
// it with the engine it built, so a hosted run of the same tree loads these
// runtimes from the store and prepares none itself. A workspace whose lock pins
// a published CLI has no such extension, and the command prepares nothing. A
// hosted run is refused (errHostedPrepare). A structured outputFormat
// (--output=json|jsonl) writes one "extensions prepare" result whose data is
// one preparedRuntimeEntry per runtime (shared.RecordsData).
func ExtensionsPrepare(ctx context.Context, wsRoot string, cfg *wsproto.Config, outputFormat string) error {
	return extensionsPrepare(ctx, wsRoot, cfg, outputFormat, iox.Stdout())
}

func extensionsPrepare(ctx context.Context, wsRoot string, cfg *wsproto.Config, outputFormat string, out io.Writer) error {
	if runcredential.Hosted() {
		return errHostedPrepare
	}
	ws, err := workspace.Load(wsRoot)
	if err != nil {
		return fmt.Errorf("load workspace: %w", err)
	}
	projectPaths := make([]string, 0, len(ws.Projects))
	for _, project := range ws.Projects {
		projectPaths = append(projectPaths, project.Path)
	}
	discovered, err := extension.DiscoverExtensionsDetailed(wsRoot, cfg, projectPaths)
	if err != nil {
		return fmt.Errorf("discover extensions: %w", err)
	}
	var built []*extensionmodel.ExtensionDescription
	for _, ext := range discovered.Extensions {
		if extension.PreparedBySourceBuild(wsRoot, ext) {
			built = append(built, ext)
		}
	}
	if err := scheduler.PrepareSourceBuiltRuntimes(ctx, ws, built); err != nil {
		return fmt.Errorf("prepare extension runtimes: %w", err)
	}
	// The runtimes an --impacted hosted run compares with the diff's base: best effort, since a runtime left out only keeps its
	// extension's consumers in that run.
	for _, note := range prepareComparisonRuntimes(ctx, ws, discovered.Extensions) {
		iox.Fprintln(os.Stderr, "  putnami extensions prepare: "+note)
	}

	if protocolcli.OutputMode(outputFormat).IsStructured() {
		entries := make([]preparedRuntimeEntry, 0, len(built))
		for _, ext := range built {
			entries = append(entries, preparedRuntimeEntry{
				Kind: "extension-runtime", Name: ext.Name, Digest: ext.RuntimeDigest, Executable: ext.RuntimeExecutable,
			})
		}
		return shared.WriteResultTo(out, outputFormat, "extensions prepare", shared.RecordsData(entries), nil)
	}
	if len(built) == 0 {
		iox.Fprintln(out, "  No extension runtime to prepare: no path extension of this workspace serves a provider from the source build.")
		return nil
	}
	for _, ext := range built {
		iox.Fprintf(out, "  ✓ %s runtime %s\n", ext.Name, ext.RuntimeExecutable)
	}
	return nil
}

// prepareComparisonRuntimes resolves the baseline an --impacted run of this
// tree resolves, and prepares the runtimes its runtime comparison looks up
// for the paths the diff changes (scheduler.PrepareReachedComparisonRuntimes).
// It returns what it could not do.
func prepareComparisonRuntimes(ctx context.Context, ws *workspacemodel.Workspace, extensions []*extensionmodel.ExtensionDescription) []string {
	// Only a source workspace's hosted run compares runtimes.
	if !extension.SourceWorkspace(ws.Root) {
		return nil
	}
	resolved, err := workspace.ResolveImpactedBaselineDetailed(ws, "")
	if err != nil {
		return []string{"no baseline to compare runtimes against: " + err.Error()}
	}
	diff, err := git.DiffWorkingTree(ws.Root, resolved.Ref)
	if err != nil || diff.Base == "" {
		return []string{fmt.Sprintf("no merge base with %s to compare runtimes against: %v", resolved.Ref, err)}
	}
	// No change since the merge base moves no runtime: nothing to compare.
	if len(diff.Files) == 0 {
		return nil
	}
	notes, err := scheduler.PrepareReachedComparisonRuntimes(ctx, ws, extensions, diff.Base, diff.Files)
	if err != nil {
		notes = append(notes, err.Error())
	}
	return notes
}
