package identitycli

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	"go.putnami.dev/protocol/features/spectest"
)

// storeFreshAuth persists a non-expired base credential whose access token
// carries the given claims, so ActiveAuth serves it without a refresh round
// trip.
func storeFreshAuth(t *testing.T, home, issuer string) {
	t.Helper()
	token := jwt(t, map[string]any{
		"sub":       "user-claim",
		"email":     "claims@example.com",
		"name":      "Claims User",
		"provider":  "github",
		"scope_ref": map[string]any{"workspace_id": "ws-acme"},
	})
	writeAuthFile(t, home, clicore.StoredToken{
		AccessToken:  token,
		RefreshToken: "refresh-abc",
		TokenType:    "Bearer",
		ExpiresAt:    freshExpiry(),
		Issuer:       issuer,
		ClientID:     "putnami-cli",
	})
}

// linkWorkspace commits the workspace link `putnami cloud setup` leaves in the
// manifest of a repository linked to workspace ws-acme — the workspace id and
// a non-default control-plane URL, nothing else — and returns the repository
// root.
func linkWorkspace(t *testing.T) string {
	return linkWorkspaceWith(t, map[string]any{})
}

// linkWorkspaceWith is linkWorkspace with extra members written into the
// manifest link by hand.
func linkWorkspaceWith(t *testing.T, extra map[string]any) string {
	t.Helper()
	root := t.TempDir()
	link := map[string]any{"workspace_id": "ws-acme", "control_plane_url": "https://api.example.test"}
	for key, value := range extra {
		link[key] = value
	}
	data, err := json.Marshal(map[string]any{
		"name":    "test-workspace",
		"options": map[string]any{"@putnami/cloud": map[string]any{"workspace": link}},
	})
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "putnami.workspace.json"), data, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return root
}

func (a *authServer) whoamiUserinfoOK() {
	a.userinfoFn = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"sub":      "user-info",
			"email":    "info@example.com",
			"name":     "Info User",
			"provider": "google",
		})
	}
}

func TestWhoAmITextOutput(t *testing.T) {
	srv := newAuthServer(t)
	srv.whoamiUserinfoOK()

	home := t.TempDir()
	ioctx, env, stdout, _ := captureIO(t, srv.srv, home)
	storeFreshAuth(t, home, srv.srv.URL)
	root := linkWorkspace(t)

	if err := WhoAmI(map[string]any{}, root, env, ioctx); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	joined := strings.Join(*stdout, "\n")
	for _, want := range []string{
		"whoami  ok  info@example.com, workspace ws-acme",
		"signed in as info@example.com",
		"linked to workspace ws-acme",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("stdout missing %q:\n%s", want, joined)
		}
	}
	if srv.userinfoHits == 0 {
		t.Fatalf("expected userinfo to be queried")
	}
}

func TestWhoAmIJSONOutputIsTheNode(t *testing.T) {
	srv := newAuthServer(t)
	srv.whoamiUserinfoOK()

	home := t.TempDir()
	ioctx, env, stdout, _ := captureIO(t, srv.srv, home)
	storeFreshAuth(t, home, srv.srv.URL)
	root := linkWorkspace(t)

	if err := WhoAmI(map[string]any{"output": "json"}, root, env, ioctx); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	var envelope struct {
		Data clicore.StatusNode `json:"data"`
	}
	if err := json.Unmarshal([]byte(strings.Join(*stdout, "\n")), &envelope); err != nil {
		t.Fatalf("decode: %v\n%s", err, strings.Join(*stdout, "\n"))
	}
	node := envelope.Data
	if node.ID != "whoami" || node.State != clicore.StatusOK || len(node.Children) != 2 {
		t.Fatalf("node = %+v", node)
	}
	if node.Children[0].Detail != "signed in as info@example.com" || node.Children[1].Detail != "linked to workspace ws-acme" {
		t.Fatalf("children = %+v", node.Children)
	}
}

