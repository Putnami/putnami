package cli

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/engine"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// A run that stops only on generated-output drift runs again outside CI.
//
// A task whose committed generated output drifted fails with the refreshed
// bytes written. On a developer's machine, only the drift of a contract a
// planned generated client reads still fails (scheduler.DriftWarnsLocally): the
// client reads it as the workspace load found it, so the run that refreshed it
// cannot regenerate the client: the next run does. The terminal adapter runs
// that next run itself, once.

// driftRefresh is what a run that stopped only on drift refreshed: the
// workspace-relative outputs, and the clients whose provider's contract is
// among them.
type driftRefresh struct {
	outputs []string
	clients []string
}

// ciOrHosted reports CI or a hosted run, which keep the drift failure: there,
// the checkout is what the repository holds, and a first generation fails in a
// hosted run or in a root Git tracks.
func ciOrHosted() bool {
	return cachekey.InCI() || runcredential.Hosted()
}

// refreshesOnDrift reports whether a terminal run with these flags may run
// again after it stopped on drift: a text run that executed, outside CI and a
// hosted run (ci), without --fail-on-drift.
func refreshesOnDrift(global *GlobalFlags, ci bool) bool {
	if ci || global.FailOnDrift || global.Watch || global.Plan || global.DryRun || global.JSON {
		return false
	}
	return global.Output == "" || global.Output == "text"
}

// runsAgainCommands reports whether the commands may run a second time:
// none streams a workload (serve, a once workload), whose run is the
// workload's, and none has side effects outside the workspace (publish,
// deploy), which a second run would repeat on a contract no commit holds.
func runsAgainCommands(extensions []*extensionmodel.ExtensionDescription, commands []string) bool {
	for _, command := range commands {
		if jobmodel.CommandWorkload(extensions, command) != "" || len(extension.CommandSideEffects(extensions, command)) > 0 {
			return false
		}
	}
	return true
}

// driftOnlyFailure returns what a failed run refreshed when every task that
// failed, failed with generated-output-drift, or nil when the run passed, ran
// no scheduler, was interrupted, planned a task with external effects, or
// failed for another reason too.
func driftOnlyFailure(result engine.SessionResult) *driftRefresh {
	if result.ExitCode == engine.ExitSuccess || result.Session == nil || len(result.Results) == 0 {
		return nil
	}
	if result.Session.Aborted {
		return nil
	}
	for _, job := range result.Plan {
		if job == nil || job.JobDef == nil {
			continue
		}
		if job.JobDef.Traits.SideEffects != extensionproto.SideEffectsNone || jobmodel.HasExternalEffects(job) {
			return nil
		}
	}
	refresh := &driftRefresh{}
	failed := 0
	for _, job := range result.Results {
		if job == nil || job.Status != string(jobmodel.TaskStatusFailed) {
			continue
		}
		failed++
		if job.Error == nil || job.Error.Code != extensionmodel.OutputDriftDiagnosticCode {
			return nil
		}
		for _, event := range job.Events {
			if event.Type != jobmodel.EventTypeDiagnostic || event.Data == nil {
				continue
			}
			if code, _ := event.Data["code"].(string); code != extensionmodel.OutputDriftDiagnosticCode {
				continue
			}
			if file, _ := event.Data["file"].(string); file != "" && !slices.Contains(refresh.outputs, file) {
				refresh.outputs = append(refresh.outputs, file)
			}
		}
	}
	if failed == 0 {
		return nil
	}
	sort.Strings(refresh.outputs)
	return refresh
}

// boundClients returns, sorted, the projects of ws whose generatedFrom binds
// them to a provider whose committed contract is one of outputs, among the
// projects the run planned: the second run plans the same selection, so a
// client outside it is not regenerated and is not named.
func boundClients(ws *workspacemodel.Workspace, outputs []string, planned []*jobmodel.ScheduledJob) []string {
	if ws == nil {
		return nil
	}
	inPlan := map[string]bool{}
	for _, job := range planned {
		if job != nil && job.Project != nil {
			inPlan[job.Project.ID] = true
		}
	}
	var clients []string
	for _, project := range ws.Projects {
		if project == nil || project.GeneratedClient == nil || project.GeneratedClient.ContractPath == "" || !inPlan[project.ID] {
			continue
		}
		if slices.Contains(outputs, project.GeneratedClient.ContractPath) {
			clients = append(clients, project.Name)
		}
	}
	sort.Strings(clients)
	return clients
}

// reportDriftRefresh prints, before the second run, the outputs the first one
// refreshed and the clients the second one generates from them.
func reportDriftRefresh(out io.Writer, commands []string, refresh *driftRefresh) {
	outputs := "its generated outputs"
	if len(refresh.outputs) > 0 {
		outputs = strings.Join(refresh.outputs, ", ")
	}
	line := fmt.Sprintf("\nputnami: refreshed %s; running %s again on them", outputs, strings.Join(commands, ","))
	if len(refresh.clients) > 0 {
		line += fmt.Sprintf(", which generates the clients %s and checks their consumers", strings.Join(refresh.clients, ", "))
	}
	line += ". Commit the refreshed files: CI and --fail-on-drift fail on them.\n\n"
	_, _ = io.WriteString(out, line)
}
