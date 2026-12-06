package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// WorkloadTokenHeader carries the Putnami workload token beside the
	// Google ID token in Authorization, which the platform services check
	// until they verify the workload token.
	WorkloadTokenHeader = putnamiHeaderPrefix + "Workload-Token"

	// PlatformCollectorEnv names the collector Putnami configures for the
	// workload. Runtime stamps it beside OTEL_EXPORTER_OTLP_ENDPOINT; a push
	// presents the workload token only to that origin, never to a collector a
	// user set.
	PlatformCollectorEnv = "PUTNAMI_TELEMETRY_COLLECTOR_URL"

	putnamiHeaderPrefix       = "X-Putnami-"
	preparedWorkloadTokenPath = preparedConfigurationPrefix + "/workload-token"
	maxWorkloadTokenBody      = 64 << 10

	// workloadTokenExpirySkew stops presenting a token this long before it
	// expires, so a verifier never receives one that expires in flight.
	workloadTokenExpirySkew = 30 * time.Second
	// workloadTokenMinRefresh bounds how soon after it arrives a token is
	// refreshed.
	workloadTokenMinRefresh = time.Second
	// workloadTokenRetryInitial and workloadTokenRetryMax bound the backoff
	// of a failed refresh.
	workloadTokenRetryInitial = 30 * time.Second
	workloadTokenRetryMax     = 5 * time.Minute
	// workloadTokenMaxLifetime is the longest life Config gives a token; a
	// later expiry is held as this one.
	workloadTokenMaxLifetime = time.Hour
)

// compactJWS is the character set of a compact JWS: three base64url parts.
var compactJWS = regexp.MustCompile(`^[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+$`)

// workloadTokenRefresher asks Config for a fresh workload token.
type workloadTokenRefresher func(ctx context.Context) (string, time.Time, error)

// WorkloadTokens holds the Putnami workload token Config issues at boot. The
// token lives in memory only, is never logged, and is refreshed before it
// expires through Config's workload-token route under the boot's own
// credential. A workload without a token, because Config issues none or a
// refresh failed past the token's expiry, keeps its Google ID token.
type WorkloadTokens struct {
	mu        sync.Mutex
	token     string
	expiresAt time.Time
	refresh   workloadTokenRefresher
	timer     workloadTokenTimer
	failures  int
	// generation increases with every token held, so a timer scheduled for an
	// older token does nothing.
	generation uint64
	stopped    bool

	now       func() time.Time
	afterFunc func(time.Duration, func()) workloadTokenTimer
	timeout   time.Duration
}

type workloadTokenTimer interface{ Stop() bool }

// NewWorkloadTokens returns an empty holder. The zero value is an empty
// holder too.
func NewWorkloadTokens() *WorkloadTokens {
	return &WorkloadTokens{}
}

func (w *WorkloadTokens) clock() time.Time {
	if w.now == nil {
		return time.Now()
	}
	return w.now()
}

func (w *WorkloadTokens) after(d time.Duration, f func()) workloadTokenTimer {
	if w.afterFunc == nil {
		return time.AfterFunc(d, f)
	}
	return w.afterFunc(d, f)
}

// Stop cancels the scheduled refresh; a refresh in flight schedules no other.
// The held token stays until it expires.
func (w *WorkloadTokens) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

var (
	defaultWorkloadTokensMu sync.Mutex
	defaultWorkloadTokens   = NewWorkloadTokens()
)

// DefaultWorkloadTokens is the process-wide holder the discovered prepared
// boot source fills and the activated telemetry reads.
func DefaultWorkloadTokens() *WorkloadTokens {
	defaultWorkloadTokensMu.Lock()
	defer defaultWorkloadTokensMu.Unlock()
	return defaultWorkloadTokens
}

// Token answers the held token while it has not expired.
func (w *WorkloadTokens) Token() (string, bool) {
	if w == nil {
		return "", false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.heldLocked() {
		return "", false
	}
	return w.token, true
}

// Headers answers the header that presents the held token, or nil when none
// is held. Its signature fits telemetry.OTLPConfig.HeaderSource.
func (w *WorkloadTokens) Headers(context.Context) map[string]string {
	token, ok := w.Token()
	if !ok {
		return nil
	}
	return map[string]string{WorkloadTokenHeader: token}
}

// CollectorHeaderSource answers the header source of the pushes to the
// collector at endpoint: Headers when endpoint has the origin of
// PUTNAMI_TELEMETRY_COLLECTOR_URL, over HTTPS (plain HTTP only to a loopback
// host), and nil for any other endpoint, which never receives the token. Its
// signature fits telemetry.EnvironmentOptions.HeaderSource.
func (w *WorkloadTokens) CollectorHeaderSource(endpoint string) func(context.Context) map[string]string {
	platform := platformEndpointOrigin(os.Getenv(PlatformCollectorEnv))
	if w == nil || platform == "" || platformEndpointOrigin(endpoint) != platform {
		return nil
	}
	return w.Headers
}

// platformEndpointOrigin answers the origin of a URL a token may travel to,
// or "": scheme and host in lower case, the scheme's default port dropped.
// Only https, or http to a loopback host, qualifies; a URL with user
// information or a host outside ASCII does not. The TypeScript runtime applies
// the same rule.
func platformEndpointOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	for _, r := range raw {
		if r > unicode.MaxASCII {
			return ""
		}
	}
	u, err := neturl.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" {
		return ""
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if scheme != "https" && (scheme != "http" || !platformLoopbackHost(host)) {
		return ""
	}
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}