func TestWhoAmINotSignedInFailsWithTheLoginFix(t *testing.T) {
	srv := newAuthServer(t)
	srv.whoamiUserinfoOK()

	home := t.TempDir() // no auth.json written
	ioctx, env, stdout, _ := captureIO(t, srv.srv, home)
	root := linkWorkspace(t)

	err := WhoAmI(map[string]any{}, root, env, ioctx)
	if clicore.ExitCode(err) != clicore.ExitFailure {
		t.Fatalf("exit code = %d (%v), want ExitFailure", clicore.ExitCode(err), err)
	}
	if !strings.Contains(err.Error(), "whoami is failing: not signed in") {
		t.Fatalf("error = %v", err)
	}
	joined := strings.Join(*stdout, "\n")
	if !strings.Contains(joined, "fix: putnami cloud login") {
		t.Fatalf("stdout missing the login fix:\n%s", joined)
	}
}

func TestWhoAmIUserinfoRefusalEndsTheSession(t *testing.T) {
	srv := newAuthServer(t)
	srv.userinfoFn = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token"})
	}

	home := t.TempDir()
	ioctx, env, _, _ := captureIO(t, srv.srv, home)
	storeFreshAuth(t, home, srv.srv.URL)
	root := linkWorkspace(t)

	node := WhoamiStatusNode(map[string]any{}, root, env, ioctx)
	if node.State != clicore.StatusFailing || node.Children[0].Detail != "not signed in" {
		t.Fatalf("node = %+v", node)
	}
}

func TestWhoAmIUserinfoOutageFallsBackToTheClaims(t *testing.T) {
	srv := newAuthServer(t)
	srv.userinfoFn = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "boom"})
	}

	home := t.TempDir()
	ioctx, env, _, _ := captureIO(t, srv.srv, home)
	storeFreshAuth(t, home, srv.srv.URL)
	root := linkWorkspace(t)

	node := WhoamiStatusNode(map[string]any{}, root, env, ioctx)
	if node.State != clicore.StatusOK || node.Children[0].Detail != "signed in as claims@example.com" {
		t.Fatalf("node = %+v", node)
	}
}

func TestWhoamiStatusNodeFrom(t *testing.T) {
	at := fixedNow()
	linked := whoamiLink{WorkspaceID: "11111111-aaaa-bbbb-cccc-000000000000"}
	cases := []struct {
		name       string
		session    whoamiSession
		link       whoamiLink
		state      clicore.StatusState
		detail     string
		fix        string
		metricSecs float64
	}{
		{
			name:    "signed in and linked",
			session: whoamiSession{User: User{Email: "dev@example.com"}, ExpiresAt: at.Add(90 * time.Minute)},
			link:    linked, state: clicore.StatusOK, detail: "dev@example.com, workspace 11111111", metricSecs: 5400,
		},
		{
			name:    "CI token",
			session: whoamiSession{CIToken: true},
			link:    linked, state: clicore.StatusOK, detail: "PUTNAMI_CLOUD_TOKEN, workspace 11111111",
		},
		{
			name:    "not signed in",
			session: whoamiSession{Err: clicore.NewError("not authenticated", clicore.ExitAuth)},
			link:    linked, state: clicore.StatusFailing, detail: "not signed in, workspace 11111111", fix: "putnami cloud login",
		},
		{
			name:    "sign-in service down",
			session: whoamiSession{Err: errors.New("refresh failed: connection refused")},
			link:    linked, state: clicore.StatusUnknown, detail: "refresh failed: connection refused, workspace 11111111", fix: "putnami cloud login",
		},
		{
			name:    "not linked",
			session: whoamiSession{User: User{Name: "Dev"}},
			link:    whoamiLink{Err: errors.New("workspace not configured")},
			state:   clicore.StatusFailing, detail: "Dev, this repository is not linked to a workspace", fix: "putnami cloud setup",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := whoamiStatusNodeFrom(tc.session, tc.link, at)
			if node.ID != "whoami" || node.State != tc.state || node.Detail != tc.detail || node.Fix != tc.fix {
				t.Fatalf("node = %+v", node)
			}
			if tc.metricSecs == 0 {
				if len(node.Metrics) != 0 {
					t.Fatalf("metrics = %+v, want none", node.Metrics)
				}
				return
			}
			if len(node.Metrics) != 1 || node.Metrics[0].ID != "session_expires_in" || node.Metrics[0].Value != tc.metricSecs {
				t.Fatalf("metrics = %+v", node.Metrics)
			}
		})
	}
}

