package runtimecli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	"go.putnami.dev/cloud/extension/internal/clicore/hometest"
	"go.putnami.dev/protocol/features/spectest"
)

// envStatusFacts is a prod environment that declares three workloads and
// follows canary: one ready, one failed, one not deployed, and one more
// deployed that putnami.ci.json does not select.
func envStatusFacts() envStatusRead {
	return envStatusRead{
		Declared: []envDeclaration{{Name: "prod", Channel: "canary", Workloads: []EnvDoctorWorkload{
			{Path: "shop/workloads/api", Name: "shop/workloads/api"},
			{Path: "shop/workloads/web", Name: "shop-web"},
			{Path: "shop/workloads/jobs", Name: "shop/workloads/jobs"},
		}}},
		Deployments: []deploymentSummaryEntry{
			{Project: "shop/workloads/api", Environment: "prod", State: "Ready", Revision: "api-00042"},
			{Project: "shop-web", Environment: "prod", State: "Failed", Revision: "web-00007", LastReleaseID: "cm_web", LastRunReason: "container exited 1"},
			{Project: "shop/workloads/old", Environment: "prod", State: "Ready", Revision: "old-00001"},
		},
		Follow: map[string]statusChannelFollow{"prod": {Environment: "prod", Channels: []followedChannel{{
			Channel: "canary",
			Receipt: &channelMoveReceipt{Generation: 310, Disposition: "opened", Settled: true, ReleaseIDs: []string{"cm_310"}},
		}}}},
	}
}

func TestEnvStatusNodeFromNamedEnvironment(t *testing.T) {
	facts := envStatusFacts()
	facts.Named = "prod"
	node := envStatusNodeFrom(facts)
	if node.ID != "env" || node.Title != "env prod" || node.State != clicore.StatusFailing {
		t.Fatalf("node = %+v", node)
	}
	if want := "1 of 3 workloads ready, 1 not deployed, 1 deployed and not declared, canary gen 310"; node.Detail != want {
		t.Fatalf("detail = %q, want %q", node.Detail, want)
	}
	if node.Fix != "putnami cloud deploy status cm_web" {
		t.Fatalf("fix = %q, want the failed workload's release", node.Fix)
	}
	want := []struct {
		id     string
		state  clicore.StatusState
		detail string
		fix    string
	}{
		{"env.prod.channel", clicore.StatusOK, "gen 310 opened, release cm_310", ""},
		{"env.prod.shop/workloads/api", clicore.StatusOK, "ready, revision api-00042", ""},
		{"env.prod.shop-web", clicore.StatusFailing, "failed, revision web-00007: container exited 1", "putnami cloud deploy status cm_web"},
		{"env.prod.shop/workloads/jobs", clicore.StatusDegraded, "declared, not deployed", "putnami cloud env doctor prod"},
		{"env.prod.shop/workloads/old", clicore.StatusDegraded, "deployed, not declared in putnami.ci.json, revision old-00001", ""},
	}
	if len(node.Children) != len(want) {
		t.Fatalf("children = %+v", node.Children)
	}
	for index, child := range node.Children {
		if child.ID != want[index].id || child.State != want[index].state || child.Detail != want[index].detail || child.Fix != want[index].fix {
			t.Errorf("child %d = %+v, want %+v", index, child, want[index])
		}
	}
	metrics := map[string]float64{}
	for _, metric := range node.Metrics {
		metrics[metric.ID] = metric.Value
	}
	if metrics["workloads_declared"] != 3 || metrics["workloads_ready"] != 1 || metrics["workloads_not_deployed"] != 1 || metrics["workloads_not_declared"] != 1 || metrics["cd_generation"] != 310 {
		t.Fatalf("metrics = %+v", node.Metrics)
	}
}

