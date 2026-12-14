package docslinks

import (
	"fmt"
	"path/filepath"

	protocolcli "go.putnami.dev/protocol/cli"
	proto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/sdk/extension/cli"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// Param is the lint flag that turns the check off for a project when false.
const Param = "docs-links"

// Job is a lint task body an extension may register to check one project's
// documents; the shipped language extensions register none, since the
// workspace's link check is the SDD extension's docs-links-validate:
//
//	"lint-docs": docslinks.Job(),
//
// It checks the project's documents and fails the task when a link is broken.
// A link may name any file of the workspace, and inside a Git work tree the
// check reads the workspace's candidate cut and nothing else, so the task
// declares the workspace input `git:**` and is cached on it: deleting a link
// target, renaming it or editing a heading an anchor names moves the key, and
// an ignored file does not. The task also declares the runtime input
// `workspaceCandidateFiles`, so the job reads that cut from its context and
// starts no Git (go.putnami.dev/protocol/job).
func Job(markers ...string) cli.JobFunc {
	return func(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
		if !ctx.Params.Bool(Param, true) {
			return "SKIP", nil, nil
		}
		emit.PhaseStart(Code)
		findings, err := CheckProjectFrom(ctx, ctx.WorkspaceRoot, ctx.Project.FullPath, markers...)
		if err != nil {
			emit.PhaseEnd(Code, "failed")
			return "FAILED", nil, protocolcli.Classify(fmt.Errorf("check documentation links: %w", err),
				protocolcli.ErrInvalidConfig)
		}
		files := Emit(emit, ctx.WorkspaceRoot, findings)
		data := map[string]any{"lintSummary": map[string]any{"errors": len(findings)}}
		if len(findings) == 0 {
			emit.PhaseEnd(Code, "success")
			return "OK", data, nil
		}
		emit.PhaseEnd(Code, "failed")
		emit.Summary(fmt.Sprintf("%d broken documentation link%s in %d file%s",
			len(findings), plural(len(findings)), files, plural(files)))
		return "FAILED", data, nil
	}
}

// ExtensionPins is the extensionPins every lint-docs task declares: the check
// reads the workspace's candidate cut for links and their targets, and the
// workspace options, never an extension pin, so its key holds the workspace
// root's putnami.workspace.json and putnami.lock.json without the pins and a
// pin move keeps it.
const ExtensionPins = proto.TaskExtensionPinsNone

// Inputs returns the input ports every lint-docs task declares, so each
// language extension's manifest test holds its declaration to the one Job
// reads:
//
//   - repository, the workspace input `git:**`, holds the candidate cut the
//     check reads, and the verdict depends on nothing else;
//   - readme, the project input README.md, names the document the check starts
//     from. A project side left empty would key on every file under the
//     project, ignored build output included;
//   - workspaceCandidateFiles, the runtime input that hands the job the cut
//     repository keys, from its context;
//   - docs-links, the parameter that turns the check off.
func Inputs() map[string]proto.TaskInputPort {
	return map[string]proto.TaskInputPort{
		"readme":     {From: proto.TaskInputFromProject, Files: []string{"README.md"}},
		"repository": {From: proto.TaskInputFromWorkspace, Files: []string{"git:**"}},
		proto.RuntimeInputWorkspaceCandidateFiles: {From: proto.TaskInputFromRuntime},
		Param: {From: proto.TaskInputFromParams},
	}
}

// Emit reports each finding as an error diagnostic with a workspace-relative
// path and adds their count to the lint-errors metric. It returns the number
// of files that hold a finding.
func Emit(emit *jsonl.Emitter, workspaceRoot string, findings []Finding) int {
	files := make(map[string]struct{})
	for _, finding := range findings {
		file := filepath.ToSlash(relOrSelf(workspaceRoot, finding.File))
		files[file] = struct{}{}
		emit.DiagnosticWithCode("error", finding.Message+" ("+Code+")", file, finding.Line, finding.Column, Code)
	}
	if len(findings) > 0 {
		emit.Metric("lint-errors", len(findings), "count")
	}
	return len(files)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