func TestSessionExpiryReadsTheRefreshToken(t *testing.T) {
	refresh := jwt(t, map[string]any{"exp": float64(fixedNow().Add(24 * time.Hour).Unix())})
	if got := sessionExpiry(&clicore.StoredToken{RefreshToken: refresh}); !got.Equal(fixedNow().Add(24 * time.Hour)) {
		t.Fatalf("expiry = %s", got)
	}
	if got := sessionExpiry(&clicore.StoredToken{RefreshToken: "opaque"}); !got.IsZero() {
		t.Fatalf("opaque refresh expiry = %s, want zero", got)
	}
	if got := sessionExpiry(&clicore.StoredToken{ExpiresAt: freshExpiry()}); !got.Equal(fixedNow().Add(time.Hour)) {
		t.Fatalf("access expiry = %s", got)
	}
}

func TestSignedInWording(t *testing.T) {
	if got := loginSuccessMessage(User{Email: "dev@example.com"}); got != "Signed in as dev@example.com." {
		t.Fatalf("login message = %q", got)
	}
	if got := loginSuccessMessage(User{}); got != "Signed in." {
		t.Fatalf("anonymous login message = %q", got)
	}
}

func TestWhoAmINamesTheCredentialAndWhy(t *testing.T) {
	spectest.Proves(t, "cloud/agent-session", "the-command-names-its-credential", "whoami-names-the-credential-and-why")
	srv := newAuthServer(t)
	root := linkWorkspace(t)

	// A signed-in session and PUTNAMI_CLOUD_TOKEN: the session wins, and
	// whoami says so.
	home := t.TempDir()
	ioctx, env, _, _ := captureIO(t, srv.srv, home)
	env[clicore.CloudTokenEnv] = "pkt_workspace_machine"
	storeFreshAuth(t, home, srv.srv.URL)
	node := WhoamiStatusNode(map[string]any{}, root, env, ioctx)
	session := node.Children[0]
	if node.State != clicore.StatusOK || !strings.HasPrefix(session.Detail, "signed in as ") ||
		!strings.Contains(session.Detail, "workspace commands use the signed-in session, which wins over PUTNAMI_CLOUD_TOKEN") {
		t.Fatalf("session and token: node = %+v", node)
	}

	// No stored session: the machine token, and why.
	bare := t.TempDir()
	ioctx, env, _, _ = captureIO(t, srv.srv, bare)
	env[clicore.CloudTokenEnv] = "pkt_workspace_machine"
	node = WhoamiStatusNode(map[string]any{}, root, env, ioctx)
	if node.State != clicore.StatusOK || !strings.Contains(node.Children[0].Detail, "no signed-in session is stored on this machine") {
		t.Fatalf("machine token alone: node = %+v", node)
	}

	// A session alone says nothing about a token.
	ioctx, env, _, _ = captureIO(t, srv.srv, home)
	node = WhoamiStatusNode(map[string]any{}, root, env, ioctx)
	if strings.Contains(node.Children[0].Detail, "PUTNAMI_CLOUD_TOKEN") {
		t.Fatalf("session alone: node = %+v", node)
	}
}

