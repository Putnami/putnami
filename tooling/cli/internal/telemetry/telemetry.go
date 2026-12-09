// Package telemetry provides anonymous CLI usage telemetry.
//
// No PII and no identifier is collected. Events are recorded to a local JSONL
// buffer file in the user's home directory. The first run that records on a
// machine prints a one-line notice on stderr, whether stderr is a terminal or
// not. A session end says whether it is the machine's first session end of the
// UTC ISO week and of the UTC month, from markers kept in the local
// configuration, so the receiver counts active machines without an identifier.
// Each event carries the CI provider and the coding agent the run detected.
//
// Delivery is one fail-silent POST with a two-second timeout after an atomic,
// at-most-once local handoff, which avoids replay after a fast process exit at
// the cost of bounded post-handoff loss. A run in CI or under a coding agent
// sends its buffer, its own events included, before it exits; any other run
// sends the previous buffer in the background. The buffer is bounded to
// maxBufferEvents; `telemetry off` removes it entirely; and `telemetry show`
// prints what has been recorded locally.
package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/protocol/telemetry/cliusage"
	"go.putnami.dev/sdk/extension/filelock"
)

// configFileName is stored in the user's home config directory.
const configFileName = ".putnami-telemetry.json"

// bufferFileName stores recorded events locally.
const bufferFileName = ".putnami-telemetry-buffer.jsonl"

// periodsFileName stores the UTC ISO week and the UTC month of the machine's
// last session end. It is a file of its own because a released CLI rewrites
// configFileName through a struct that does not hold them.
const periodsFileName = ".putnami-telemetry-periods.json"

// handoffTempSuffix names the private, short-lived file used to atomically
// replace the buffer during a delivery handoff. It is never a delivery source:
// a stale copy means dispatch did not begin, because dispatch follows rename.
const handoffTempSuffix = ".handoff.tmp"

func handoffTempPath(bufferPath string) string { return bufferPath + handoffTempSuffix }

// bufferLockFileName serializes buffer reads, appends, handoffs, and opt-out
// removal across concurrent CLI processes.
const bufferLockFileName = ".putnami-telemetry-buffer.lock"

// consentLockFileName serializes opt-out with in-flight telemetry dispatches.
const consentLockFileName = ".putnami-telemetry-consent.lock"

// maxBufferEvents bounds the local buffer file. Once an append pushes the
// record count past this limit, the oldest records are dropped so the file
// cannot grow unbounded for long-lived opted-in installs.
const maxBufferEvents = 1000

// FirstRunNotice is emitted once per machine, on stderr, by the first run that
// records usage, before anything is recorded or sent. Keep it short: it
// appears in the normal CLI output path, in CI logs and in agent transcripts,
// and is the public page's exact link target.
const FirstRunNotice = "putnami collects anonymous usage data to improve the CLI — command names, counts, durations, and whether it runs in CI or under a coding agent; never code, paths, identifiers, or personal details. Opt out anytime: putnami telemetry off · details & your rights: https://putnami.dev/docs/concepts/cli-telemetry"

// Decision identifies the rule that set telemetry's effective state.
type Decision string

const (
	DecisionConfig  Decision = "config"
	DecisionEnv     Decision = "env"
	DecisionDefault Decision = "default"
)

// State is the resolved telemetry state, including the rule that won
// the precedence order. It is used by `telemetry status` instead of exposing
// implementation details of the tri-state config field.
type State struct {
	Enabled  bool
	Decision Decision
}

// Config holds the user's telemetry preferences. Enabled is deliberately a
// pointer: nil means the user has not made an explicit on/off choice, while
// false means `putnami telemetry off` was run. That distinction is what allows
// default-on telemetry without overriding an opt-out.
type Config struct {
	Enabled       *bool  `json:"enabled,omitempty"`
	NoticeShownAt string `json:"noticeShownAt,omitempty"` // ISO 8601 timestamp of the notice
	// FirstRunsPending holds the commands of cliusage.FirstRunCommands whose
	// first run this machine still reports. The run that shows the notice arms
	// it; ReportFirstRun and Disable remove from it.
	FirstRunsPending []string `json:"firstRunsPending,omitempty"`
	// LegacyDeviceID and LegacyDeviceIDMonth read the rotating identifier an
	// earlier CLI stored. PrepareRun and Disable remove them; nothing sends
	// them.
	LegacyDeviceID      string `json:"deviceId,omitempty"`
	LegacyDeviceIDMonth string `json:"deviceIdMonth,omitempty"`
}

