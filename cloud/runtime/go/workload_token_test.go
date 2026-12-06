package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/logger"
	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/telemetry"
)

const testWorkloadToken = "eyJhbGciOiJFUzI1NiJ9.workload-claims.signature"

// fakeTokenClock drives a holder's clock and timers by hand.
type fakeTokenClock struct {
	mu     sync.Mutex
	now    time.Time
	delays []time.Duration
	fire   []func()
}

type fakeTimer struct{}

func (fakeTimer) Stop() bool { return true }

func newFakeHolder(start time.Time) (*WorkloadTokens, *fakeTokenClock) {
	clock := &fakeTokenClock{now: start}
	holder := NewWorkloadTokens()
	holder.now = func() time.Time {
		clock.mu.Lock()
		defer clock.mu.Unlock()
		return clock.now
	}
	holder.afterFunc = func(d time.Duration, f func()) workloadTokenTimer {
		clock.mu.Lock()
		defer clock.mu.Unlock()
		clock.delays = append(clock.delays, d)
		clock.fire = append(clock.fire, f)
		return fakeTimer{}
	}
	return holder, clock
}

func (c *fakeTokenClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// fireLast runs the last scheduled timer and answers its delay.
func (c *fakeTokenClock) fireLast(t *testing.T) time.Duration {
	t.Helper()
	c.mu.Lock()
	if len(c.fire) == 0 {
		c.mu.Unlock()
		t.Fatal("no refresh was scheduled")
	}
	f, d := c.fire[len(c.fire)-1], c.delays[len(c.delays)-1]
	c.mu.Unlock()
	f()
	return d
}

func (c *fakeTokenClock) lastDelay() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.delays) == 0 {
		return 0
	}
	return c.delays[len(c.delays)-1]
}

// configDouble answers the boot and workload-token routes, and records what
// they receive.
type configDouble struct {
	mu            sync.Mutex
	bootBodies    []map[string]any
	bootAnswers   []string
	tokenStatus   int
	tokenAnswer   string
	tokenRequests []*http.Request
	tokenBodies   []string
}

func (d *configDouble) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		defer d.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case preparedBootPath:
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			d.bootBodies = append(d.bootBodies, body)
			answer := d.bootAnswers[0]
			if len(d.bootAnswers) > 1 {
				d.bootAnswers = d.bootAnswers[1:]
			}
			_, _ = w.Write([]byte(answer))
		case preparedWorkloadTokenPath:
			d.tokenRequests = append(d.tokenRequests, r.Clone(context.Background()))
			d.tokenBodies = append(d.tokenBodies, string(raw))
			if d.tokenStatus != 0 && d.tokenStatus != http.StatusOK {
				w.WriteHeader(d.tokenStatus)
				return
			}
			_, _ = w.Write([]byte(d.tokenAnswer))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func tokenAnswer(token string, expiresAt time.Time) string {
	return `{"token":"` + token + `","expiresAt":"` + expiresAt.UTC().Format(time.RFC3339) + `"}`
}

func bootWithToken(token string, expiresAt time.Time) string {
	return `{"config":{"port":8080},"workloadToken":` + tokenAnswer(token, expiresAt) + `}`
}

func newTokenBootSource(serverURL string, holder *WorkloadTokens) *PreparedBootSource {
	return NewPreparedBootSource(PreparedBootSourceConfig{
		ServerURL: serverURL, Audience: "https://config.example.test", Reference: testPreparedBootReference,
		Token: "google-id-token", Timeout: time.Second, RetryBudget: -1, WorkloadTokens: holder,
	})
}

var tokenTestStart = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func TestBootAsksForTheWorkloadToken(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-request", "boot-asks-for-the-workload-token")
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-request", "a-hand-built-source-without-holder-does-not-ask")
	double := &configDouble{bootAnswers: []string{`{"config":{}}`}}
	srv := double.server(t)

	isolateDiscoveryEnv(t, false)
	t.Setenv(PreparedBootBindingEnv, testPreparedBootReference)
	t.Setenv("CONFIG_SERVER_URL", srv.URL)
	t.Setenv("CONFIG_SERVER_AUDIENCE", "https://config.example.test")
	t.Setenv("CONFIG_SERVER_TOKEN", "google-id-token")
	discovered := DiscoverPreparedBootSource()
	if discovered.config.WorkloadTokens != DefaultWorkloadTokens() {
		t.Fatal("the discovered boot source does not fill the process-wide holder")
	}
	if _, err := discovered.Load(); err != nil {
		t.Fatalf("boot: %v", err)
	}
	if _, err := newTokenBootSource(srv.URL, nil).Load(); err != nil {
		t.Fatalf("boot without holder: %v", err)
	}
	if got := double.bootBodies[0]["workloadToken"]; got != true {
		t.Errorf("discovered boot request workloadToken = %#v, want true", got)
	}
	if _, asked := double.bootBodies[1]["workloadToken"]; asked {
		t.Errorf("a source without holder asked for the token: %#v", double.bootBodies[1])
	}
}