func TestEnvStatusNodeFromEveryEnvironment(t *testing.T) {
	facts := envStatusFacts()
	facts.Declared = append(facts.Declared, envDeclaration{Name: "staging", Channel: "canary"})
	facts.Deployments = append(facts.Deployments, deploymentSummaryEntry{Project: "shop/workloads/api", Environment: "preview", State: "Ready"})
	facts.Follow["staging"] = statusChannelFollow{Environment: "staging", Unavailable: "503 Service Unavailable"}
	node := envStatusNodeFrom(facts)
	if node.ID != "env" || node.Title != "env" || node.State != clicore.StatusFailing {
		t.Fatalf("node = %+v", node)
	}
	wantDetail := "prod: 1 of 3 workloads ready, 1 not deployed, 1 deployed and not declared, canary gen 310; " +
		"staging: no workload declared; " +
		"preview: not declared in putnami.ci.json, 1 workload deployed"
	if node.Detail != wantDetail {
		t.Fatalf("detail = %q, want %q", node.Detail, wantDetail)
	}
	if len(node.Children) != 3 || node.Children[0].ID != "env.prod" || node.Children[1].ID != "env.staging" || node.Children[2].ID != "env.preview" {
		t.Fatalf("children = %+v", node.Children)
	}
	staging := node.Children[1]
	if staging.State != clicore.StatusUnknown || staging.Children[0].Detail != "channel follow not read: 503 Service Unavailable" {
		t.Fatalf("staging = %+v", staging)
	}
	preview := node.Children[2]
	if preview.State != clicore.StatusDegraded || preview.Fix != "" || preview.Children[0].Fix != "" {
		t.Fatalf("preview = %+v", preview)
	}
	if node.Fix != "putnami cloud deploy status cm_web" {
		t.Fatalf("fix = %q", node.Fix)
	}
	for _, metric := range node.Metrics {
		if metric.ID == "cd_generation_prod" && metric.Value == 310 && metric.Title == "prod CD generation" {
			return
		}
	}
	t.Fatalf("metrics lack the prod CD generation: %+v", node.Metrics)
}

func TestEnvStatusNodeFromKeepsTheNodeWhenTheSummaryFails(t *testing.T) {
	facts := envStatusFacts()
	facts.Named = "prod"
	facts.Deployments = nil
	facts.DeploymentsErr = errors.New("status: 503 Service Unavailable")
	node := envStatusNodeFrom(facts)
	if node.State != clicore.StatusUnknown || node.Detail != "3 workloads declared, deployments not read, canary gen 310" {
		t.Fatalf("node = %+v", node)
	}
	if len(node.Children) != 2 || node.Children[1].ID != "env.prod.deployments" || node.Children[1].State != clicore.StatusUnknown {
		t.Fatalf("children = %+v", node.Children)
	}
}

func TestEnvStatusNodeFromReadsEachWorkloadState(t *testing.T) {
	cases := []struct {
		deployment deploymentSummaryEntry
		state      clicore.StatusState
		detail     string
	}{
		{deploymentSummaryEntry{State: "ready", LastRunStatus: "Failed", LastRunReason: "no image"}, clicore.StatusDegraded, "ready, last run failed: no image"},
		{deploymentSummaryEntry{State: "Provisioning"}, clicore.StatusDegraded, "provisioning"},
		{deploymentSummaryEntry{State: "Partial"}, clicore.StatusFailing, "partial"},
		{deploymentSummaryEntry{}, clicore.StatusUnknown, "no state reported"},
		{deploymentSummaryEntry{State: "Paused"}, clicore.StatusUnknown, "state paused"},
	}
	for _, tc := range cases {
		node := envWorkloadNode("prod", "api", tc.deployment)
		if node.State != tc.state || node.Detail != tc.detail {
			t.Errorf("%+v: node = %+v, want %s %q", tc.deployment, node, tc.state, tc.detail)
		}
	}
}

func TestEnvChannelNodeJudgesTheMove(t *testing.T) {
	declaration := envDeclaration{Name: "prod", Channel: "canary"}
	cases := []struct {
		name   string
		follow statusChannelFollow
		state  clicore.StatusState
		fix    string
	}{
		{"converged", statusChannelFollow{Environment: "prod", Channels: []followedChannel{{Channel: "canary", Receipt: &channelMoveReceipt{Generation: 1, Disposition: "converged", Settled: true}}}}, clicore.StatusOK, ""},
		{"in flight", statusChannelFollow{Environment: "prod", Channels: []followedChannel{{Channel: "canary", Receipt: &channelMoveReceipt{Generation: 2, Disposition: "opened"}}}}, clicore.StatusOK, ""},
		{"partially opened", statusChannelFollow{Environment: "prod", Channels: []followedChannel{{Channel: "canary", Receipt: &channelMoveReceipt{Generation: 3, Disposition: "partially_opened", Settled: true, ReleaseIDs: []string{"cm_a", "cm_b"}}}}}, clicore.StatusDegraded, "putnami cloud deploy status cm_b"},
		{"not deployable", statusChannelFollow{Environment: "prod", Channels: []followedChannel{{Channel: "canary", Receipt: &channelMoveReceipt{Generation: 4, Disposition: "not_deployable", Settled: true}}}}, clicore.StatusDegraded, "putnami cloud env doctor prod"},
		{"follows another channel", statusChannelFollow{Environment: "prod", Channels: []followedChannel{{Channel: "stable"}}}, clicore.StatusDegraded, "putnami cloud env doctor prod"},
		{"unavailable", statusChannelFollow{Environment: "prod", Unavailable: "404 Not Found"}, clicore.StatusUnknown, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node, _, _ := envChannelNode("prod", declaration, tc.follow)
			if node.State != tc.state || node.Fix != tc.fix {
				t.Fatalf("node = %+v, want %s fix %q", node, tc.state, tc.fix)
			}
		})
	}
	// An environment declared without a channel follows none, as env doctor
	// reports: ok, with nothing to fix.
	node, _, _ := envChannelNode("dev", envDeclaration{Name: "dev"}, statusChannelFollow{Environment: "dev"})
	if node.State != clicore.StatusOK || node.Fix != "" || node.Detail != "follows no channel" {
		t.Fatalf("no channel declared: node = %+v, want ok", node)
	}
}