func (cfg *Config) hasLegacyIdentifier() bool {
	return cfg.LegacyDeviceID != "" || cfg.LegacyDeviceIDMonth != ""
}

func (cfg *Config) dropLegacyIdentifier() {
	cfg.LegacyDeviceID = ""
	cfg.LegacyDeviceIDMonth = ""
}

// Event is a single anonymous telemetry event.
type Event struct {
	Name      string         `json:"name"`
	Timestamp string         `json:"timestamp"`
	Data      map[string]any `json:"data,omitempty"`
}

// Client manages telemetry collection and persistence.
type Client struct {
	mu                   sync.Mutex
	config               *Config
	configPath           string
	bufferPath           string
	events               []Event
	runContext           RunContext
	runPrepared          bool
	runCollectionAllowed bool
	// silent says the client collects and sends nothing (Silent).
	silent bool
}

// Silent returns a client that collects, records and sends nothing, whatever
// the consent: the client of a run that is no run of the user's, such as a
// machine worker's settling run.
func Silent() *Client {
	return &Client{config: &Config{}, silent: true}
}

// NewClient creates a telemetry client. It reads the config from the user's
// home directory to determine if telemetry is enabled, and the run context
// from the process environment.
func NewClient() *Client {
	runContext := DetectRunContext()
	homeDir, _ := os.UserHomeDir()
	if homeDir == "" {
		return &Client{config: &Config{}, runContext: runContext}
	}

	configPath := filepath.Join(homeDir, configFileName)
	bufferPath := filepath.Join(homeDir, bufferFileName)

	cfg := readConfig(configPath)
	return &Client{
		config:     cfg,
		configPath: configPath,
		bufferPath: bufferPath,
		runContext: runContext,
	}
}

// RunContext returns the CI provider and the coding agent this client's run
// detected.
func (c *Client) RunContext() RunContext {
	return c.runContext
}

// IsEnabled returns whether telemetry collection is active.
func (c *Client) IsEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshConfigLocked()
	return resolve(c.config).Enabled
}

// EffectiveState resolves config, environment, and default precedence for the
// current process. Config always wins so an explicit opt-in or opt-out is
// predictable even in an inherited shell environment.
func EffectiveState() State {
	return resolve(Status())
}

func resolve(cfg *Config) State {
	return resolveWithEnv(cfg, os.LookupEnv)
}

func resolveWithEnv(cfg *Config, lookup func(string) (string, bool)) State {
	if cfg != nil && cfg.Enabled != nil {
		return State{Enabled: *cfg.Enabled, Decision: DecisionConfig}
	}
	if value, _ := lookup("DO_NOT_TRACK"); value == "1" {
		return State{Enabled: false, Decision: DecisionEnv}
	}
	telemetryValue, _ := lookup("PUTNAMI_TELEMETRY")
	switch strings.ToLower(strings.TrimSpace(telemetryValue)) {
	case "off", "0", "false":
		return State{Enabled: false, Decision: DecisionEnv}
	case "on", "1", "true":
		return State{Enabled: true, Decision: DecisionEnv}
	}
	return State{Enabled: true, Decision: DecisionDefault}
}

// PrepareRun establishes the collection gate for one run, interactive or not.
// It returns true exactly when the caller must print FirstRunNotice: on the
// first run that records on this machine. That notice run arms the machine's
// first-run reports (Config.FirstRunsPending), so a machine noticed earlier
// reports none. It also removes an identifier an earlier CLI stored, whether
// telemetry is enabled or not.
func (c *Client) PrepareRun() bool {
	return c.prepareRunAt(time.Now().UTC())
}