func TestTheBootAnswerTokenIsHeld(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-holding", "the-answer-token-is-held-in-memory")
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-holding", "an-answer-without-token-keeps-the-google-token")
	holder, _ := newFakeHolder(tokenTestStart)
	double := &configDouble{bootAnswers: []string{`{"config":{"port":8080}}`}}
	srv := double.server(t)
	if _, err := newTokenBootSource(srv.URL, holder).Load(); err != nil {
		t.Fatalf("boot without token: %v", err)
	}
	if _, ok := holder.Token(); ok || holder.Headers(context.Background()) != nil {
		t.Fatal("a boot answer without workloadToken left a token to present")
	}

	double.bootAnswers = []string{bootWithToken(testWorkloadToken, tokenTestStart.Add(15*time.Minute))}
	tree, err := newTokenBootSource(srv.URL, holder).Load()
	if err != nil || tree["port"] != nil && tree["port"] != int64(8080) {
		t.Fatalf("boot with token: tree=%#v err=%v", tree, err)
	}
	if token, ok := holder.Token(); !ok || token != testWorkloadToken {
		t.Fatalf("held token = %q, %v; want the answered token", token, ok)
	}
	if got := holder.Headers(context.Background())[WorkloadTokenHeader]; got != testWorkloadToken {
		t.Fatalf("headers present %q, want the token", got)
	}
}