// TestEnvStatusFixIsTheWorstChecks: the env line names the fix of its worst
// check, not of the first one that is not ok.
func TestEnvStatusFixIsTheWorstChecks(t *testing.T) {
	children := []clicore.StatusNode{
		{ID: "env.dev", State: clicore.StatusDegraded, Fix: "putnami cloud env doctor dev"},
		{ID: "env.prod", State: clicore.StatusFailing, Children: []clicore.StatusNode{
			{ID: "env.prod.web", State: clicore.StatusFailing, Fix: "putnami cloud deploy status cm_web"},
		}},
	}
	if fix := firstFix(children); fix != "putnami cloud deploy status cm_web" {
		t.Fatalf("fix = %q, want the failing check's", fix)
	}
}

func TestEnvStatusWithNothingDeclaredOrDeployed(t *testing.T) {
	node := envStatusNodeFrom(envStatusRead{})
	if node.State != clicore.StatusDegraded || node.Fix != "putnami cloud env doctor" {
		t.Fatalf("node = %+v", node)
	}
	unread := envStatusNodeFrom(envStatusRead{DeploymentsErr: errors.New("status: 503 Service Unavailable")})
	if unread.State != clicore.StatusUnknown || unread.Detail != "status: 503 Service Unavailable" {
		t.Fatalf("nothing declared, deployments unread: node = %+v, want unknown", unread)
	}
	named := envStatusNodeFrom(envStatusRead{Named: "qa"})
	if named.State != clicore.StatusFailing || named.Fix != "putnami cloud env doctor qa" {
		t.Fatalf("named = %+v", named)
	}
}

// envStatusServer answers the deployments summary and the channel-follow
// read of the doctor workspace, and fails the test on any other path.
func envStatusServer(t *testing.T, readinessCalls *int) *httptest.Server {
	t.Helper()
	return envStatusServerWith(t, readinessCalls, "")
}

// envStatusServerWith is envStatusServer whose channel-follow answer carries
// the extra members in follow, such as `"workloads":[...],`.
func envStatusServerWith(t *testing.T, readinessCalls *int, follow string) *httptest.Server {
	t.Helper()
	return envStatusServerDeployments(t, readinessCalls, follow, `
				{"project":"shop/workloads/api","environment":"prod","revision":"api-00042","state":"Ready","last_release_id":"cm_310"},
				{"project":"shop-web","environment":"prod","revision":"web-00007","state":"Ready","last_release_id":"cm_310"}`)
}

// envStatusServerDeployments is envStatusServerWith whose deployments summary
// lists the deployments entries, a JSON array body without its brackets.
func envStatusServerDeployments(t *testing.T, readinessCalls *int, follow, deployments string) *httptest.Server {
	t.Helper()
	base := "/v1/workspaces/" + doctorWorkspaceID
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case base + "/deployments":
			_, _ = w.Write([]byte(`{"workspace_id":"` + doctorWorkspaceID + `","deployments":[` + deployments + `]}`))
		case base + "/environments/prod/channel-follow":
			_, _ = w.Write([]byte(`{"workspace_id":"` + doctorWorkspaceID + `","environment":"prod","definition_revision":3,` + follow + `"channels":[
				{"channel":"canary","receipt":{"namespace":"acme","channel":"canary","generation":310,"release_set_id":"rs_ab12cd34ef567890","moved_at":"2026-10-04T10:02:30Z","received_at":"2026-10-04T10:02:31Z","disposition":"opened","release_ids":["cm_310"],"settled":true}}]}`))
		default:
			if strings.HasSuffix(r.URL.Path, "/readiness") {
				*readinessCalls++
			}
			http.NotFound(w, r)
		}
	}))
}