func (c *Client) prepareRunAt(now time.Time) bool {
	if c.silent {
		return false
	}
	c.mu.Lock()
	c.runPrepared = true
	c.runCollectionAllowed = false
	c.refreshConfigLocked()
	enabled := resolve(c.config).Enabled
	settled := !c.config.hasLegacyIdentifier() && (!enabled || c.config.NoticeShownAt != "")
	if settled || c.configPath == "" || c.bufferPath == "" {
		// Nothing to persist: an enabled run collects once a notice was shown.
		// Without a home directory nothing is recorded.
		c.runCollectionAllowed = settled && enabled
		c.mu.Unlock()
		return false
	}
	c.mu.Unlock()

	// Serialize the configuration write with Disable, Drain and Flush. A buffer
	// left from before any notice on this machine is removed with the notice.
	consentLock, err := acquireConsentLock(c.bufferPath)
	if err != nil {
		return false
	}
	defer consentLock.Release()
	bufferLock, err := acquireBufferLock(c.bufferPath)
	if err != nil {
		return false
	}
	defer bufferLock.Release()

	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshConfigLocked()
	legacy := c.config.hasLegacyIdentifier()
	c.config.dropLegacyIdentifier()
	if !resolve(c.config).Enabled {
		if legacy {
			_ = writeConfig(c.configPath, c.config)
		}
		return false
	}

	notice := c.config.NoticeShownAt == ""
	if notice {
		_ = os.Remove(c.bufferPath)
		c.config.NoticeShownAt = now.Format(time.RFC3339)
		c.config.FirstRunsPending = slices.Clone(cliusage.FirstRunCommands)
	}
	if (notice || legacy) && writeConfig(c.configPath, c.config) != nil {
		return false
	}
	c.runCollectionAllowed = true
	return notice
}

// runPeriods are the UTC ISO week (2026-W48) and the UTC month (2026-11) of
// the machine's last session end. They never leave the machine: a session end
// only says whether it moved them.
type runPeriods struct {
	Week  string `json:"week,omitempty"`
	Month string `json:"month,omitempty"`
}

func periodsPath(bufferPath string) string {
	return filepath.Join(filepath.Dir(bufferPath), periodsFileName)
}

// claimRunPeriods moves the machine's week and month markers to those of now
// and reports whether each moved: whether this session end is the machine's
// first of its UTC ISO week and of its UTC month. The buffer lock serializes
// the claim with every other telemetry write, so two concurrent runs never
// both claim a period, and a run whose consent was withdrawn claims none.
func (c *Client) claimRunPeriods(now time.Time) (firstOfWeek, firstOfMonth bool) {
	if c.configPath == "" || c.bufferPath == "" {
		return false, false
	}
	week, month := runWeek(now), runMonth(now)
	lock, err := acquireBufferLock(c.bufferPath)
	if err != nil {
		return false, false
	}
	defer lock.Release()

	c.mu.Lock()
	c.refreshConfigLocked()
	enabled := resolve(c.config).Enabled
	c.mu.Unlock()
	if !enabled {
		return false, false
	}
	path := periodsPath(c.bufferPath)
	var periods runPeriods
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &periods)
	}
	firstOfWeek, firstOfMonth = periods.Week != week, periods.Month != month
	if !firstOfWeek && !firstOfMonth {
		return false, false
	}
	data, err := json.Marshal(runPeriods{Week: week, Month: month})
	if err != nil || os.WriteFile(path, append(data, '\n'), 0o644) != nil {
		return false, false
	}
	return firstOfWeek, firstOfMonth
}

// runWeek is the UTC ISO week of now, such as 2026-W48.
func runWeek(now time.Time) string {
	year, week := now.UTC().ISOWeek()
	return fmt.Sprintf("%04d-W%02d", year, week)
}

// runMonth is the UTC month of now, such as 2026-11.
func runMonth(now time.Time) string {
	return now.UTC().Format("2006-01")
}