// platformLoopbackHost reports whether host is localhost, an IPv4 address in
// 127.0.0.0/8 or the IPv6 address ::1.
func platformLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if strings.Contains(host, ":") {
		return ip.Equal(net.IPv6loopback)
	}
	return ip.To4() != nil && ip.To4()[0] == 127
}

// accept holds a token the boot answered and schedules its refresh through
// refresh, each attempt bounded by timeout (zero keeps the default).
func (w *WorkloadTokens) accept(token string, expiresAt time.Time, refresh workloadTokenRefresher, timeout time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bindLocked(refresh, timeout)
	w.failures = 0
	w.holdLocked(token, expiresAt)
}

// recover schedules a refresh with the holder's backoff when no token is
// held: the boot fell back without asking for one after an outage.
func (w *WorkloadTokens) recover(refresh workloadTokenRefresher, timeout time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.bindLocked(refresh, timeout)
	if w.heldLocked() {
		return
	}
	w.scheduleLocked(workloadTokenRetryInitial)
}

func (w *WorkloadTokens) bindLocked(refresh workloadTokenRefresher, timeout time.Duration) {
	w.refresh = refresh
	if timeout > 0 {
		w.timeout = timeout
	}
}

// heldLocked reports whether a token is held and still presentable.
func (w *WorkloadTokens) heldLocked() bool {
	return w.token != "" && w.clock().Before(w.expiresAt.Add(-workloadTokenExpirySkew))
}

// holdLocked replaces the held token and schedules the next refresh at two
// thirds of its remaining life.
func (w *WorkloadTokens) holdLocked(token string, expiresAt time.Time) {
	if latest := w.clock().Add(workloadTokenMaxLifetime); expiresAt.After(latest) {
		expiresAt = latest
	}
	w.token, w.expiresAt = token, expiresAt
	w.generation++
	delay := expiresAt.Sub(w.clock()) * 2 / 3
	if delay < workloadTokenMinRefresh {
		delay = workloadTokenMinRefresh
	}
	w.scheduleLocked(delay)
}

func (w *WorkloadTokens) scheduleLocked(delay time.Duration) {
	if w.stopped {
		return
	}
	if w.timer != nil {
		w.timer.Stop()
	}
	generation := w.generation
	w.timer = w.after(delay, func() { w.refreshScheduled(generation) })
}

// refreshScheduled runs a scheduled refresh unless a newer token arrived since.
func (w *WorkloadTokens) refreshScheduled(generation uint64) {
	w.mu.Lock()
	current := w.generation == generation
	w.mu.Unlock()
	if current {
		w.refreshNow(context.Background())
	}
}

