package main

import (
	"encoding/json"
	"errors"
	"fmt"

	protocolcli "go.putnami.dev/protocol/cli"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"

	"go.putnami.dev/tooling/dev/internal/versionpins"
)

// runVersionPinsValidate is the one step of the workspace-once `validate`
// command: every Putnami version pin of the workspace names one version. An
// extension or template putnami.workspace.json pins to an exact release must be
// the release putnami.lock.json records, an @putnami/* npm package one version
// across every package.json, and a go.putnami.dev module one replace version
// across go.work and the go.mod of each module it uses. A failure says that
// pins move only through `putnami upgrade`.
//
// The step reads no project graph, only the files that hold pins, which its
// cache key names, and the candidate cut it lists package.json files from.
func runVersionPinsValidate(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	if ctx == nil || ctx.WorkspaceRoot == "" {
		return "", nil, protocolcli.Classify(errors.New("the job context names no workspace root"), protocolcli.ErrInvalidConfig)
	}
	report, verdict := versionpins.Check(ctx, ctx.WorkspaceRoot)
	for _, finding := range report.Diagnostics {
		emit.DiagnosticWithCode(string(finding.Severity), finding.Message, finding.Field, 0, 0, finding.Code)
	}
	if verdict == nil {
		emit.Summary(fmt.Sprintf("version pins: %d pin(s) in %d file(s) agree", report.Pins, len(report.Files)))
	}
	data, err := reportData(report)
	if err != nil {
		return "", nil, err
	}
	if verdict != nil {
		return "", data, verdict
	}
	return "OK", data, nil
}

// reportData is the report as the result's data: the report travels whole.
func reportData(report versionpins.VersionPinsReport) (map[string]any, error) {
	encoded, err := json.Marshal(report)
	if err != nil {
		return nil, protocolcli.Classify(fmt.Errorf("encode the version pin report: %w", err), protocolcli.ErrInvalidConfig)
	}
	var data map[string]any
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, protocolcli.Classify(fmt.Errorf("decode the version pin report: %w", err), protocolcli.ErrInvalidConfig)
	}
	return data, nil
}