// envStatusEnv is the environment of a command that reads srv with
// PUTNAMI_CLOUD_TOKEN, in a user home the test owns: a stored session in the
// real home outranks the token.
func envStatusEnv(t *testing.T, srv *httptest.Server) map[string]string {
	t.Helper()
	return hometest.Env(t.TempDir(), map[string]string{"PUTNAMI_CLOUD_TOKEN": "user-token", "PUTNAMI_CONTROL_PLANE_URL": srv.URL})
}

func TestEnvStatusPrintsTheNodeWithoutTheReadinessRoute(t *testing.T) {
	readiness := 0
	srv := envStatusServer(t, &readiness)
	defer srv.Close()
	env := envStatusEnv(t, srv)

	cap := &captureIO{}
	if err := EnvStatus(map[string]any{}, []string{"prod"}, doctorWorkspace(t), env, cap.io(srv.Client())); err != nil {
		t.Fatalf("EnvStatus: %v", err)
	}
	text := strings.Join(cap.stdout, "\n")
	for _, want := range []string{
		"env prod  ok  2 of 2 workloads ready, canary gen 310",
		"channel canary",
		"gen 310 opened 2026-10-04T10:02Z (rs_ab12cd34…), release cm_310",
		"shop/workloads/api",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if readiness != 0 {
		t.Fatalf("env status read the readiness route %d times", readiness)
	}

	cap = &captureIO{}
	if err := EnvStatus(map[string]any{"output": "json"}, nil, doctorWorkspace(t), env, cap.io(srv.Client())); err != nil {
		t.Fatalf("EnvStatus every environment: %v", err)
	}
	var node clicore.StatusNode
	if err := decodeResultData([]byte(strings.Join(cap.stdout, "\n")), &node); err != nil {
		t.Fatal(err)
	}
	if node.ID != "env" || node.State != clicore.StatusOK || len(node.Children) != 1 || node.Children[0].ID != "env.prod" {
		t.Fatalf("node = %+v", node)
	}
}

// TestEnvStatusNodeNarrowsToTheEnvFlag: `cloud status --env prod` checks only
// prod on the env line; without --env the line covers every environment.
func TestEnvStatusNodeNarrowsToTheEnvFlag(t *testing.T) {
	readiness := 0
	srv := envStatusServer(t, &readiness)
	defer srv.Close()
	env := envStatusEnv(t, srv)
	root := doctorWorkspace(t)

	named := EnvStatusNode(map[string]any{"env": "prod"}, root, env, (&captureIO{}).io(srv.Client()))
	if named.ID != "env" || named.Title != "env prod" || named.State != clicore.StatusOK {
		t.Fatalf("--env prod node = %+v, want the prod environment alone", named)
	}
	every := EnvStatusNode(map[string]any{}, root, env, (&captureIO{}).io(srv.Client()))
	if every.Title != "env" || len(every.Children) != 1 || every.Children[0].ID != "env.prod" {
		t.Fatalf("node = %+v, want every declared environment", every)
	}
}

func TestEnvStatusRefusesTwoEnvironments(t *testing.T) {
	for name, tc := range map[string]struct {
		params map[string]any
		args   []string
	}{
		"two positionals":           {map[string]any{}, []string{"prod", "staging"}},
		"positional and other flag": {map[string]any{"env": "staging"}, []string{"prod"}},
	} {
		t.Run(name, func(t *testing.T) {
			err := EnvStatus(tc.params, tc.args, t.TempDir(), map[string]string{}, (&captureIO{}).io(nil))
			if clicore.ExitCode(err) != clicore.ExitUsage {
				t.Fatalf("exit = %d (%v), want usage", clicore.ExitCode(err), err)
			}
		})
	}
}

func TestEnvStatusLensesKeepTheTable(t *testing.T) {
	readiness := 0
	srv := envStatusServer(t, &readiness)
	defer srv.Close()
	env := envStatusEnv(t, srv)
	root := doctorWorkspace(t)
	writeDoctorFile(t, filepath.Join(root, "putnami.workspace.json"), map[string]any{
		"options": map[string]any{"@putnami/cloud": map[string]any{"workspace": map[string]any{
			"workspace_id": doctorWorkspaceID, "control_plane_url": "https://control.invalid", "environment": "staging",
		}}},
	})

	cap := &captureIO{}
	params := map[string]any{"provenance": true}
	if err := EnvStatus(params, nil, root, env, cap.io(srv.Client())); err != nil {
		t.Fatalf("EnvStatus --provenance: %v", err)
	}
	// setup commits no environment to the manifest link, so a lens without a
	// named environment reads prod even when one was written there by hand.
	if params["env"] != "prod" {
		t.Fatalf("lens environment = %v, want prod", params["env"])
	}
	if text := strings.Join(cap.stdout, "\n"); !strings.Contains(text, "PROJECT") || !strings.Contains(text, "CONFIG VERSION") {
		t.Fatalf("--provenance must print the table:\n%s", text)
	}
}

func TestEnvStatusNodeIsUnknownWithoutAWorkspace(t *testing.T) {
	node := EnvStatusNode(map[string]any{}, t.TempDir(), hometest.Env(t.TempDir(), nil), clicore.IO{})
	if node.State != clicore.StatusUnknown || node.Detail == "" || node.ID != "env" {
		t.Fatalf("node = %+v, want unknown with the reason", node)
	}
}

// TestEnvStatusNamesEnableForAWorkloadTheDefinitionOmits: a declared workload
// the accepted environment definition does not select is degraded with env
// enable as its fix, whether it is deployed or not, and a failing workload
// keeps its own fix.
func TestEnvStatusNamesEnableForAWorkloadTheDefinitionOmits(t *testing.T) {
	spectest.Proves(t, "cloud/env-definition-drift", "status-names-enable-for-an-omitted-workload", "env-status-omitted-workload")
	facts := envStatusFacts()
	facts.Named = "prod"
	follow := facts.Follow["prod"]
	follow.DefinitionRevision = 1
	follow.Workloads = []string{"shop/workloads/web"}
	facts.Follow["prod"] = follow
	node := envStatusNodeFrom(facts)
	children := map[string]clicore.StatusNode{}
	for _, child := range node.Children {
		children[child.ID] = child
	}
	for id, want := range map[string]struct {
		state  clicore.StatusState
		detail string
		fix    string
	}{
		"env.prod.shop/workloads/api":  {clicore.StatusDegraded, "ready, revision api-00042, not in accepted environment definition revision 1", "putnami cloud env enable prod"},
		"env.prod.shop/workloads/jobs": {clicore.StatusDegraded, "declared, not deployed, not in accepted environment definition revision 1", "putnami cloud env enable prod"},
		"env.prod.shop-web":            {clicore.StatusFailing, "failed, revision web-00007: container exited 1", "putnami cloud deploy status cm_web"},
	} {
		if got := children[id]; got.State != want.state || got.Detail != want.detail || got.Fix != want.fix {
			t.Errorf("%s = %+v, want %+v", id, got, want)
		}
	}
	if !strings.HasSuffix(node.Detail, ", 1 deployed and not declared, 2 not in the accepted definition, canary gen 310") {
		t.Fatalf("detail = %q", node.Detail)
	}
	metrics := map[string]float64{}
	for _, metric := range node.Metrics {
		metrics[metric.ID] = metric.Value
	}
	if metrics["workloads_not_accepted"] != 2 {
		t.Fatalf("metrics = %+v, want 2 workloads not accepted", node.Metrics)
	}
	if node.State != clicore.StatusFailing || node.Fix != "putnami cloud deploy status cm_web" {
		t.Fatalf("node = %s %q, want the failed workload's fix ahead of env enable", node.State, node.Fix)
	}

	facts.Deployments, facts.DeploymentsErr = nil, errors.New("503 Service Unavailable")
	node = envStatusNodeFrom(facts)
	if fix := firstFixIn(node.Children, clicore.StatusDegraded); fix != "putnami cloud env enable prod" {
		t.Fatalf("children = %+v, want the omitted workloads named without the summary", node.Children)
	}

	follow.Workloads = []string{}
	facts.Follow["prod"] = follow
	facts.Deployments, facts.DeploymentsErr = envStatusFacts().Deployments, nil
	if detail := envStatusNodeFrom(facts).Detail; !strings.Contains(detail, ", 3 not in the accepted definition") {
		t.Fatalf("detail = %q, want every declared workload outside a definition that selects none", detail)
	}

	follow.Workloads = nil
	facts.Follow["prod"] = follow
	for _, child := range envStatusNodeFrom(facts).Children {
		if strings.Contains(child.Detail, "accepted environment definition") {
			t.Fatalf("child %+v judged against a definition the control plane did not report", child)
		}
	}
}

// TestEnvStatusReadsTheDefinitionWorkloadsFromChannelFollow runs the command
// against a control plane whose channel-follow answer lists the accepted
// definition's workloads: shop-web is declared and omitted.
func TestEnvStatusReadsTheDefinitionWorkloadsFromChannelFollow(t *testing.T) {
	spectest.Proves(t, "cloud/env-definition-drift", "status-names-enable-for-an-omitted-workload", "env-status-reads-definition-workloads")
	readiness := 0
	srv := envStatusServerWith(t, &readiness, `"workloads":["shop/workloads/api"],`)
	defer srv.Close()
	env := envStatusEnv(t, srv)

	cap := &captureIO{}
	if err := EnvStatus(map[string]any{"output": "json"}, []string{"prod"}, doctorWorkspace(t), env, cap.io(srv.Client())); err != nil {
		t.Fatalf("EnvStatus: %v", err)
	}
	var node clicore.StatusNode
	if err := decodeResultData([]byte(strings.Join(cap.stdout, "\n")), &node); err != nil {
		t.Fatal(err)
	}
	if node.State != clicore.StatusDegraded || node.Fix != "putnami cloud env enable prod" ||
		!strings.Contains(node.Detail, "1 not in the accepted definition") {
		t.Fatalf("node = %+v, want degraded naming env enable", node)
	}
}

// envStatusHostsFacts is envStatusFacts whose ready api has a platform host
// and two subdomains, one Control answers a CNAME target for and one it does
// not, and whose undeclared workload has a platform host too.
func envStatusHostsFacts() envStatusRead {
	facts := envStatusFacts()
	facts.Named = "prod"
	facts.Deployments[0].PlatformHost = "api--prod.acme.putnami.io"
	facts.Deployments[0].CustomDomains = []customDomainTarget{
		{Domain: "api.acme.com", CNAMETarget: "api--prod.acme.putnami.io"},
		{Domain: "shop.acme.com"},
	}
	facts.Deployments[2].PlatformHost = "old--prod.acme.putnami.io"
	return facts
}

func envStatusChild(t *testing.T, node clicore.StatusNode, id string) clicore.StatusNode {
	t.Helper()
	child, ok := node.Child(id)
	if !ok {
		t.Fatalf("no child %s in %+v", id, node.Children)
	}
	return child
}

// TestEnvStatusPrintsThePlatformHost: a workload's platform host follows its
// state in the detail and is a fact of its node, declared or not.
func TestEnvStatusPrintsThePlatformHost(t *testing.T) {
	spectest.Proves(t, "cloud/env-status-hosts", "status-prints-the-platform-host", "env-status-platform-host")
	node := envStatusNodeFrom(envStatusHostsFacts())
	api := envStatusChild(t, node, "env.prod.shop/workloads/api")
	if api.State != clicore.StatusOK || api.Detail != "ready, revision api-00042, host api--prod.acme.putnami.io" {
		t.Fatalf("api = %+v", api)
	}
	old := envStatusChild(t, node, "env.prod.shop/workloads/old")
	if old.Detail != "deployed, not declared in putnami.ci.json, revision old-00001, host old--prod.acme.putnami.io" {
		t.Fatalf("old = %+v", old)
	}
	text := strings.Join(clicore.RenderStatusReport(node), "\n")
	if !strings.Contains(text, "host api--prod.acme.putnami.io") {
		t.Fatalf("report lacks the platform host:\n%s", text)
	}
}

// TestEnvStatusPrintsTheCNAMEOfASubdomain: a subdomain prints the CNAME to
// set, to Control's target, else to the platform host, as an unknown check,
// since the CLI does not resolve it, and leaves the workload ok.
func TestEnvStatusPrintsTheCNAMEOfASubdomain(t *testing.T) {
	spectest.Proves(t, "cloud/env-status-hosts", "status-prints-the-custom-domain-records", "env-status-subdomain-cname")
	node := envStatusNodeFrom(envStatusHostsFacts())
	api := envStatusChild(t, node, "env.prod.shop/workloads/api")
	if len(api.Children) != 2 {
		t.Fatalf("api children = %+v", api.Children)
	}
	for index, want := range []struct{ id, title, detail string }{
		{"env.prod.shop/workloads/api.domain.api.acme.com", "domain api.acme.com", "set CNAME to api--prod.acme.putnami.io"},
		{"env.prod.shop/workloads/api.domain.shop.acme.com", "domain shop.acme.com", "set CNAME to api--prod.acme.putnami.io"},
	} {
		got := api.Children[index]
		if got.ID != want.id || got.Title != want.title || got.Detail != want.detail || got.State != clicore.StatusUnknown || got.Fix != "" {
			t.Errorf("domain %d = %+v, want %+v", index, got, want)
		}
	}
	if api.State != clicore.StatusOK {
		t.Fatalf("api state = %s, want ok", api.State)
	}
	text := strings.Join(clicore.RenderStatusReport(node), "\n")
	if !strings.Contains(text, "domain api.acme.com") || !strings.Contains(text, "set CNAME to api--prod.acme.putnami.io") {
		t.Fatalf("report lacks the CNAME:\n%s", text)
	}
}

// TestEnvStatusPrintsTheRecordsOfAnApex: an apex prints A and AAAA records to
// the gateway, with no address, which Control does not answer.
func TestEnvStatusPrintsTheRecordsOfAnApex(t *testing.T) {
	spectest.Proves(t, "cloud/env-status-hosts", "status-prints-the-custom-domain-records", "env-status-apex-records")
	facts := envStatusHostsFacts()
	facts.Deployments[0].CustomDomains = []customDomainTarget{{Domain: "acme.com", Apex: true}}
	api := envStatusChild(t, envStatusNodeFrom(facts), "env.prod.shop/workloads/api")
	if len(api.Children) != 1 {
		t.Fatalf("api children = %+v", api.Children)
	}
	apex := api.Children[0]
	if apex.ID != "env.prod.shop/workloads/api.domain.acme.com" || apex.State != clicore.StatusUnknown ||
		apex.Detail != "set A and AAAA to the Putnami gateway" {
		t.Fatalf("apex = %+v", apex)
	}
	want := map[string]string{"domain": "acme.com", "apex": "true", "record": "A,AAAA"}
	if len(apex.Facts) != len(want) {
		t.Fatalf("apex facts = %v, want %v", apex.Facts, want)
	}
	for key, value := range want {
		if apex.Facts[key] != value {
			t.Fatalf("apex facts = %v, want %v", apex.Facts, want)
		}
	}
}

// TestEnvStatusWithoutAPlatformHost: an entry Control gives no platform host
// yet prints no host, and its subdomain without a target is unknown, without
// changing the workload or an environment that is ok.
func TestEnvStatusWithoutAPlatformHost(t *testing.T) {
	spectest.Proves(t, "cloud/env-status-hosts", "status-prints-the-platform-host", "env-status-no-platform-host")
	spectest.Proves(t, "cloud/env-status-hosts", "status-prints-the-custom-domain-records", "env-status-domain-without-target")
	facts := envStatusOKFacts()
	baseline := envStatusNodeFrom(facts)
	if baseline.State != clicore.StatusOK {
		t.Fatalf("baseline = %+v, want an ok environment", baseline)
	}
	facts.Deployments[0].CustomDomains = []customDomainTarget{{Domain: "api.acme.com"}}
	node := envStatusNodeFrom(facts)
	api := envStatusChild(t, node, "env.prod.shop/workloads/api")
	if api.State != clicore.StatusOK || api.Detail != "ready, revision api-00042" || api.Facts != nil {
		t.Fatalf("api = %+v, want ok with no host", api)
	}
	domain := api.Children[0]
	if _, hasTarget := domain.Facts["target"]; domain.State != clicore.StatusUnknown || domain.Detail != "CNAME target not known yet: no platform host" || hasTarget || domain.Facts["record"] != "CNAME" {
		t.Fatalf("domain = %+v", domain)
	}
	if node.State != clicore.StatusOK || node.Detail != baseline.Detail || node.Fix != "" {
		t.Fatalf("node = %s %q %q, want the ok node without domains", node.State, node.Detail, node.Fix)
	}
}

// envStatusOKFacts is a prod environment whose one declared workload is
// ready: the environment is ok.
func envStatusOKFacts() envStatusRead {
	facts := envStatusFacts()
	facts.Named = "prod"
	facts.Declared[0].Workloads = facts.Declared[0].Workloads[:1]
	facts.Deployments = facts.Deployments[:1]
	return facts
}

// TestEnvStatusPrintsTheHostAfterTheUnacceptedDefinition: the platform host
// ends the detail of a workload the accepted definition omits too.
func TestEnvStatusPrintsTheHostAfterTheUnacceptedDefinition(t *testing.T) {
	spectest.Proves(t, "cloud/env-status-hosts", "status-prints-the-platform-host", "env-status-platform-host")
	facts := envStatusHostsFacts()
	follow := facts.Follow["prod"]
	follow.DefinitionRevision = 1
	follow.Workloads = []string{"shop/workloads/web"}
	facts.Follow["prod"] = follow
	api := envStatusChild(t, envStatusNodeFrom(facts), "env.prod.shop/workloads/api")
	if want := "ready, revision api-00042, not in accepted environment definition revision 1, host api--prod.acme.putnami.io"; api.Detail != want {
		t.Fatalf("detail = %q, want %q", api.Detail, want)
	}
}

// TestEnvStatusDecodesTheHostsOfTheSummary runs the command against a control
// plane whose summary carries platform_host and custom_domains: the summary
// entry decodes both, and the printed node carries them in its facts.
func TestEnvStatusDecodesTheHostsOfTheSummary(t *testing.T) {
	spectest.Proves(t, "cloud/env-status-hosts", "structured-output-carries-the-hosts", "env-status-summary-decodes-hosts")
	spectest.Proves(t, "cloud/env-status-hosts", "structured-output-carries-the-hosts", "env-status-node-facts-carry-hosts")
	readiness := 0
	srv := envStatusServerDeployments(t, &readiness, "", `
		{"project":"shop/workloads/api","environment":"prod","revision":"api-00042","state":"Ready",
		 "platform_host":"api--prod.acme.putnami.io",
		 "custom_domains":[{"domain":"api.acme.com","cname_target":"api--prod.acme.putnami.io"},{"domain":"acme.com","apex":true}]},
		{"project":"shop-web","environment":"prod","revision":"web-00007","state":"Ready"}`)
	defer srv.Close()
	env := envStatusEnv(t, srv)
	root := doctorWorkspace(t)

	ctx, err := clicore.ResolveWorkspaceContext(map[string]any{}, root, env, (&captureIO{}).io(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	summary, err := statusFetch(ctx, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entry := summary.Deployments[0]
	if entry.PlatformHost != "api--prod.acme.putnami.io" || len(entry.CustomDomains) != 2 ||
		entry.CustomDomains[0] != (customDomainTarget{Domain: "api.acme.com", CNAMETarget: "api--prod.acme.putnami.io"}) ||
		entry.CustomDomains[1] != (customDomainTarget{Domain: "acme.com", Apex: true}) {
		t.Fatalf("entry = %+v", entry)
	}
	encoded, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	if want := `"platform_host":"api--prod.acme.putnami.io","custom_domains":[{"domain":"api.acme.com","cname_target":"api--prod.acme.putnami.io"},{"domain":"acme.com","apex":true}]`; !strings.Contains(string(encoded), want) {
		t.Fatalf("structured summary = %s, want %s", encoded, want)
	}
	if strings.Contains(string(encoded), `"shop-web","environment":"prod","revision":"web-00007","platform_host"`) {
		t.Fatalf("an entry with no platform host must omit it: %s", encoded)
	}

	cap := &captureIO{}
	if err := EnvStatus(map[string]any{"output": "json"}, []string{"prod"}, root, env, cap.io(srv.Client())); err != nil {
		t.Fatalf("EnvStatus: %v", err)
	}
	var node clicore.StatusNode
	if err := decodeResultData([]byte(strings.Join(cap.stdout, "\n")), &node); err != nil {
		t.Fatal(err)
	}
	api := envStatusChild(t, node, "env.prod.shop/workloads/api")
	if api.Facts["platform_host"] != "api--prod.acme.putnami.io" || len(api.Children) != 2 {
		t.Fatalf("api = %+v", api)
	}
	if facts := api.Children[0].Facts; facts["domain"] != "api.acme.com" || facts["record"] != "CNAME" || facts["target"] != "api--prod.acme.putnami.io" {
		t.Fatalf("subdomain facts = %v", facts)
	}
	if facts := api.Children[1].Facts; facts["domain"] != "acme.com" || facts["record"] != "A,AAAA" || facts["apex"] != "true" || facts["target"] != "" {
		t.Fatalf("apex facts = %v", facts)
	}
}
