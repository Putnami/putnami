package cloudcli

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"

	configcli "go.putnami.dev/cloud/extension/internal/configcli"
	distributionproto "go.putnami.dev/protocol/distribution"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/publicationoutbox"
	"go.putnami.dev/sdk/extension/releaseset"
)

// refusingOutboxClient fails a test that reaches any registry: a publish job
// under publication-v1 holds no credential and uploads nothing itself.
func refusingOutboxClient(t *testing.T) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		t.Fatalf("a packing publish step reached the registry: %s %s", request.Method, request.URL)
		return nil, nil
	})}
}

func refusingArtifact(t *testing.T) func(string, string, string, string, map[string]any) error {
	t.Helper()
	return func(id, _, kind, _ string, _ map[string]any) error {
		t.Fatalf("a packing publish step emitted artifact %s (%s); the engine reports the member", id, kind)
		return nil
	}
}

// The engine derives a member's kind from its ecosystem and declared steps
// (releaseset.KindFor) and admits it to publication-v1 only when put-write/v1
// has a profile for that kind. The Cloud publish steps that pack must
// map to the kinds whose bytes they pack.
func TestCloudPackingStepsMapToPublicationKinds(t *testing.T) {
	for _, test := range []struct {
		ecosystem                distributionproto.Ecosystem
		packageStep, publishStep string
		want                     distributionproto.MemberKind
	}{
		{cloudConfigEcosystem, cloudConfigPackageStep, cloudConfigPublishStep, distributionproto.KindConfig},
		{cloudArchiveEcosystem, cloudArchivePackageStep, cloudArchivePublishStep, distributionproto.KindArchive},
		{cloudArchiveEcosystem, cloudTemplatePackageStep, cloudArchivePublishStep, distributionproto.KindArchive},
		{cloudSiteContentEcosystem, cloudSiteContentPackageStep, cloudSiteContentPublishStep, distributionproto.KindDoc},
		{cloudDeploymentEcosystem, cloudDeploymentPackageStep, cloudDeploymentPublishStep, distributionproto.KindDeployment},
	} {
		if got := releaseset.KindFor(test.ecosystem, test.packageStep, test.publishStep); got != test.want {
			t.Errorf("KindFor(%s, %s, %s) = %q, want %q", test.ecosystem, test.packageStep, test.publishStep, got, test.want)
		}
	}
}

