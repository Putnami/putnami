package engine

import (
	"go.putnami.dev/cli/model/extension"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	wsproto "go.putnami.dev/protocol/workspace"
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

// compareRootFiles compares, for each loaded extension whose workspace
// adapter lists a changed root file in rootShares, each project its probe
// answer watches the file for: its share at the diff base against its share
// in the tree, through the run's share resolver (Request.rootShares), which
// answers the task keys too. The probe answers are the ones this run adopted
// (Request.probeSnapshot); a run that adopted none, or that has no resolver,
// compares nothing and keeps every project.
func compareRootFiles(
	req *Request,
	ws *workspacemodel.Workspace,
	extensions []*extension.ExtensionDescription,
	diffBase string,
	files []string,
) workspace.RootFileImpact {
	recorded := adoptedProbeAnswers(req)
	if len(recorded) == 0 || req.rootShares == nil {
		return workspace.RootFileImpact{}
	}
	var sharers []workspace.RootFileSharer
	for _, ext := range extensions {
		if ext == nil || ext.Workspace == nil || len(ext.Workspace.RootShares) == 0 {
			continue
		}
		sharers = append(sharers, workspace.RootFileSharer{Extension: ext.Name, Files: ext.Workspace.RootShares})
	}
	if len(sharers) == 0 {
		return workspace.RootFileImpact{}
	}
	return workspace.CompareRootFiles(ws, recorded, sharers, req.rootShares, files, func(path string) ([]byte, bool, error) {
		return git.ReadFileAtRevision(ws.Root, diffBase, path)
	})
}