func TestAnUnusableTokenNeverFailsTheBoot(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-holding", "a-malformed-or-expired-token-never-fails-the-boot")
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-confinement", "no-log-carries-the-token")
	var logs bytes.Buffer
	captureRuntimeLogs(t, &logs)
	for _, member := range []string{
		`"a-string"`,
		`{"token":"` + testWorkloadToken + `"}`,
		`{"token":"` + testWorkloadToken + `","expiresAt":"tomorrow"}`,
		`{"token":"has space ` + testWorkloadToken + `","expiresAt":"2026-12-03T13:00:00Z"}`,
		tokenAnswer(testWorkloadToken, tokenTestStart.Add(-time.Minute)),
	} {
		holder, _ := newFakeHolder(tokenTestStart)
		double := &configDouble{bootAnswers: []string{`{"config":{"port":8080},"workloadToken":` + member + `}`}}
		srv := double.server(t)
		tree, err := newTokenBootSource(srv.URL, holder).Load()
		if err != nil || tree["port"] != int64(8080) {
			t.Fatalf("member %s failed the boot: tree=%#v err=%v", member, tree, err)
		}
		if _, ok := holder.Token(); ok {
			t.Fatalf("member %s left a token to present", member)
		}
	}
	if !strings.Contains(logs.String(), "workload token is unusable") {
		t.Fatalf("an unusable token was not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), "workload-claims") {
		t.Fatalf("a log record carries the token: %s", logs.String())
	}
}

func TestABootRefreshReplacesTheHeldToken(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-holding", "a-boot-refresh-replaces-the-held-token")
	holder, _ := newFakeHolder(tokenTestStart)
	double := &configDouble{bootAnswers: []string{
		bootWithToken("first.token.value", tokenTestStart.Add(15*time.Minute)),
		bootWithToken("second.token.value", tokenTestStart.Add(20*time.Minute)),
	}}
	srv := double.server(t)
	source := newTokenBootSource(srv.URL, holder)
	if _, err := source.Load(); err != nil {
		t.Fatalf("boot: %v", err)
	}
	if _, failure := source.refreshOnce(context.Background()); failure != nil {
		t.Fatalf("boot refresh: %s", failure.message)
	}
	if token, _ := holder.Token(); token != "second.token.value" {
		t.Fatalf("held token = %q, want the boot refresh's", token)
	}
}

func TestTheTokenRefreshesBeforeExpiryWithTheBootCredential(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-refresh", "the-token-refreshes-before-expiry-with-the-boot-credential")
	holder, clock := newFakeHolder(tokenTestStart)
	double := &configDouble{
		bootAnswers: []string{bootWithToken("first.token.value", tokenTestStart.Add(15*time.Minute))},
		tokenAnswer: tokenAnswer("fresh.token.value", tokenTestStart.Add(25*time.Minute)),
	}
	srv := double.server(t)
	if _, err := newTokenBootSource(srv.URL, holder).Load(); err != nil {
		t.Fatalf("boot: %v", err)
	}
	if d := clock.lastDelay(); d != 10*time.Minute {
		t.Fatalf("refresh scheduled in %s, want two thirds of 15m", d)
	}
	clock.advance(10 * time.Minute)
	clock.fireLast(t)

	if len(double.tokenRequests) != 1 {
		t.Fatalf("token route asked %d times, want 1", len(double.tokenRequests))
	}
	req := double.tokenRequests[0]
	if req.Method != http.MethodPost || req.Header.Get("Authorization") != "Bearer google-id-token" {
		t.Errorf("refresh %s with Authorization %q, want a POST with the boot's Google token", req.Method, req.Header.Get("Authorization"))
	}
	if req.Header.Get(WorkloadTokenHeader) != "" {
		t.Errorf("the refresh presented the workload token")
	}
	if double.tokenBodies[0] != `{"reference":"`+testPreparedBootReference+`"}` {
		t.Errorf("refresh body = %s, want the boot reference alone", double.tokenBodies[0])
	}
	if token, _ := holder.Token(); token != "fresh.token.value" {
		t.Fatalf("held token = %q, want the refreshed one", token)
	}
	if d := clock.lastDelay(); d != 10*time.Minute {
		t.Fatalf("next refresh in %s, want two thirds of the fresh token's 15m left", d)
	}
}

func TestAFailedRefreshKeepsTheTokenUntilExpiry(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-refresh", "a-failed-refresh-logs-its-cause-and-keeps-the-token-until-expiry")
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-refresh", "an-expired-token-is-not-presented")
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-confinement", "no-log-carries-the-token")
	var logs bytes.Buffer
	captureRuntimeLogs(t, &logs)
	holder, clock := newFakeHolder(tokenTestStart)
	double := &configDouble{
		bootAnswers: []string{bootWithToken(testWorkloadToken, tokenTestStart.Add(15*time.Minute))},
		tokenStatus: http.StatusServiceUnavailable,
	}
	srv := double.server(t)
	if _, err := newTokenBootSource(srv.URL, holder).Load(); err != nil {
		t.Fatalf("boot: %v", err)
	}
	clock.advance(10 * time.Minute)
	clock.fireLast(t)
	if token, ok := holder.Token(); !ok || token != testWorkloadToken {
		t.Fatal("a failed refresh dropped a token that has not expired")
	}
	if d := clock.lastDelay(); d != workloadTokenRetryInitial {
		t.Fatalf("retry in %s, want %s", d, workloadTokenRetryInitial)
	}
	clock.fireLast(t)
	if d := clock.lastDelay(); d != 2*workloadTokenRetryInitial {
		t.Fatalf("second retry in %s, want the backoff doubled", d)
	}
	if !strings.Contains(logs.String(), "HTTP 503") {
		t.Fatalf("the refresh failure does not log its cause: %s", logs.String())
	}
	if strings.Contains(logs.String(), "workload-claims") {
		t.Fatalf("a log record carries the token: %s", logs.String())
	}

	clock.advance(5*time.Minute - workloadTokenExpirySkew)
	if _, ok := holder.Token(); ok || holder.Headers(context.Background()) != nil {
		t.Fatal("an expired token is still presented")
	}

	// Config issues again: the next retry holds a fresh token.
	double.mu.Lock()
	double.tokenStatus = http.StatusOK
	double.tokenAnswer = tokenAnswer("fresh.token.value", tokenTestStart.Add(40*time.Minute))
	double.mu.Unlock()
	clock.fireLast(t)
	if token, _ := holder.Token(); token != "fresh.token.value" {
		t.Fatalf("held token = %q after a successful retry", token)
	}
}

func TestCollectorExportsCarryTheWorkloadTokenBesideTheGoogleToken(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-presentation", "collector-exports-carry-the-workload-token-beside-the-google-token")
	var mu sync.Mutex
	var auth, workload []string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		workload = append(workload, r.Header.Get(WorkloadTokenHeader))
		mu.Unlock()
	}))
	defer collector.Close()

	holder, _ := newFakeHolder(tokenTestStart)
	cfg := telemetry.OTLPConfig{
		Endpoint:          collector.URL,
		BearerTokenSource: func(context.Context) (string, error) { return "google-id-token", nil },
		HeaderSource:      holder.Headers,
	}
	push := func() {
		sink := telemetry.NewOTLPLogSink(cfg)
		sink.Write(logger.LogEntry{Level: logger.LevelInfo, Message: "hello"})
		if err := sink.Flush(); err != nil {
			t.Fatalf("flush: %v", err)
		}
	}
	push()
	holder.accept(testWorkloadToken, tokenTestStart.Add(15*time.Minute), nil, 0)
	push()

	mu.Lock()
	defer mu.Unlock()
	if len(auth) != 2 || auth[0] != "Bearer google-id-token" || auth[1] != "Bearer google-id-token" {
		t.Fatalf("Authorization = %q, want the Google token on every push", auth)
	}
	if workload[0] != "" || workload[1] != testWorkloadToken {
		t.Fatalf("%s = %q, want none before the token and the token after", WorkloadTokenHeader, workload)
	}
}

