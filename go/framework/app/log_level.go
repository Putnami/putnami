package app

import (
	"context"
	"time"

	"go.putnami.dev/config"
	"go.putnami.dev/logger"
)

// loggerOptions is the logger config block. Level is the minimum level
// (logger.level), Levels the levels by logger name, DirectiveMayAddRecords
// the opt-in that lets an export directive add records, and Access the
// access record table; RefreshSeconds is how often a started application
// re-reads them, and 0 turns the re-read off.
type loggerOptions struct {
	Level                  string            `json:"level"`
	Levels                 map[string]string `json:"levels"`
	DirectiveMayAddRecords bool              `json:"directiveMayAddRecords"`
	Access                 accessOptions     `json:"access"`
	RefreshSeconds         int               `json:"refreshSeconds" default:"30"`
}

// accessOptions is the logger.access block: the access record level of each
// status code or class, for the service and by route. It mirrors
// logger.AccessSettings in this module, so the config schema lists its
// members: the schema keeps a type of another module closed and empty.
type accessOptions struct {
	Levels map[string]string            `json:"levels"`
	Routes map[string]map[string]string `json:"routes"`
}

// settings returns the members of the block a running process re-reads.
func (o loggerOptions) settings() logger.Settings {
	return logger.Settings{
		Level:                  o.Level,
		Levels:                 o.Levels,
		DirectiveMayAddRecords: o.DirectiveMayAddRecords,
		Access:                 logger.AccessSettings{Levels: o.Access.Levels, Routes: o.Access.Routes},
	}
}

var loggerSchema = config.Config[loggerOptions]("logger")

// defaultRefreshSeconds is the re-read period when the logger block cannot be
// read at start; it matches the refreshSeconds default.
const defaultRefreshSeconds = 30

// replaceLevelWatchWait bounds how long a new watcher waits for the one it
// replaces. A canceled watcher applies no level once its read returns, so a
// hung config read never blocks the replacement past this wait.
var replaceLevelWatchWait = 5 * time.Second

// applyLogLevel sets the live log level from logger.level, read from every
// config source, applies the block's other settings, and returns the block. A
// block that cannot be read keeps the current settings, and the watcher
// re-reads it every defaultRefreshSeconds.
func (a *Application) applyLogLevel(ctx context.Context) loggerOptions {
	opts, err := config.LoadContext(ctx, loggerSchema)
	if err != nil {
		a.log.Warn("the logger config block is unreadable: the log level stays", logger.ErrorAttr(err))
		return loggerOptions{RefreshSeconds: defaultRefreshSeconds}
	}
	logger.SetLevel(logger.ResolveLevel(opts.Level))
	logger.ApplySettings(opts.settings())
	return opts
}

// watchLogLevel re-reads the logger block every opts.RefreshSeconds and
// applies the changed settings, until Stop. It replaces a watcher a previous
// Start left.
func (a *Application) watchLogLevel(opts loggerOptions) {
	if opts.RefreshSeconds <= 0 {
		return
	}
	a.startLevelWatch(time.Duration(opts.RefreshSeconds)*time.Second, readLocalLoggerSettings)
}

// startLevelWatch runs logger.WatchSettings with read every interval until
// stopWatchingLogLevel, replacing a previous watcher.
func (a *Application) startLevelWatch(interval time.Duration, read func(context.Context) (logger.Settings, error)) {
	wait, cancelWait := context.WithTimeout(context.Background(), replaceLevelWatchWait)
	a.stopWatchingLogLevel(wait)
	cancelWait()
	ctx, cancel := context.WithCancel(context.Background())
	done := logger.WatchSettings(ctx, interval, read)
	a.mu.Lock()
	a.stopLevelWatch = func(wait context.Context) {
		cancel()
		select {
		case <-done:
		case <-wait.Done():
		}
	}
	a.mu.Unlock()
}

// stopWatchingLogLevel ends the watcher watchLogLevel started, if any, and
// returns once it applies no further level, or when ctx ends first: a config
// read in flight never holds Stop past its deadline.
func (a *Application) stopWatchingLogLevel(ctx context.Context) {
	a.mu.Lock()
	stop := a.stopLevelWatch
	a.stopLevelWatch = nil
	a.mu.Unlock()
	if stop != nil {
		stop(ctx)
	}
}

// readLocalLoggerSettings reads the logger block from the config sources that
// load without the network: the conf files and CONFIG_DATA. A source that
// implements config.ContextSource may block on a remote call, so the watcher
// skips it.
func readLocalLoggerSettings(ctx context.Context) (logger.Settings, error) {
	var local []config.Source
	for _, source := range config.DiscoverSources() {
		if _, remote := source.(config.ContextSource); !remote {
			local = append(local, source)
		}
	}
	if len(local) == 0 {
		// LoadContext with no source discovers every source, remote ones too.
		return logger.Settings{}, nil
	}
	opts, err := config.LoadContext(ctx, loggerSchema, local...)
	return opts.settings(), err
}
