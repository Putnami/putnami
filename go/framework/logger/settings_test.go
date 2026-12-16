package logger

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

// restoreSettings puts the live level and every setting back after a test
// that changes them.
func restoreSettings(t *testing.T) {
	t.Helper()
	restoreLiveLevel(t)
	t.Cleanup(func() {
		SetNamedLevels(nil)
		SetDirectiveMayAddRecords(false)
		SetLevelCap(nil)
		accessSettings.Store(nil)
	})
}

func emitted(buf *bytes.Buffer, message string) bool {
	return strings.Contains(buf.String(), `"message":"`+message+`"`)
}

func TestANamedLevelOverridesTheLiveLevel(t *testing.T) {
	spectest.Proves(t, "go/structured-logging", "named-levels", "a-named-level-overrides-the-live-level")
	restoreSettings(t)

	var buf bytes.Buffer
	app := newLogger("app", liveLevel, NewJSONSinkWriter(&buf))
	http := app.Named("http")
	fixed := New("app.http", LevelError, NewJSONSinkWriter(&buf))

	SetLevel(LevelWarn)
	SetNamedLevels(map[string]string{"app.http": "debug", "app": "loud"})
	http.Debug("named-debug")
	fixed.Info("fixed-info")
	app.Info("app-info")
	if !emitted(&buf, "named-debug") || !emitted(&buf, "fixed-info") {
		t.Fatalf("a named level did not lower its loggers: %s", buf.String())
	}
	if emitted(&buf, "app-info") {
		t.Fatalf("an unknown named level applied: %s", buf.String())
	}

	// SetLevel leaves a named logger, and a cleared table hands it back.
	SetLevel(LevelError)
	http.Info("named-info")
	if !emitted(&buf, "named-info") {
		t.Fatal("SetLevel changed a named logger's level")
	}
	SetNamedLevels(map[string]string{"app.http": "error"})
	http.Warn("named-warn")
	if emitted(&buf, "named-warn") {
		t.Fatal("a changed named level did not apply to the next record")
	}
	SetNamedLevels(nil)
	SetLevel(LevelDebug)
	http.Debug("live-again")
	if !emitted(&buf, "live-again") {
		t.Fatal("a logger left logger.levels did not follow the live level")
	}
}

func TestALoweringCapsEveryLoggerUnderTheOptIn(t *testing.T) {
	spectest.Proves(t, "go/structured-logging", "level-lowering", "a-lowering-caps-every-logger-under-the-opt-in")
	restoreSettings(t)

	var buf bytes.Buffer
	live := newLogger("app", liveLevel, NewJSONSinkWriter(&buf))
	fixed := New("worker", LevelError, NewJSONSinkWriter(&buf))
	SetLevel(LevelWarn)
	SetNamedLevels(map[string]string{"worker": "error"})
	SetDirectiveMayAddRecords(true)
	SetLevelCap(func() Level { return LevelDebug })

	live.Debug("live-debug")
	fixed.Info("fixed-info")
	if !emitted(&buf, "live-debug") || !emitted(&buf, "fixed-info") {
		t.Fatalf("the cap did not lower every logger: %s", buf.String())
	}

	// A limit still tightens on top of the cap.
	SetLevelLimit(func() Level { return LevelWarn })
	t.Cleanup(func() { SetLevelLimit(nil) })
	live.Info("limited")
	if emitted(&buf, "limited") {
		t.Fatal("the limit did not tighten on top of the cap")
	}
	SetLevelLimit(nil)

	// A cap above a level raises nothing.
	SetLevelCap(func() Level { return noCap })
	live.Info("capped-high")
	if emitted(&buf, "capped-high") {
		t.Fatal("a cap above the level raised a record")
	}
}

func TestALoweringWithoutTheOptInChangesNothing(t *testing.T) {
	spectest.Proves(t, "go/structured-logging", "level-lowering", "a-lowering-without-the-opt-in-changes-nothing")
	restoreSettings(t)

	var buf bytes.Buffer
	live := newLogger("app", liveLevel, NewJSONSinkWriter(&buf))
	SetLevel(LevelWarn)
	SetLevelCap(func() Level { return LevelDebug })
	live.Info("no-opt-in")
	if emitted(&buf, "no-opt-in") {
		t.Fatal("a cap applied without logger.directiveMayAddRecords")
	}
	SetLevelCap(nil)
	SetDirectiveMayAddRecords(true)
	if !DirectiveMayAddRecords() {
		t.Fatal("the opt-in did not read back")
	}
	live.Info("no-cap")
	if emitted(&buf, "no-cap") {
		t.Fatal("the opt-in alone lowered the level")
	}
}

func TestWatchSettingsAppliesChangedNamedLevels(t *testing.T) {
	spectest.Proves(t, "go/structured-logging", "named-levels", "the-watcher-applies-changed-named-levels")
	restoreSettings(t)
	t.Setenv(LevelEnv, "")

	var mu sync.Mutex
	settings := Settings{Level: "warn", Levels: map[string]string{"app.http": "warn"}}
	fail := false
	reads := make(chan struct{}, 64)
	read := func(context.Context) (Settings, error) {
		mu.Lock()
		defer mu.Unlock()
		reads <- struct{}{}
		if fail {
			return Settings{}, errors.New("unreadable")
		}
		return settings, nil
	}
	set := func(change func(*Settings)) {
		mu.Lock()
		change(&settings)
		mu.Unlock()
	}
	waitReads := func(n int) {
		for range n {
			select {
			case <-reads:
			case <-time.After(5 * time.Second):
				t.Fatal("watcher stopped reading")
			}
		}
	}

	var buf bytes.Buffer
	http := newLogger("app", liveLevel, NewJSONSinkWriter(&buf)).Named("http")
	SetLevel(LevelWarn)
	ctx, cancel := context.WithCancel(context.Background())
	done := WatchSettings(ctx, time.Millisecond, read)
	waitReads(3)

	set(func(s *Settings) {
		s.Levels = map[string]string{"app.http": "debug"}
		s.DirectiveMayAddRecords = true
		s.Access = AccessSettings{Levels: map[string]string{"4xx": "off"}}
	})
	waitReads(3)
	http.Debug("watched")
	if !emitted(&buf, "watched") {
		t.Fatal("a changed logger.levels was not applied")
	}
	if !DirectiveMayAddRecords() {
		t.Fatal("a changed logger.directiveMayAddRecords was not applied")
	}
	if access := CurrentAccessSettings(); access == nil || access.Levels["4xx"] != "off" {
		t.Fatalf("a changed logger.access was not applied: %+v", access)
	}
	if CurrentLevel() != LevelWarn {
		t.Fatalf("an unchanged logger.level was applied: %v", CurrentLevel())
	}

	// A failed read keeps every value.
	set(func(s *Settings) { fail = true })
	waitReads(3)
	if !DirectiveMayAddRecords() {
		t.Fatal("a failed read changed a setting")
	}

	set(func(s *Settings) { fail = false; s.Level = "error" })
	waitReads(3)
	if CurrentLevel() != LevelError {
		t.Fatalf("a changed logger.level was not applied: %v", CurrentLevel())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("WatchSettings did not return after its context ended")
	}
	if got := WatchSettings(context.Background(), 0, read); got == nil {
		t.Fatal("no channel for a zero interval")
	}
}