func TestAForeignCollectorEndpointNeverReceivesTheToken(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-confinement", "a-foreign-collector-endpoint-never-receives-the-token")
	holder, _ := newFakeHolder(tokenTestStart)
	holder.accept(testWorkloadToken, tokenTestStart.Add(15*time.Minute), nil, 0)

	t.Setenv(PlatformCollectorEnv, "")
	if holder.CollectorHeaderSource("https://collector.example.test") != nil {
		t.Fatal("an endpoint without PUTNAMI_TELEMETRY_COLLECTOR_URL got the token")
	}
	t.Setenv(PlatformCollectorEnv, "https://ws-otel-collector.example.test/")
	for _, endpoint := range []string{
		"https://vendor.example.com",
		"http://ws-otel-collector.example.test",
		"https://ws-otel-collector.example.test.attacker.example",
		"https://user@ws-otel-collector.example.test",
		"",
	} {
		if holder.CollectorHeaderSource(endpoint) != nil {
			t.Errorf("foreign endpoint %q got the token", endpoint)
		}
	}
	source := holder.CollectorHeaderSource("https://WS-OTEL-COLLECTOR.example.test/v1")
	if source == nil || source(context.Background())[WorkloadTokenHeader] != testWorkloadToken {
		t.Fatal("the platform collector does not receive the token")
	}
	t.Setenv(PlatformCollectorEnv, "http://ws-otel-collector.example.test")
	if holder.CollectorHeaderSource("http://ws-otel-collector.example.test") != nil {
		t.Fatal("a plain-HTTP collector off loopback got the token")
	}

	// A sink built with the guard for a user-set collector sends no token.
	var got []string
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		got = append(got, r.Header.Get(WorkloadTokenHeader))
	}))
	defer collector.Close()
	t.Setenv(PlatformCollectorEnv, "https://ws-otel-collector.example.test")
	sink := telemetry.NewOTLPLogSink(telemetry.OTLPConfig{Endpoint: collector.URL, HeaderSource: holder.CollectorHeaderSource(collector.URL)})
	sink.Write(logger.LogEntry{Level: logger.LevelInfo, Message: "hello"})
	if err := sink.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("a user-set collector received %q", got)
	}
}

