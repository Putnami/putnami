package logger

import (
	"context"
	"math"
	"reflect"
	"strings"
	"sync/atomic"
	"time"
)

// Settings is the part of the logger config block a running process
// re-reads: the live level, the levels by logger name, the opt-in that lets a
// directive add records, and the access table the HTTP access record reads.
type Settings struct {
	// Level is logger.level, applied through ResolveLevel.
	Level string `json:"level"`
	// Levels is logger.levels: a full logger name, such as app.http, to its
	// own minimum level. An unknown level counts as absent.
	Levels map[string]string `json:"levels"`
	// DirectiveMayAddRecords is logger.directiveMayAddRecords: when true, an
	// export directive may lower levels and show access records.
	DirectiveMayAddRecords bool `json:"directiveMayAddRecords"`
	// Access is logger.access.
	Access AccessSettings `json:"access"`
}

// AccessSettings is logger.access: the access record level of each status
// code or class, for the service and by route.
type AccessSettings struct {
	// Levels maps a status code, such as 404, or a class, 1xx to 5xx, to
	// debug, info, warn, error or off.
	Levels map[string]string `json:"levels"`
	// Routes maps a route, as an access record's http.routePath shows it, to
	// a table of its own.
	Routes map[string]map[string]string `json:"routes"`
}

// namedTable is the level of each logger name in logger.levels.
type namedTable struct {
	levels map[string]Level
}

// namedLevels is the table of the last SetNamedLevels call, or nil when it
// names no logger, so a logger outside it pays one atomic load per record.
// Each call stores a new table: a logger's cached entry names the table it
// was read from, so it is never stale.
var namedLevels atomic.Pointer[namedTable]

// namedLevel is a logger's cached entry of a namedLevels table.
type namedLevel struct {
	table *namedTable
	level Level
	ok    bool
}

// SetNamedLevels sets the minimum level of each logger whose full name is a
// key of levels: debug, info, warn or error. A logger outside it keeps its
// own level. An unknown level counts as absent, and an empty map removes
// every named level. SetLevel leaves a named logger's level.
func SetNamedLevels(levels map[string]string) {
	var parsed map[string]Level
	for name, raw := range levels {
		level, ok := knownLevel(raw)
		if !ok {
			continue
		}
		if parsed == nil {
			parsed = make(map[string]Level, len(levels))
		}
		parsed[name] = level
	}
	if parsed == nil {
		namedLevels.Store(nil)
	} else {
		namedLevels.Store(&namedTable{levels: parsed})
	}
}

// knownLevel parses one of debug, info, warn or error, case and spaces
// ignored.
func knownLevel(raw string) (Level, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return LevelDebug, true
	case "info":
		return LevelInfo, true
	case "warn":
		return LevelWarn, true
	case "error":
		return LevelError, true
	}
	return 0, false
}

// minimum returns this logger's minimum level: its logger.levels entry, else
// its own level.
func (l *Logger) minimum() Level {
	table := namedLevels.Load()
	if table == nil {
		return l.level.Level()
	}
	cached := l.named.Load()
	if cached == nil || cached.table != table {
		level, ok := table.levels[l.name]
		cached = &namedLevel{table: table, level: level, ok: ok}
		l.named.Store(cached)
	}
	if cached.ok {
		return cached.level
	}
	return l.level.Level()
}

// mayAddRecords is logger.directiveMayAddRecords.
var mayAddRecords atomic.Bool

// SetDirectiveMayAddRecords sets logger.directiveMayAddRecords: whether an
// export directive may lower levels through SetLevelCap and show access
// records a service's tables hide.
func SetDirectiveMayAddRecords(may bool) {
	mayAddRecords.Store(may)
}

// DirectiveMayAddRecords returns logger.directiveMayAddRecords.
func DirectiveMayAddRecords() bool {
	return mayAddRecords.Load()
}

// noCap is the level a cap returns when it lowers nothing.
const noCap = Level(math.MaxInt)

// levelCap holds the function SetLevelCap installed, or nil.
var levelCap atomic.Pointer[func() Level]

// SetLevelCap installs cap, a process-wide ceiling on every logger's minimum
// level, consulted on each record only while DirectiveMayAddRecords holds: a
// record passes when it passes the lower of its logger's minimum level and
// the level cap returns, then the level limit. A nil cap removes it.
//
// An export directive's log-level-lower uses it: cap returns the directive's
// level while the directive holds, and a level above error once it ends.
func SetLevelCap(cap func() Level) {
	if cap == nil {
		levelCap.Store(nil)
		return
	}
	levelCap.Store(&cap)
}

// capped returns minimum lowered by the level cap, when one is installed and
// DirectiveMayAddRecords holds.
func capped(minimum Level) Level {
	cap := levelCap.Load()
	if cap == nil || !mayAddRecords.Load() {
		return minimum
	}
	return min(minimum, (*cap)())
}

// ApplySettings applies every member of settings but Level: the named
// levels, the opt-in and the access settings. Level goes through SetLevel,
// so a level set since start is kept until the configuration changes.
func ApplySettings(settings Settings) {
	SetNamedLevels(settings.Levels)
	SetDirectiveMayAddRecords(settings.DirectiveMayAddRecords)
	SetAccessSettings(settings.Access)
}

// accessSettings holds the access settings SetAccessSettings installed.
var accessSettings atomic.Pointer[AccessSettings]

// SetAccessSettings sets logger.access, which the HTTP access record reads on
// each request.
func SetAccessSettings(access AccessSettings) {
	accessSettings.Store(&access)
}

// CurrentAccessSettings returns the access settings SetAccessSettings
// installed, or nil before the first call. The returned value is shared:
// callers do not change it.
func CurrentAccessSettings() *AccessSettings {
	return accessSettings.Load()
}

// WatchSettings reads the logger block with read once, then re-reads it every
// interval in a background goroutine. The first read happens before
// WatchSettings returns and only records the values. On a later read, a
// changed Level applies through SetLevel and ResolveLevel, and changed
// other members apply through ApplySettings. A failed read keeps every
// value. The goroutine ends when ctx ends; the returned channel closes then,
// and no value applies after it. With an interval of zero or less,
// WatchSettings reads nothing and returns a closed channel.
func WatchSettings(ctx context.Context, interval time.Duration, read func(context.Context) (Settings, error)) <-chan struct{} {
	return watch(ctx, interval, read, func(last, next Settings, known bool) {
		if !known || next.Level != last.Level {
			SetLevel(ResolveLevel(next.Level))
		}
		last.Level = next.Level
		if !known || !reflect.DeepEqual(last, next) {
			ApplySettings(next)
		}
	})
}

// watch runs the re-read loop of WatchLevel and WatchSettings: apply gets the
// previous value, the new one and whether the previous one was read.
func watch[T any](ctx context.Context, interval time.Duration, read func(context.Context) (T, error), apply func(last, next T, known bool)) <-chan struct{} {
	done := make(chan struct{})
	if interval <= 0 {
		close(done)
		return done
	}
	last, err := read(ctx)
	known := err == nil
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			value, err := read(ctx)
			if err != nil {
				continue
			}
			if ctx.Err() != nil {
				// Ended during the read: a stopped watcher applies nothing.
				return
			}
			apply(last, value, known)
			last, known = value, true
		}
	}()
	return done
}
