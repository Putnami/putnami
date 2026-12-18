package engine

import (
	"context"

	"go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
	internalextension "go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// adoptedProbeAnswers are the probe answers this run adopted
// (Request.probeSnapshot), by extension, none when it adopted none.
func adoptedProbeAnswers(req *Request) []wsproto.ProbeResult {
	if req.probeSnapshot == nil {
		return nil
	}
	answers := make([]wsproto.ProbeResult, 0, len(req.probeSnapshot.Providers))
	for _, provider := range req.probeSnapshot.Providers {
		answers = append(answers, provider.Result)
	}
	return answers
}

// compareRootFiles asks each loaded extension whose workspace adapter lists a
// changed root file in rootImpact which of the projects its probe answer
// watches the file for the change reaches. The probe answers are the ones
// this run adopted (Request.probeSnapshot); a run that adopted none asks
// nothing and keeps every project.
func compareRootFiles(
	ctx context.Context,
	req *Request,
	ws *workspacemodel.Workspace,
	extensions []*extension.ExtensionDescription,
	diffBase string,
	files []string,
) workspace.RootFileImpact {
	if req.probeSnapshot == nil || len(req.probeSnapshot.Providers) == 0 {
		return workspace.RootFileImpact{}
	}
	recorded := make([]wsproto.ProbeResult, 0, len(req.probeSnapshot.Providers))
	for _, provider := range req.probeSnapshot.Providers {
		recorded = append(recorded, provider.Result)
	}
	var comparers []workspace.RootImpactComparer
	for _, ext := range extensions {
		if ext == nil || ext.Workspace == nil || len(ext.Workspace.RootImpact) == 0 {
			continue
		}
		comparers = append(comparers, workspace.RootImpactComparer{
			Extension: ext.Name,
			Files:     ext.Workspace.RootImpact,
			Provider: &workspace.ExecProbeProvider{
				Extension:         ext.Name,
				Dir:               ws.Root,
				Context:           ctx,
				Resolve:           runtimeResolverFor(ctx, ws, ext, req.preparation),
				PreparedBeforeRun: !internalextension.StartsRepositoryCode(ws.Root, ext),
			},
		})
	}
	if len(comparers) == 0 {
		return workspace.RootFileImpact{}
	}
	return workspace.CompareRootFiles(ws, recorded, comparers, files, func(path string) ([]byte, bool, error) {
		return git.ReadFileAtRevision(ws.Root, diffBase, path)
	})
}