func TestNoErrorCarriesTheToken(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-confinement", "no-error-carries-the-token")
	for _, raw := range []string{
		`"` + testWorkloadToken + `"`,
		`{"token":"` + testWorkloadToken + `","expiresAt":"never"}`,
		`{"token":"` + testWorkloadToken + ` x","expiresAt":"2027-01-01T00:00:00Z"}`,
		`{"token":"` + testWorkloadToken + `","expiresAt":"2020-01-01T00:00:00Z"}`,
	} {
		if _, _, err := parseWorkloadTokenAnswer([]byte(raw), tokenTestStart); err == nil || strings.Contains(err.Error(), "workload-claims") {
			t.Errorf("answer %s: err = %v, want an error without the token", raw, err)
		}
	}
	for _, answer := range []struct {
		status int
		body   string
	}{{http.StatusInternalServerError, testWorkloadToken}, {http.StatusOK, `{"token":"` + testWorkloadToken + `"}`}} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(answer.status)
			_, _ = w.Write([]byte(answer.body))
		}))
		holder, _ := newFakeHolder(tokenTestStart)
		_, _, err := newTokenBootSource(server.URL, holder).refreshWorkloadToken(context.Background())
		server.Close()
		if err == nil || strings.Contains(err.Error(), "workload-claims") {
			t.Errorf("refresh answered %d: err = %v, want an error without the token", answer.status, err)
		}
	}
}

func TestALifetimeBeyondOneHourIsCapped(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-refresh", "a-lifetime-beyond-one-hour-is-capped")
	holder, clock := newFakeHolder(tokenTestStart)
	holder.accept(testWorkloadToken, tokenTestStart.Add(100*365*24*time.Hour), nil, 0)
	if d := clock.lastDelay(); d != 40*time.Minute {
		t.Fatalf("refresh in %s, want two thirds of the one-hour cap", d)
	}
	clock.advance(time.Hour - workloadTokenExpirySkew)
	if _, ok := holder.Token(); ok {
		t.Fatal("a token is presented past the one-hour cap")
	}
}

func TestARedirectNeverCarriesTheToken(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-confinement", "a-redirect-never-carries-the-token")
	var reached sync.Mutex
	got := 0
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		reached.Lock()
		got++
		reached.Unlock()
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	holder, _ := newFakeHolder(tokenTestStart)
	holder.accept(testWorkloadToken, tokenTestStart.Add(15*time.Minute), nil, 0)
	if _, _, err := newTokenBootSource(redirector.URL, holder).refreshWorkloadToken(context.Background()); err == nil {
		t.Fatal("a redirected refresh succeeded")
	}
	sink := telemetry.NewOTLPLogSink(telemetry.OTLPConfig{Endpoint: redirector.URL, HeaderSource: holder.Headers})
	sink.Write(logger.LogEntry{Level: logger.LevelInfo, Message: "hello"})
	_ = sink.Flush()
	reached.Lock()
	defer reached.Unlock()
	if got != 0 {
		t.Fatalf("the redirect target received %d requests", got)
	}
}