// CanCollect reports whether this client may collect for the active run. It
// re-reads the config so a lifecycle hook's `telemetry off` still wins.
func (c *Client) CanCollect() bool {
	if c.silent {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshConfigLocked()
	if !resolve(c.config).Enabled {
		return false
	}
	return !c.runPrepared || c.runCollectionAllowed
}

// DrainsInBackground reports whether this run sends the events buffered by
// earlier runs in the background, leaving its own for the next run: a prepared
// run that collects and runs neither in CI nor under a coding agent.
func (c *Client) DrainsInBackground() bool {
	return c.CanDeliver() && !c.runContext.Unattended()
}

// DeliversBeforeExit reports whether this run sends its buffer, its own events
// included, before it exits: a prepared run that collects in CI or under a
// coding agent, whose machine may be reclaimed once it exits.
func (c *Client) DeliversBeforeExit() bool {
	return c.CanDeliver() && c.runContext.Unattended()
}

// CanDeliver reports whether this run may send buffered events: a prepared
// run that collects.
func (c *Client) CanDeliver() bool {
	if c.silent {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshConfigLocked()
	return c.runPrepared && c.runCollectionAllowed && resolve(c.config).Enabled
}

func (c *Client) refreshConfigLocked() {
	// The consent file can be changed by another CLI process (including a
	// lifecycle hook that runs `putnami telemetry off`). Refresh it before
	// touching the buffer so a stale client cannot recreate opted-out data.
	if c.configPath != "" {
		c.config = readConfig(c.configPath)
	}
}

// track records a curated anonymous event. No-op if telemetry is disabled or
// the event falls outside the closed telemetry vocabulary.
func (c *Client) track(event Event) {
	if !c.CanCollect() {
		return
	}
	if err := validateEventVocabulary(event); err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	event.Timestamp = time.Now().UTC().Format(time.RFC3339)
	c.events = append(c.events, event)
}

// Flush appends collected events to the local buffer file and trims it to its
// size bound; nothing is sent over the network.
func (c *Client) Flush() error {
	if !c.CanCollect() {
		return nil
	}
	lock, err := acquireBufferLock(c.bufferPath)
	if err != nil {
		return err
	}
	defer lock.Release()
	if !c.CanCollect() {
		c.Discard()
		return nil
	}

	c.mu.Lock()
	events := make([]Event, len(c.events))
	copy(events, c.events)
	c.events = c.events[:0]
	c.mu.Unlock()

	if len(events) == 0 {
		return nil
	}

	f, err := os.OpenFile(c.bufferPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}

	enc := json.NewEncoder(f)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}

	enforceBufferLimit(c.bufferPath)
	return nil
}

// Discard drops events that have not yet been persisted. It is used when a
// running command observes that consent was withdrawn after the client was
// created, so no stale event can recreate the removed buffer.
func (c *Client) Discard() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = nil
}

// claimFirstRun removes command from the machine's armed first runs and
// reports whether this call removed it. The buffer lock serializes the claim
// with every other config write, so one process claims each command once. A
// command that is not armed takes no lock.
func (c *Client) claimFirstRun(command string) bool {
	if c.configPath == "" || c.bufferPath == "" {
		return false
	}
	armed := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.refreshConfigLocked()
		return slices.Contains(c.config.FirstRunsPending, command)
	}
	if !armed() {
		return false
	}
	lock, err := acquireBufferLock(c.bufferPath)
	if err != nil {
		return false
	}
	defer lock.Release()

	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshConfigLocked()
	index := slices.Index(c.config.FirstRunsPending, command)
	if index < 0 {
		return false
	}
	c.config.FirstRunsPending = slices.Delete(slices.Clone(c.config.FirstRunsPending), index, index+1)
	return writeConfig(c.configPath, c.config) == nil
}

