package http

import (
	"sync/atomic"

	"go.putnami.dev/logger"
	"go.putnami.dev/protocol/telemetry"
)

// accessDirective returns the log-access table of the export directive in
// force, or nil.
var accessDirective atomic.Pointer[func() telemetry.AccessTable]

// SetAccessDirective installs the function that returns the log-access table
// of the export directive in force (telemetry/request-logs); nil removes it.
// The telemetry module installs it when a directive with log-access arrives.
func SetAccessDirective(directive func() telemetry.AccessTable) {
	if directive == nil {
		accessDirective.Store(nil)
		return
	}
	accessDirective.Store(&directive)
}

// compiledAccess holds the tables of one logger.access value: the service's
// and one per route.
type compiledAccess struct {
	source  *logger.AccessSettings
	service telemetry.AccessTable
	routes  map[string]telemetry.AccessTable
}

// compiled caches the tables of the logger.access value in force, compiled
// again only when a new value is installed.
var compiled atomic.Pointer[compiledAccess]

func currentAccess() *compiledAccess {
	source := logger.CurrentAccessSettings()
	if c := compiled.Load(); c != nil && c.source == source {
		return c
	}
	c := &compiledAccess{source: source}
	if source != nil {
		c.service = telemetry.AccessTableFromConfig(source.Levels)
		if len(source.Routes) > 0 {
			c.routes = make(map[string]telemetry.AccessTable, len(source.Routes))
			for route, table := range source.Routes {
				c.routes[route] = telemetry.AccessTableFromConfig(table)
			}
		}
	}
	compiled.Store(c)
	return c
}

// requestAccessLevel returns the access level of a request answered with
// status under routePath, as its access record shows it: off, debug, info,
// warn or error, from the directive in force, logger.access and the defaults.
func requestAccessLevel(status int, routePath string) string {
	access := currentAccess()
	var directive telemetry.AccessTable
	if f := accessDirective.Load(); f != nil {
		directive = (*f)()
	}
	var route telemetry.AccessTable
	if access.routes != nil {
		route = access.routes[routePath]
	}
	return telemetry.ResolveAccessLevel(status, directive, route, access.service, logger.DirectiveMayAddRecords())
}

// accessLogLevel maps an access level other than off to its logger level.
func accessLogLevel(level string) logger.Level {
	switch level {
	case "info":
		return logger.LevelInfo
	case "warn":
		return logger.LevelWarn
	case "error":
		return logger.LevelError
	default:
		return logger.LevelDebug
	}
}