func TestAConfigThatRefusesTheMemberBootsWithoutIt(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-request", "a-config-that-refuses-the-member-boots-without-it")
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		var request struct {
			Reference string `json:"reference"`
		}
		if err := decoder.Decode(&request); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"config":{"port":8080}}`))
	}))
	defer server.Close()
	holder, _ := newFakeHolder(tokenTestStart)
	source := newTokenBootSource(server.URL, holder)
	tree, err := source.Load()
	if err != nil || tree["port"] != int64(8080) {
		t.Fatalf("a strict Config failed the boot: tree=%#v err=%v", tree, err)
	}
	if _, failure := source.refreshOnce(context.Background()); failure != nil {
		t.Fatalf("boot refresh: %s", failure.message)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 3 || !strings.Contains(bodies[0], `"workloadToken":true`) ||
		strings.Contains(bodies[1], "workloadToken") || strings.Contains(bodies[2], "workloadToken") {
		t.Fatalf("requests = %q, want one asking, then none", bodies)
	}
}

func TestOnlyTheFirstFailureOfAStreakWarns(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-refresh", "only-the-first-failure-of-a-streak-warns")
	var logs bytes.Buffer
	captureRuntimeLogs(t, &logs)
	holder, _ := newFakeHolder(tokenTestStart)
	failing := true
	holder.accept(testWorkloadToken, tokenTestStart.Add(15*time.Minute), func(context.Context) (string, time.Time, error) {
		if failing {
			return "", time.Time{}, errors.New("the workload token route answered HTTP 503")
		}
		return "fresh.token.value", tokenTestStart.Add(20 * time.Minute), nil
	}, 0)
	severities := func() map[string]int {
		counts := map[string]int{}
		for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			var record map[string]any
			if json.Unmarshal([]byte(line), &record) == nil && strings.Contains(fmt.Sprint(record["message"]), "refresh failed") {
				counts[fmt.Sprint(record["severity"])]++
			}
		}
		return counts
	}
	for range 3 {
		holder.refreshNow(context.Background())
	}
	if got := severities(); got["WARNING"] != 1 || got["DEBUG"] != 2 {
		t.Fatalf("severities of three failures = %v, want one WARNING then DEBUG", got)
	}
	// A success ends the streak: the next failure warns again.
	failing = false
	holder.refreshNow(context.Background())
	failing = true
	holder.refreshNow(context.Background())
	if got := severities(); got["WARNING"] != 2 {
		t.Fatalf("severities = %v, want a new streak to warn", got)
	}
}

func TestATransientFailureAfterTheRefusedMemberStillBoots(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-request", "a-config-that-refuses-the-member-boots-without-it")
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-boot-fallback", "a-refused-member-schedules-no-recovery")
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		switch {
		case strings.Contains(string(raw), "workloadToken"):
			w.WriteHeader(http.StatusBadRequest)
		case n == 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = w.Write([]byte(`{"config":{"port":8080}}`))
		}
	}))
	defer server.Close()
	holder, clock := newFakeHolder(tokenTestStart)
	source := NewPreparedBootSource(PreparedBootSourceConfig{
		ServerURL: server.URL, Audience: "https://config.example.test", Reference: testPreparedBootReference,
		Token: "google-id-token", Timeout: time.Second, RetryBudget: 5 * time.Second, WorkloadTokens: holder,
	})
	tree, err := source.Load()
	if err != nil || tree["port"] != int64(8080) {
		t.Fatalf("boot after a refused member and an outage: tree=%#v err=%v", tree, err)
	}
	if d := clock.lastDelay(); d != 0 {
		t.Fatalf("a Config that refused the member got a recovery refresh in %s", d)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, body := range bodies[1:] {
		if strings.Contains(body, "workloadToken") {
			t.Fatalf("request %d asked for the token again: %q", i+2, bodies)
		}
	}
}

func TestASigningOutageBootsWithoutTheTokenAndRecovers(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-boot-fallback", "a-signing-outage-boots-without-the-token-and-recovers")
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == preparedWorkloadTokenPath:
			_, _ = w.Write([]byte(tokenAnswer("recovered.token.value", tokenTestStart.Add(15*time.Minute))))
		case strings.Contains(string(raw), "workloadToken"):
			bodies = append(bodies, string(raw))
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			bodies = append(bodies, string(raw))
			_, _ = w.Write([]byte(`{"config":{"port":8080}}`))
		}
	}))
	defer server.Close()
	holder, clock := newFakeHolder(tokenTestStart)
	source := NewPreparedBootSource(PreparedBootSourceConfig{
		ServerURL: server.URL, Audience: "https://config.example.test", Reference: testPreparedBootReference,
		Token: "google-id-token", Timeout: time.Second, RetryBudget: 5 * time.Second, WorkloadTokens: holder,
	})
	tree, err := source.Load()
	if err != nil || tree["port"] != int64(8080) {
		t.Fatalf("a signing outage failed the boot: tree=%#v err=%v", tree, err)
	}
	if _, held := holder.Token(); held {
		t.Fatal("the fallback boot left a token")
	}
	if d := clock.lastDelay(); d != workloadTokenRetryInitial {
		t.Fatalf("recovery scheduled in %s, want %s", d, workloadTokenRetryInitial)
	}
	clock.fireLast(t)
	if token, _ := holder.Token(); token != "recovered.token.value" {
		t.Fatalf("held token = %q after the recovery refresh", token)
	}

	// A boot refresh falls back the same way within its one attempt.
	if _, failure := source.refreshOnce(context.Background()); failure != nil {
		t.Fatalf("boot refresh during the outage: %s", failure.message)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 4 || !strings.Contains(bodies[0], "workloadToken") || strings.Contains(bodies[1], "workloadToken") ||
		!strings.Contains(bodies[2], "workloadToken") || strings.Contains(bodies[3], "workloadToken") {
		t.Fatalf("boot bodies = %q, want asked, not asked, then the same for the refresh", bodies)
	}
}

func TestAnAnswerWithoutTheMemberSchedulesNothing(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-boot-fallback", "an-answer-without-the-member-schedules-nothing")
	holder, clock := newFakeHolder(tokenTestStart)
	double := &configDouble{bootAnswers: []string{`{"config":{"port":8080}}`}}
	srv := double.server(t)
	source := newTokenBootSource(srv.URL, holder)
	if _, err := source.Load(); err != nil {
		t.Fatalf("boot: %v", err)
	}
	if _, failure := source.refreshOnce(context.Background()); failure != nil {
		t.Fatalf("boot refresh: %s", failure.message)
	}
	if clock.lastDelay() != 0 || len(double.tokenRequests) != 0 {
		t.Fatalf("issuance off scheduled %s and asked the route %d times", clock.lastDelay(), len(double.tokenRequests))
	}
}

func TestPlatformOriginsFollowTheSharedTable(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-origins", "platform-origins-follow-the-shared-table")
	// The TypeScript runtime tests the same table.
	for _, tc := range []struct {
		platform, endpoint string
		same               bool
	}{
		{"https://c.example.test", "https://c.example.test:443/v1/logs", true},
		{"http://localhost:80", "http://localhost/", true},
		{"https://C.Example.TEST", "https://c.example.test", true},
		{"https://c.example.test.", "https://c.example.test", false},
		{"https://c.example.test", "https://user@c.example.test", false},
		{"https://bücher.example", "https://xn--bcher-kva.example", false},
		{"https://xn--bcher-kva.example", "https://xn--bcher-kva.example/", true},
		{"http://127.0.0.1:4318", "http://127.0.0.1:4318/v1", true},
		{"http://127.1.2.3:4318", "http://127.1.2.3:4318", true},
		{"http://[::1]:4318", "http://[::1]:4318", true},
		{"http://[::ffff:127.0.0.1]:4318", "http://[::ffff:127.0.0.1]:4318", false},
		{"http://c.example.test", "http://c.example.test", false},
		{"https://c.example.test:8443", "https://c.example.test", false},
		{"http://LOCALHOST:4318", "http://localhost:4318", true},
	} {
		platform := platformEndpointOrigin(tc.platform)
		if got := platform != "" && platform == platformEndpointOrigin(tc.endpoint); got != tc.same {
			t.Errorf("platform %q, endpoint %q: same origin = %v, want %v", tc.platform, tc.endpoint, got, tc.same)
		}
	}
}

func TestAZeroHolderIsUsableAndStops(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-lifecycle", "a-zero-holder-is-usable-and-stops")
	var zero WorkloadTokens
	if _, held := zero.Token(); held || zero.Headers(context.Background()) != nil {
		t.Fatal("a zero holder presents a token")
	}
	zero.accept(testWorkloadToken, time.Now().Add(15*time.Minute), nil, 0)
	if token, _ := zero.Token(); token != testWorkloadToken {
		t.Fatal("a zero holder does not hold a token")
	}
	zero.Stop()
	zero.refreshNow(context.Background())

	var logs bytes.Buffer
	captureRuntimeLogs(t, &logs)
	holder, clock := newFakeHolder(tokenTestStart)
	holder.accept(testWorkloadToken, tokenTestStart.Add(15*time.Minute), func(context.Context) (string, time.Time, error) {
		return "", time.Time{}, errors.New("unavailable")
	}, 0)
	scheduled := len(clock.delays)
	holder.Stop()
	holder.refreshNow(context.Background())
	if len(clock.delays) != scheduled {
		t.Fatal("a stopped holder scheduled another refresh")
	}
	// The failure is still logged, but it names no retry: nothing asks again.
	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &record); err != nil {
		t.Fatalf("the failure after Stop wrote no single record: %v:\n%s", err, logs.String())
	}
	if retry, named := record["retry"]; named {
		t.Errorf("a stopped holder names a retry of %v it never schedules", retry)
	}
}

func TestTheRefreshUsesTheConfigServerTimeout(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-lifecycle", "the-refresh-uses-the-config-server-timeout")
	holder, clock := newFakeHolder(tokenTestStart)
	var budget time.Duration
	double := &configDouble{bootAnswers: []string{bootWithToken(testWorkloadToken, tokenTestStart.Add(15*time.Minute))}}
	srv := double.server(t)
	source := NewPreparedBootSource(PreparedBootSourceConfig{
		ServerURL: srv.URL, Audience: "https://config.example.test", Reference: testPreparedBootReference,
		Token: "google-id-token", Timeout: 2500 * time.Millisecond, RetryBudget: -1, WorkloadTokens: holder,
	})
	if _, err := source.Load(); err != nil {
		t.Fatalf("boot: %v", err)
	}
	holder.mu.Lock()
	holder.refresh = func(ctx context.Context) (string, time.Time, error) {
		deadline, _ := ctx.Deadline()
		budget = time.Until(deadline)
		return "", time.Time{}, errors.New("unavailable")
	}
	holder.mu.Unlock()
	clock.fireLast(t)
	if budget <= 2*time.Second || budget > 2500*time.Millisecond {
		t.Fatalf("refresh budget = %s, want CONFIG_SERVER_TIMEOUT (2.5s)", budget)
	}
}

func TestOnlyACompactJWSIsHeld(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-holding", "only-a-compact-jws-is-held")
	for _, token := range []string{"a.b", "a.b.c.d", "a.b\x01.c", "a.b.cé", "a.b.c=", "a..c", testWorkloadToken + " "} {
		if err := checkWorkloadToken(token, tokenTestStart.Add(time.Hour), tokenTestStart); err == nil {
			t.Errorf("token %q was accepted", token)
		}
	}
	if err := checkWorkloadToken(testWorkloadToken, tokenTestStart.Add(time.Hour), tokenTestStart); err != nil {
		t.Fatalf("a compact JWS was refused: %v", err)
	}
}

func TestASigningOutageBootsWithRetriesOff(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-boot-fallback", "retries-off-still-boot-without-the-member")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "workloadToken") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"config":{"port":8080}}`))
	}))
	defer server.Close()
	holder, clock := newFakeHolder(tokenTestStart)
	source := NewPreparedBootSource(PreparedBootSourceConfig{
		ServerURL: server.URL, Audience: "https://config.example.test", Reference: testPreparedBootReference,
		Token: "google-id-token", Timeout: time.Second, RetryBudget: -1, WorkloadTokens: holder,
	})
	tree, err := source.Load()
	if err != nil || tree["port"] != int64(8080) {
		t.Fatalf("a signing outage failed a boot with retries off: tree=%#v err=%v", tree, err)
	}
	if d := clock.lastDelay(); d != workloadTokenRetryInitial {
		t.Fatalf("recovery scheduled in %s, want %s", d, workloadTokenRetryInitial)
	}
}