// storeDelegatedAuth persists the session a person's MCP connection approves
// for a hosted agent: an actor, one workspace, the MCP scopes, a refresh
// token, and no openid scope.
func storeDelegatedAuth(t *testing.T, home, issuer, expiresAt string) {
	t.Helper()
	token := jwt(t, map[string]any{
		"sub":       "person-1",
		"email":     "person@example.com",
		"aud":       "https://mcp.example.test",
		"scope":     "mcp.read mcp.act",
		"act":       map[string]any{"sub": "agent-cli"},
		"scope_ref": map[string]any{"workspace_id": "ws-acme"},
	})
	writeAuthFile(t, home, clicore.StoredToken{
		AccessToken:  token,
		RefreshToken: jwt(t, map[string]any{"exp": float64(fixedNow().Add(24 * time.Hour).Unix())}),
		TokenType:    "Bearer",
		ExpiresAt:    expiresAt,
		Issuer:       issuer,
		ClientID:     "putnami-cli",
	})
}

func TestWhoAmIRecognisesADelegatedSession(t *testing.T) {
	spectest.Proves(t, "cloud/agent-session", "a-delegated-session-says-what-it-reaches", "whoami-recognizes-a-delegated-session")
	t.Cleanup(clicore.ForgetSentDelegation)
	srv := newAuthServer(t)
	srv.userinfoFn = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid_token"})
	}
	home := t.TempDir()
	ioctx, env, stdout, _ := captureIO(t, srv.srv, home)
	storeDelegatedAuth(t, home, srv.srv.URL, freshExpiry())
	root := linkWorkspace(t)

	if err := WhoAmI(map[string]any{}, root, env, ioctx); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	joined := strings.Join(*stdout, "\n")
	for _, want := range []string{
		"person@example.com through an MCP connection (agent-cli), workspace ws-acme",
		"signed in as person@example.com through an MCP connection (agent-cli), workspace ws-acme, delegated routes only (scopes mcp.read mcp.act)",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("stdout missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "not signed in") || srv.userinfoHits != 0 {
		t.Fatalf("delegated session asked userinfo (%d) or read as signed out:\n%s", srv.userinfoHits, joined)
	}
	node := WhoamiStatusNode(map[string]any{}, root, env, ioctx)
	if len(node.Metrics) != 1 || node.Metrics[0].Value != (24*time.Hour).Seconds() {
		t.Fatalf("delegated session expiry = %+v", node.Metrics)
	}
}

func TestWhoAmIDelegatedSessionWhoseRefreshFailsIsSignedOut(t *testing.T) {
	t.Cleanup(clicore.ForgetSentDelegation)
	srv := newAuthServer(t)
	srv.tokenFn = func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "refresh token revoked"})
	}
	home := t.TempDir()
	ioctx, env, _, _ := captureIO(t, srv.srv, home)
	storeDelegatedAuth(t, home, srv.srv.URL, fixedNow().Add(-time.Hour).UTC().Format(time.RFC3339Nano))
	root := linkWorkspace(t)

	node := WhoamiStatusNode(map[string]any{}, root, env, ioctx)
	if node.State != clicore.StatusFailing || node.Children[0].Detail != "not signed in" {
		t.Fatalf("node = %+v", node)
	}
}

// TestWhoAmINamesTheWorkspaceByTheIDSetupCommits: `putnami cloud setup`
// commits only the workspace id (and a non-default control-plane URL) to the
// manifest link, so whoami names the workspace by that id; a display name
// written into the link by hand is no source it reads.
func TestWhoAmINamesTheWorkspaceByTheIDSetupCommits(t *testing.T) {
	srv := newAuthServer(t)
	srv.whoamiUserinfoOK()

	home := t.TempDir()
	ioctx, env, stdout, _ := captureIO(t, srv.srv, home)
	storeFreshAuth(t, home, srv.srv.URL)
	root := linkWorkspaceWith(t, map[string]any{"workspace_name": "hand-written"})

	if err := WhoAmI(map[string]any{}, root, env, ioctx); err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	joined := strings.Join(*stdout, "\n")
	if strings.Contains(joined, "hand-written") {
		t.Fatalf("whoami read a workspace name setup never commits:\n%s", joined)
	}
	if !strings.Contains(joined, "linked to workspace ws-acme") {
		t.Fatalf("stdout missing the workspace id:\n%s", joined)
	}
}
