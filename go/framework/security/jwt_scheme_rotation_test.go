package security

import (
	"net/http/httptest"
	"testing"
	"time"

	phttp "go.putnami.dev/http"
	"go.putnami.dev/protocol/features/spectest"
)

// resolveJWT runs mw on a request carrying the Authorization header value and
// returns the resolved subject, or "" when no identity resolved.
func resolveJWT(t *testing.T, mw phttp.Middleware, authorization string) string {
	t.Helper()
	req := httptest.NewRequest("GET", "/", nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	ctx := phttp.NewContext(httptest.NewRecorder(), req)
	mw(ctx, func(*phttp.Context) *phttp.Response { return phttp.JSON("ok") })
	if ctx.User == nil {
		return ""
	}
	return ctx.User.Subject
}

func liveClaims() map[string]any {
	return map[string]any{"sub": "user-1", "exp": float64(time.Now().Add(time.Hour).Unix())}
}

func TestJWT_SchemeWordIsConfigurableAndCaseInsensitive(t *testing.T) {
	spectest.Proves(t, "go/authentication-authorization", "credential-validation", "jwt-is-read-under-the-configured-scheme-word")
	token := makeJWT(t, liveClaims(), testJWTSecret)
	mw := JWT(JWTConfig{Secret: testJWTSecret, Scheme: "Token"})

	for _, header := range []string{"Token " + token, "token " + token, "TOKEN  " + token + " "} {
		if got := resolveJWT(t, mw, header); got != "user-1" {
			t.Errorf("%q: subject = %q, want user-1", header, got)
		}
	}
	for _, header := range []string{"Bearer " + token, token, "Token", "Tokens " + token} {
		if got := resolveJWT(t, mw, header); got != "" {
			t.Errorf("%q: resolved %q, want no identity", header, got)
		}
	}

	// "Baſic" folds to "Basic" under Unicode case folding; the scheme word
	// compares as ASCII only, as in the TypeScript strategy.
	basic := JWT(JWTConfig{Secret: testJWTSecret, Scheme: "Basic"})
	if got := resolveJWT(t, basic, "basic "+token); got != "user-1" {
		t.Errorf("basic: subject = %q, want user-1", got)
	}
	if got := resolveJWT(t, basic, "Ba\u017fic "+token); got != "" {
		t.Errorf("Ba\u017fic: resolved %q, want no identity", got)
	}
}

func TestJWT_SchemeDefaultsToBearer(t *testing.T) {
	token := makeJWT(t, liveClaims(), testJWTSecret)
	mw := JWT(JWTConfig{Secret: testJWTSecret})

	if got := resolveJWT(t, mw, "bearer "+token); got != "user-1" {
		t.Errorf("lowercase bearer: subject = %q, want user-1", got)
	}
	if got := resolveJWT(t, mw, "Token "+token); got != "" {
		t.Errorf("Token scheme under the default: resolved %q, want no identity", got)
	}
}

func TestJWT_SchemeThatIsNotOneWordFailsClosed(t *testing.T) {
	token := makeJWT(t, liveClaims(), testJWTSecret)
	for _, scheme := range []string{"Bearer token", "Bea:rer", " Bearer"} {
		mw := JWT(JWTConfig{Secret: testJWTSecret, Scheme: scheme})
		if got := resolveJWT(t, mw, scheme+" "+token); got != "" {
			t.Errorf("scheme %q: resolved %q, want no identity", scheme, got)
		}
		if got := resolveJWT(t, mw, "Bearer "+token); got != "" {
			t.Errorf("scheme %q: Bearer resolved %q, want no identity", scheme, got)
		}
	}
}

func TestJWT_RotationAcceptsAnyConfiguredSecret(t *testing.T) {
	spectest.Proves(t, "go/authentication-authorization", "credential-validation", "jwt-verifies-under-any-rotation-secret")
	current := makeJWT(t, liveClaims(), "current-secret")
	retiring := makeJWT(t, liveClaims(), "retiring-secret")
	foreign := makeJWT(t, liveClaims(), "foreign-secret")

	for name, cfg := range map[string]JWTConfig{
		"Secret and Secrets": {Secret: "current-secret", Secrets: []string{"retiring-secret"}},
		"Secrets alone":      {Secrets: []string{"current-secret", "retiring-secret"}},
	} {
		mw := JWT(cfg)
		if got := resolveJWT(t, mw, "Bearer "+current); got != "user-1" {
			t.Errorf("%s: current key: subject = %q, want user-1", name, got)
		}
		if got := resolveJWT(t, mw, "Bearer "+retiring); got != "user-1" {
			t.Errorf("%s: retiring key: subject = %q, want user-1", name, got)
		}
		if got := resolveJWT(t, mw, "Bearer "+foreign); got != "" {
			t.Errorf("%s: foreign key: resolved %q, want no identity", name, got)
		}
	}
}

func TestJWT_RotationWithAnEmptySecretFailsClosed(t *testing.T) {
	forged := makeJWT(t, liveClaims(), "")
	signed := makeJWT(t, liveClaims(), testJWTSecret)

	for name, cfg := range map[string]JWTConfig{
		"empty entry beside Secret": {Secret: testJWTSecret, Secrets: []string{""}},
		"empty Secrets list":        {Secrets: []string{}},
	} {
		mw := JWT(cfg)
		if got := resolveJWT(t, mw, "Bearer "+forged); got != "" {
			t.Errorf("%s: forged token resolved %q, want no identity", name, got)
		}
		if got := resolveJWT(t, mw, "Bearer "+signed); got != "" {
			t.Errorf("%s: signed token resolved %q, want no identity", name, got)
		}
	}
}