// refreshNow asks Config for a fresh token once. A failure logs its cause,
// keeps the held token until it expires, and schedules another try with
// backoff, except a 404 while no token was ever held: that Config has no
// token route, so it is not asked again. A stopped holder schedules nothing.
func (w *WorkloadTokens) refreshNow(ctx context.Context) {
	w.mu.Lock()
	refresh, generation, timeout := w.refresh, w.generation, w.timeout
	w.mu.Unlock()
	if refresh == nil {
		return
	}
	if timeout <= 0 {
		timeout = defaultRemoteSourceTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	token, expiresAt, err := refresh(ctx)
	cancel()

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.generation != generation {
		// A boot refresh held a newer token meanwhile.
		return
	}
	if err == nil {
		err = checkWorkloadToken(token, expiresAt, w.clock())
	}
	if err == nil {
		w.failures = 0
		w.holdLocked(token, expiresAt)
		return
	}
	w.failures++
	delay := workloadTokenRetryInitial
	for i := 1; i < w.failures && delay < workloadTokenRetryMax; i++ {
		delay *= 2
	}
	if delay > workloadTokenRetryMax {
		delay = workloadTokenRetryMax
	}
	// A Config whose issuance is off (503), or one without the route (404),
	// is not an incident while no token was ever held: it logs at info, and
	// the route is asked again at the longest interval after a 503 and never
	// after a 404. The first failure of any other streak warns; the next
	// ones of a streak are debug records.
	var status workloadTokenStatusError
	quiet := w.generation == 0 && errors.As(err, &status) &&
		(status.status == http.StatusNotFound || status.status == http.StatusServiceUnavailable)
	if quiet {
		delay = workloadTokenRetryMax
	}
	log := runtimeLog().Warn
	switch {
	case w.failures > 1:
		log = runtimeLog().Debug
	case quiet:
		log = runtimeLog().Info
	}
	message := "workload token refresh failed; the held token stays until it expires and calls then carry the Google ID token alone"
	if w.token == "" {
		message = "no workload token from Config; calls carry the Google ID token alone"
	}
	// A route that is missing while no token was ever held is never asked
	// again, and a stopped holder asks nothing more, so neither record names
	// a retry.
	noRoute := quiet && status.status == http.StatusNotFound
	attrs := []slog.Attr{slog.String("cause", err.Error()), slog.Int("attempt", w.failures)}
	if !noRoute && !w.stopped {
		attrs = append(attrs, slog.Duration("retry", delay))
	}
	log(message, attrs...)
	if noRoute {
		return
	}
	w.scheduleLocked(delay)
}

// workloadTokenStatusError is a refresh the route answered with a status other
// than 200.
type workloadTokenStatusError struct{ status int }

func (e workloadTokenStatusError) Error() string {
	return fmt.Sprintf("the workload token route answered HTTP %d", e.status)
}

// checkWorkloadToken refuses a token that cannot be presented.
func checkWorkloadToken(token string, expiresAt time.Time, now time.Time) error {
	if len(token) > maxWorkloadTokenBody || !compactJWS.MatchString(token) {
		return errors.New("the workload token is malformed")
	}
	if !now.Before(expiresAt.Add(-workloadTokenExpirySkew)) {
		return errors.New("the workload token is already expired")
	}
	return nil
}

// workloadTokenAnswer is Config's WorkloadToken object.
type workloadTokenAnswer struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expiresAt"`
}

// parseWorkloadTokenAnswer decodes and checks a WorkloadToken object. The
// error never carries the token.
func parseWorkloadTokenAnswer(raw []byte, now time.Time) (string, time.Time, error) {
	var answer workloadTokenAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		return "", time.Time{}, errors.New("the workload token answer is not an object with token and expiresAt")
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(answer.ExpiresAt))
	if err != nil {
		return "", time.Time{}, errors.New("the workload token expiry is not an RFC 3339 time")
	}
	if err := checkWorkloadToken(answer.Token, expiresAt, now); err != nil {
		return "", time.Time{}, err
	}
	return answer.Token, expiresAt, nil
}

// acceptBootWorkloadToken holds the token a boot answer carries. A missing
// member keeps the workload on its Google ID token; an unusable one is logged
// without its value and never fails the boot.
func (s *PreparedBootSource) acceptBootWorkloadToken(raw json.RawMessage) {
	holder := s.config.WorkloadTokens
	if holder == nil || len(raw) == 0 || string(raw) == "null" {
		return
	}
	token, expiresAt, err := parseWorkloadTokenAnswer(raw, holder.clock())
	if err != nil {
		runtimeLog().Warn("the boot answer's workload token is unusable; calls carry the Google ID token alone",
			slog.String("cause", err.Error()))
		return
	}
	holder.accept(token, expiresAt, s.refreshWorkloadToken, s.config.Timeout)
}

// refreshWorkloadToken asks Config's workload-token route for a fresh token
// with the boot reference and the boot's credential.
func (s *PreparedBootSource) refreshWorkloadToken(ctx context.Context) (string, time.Time, error) {
	body, err := json.Marshal(struct {
		Reference string `json:"reference"`
	}{Reference: s.config.Reference})
	if err != nil {
		return "", time.Time{}, errors.New("encode the workload token request")
	}
	bearer, err := s.resolveToken(ctx)
	if err != nil {
		return "", time.Time{}, errors.New("the Google ID token of the refresh is unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.origin+preparedWorkloadTokenPath, bytes.NewReader(body))
	if err != nil {
		return "", time.Time{}, errors.New("build the workload token request")
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", time.Time{}, errors.New("the workload token request timed out")
		}
		return "", time.Time{}, errors.New("the workload token route is unreachable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, workloadTokenStatusError{status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxWorkloadTokenBody+1))
	if err != nil {
		return "", time.Time{}, errors.New("read the workload token answer")
	}
	if len(raw) > maxWorkloadTokenBody {
		return "", time.Time{}, errors.New("the workload token answer exceeds its limit")
	}
	return parseWorkloadTokenAnswer(raw, s.config.WorkloadTokens.clock())
}