func TestIssuanceOffIsPolledQuietly(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-lifecycle", "issuance-off-is-polled-quietly")
	var logs bytes.Buffer
	captureRuntimeLogs(t, &logs)
	for _, tc := range []struct {
		status int
		delay  time.Duration
	}{{http.StatusNotFound, 0}, {http.StatusServiceUnavailable, workloadTokenRetryMax}} {
		holder, clock := newFakeHolder(tokenTestStart)
		holder.recover(func(context.Context) (string, time.Time, error) {
			return "", time.Time{}, workloadTokenStatusError{status: tc.status}
		}, 0)
		clock.fireLast(t)
		if len(clock.delays) != 1 && tc.delay == 0 {
			t.Errorf("HTTP %d: the route is asked again in %s", tc.status, clock.lastDelay())
		}
		if tc.delay != 0 && clock.lastDelay() != tc.delay {
			t.Errorf("HTTP %d: asked again in %s, want %s", tc.status, clock.lastDelay(), tc.delay)
		}
	}
	// Each status writes exactly one record, at INFO. The 404 names no retry,
	// since nothing asks the route again; the 503 names the one it schedules.
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("a record is not JSON: %v: %s", err, line)
		}
		records = append(records, record)
	}
	if len(records) != 2 {
		t.Fatalf("issuance off wrote %d records, want one for the 404 and one for the 503:\n%s", len(records), logs.String())
	}
	for i, status := range []int{http.StatusNotFound, http.StatusServiceUnavailable} {
		if records[i]["severity"] != "INFO" {
			t.Errorf("HTTP %d logged at %v, want INFO", status, records[i]["severity"])
		}
	}
	if retry, named := records[0]["retry"]; named {
		t.Errorf("HTTP 404 names a retry of %v, but nothing asks the route again", retry)
	}
	if _, named := records[1]["retry"]; !named {
		t.Errorf("HTTP 503 names no retry, but the route is asked again in %s", workloadTokenRetryMax)
	}
}