func TestManagedConfigPublishPacksIntoThePublicationOutbox(t *testing.T) {
	root, prepared := configMemberPackageFixture(t)
	outbox := filepath.Join(t.TempDir(), "outbox")
	params := configMemberPlan(prepared, "sha256:"+strings.Repeat("f", 64))
	var stdout []string
	err := publishConfig(params, nil, root, map[string]string{"PUTNAMI_HOME": t.TempDir(), extensionproto.PublicationOutboxEnv: outbox}, clicore.IO{
		Client: refusingOutboxClient(t), Artifact: refusingArtifact(t),
		Stdout: func(line string) { stdout = append(stdout, line) },
	})
	if err != nil {
		t.Fatal(err)
	}
	packed, err := publicationoutbox.Read(outbox)
	if err != nil {
		t.Fatalf("engine reader refused the outbox: %v", err)
	}
	if len(packed.Descriptor.Members) != 1 {
		t.Fatalf("outbox members = %+v, want exactly the planned Config member", packed.Descriptor.Members)
	}
	member := packed.Descriptor.Members[0]
	if member.Ecosystem != extensionproto.OutboxEcosystemPut || member.Coordinate != prepared.Coordinate ||
		member.Version != prepared.Version || member.Project != prepared.ProjectID || member.Put == nil ||
		member.Put.MediaType != "application/vnd.putnami.config.authored-member+json" || len(member.Put.Blobs) != 0 {
		t.Fatalf("packed member = %+v, want the planned Config member with no blob", member)
	}
	manifest, err := packed.ReadFile(member.Put.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(manifest, prepared.Member.Bytes) || member.Put.Manifest.Digest != prepared.Member.Descriptor.ContentDigest {
		t.Fatalf("packed manifest %s (%s), want the packaged member bytes (%s)", manifest, member.Put.Manifest.Digest, prepared.Member.Descriptor.ContentDigest)
	}
	if got := strings.Join(stdout, "\n"); !strings.Contains(got, "Packed Config member workspace-native/my-app-config@1.2.3 into the publication outbox.") {
		t.Fatalf("stdout = %q", got)
	}
}

// The managed Config step publishes the member of each environment that
// selects the project and that the plan selects, all into one outbox; a member
// the plan keeps unchanged is not packed again.
func TestManagedConfigPublishPacksTheMemberOfEachEnvironment(t *testing.T) {
	spectest.Proves(t, "cloud/config-member-per-environment", "each-member-reads-its-environment-values", "the-publish-step-publishes-each-selected-member")
	root := configMemberSourceFixture(t)
	writeJSONFile(t, filepath.Join(root, "putnami.ci.json"), map[string]any{
		"version": 3, "commands": []string{"build"},
		"envs": map[string]any{
			"prod":    map[string]any{"channel": "latest", "workloads": []any{map[string]any{"select": "my-app"}}},
			"staging": map[string]any{"channel": "canary", "workloads": []any{map[string]any{"select": "my-app"}}},
		},
	})
	if err := os.WriteFile(filepath.Join(root, "conf", "env.staging.yaml"), []byte("server:\n  port: 9090\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The package and publish commands default --env to prod; the Config steps
	// still cover every environment.
	if err := packageConfigMember(map[string]any{"app": "my-app", "namespace": "workspace-native", "env": "prod"}, nil, root, clicore.IO{Stdout: func(string) {}}); err != nil {
		t.Fatal(err)
	}
	prepared, err := configcli.PrepareAuthoredConfigs(map[string]any{"app": "my-app", "namespace": "workspace-native"}, nil, root, clicore.IO{})
	if err != nil || len(prepared) != 2 {
		t.Fatalf("prepared %d members, %v; want prod and staging", len(prepared), err)
	}
	prod, staging := prepared[0], prepared[1]
	if prod.Coordinate != "workspace-native/my-app-config" || staging.Coordinate != "workspace-native/my-app-config-staging" {
		t.Fatalf("coordinates = %s, %s", prod.Coordinate, staging.Coordinate)
	}
	fingerprint := "sha256:" + strings.Repeat("f", 64)
	planned := func(member *configcli.PreparedAuthoredConfig, selected bool) releaseset.PlannedMember {
		return releaseset.PlannedMember{
			Ecosystem: "put", Coordinate: member.Coordinate, Version: member.Version,
			SourceRevision: member.Member.Descriptor.SourceProvenance.Revision, SelectionFingerprint: fingerprint,
			Selected: selected, ProjectID: member.ProjectID,
		}
	}
	for _, tc := range []struct {
		name  string
		plan  *releaseset.Plan
		packs []*configcli.PreparedAuthoredConfig
	}{
		{name: "both selected", packs: []*configcli.PreparedAuthoredConfig{prod, staging}, plan: &releaseset.Plan{
			ProtocolVersion: distributionproto.ProtocolVersion, Namespace: "release", Channels: []string{"stable"},
			Heads:   map[string]*distributionproto.ChannelHead{"stable": nil},
			Members: []releaseset.PlannedMember{planned(prod, true), planned(staging, true)},
		}},
		{name: "prod unchanged", packs: []*configcli.PreparedAuthoredConfig{staging}, plan: unchangedProdPlan(t, planned(prod, false), planned(staging, true))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outbox := filepath.Join(t.TempDir(), "outbox")
			params := map[string]any{"app": "my-app", "namespace": "workspace-native", "env": "prod", releaseset.ContextParamName: tc.plan}
			err := publishConfig(params, nil, root, map[string]string{"PUTNAMI_HOME": t.TempDir(), extensionproto.PublicationOutboxEnv: outbox}, clicore.IO{
				Client: refusingOutboxClient(t), Artifact: refusingArtifact(t), Stdout: func(string) {},
			})
			if err != nil {
				t.Fatal(err)
			}
			packed, err := publicationoutbox.Read(outbox)
			if err != nil {
				t.Fatalf("engine reader refused the outbox: %v", err)
			}
			if len(packed.Descriptor.Members) != len(tc.packs) {
				t.Fatalf("outbox members = %+v, want %d", packed.Descriptor.Members, len(tc.packs))
			}
			for index, member := range packed.Descriptor.Members {
				want := tc.packs[index]
				manifest, err := packed.ReadFile(member.Put.Manifest)
				if err != nil {
					t.Fatal(err)
				}
				if member.Coordinate != want.Coordinate || member.Project != want.ProjectID || !bytes.Equal(manifest, want.Member.Bytes) {
					t.Fatalf("packed %s for %s, want the %s member", member.Coordinate, member.Project, want.Environment)
				}
			}
		})
	}
}

// unchangedProdPlan is a plan whose baseline head already holds the prod
// member, which the plan keeps unchanged, and selects the staging member.
func unchangedProdPlan(t *testing.T, prod, staging releaseset.PlannedMember) *releaseset.Plan {
	t.Helper()
	prod.ArtifactDigest = "sha256:" + strings.Repeat("a", 64)
	record := distributionproto.ReleaseSetMember{
		Ecosystem: prod.Ecosystem, Coordinate: prod.Coordinate, Version: prod.Version, ArtifactDigest: prod.ArtifactDigest,
		Dependencies: []distributionproto.ReleaseSetDependency{}, SourceRevision: prod.SourceRevision, SelectionFingerprint: prod.SelectionFingerprint,
	}
	prod.Dependencies = []distributionproto.ReleaseSetDependency{}
	set := &distributionproto.ReleaseSet{ProtocolVersion: distributionproto.ProtocolVersion, Namespace: "release", Members: []distributionproto.ReleaseSetMember{record}}
	ref, diagnostics := distributionproto.DeriveReleaseSetRef(set)
	if len(diagnostics) != 0 {
		t.Fatalf("baseline set: %v", diagnostics)
	}
	return &releaseset.Plan{
		ProtocolVersion: distributionproto.ProtocolVersion, Namespace: "release", Channels: []string{"stable"},
		Heads:   map[string]*distributionproto.ChannelHead{"stable": {Ref: ref, Generation: 1, ReleaseSet: set}},
		Members: []releaseset.PlannedMember{prod, staging},
	}
}

func TestUnmanagedConfigPublishRefusesThePublicationOutbox(t *testing.T) {
	root, _ := configMemberPackageFixture(t)
	outbox := filepath.Join(t.TempDir(), "outbox")
	err := publishConfig(map[string]any{"app": "my-app", "namespace": "workspace-native", "env": "prod"}, nil, root,
		map[string]string{"PUTNAMI_HOME": t.TempDir(), extensionproto.PublicationOutboxEnv: outbox},
		clicore.IO{Client: refusingOutboxClient(t), Artifact: refusingArtifact(t)})
	if err == nil || !strings.Contains(err.Error(), "the job carries no plan") {
		t.Fatalf("publishConfig error = %v, want a refusal without a plan", err)
	}
	if _, statErr := os.Stat(outbox); !os.IsNotExist(statErr) {
		t.Fatalf("a refused publish touched the outbox: %v", statErr)
	}
}

// RunMain is the entry point the engine runs for the archive publish step.
// Under publication-v1 it packs the planned member and emits no published
// member event: the engine reports the member after its own upload.
func TestPublishArchivesUnderThePublicationOutboxEmitsNoMember(t *testing.T) {
	workspaceRoot := archiveMemberWorkspace(t)
	outbox := filepath.Join(t.TempDir(), "outbox")
	contextFile := filepath.Join(t.TempDir(), "context.json")
	writeJSONFile(t, contextFile, map[string]any{
		"workspaceRoot": workspaceRoot,
		"params": map[string]any{
			"app": "apps/cli", "channel": "stable",
			releaseset.ContextParamName: &releaseset.Plan{
				ProtocolVersion: distributionproto.ProtocolVersion,
				Namespace:       "putnami-cloud",
				Channels:        []string{"stable"},
				Heads:           map[string]*distributionproto.ChannelHead{"stable": nil},
				Members: []releaseset.PlannedMember{{
					Ecosystem: "archive", Coordinate: "putnami/cloud", Version: "1.2.3",
					SourceRevision: strings.Repeat("a", 40), SelectionFingerprint: "sha256:" + strings.Repeat("b", 64),
					ProjectID: "/apps/cli", Selected: true,
				}},
			},
		},
	})
	var output []string
	exitCode := RunMain([]string{"packages", "publish", "--putnamiContext", contextFile}, clicore.IO{
		Env:    map[string]string{"PUTNAMI_HOME": t.TempDir(), extensionproto.PublicationOutboxEnv: outbox},
		Client: refusingOutboxClient(t),
		Stdout: func(line string) { output = append(output, line) },
		Stderr: func(string) {},
	})
	if exitCode != clicore.ExitSuccess {
		t.Fatalf("RunMain exit = %d, output = %v", exitCode, output)
	}
	if artifacts := eventsOfType(decodeEvents(t, output), "artifact"); len(artifacts) != 0 {
		t.Fatalf("artifact events = %+v, want none under publication-v1", artifacts)
	}
	packed, err := publicationoutbox.Read(outbox)
	if err != nil {
		t.Fatalf("engine reader refused the outbox: %v", err)
	}
	if len(packed.Descriptor.Members) != 1 {
		t.Fatalf("outbox members = %+v", packed.Descriptor.Members)
	}
	member := packed.Descriptor.Members[0]
	if member.Ecosystem != extensionproto.OutboxEcosystemArchive || member.Coordinate != "putnami/cloud" ||
		member.Version != "1.2.3" || member.Project != "/apps/cli" || member.Put == nil || len(member.Put.Blobs) == 0 {
		t.Fatalf("packed member = %+v, want the planned archive member", member)
	}
}
