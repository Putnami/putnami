package runtimecli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	"go.putnami.dev/protocol/features/spectest"
)

// publishV2TwoProjects is the fixture with a second workload, so a rotation
// can be seen to land on one project and not the other.
func publishV2TwoProjects() publishV2DeployInput {
	input := publishV2Fixture()
	second := input.Projects[0]
	second.Name = "accounts/workloads/admin-api"
	second.Migrations = nil
	input.Projects = append(input.Projects, second)
	return input
}

// submitPublishV2 runs deployPublishV2 against a fake Control and returns the
// projects of the deploy body it posted, with the number of calls it made.
func submitPublishV2(t *testing.T, params map[string]any, input publishV2DeployInput) ([]map[string]any, int, error) {
	t.Helper()
	var calls int
	var projects []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls++
		if strings.HasSuffix(request.URL.Path, "/environment-definitions/accept") {
			writeRuntimeCLIJSON(t, w, map[string]any{
				"workspace_id": "ws-acme", "revision": 4,
				"digest": "sha256:" + strings.Repeat("e", 64), "source_revision": input.SourceRevision,
				"accepted_at": "2026-09-07T06:30:00Z",
			})
			return
		}
		var body struct {
			ReleaseID string `json:"release_id"`
			PublishV2 struct {
				Projects []map[string]any `json:"projects"`
			} `json:"publish_v2"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		projects = body.PublishV2.Projects
		results := make([]any, 0, len(input.Projects))
		for _, project := range input.Projects {
			results = append(results, map[string]any{"name": project.Name, "status": "Ready", "action": "roll"})
		}
		writeRuntimeCLIJSON(t, w, map[string]any{"release_id": body.ReleaseID, "state": "Ready", "projects": results})
	}))
	defer server.Close()
	ctx := &deployCtx{WorkspaceContext: &clicore.WorkspaceContext{
		WorkspaceID: "ws-acme", ControlPlane: server.URL, AuthToken: clicore.NewBearer("token"),
		IO: clicore.IO{Client: server.Client()},
	}, environment: "prod"}
	ioctx := clicore.IO{Client: server.Client(), Now: func() time.Time { return time.Date(2026, 9, 7, 6, 31, 0, 0, time.UTC) }, Stdout: func(string) {}}
	params["json"] = true
	err := deployPublishV2(params, ctx, input, ioctx)
	return projects, calls, err
}

func TestDeployPublishV2RotatesOnlyTheNamedProjects(t *testing.T) {
	spectest.Proves(t, "cloud/deploy-rotate-database-password", "rotation-set-on-named-projects", "deploy-rotation-sets-named-projects-only")
	input := publishV2TwoProjects()

	projects, calls, err := submitPublishV2(t, map[string]any{"rotate-database-password": "accounts/workloads/admin-api"}, input)
	if err != nil || calls != 2 || len(projects) != 2 {
		t.Fatalf("rotation deploy: calls=%d projects=%d err=%v", calls, len(projects), err)
	}
	if _, set := projects[0]["rotate_database_password"]; set {
		t.Fatalf("an unnamed project carries the rotation: %#v", projects[0])
	}
	if projects[1]["name"] != "accounts/workloads/admin-api" || projects[1]["rotate_database_password"] != true {
		t.Fatalf("the named project does not carry the rotation: %#v", projects[1])
	}

	projects, _, err = submitPublishV2(t, map[string]any{"rotateDatabasePassword": "accounts/workloads/auth-server, accounts/workloads/admin-api"}, input)
	if err != nil || projects[0]["rotate_database_password"] != true || projects[1]["rotate_database_password"] != true {
		t.Fatalf("both named projects: %#v, %v", projects, err)
	}

	projects, _, err = submitPublishV2(t, map[string]any{}, input)
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		if _, set := project["rotate_database_password"]; set {
			t.Fatalf("a deploy without the flag carries the rotation: %#v", project)
		}
	}
}

func TestDeployPublishV2RotationRefusesBeforeAnyCall(t *testing.T) {
	spectest.Proves(t, "cloud/deploy-rotate-database-password", "rotation-set-on-named-projects", "deploy-rotation-refuses-unknown-project")
	input := publishV2TwoProjects()
	for name, value := range map[string]string{
		"a project the request does not deploy": "accounts/workloads/billing",
		"an empty name":                         "accounts/workloads/admin-api,",
		"an empty value":                        "",
		"a blank value":                         "  ",
		"a duplicated name":                     "accounts/workloads/admin-api,accounts/workloads/admin-api",
	} {
		t.Run(name, func(t *testing.T) {
			_, calls, err := submitPublishV2(t, map[string]any{"rotate-database-password": value}, input)
			if clicore.ExitCode(err) != clicore.ExitUsage || calls != 0 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}

	// The request file cannot set the member itself: only the flag rotates.
	valid, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	withMember := strings.Replace(string(valid), `"name":"accounts/workloads/admin-api"`, `"name":"accounts/workloads/admin-api","rotate_database_password":true`, 1)
	path := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(path, []byte(withMember), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readPublishV2DeployInput(path); clicore.ExitCode(err) != clicore.ExitUsage {
		t.Fatalf("a request file that sets the rotation was read: %v", err)
	}
}

func TestDeployPublishV2RotationRefusesATaggedRun(t *testing.T) {
	spectest.Proves(t, "cloud/deploy-rotate-database-password", "tagged-run-refused", "deploy-rotation-refuses-tagged-run")
	rotate := map[string]bool{"accounts/workloads/admin-api": true}
	tagged := "cv_pr-12_" + strings.Repeat("a", 32)
	if err := refusePublishV2TaggedRotation(tagged, rotate); clicore.ExitCode(err) != clicore.ExitUsage || !strings.Contains(err.Error(), "tagged run") {
		t.Fatalf("tagged rotation = %v", err)
	}
	if err := refusePublishV2TaggedRotation(tagged, nil); err != nil {
		t.Fatalf("a tagged run without rotation was refused: %v", err)
	}
	release, err := generateReleaseID()
	if err != nil {
		t.Fatal(err)
	}
	if err := refusePublishV2TaggedRotation(release, rotate); err != nil {
		t.Fatalf("the CLI's own release id %s was refused: %v", release, err)
	}
}

func TestDeployRotateDatabasePasswordHelpNamesTheRestart(t *testing.T) {
	spectest.Proves(t, "cloud/deploy-rotate-database-password", "rotation-set-on-named-projects", "deploy-rotation-help-names-restart")
	data, err := os.ReadFile(filepath.Join("..", "..", "putnami.extension.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Commands map[string]struct {
			Flags map[string]struct {
				Description string `json:"description"`
			} `json:"flags"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	flag, ok := manifest.Commands["cloud-deploy"].Flags["rotate-database-password"]
	if !ok || !strings.Contains(flag.Description, "restarts the service") || !strings.Contains(flag.Description, "tagged run cannot rotate") {
		t.Fatalf("rotate-database-password help = %q", flag.Description)
	}
}