// enforceBufferLimit trims the buffer file to the most recent maxBufferEvents
// records so it cannot grow unbounded. It is best-effort: any read/write error
// leaves the existing file untouched rather than risking data loss.
func enforceBufferLimit(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= maxBufferEvents {
		return
	}

	lines = lines[len(lines)-maxBufferEvents:]
	var buf bytes.Buffer
	for _, line := range lines {
		buf.Write(line)
		buf.WriteByte('\n')
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func acquireBufferLock(bufferPath string) (*filelock.Lock, error) {
	return filelock.Acquire(filepath.Join(filepath.Dir(bufferPath), bufferLockFileName), true, false)
}

func acquireConsentLock(bufferPath string) (*filelock.Lock, error) {
	return filelock.Acquire(filepath.Join(filepath.Dir(bufferPath), consentLockFileName), true, false)
}

// acquireBufferLockContext waits for the shared buffer lock only while ctx is
// active. Flush and Disable intentionally use the unbounded variant above;
// background draining must instead stop with its owning CLI run.
func acquireBufferLockContext(ctx context.Context, bufferPath string) (*filelock.Lock, error) {
	return acquireLockContext(ctx, filepath.Join(filepath.Dir(bufferPath), bufferLockFileName))
}

func acquireConsentLockContext(ctx context.Context, bufferPath string) (*filelock.Lock, error) {
	return acquireLockContext(ctx, filepath.Join(filepath.Dir(bufferPath), consentLockFileName))
}

func acquireLockContext(ctx context.Context, lockPath string) (*filelock.Lock, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lock, err := filelock.Acquire(lockPath, true, true)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, filelock.ErrBusy) {
			return nil, err
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Enable records an explicit opt-in.
func Enable() error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("cannot determine home directory: %w", err)
	}

	// The buffer lock orders this write with a first-run claim, so a claimed
	// command is never re-armed by a stale read.
	lock, err := acquireBufferLock(filepath.Join(homeDir, bufferFileName))
	if err != nil {
		return fmt.Errorf("lock telemetry buffer: %w", err)
	}
	defer lock.Release()

	path := filepath.Join(homeDir, configFileName)
	cfg := readConfig(path)
	cfg.Enabled = boolPtr(true)
	return writeConfig(path, cfg)
}

// Disable turns off telemetry and removes buffered data.
func Disable() error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("cannot determine home directory: %w", err)
	}

	bufferPath := filepath.Join(homeDir, bufferFileName)
	consentLock, err := acquireConsentLock(bufferPath)
	if err != nil {
		return fmt.Errorf("lock telemetry consent: %w", err)
	}
	defer consentLock.Release()

	lock, err := acquireBufferLock(bufferPath)
	if err != nil {
		return fmt.Errorf("lock telemetry buffer: %w", err)
	}
	defer lock.Release()

	configPath := filepath.Join(homeDir, configFileName)
	cfg := readConfig(configPath)
	cfg.Enabled = boolPtr(false)
	cfg.FirstRunsPending = nil
	cfg.dropLegacyIdentifier()
	if err := writeConfig(configPath, cfg); err != nil {
		return err
	}

	// Remove every local raw-event copy, including a handoff temporary left by a
	// process that exited before its atomic rename completed.
	_ = os.Remove(bufferPath)
	_ = os.Remove(handoffTempPath(bufferPath))
	_ = os.Remove(periodsPath(bufferPath))
	return nil
}

// Status returns the current telemetry configuration.
func Status() *Config {
	homeDir, _ := os.UserHomeDir()
	if homeDir == "" {
		return &Config{}
	}
	return readConfig(filepath.Join(homeDir, configFileName))
}

// Show returns the events recorded in the local buffer file.
func Show() ([]Event, error) {
	homeDir, _ := os.UserHomeDir()
	if homeDir == "" {
		return nil, nil
	}

	bufferPath := filepath.Join(homeDir, bufferFileName)
	data, err := os.ReadFile(bufferPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var events []Event
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		events = append(events, ev)
	}
	return events, nil
}

func readConfig(path string) *Config {
	data, err := os.ReadFile(path)
	if err != nil {
		return &Config{}
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return &Config{}
	}
	return &cfg
}

func boolPtr(value bool) *bool {
	return &value
}

func writeConfig(path string, cfg *Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
