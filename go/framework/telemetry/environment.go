package telemetry

import (
	"context"
	"os"
	"strings"
	"sync"

	"go.putnami.dev/app"
	"go.putnami.dev/errors"
	putnami_http "go.putnami.dev/http"
	"go.putnami.dev/logger"
)

// The standard OpenTelemetry environment variables FromEnvironment reads.
const (
	// EnvOTLPEndpoint is the collector base URL. Telemetry is on only when it
	// is set.
	EnvOTLPEndpoint = "OTEL_EXPORTER_OTLP_ENDPOINT"
	// EnvSDKDisabled set to "true" turns the default telemetry off, whatever
	// the endpoint says.
	EnvSDKDisabled = "OTEL_SDK_DISABLED"
)

// EnvironmentOptions tunes the plugin FromEnvironment builds.
type EnvironmentOptions struct {
	// BearerTokenSource, when set, builds the credential every push to the
	// collector at endpoint carries. Nil sends no credential.
	BearerTokenSource func(endpoint string) func(ctx context.Context) (string, error)
	// HeaderSource, when set, builds the source of the headers every push to
	// the collector at endpoint adds beside its credential (OTLPConfig.HeaderSource).
	HeaderSource func(endpoint string) func(ctx context.Context) map[string]string
}

// FromEnvironment returns the telemetry an application gets without asking for
// it, or nil when the environment names no collector. It reads the standard
// OpenTelemetry variables: OTEL_EXPORTER_OTLP_ENDPOINT turns it on,
// OTEL_SDK_DISABLED=true turns it off, and the service identity comes from
// OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES.
//
// The plugin it returns does three things while the application configures and
// starts:
//
//   - It adds HTTPMiddleware outermost on every http.ServerPlugin of the
//     application, so each request is counted, timed and traced, including
//     the ones an inner middleware refuses.
//   - It builds the tracer and meter providers that export to the collector,
//     unless the application installs its own Plugin from NewPlugin. That
//     plugin then owns the providers and this one only instruments the
//     servers.
//   - When the application starts, it routes the default logger, and every
//     logger derived from it, to an OTLP log sink instead of stdout
//     (logger.RouteDefault), whether or not
//     the application installs its own Plugin, which exports no logs. A
//     record that carries the putnami.ready readiness marker also reaches
//     stdout, where putnami serve reads it. Applications in one process share
//     the sink; the last to stop flushes and closes it, and the default
//     logger writes to stdout again.
//
// It registers nothing in the DI container. Register it as a default plugin
// so every application starts with it:
//
//	app.RegisterDefaultPlugin(func() app.Plugin {
//	    return telemetry.FromEnvironment(telemetry.EnvironmentOptions{})
//	})
func FromEnvironment(opts EnvironmentOptions) app.Plugin {
	if strings.EqualFold(strings.TrimSpace(os.Getenv(EnvSDKDisabled)), "true") {
		return nil
	}
	endpoint := strings.TrimRight(strings.TrimSpace(os.Getenv(EnvOTLPEndpoint)), "/")
	if endpoint == "" {
		return nil
	}
	otlp := OTLPConfig{Endpoint: endpoint}
	if opts.BearerTokenSource != nil {
		otlp.BearerTokenSource = opts.BearerTokenSource(endpoint)
	}
	if opts.HeaderSource != nil {
		otlp.HeaderSource = opts.HeaderSource(endpoint)
	}
	return &environmentPlugin{
		otlp: otlp,
		log:  logger.Default().Named("telemetry"),
	}
}

// environmentPlugin is the plugin FromEnvironment returns.
type environmentPlugin struct {
	otlp OTLPConfig
	log  *logger.Logger
	// instrumented is set once the servers carry the middleware: the chain is
	// composed once, so a second configure pass must not add it again.
	instrumented bool
	// providers is the Plugin this one configured, nil when the application
	// brings its own.
	providers *Plugin
	// mu guards releaseLogs: Start runs concurrently with the other Starters.
	mu sync.Mutex
	// releaseLogs gives up the hold on the default logger's route to the
	// collector, nil while the plugin holds none.
	releaseLogs func() error
}

func (p *environmentPlugin) Name() string { return "telemetry-environment" }

// Configure instruments every HTTP server of the application, then builds the
// providers unless the application installs its own telemetry Plugin.
// Configuring again instruments nothing twice and builds no second set of
// providers.
func (p *environmentPlugin) Configure(ctx context.Context, owner *app.Module) error {
	if owner == nil {
		return nil
	}
	root := owner.Root()
	if !p.instrumented {
		for _, server := range app.Collect[*putnami_http.ServerPlugin](root) {
			server.UseOutermost(HTTPMiddleware(root.Name()))
		}
		p.instrumented = true
	}
	if p.providers != nil {
		return nil
	}
	if len(app.Collect[*Plugin](root)) > 0 {
		p.log.Debug("the application installs its own telemetry plugin: the environment plugin only instruments its HTTP servers")
		return nil
	}
	providers := NewPlugin(Config{OTLP: &p.otlp, fromEnvironment: true})
	if err := providers.Configure(ctx, owner); err != nil {
		return err
	}
	p.providers = providers
	return nil
}

// Start routes the default logger to the collector. It runs in the start
// phase, which the application always follows with Stop, even when a start
// fails, so the route is always given up; an application that never starts,
// one that validates, describes or migrates, or one that fails to configure,
// keeps writing to stdout, its fatal error included.
func (p *environmentPlugin) Start(context.Context, *app.Module) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.releaseLogs == nil {
		cfg := p.otlp
		p.releaseLogs = logger.RouteDefault(func() logger.Sink { return NewOTLPLogSink(cfg) }, carriesReadyMarker)
	}
	return nil
}

// Stop flushes and shuts down the providers this plugin built, then gives up
// its hold on the log route: the last application to stop flushes and closes
// the log sink, and the default logger writes to stdout again.
func (p *environmentPlugin) Stop(ctx context.Context, owner *app.Module) error {
	var errs []error
	if p.providers != nil {
		providers := p.providers
		p.providers = nil
		if err := providers.Stop(ctx, owner); err != nil {
			errs = append(errs, err)
		}
	}
	p.mu.Lock()
	release := p.releaseLogs
	p.releaseLogs = nil
	p.mu.Unlock()
	if release != nil {
		if err := release(); err != nil {
			errs = append(errs, errors.Wrapf(err, CodeShutdown, "log sink shutdown failed",
				errors.String("component", "logs"),
			))
		}
	}
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	default:
		return errors.NewAggregate("telemetry shutdown", errs)
	}
}

// readyLogKey is the reserved member of a log record that carries a readiness
// marker, runtime.ReadyLogKey of go.putnami.dev/protocol/runtime, which the
// application and HTTP server records carry.
const readyLogKey = "putnami.ready"

// carriesReadyMarker reports whether a record carries the putnami.ready
// readiness marker, which stays on stdout where putnami serve reads it.
func carriesReadyMarker(entry logger.LogEntry) bool {
	for _, attr := range entry.Attrs {
		if attr.Key == readyLogKey {
			return true
		}
	}
	_, ok := entry.Context[readyLogKey]
	return ok
}

var (
	_ app.Plugin     = (*environmentPlugin)(nil)
	_ app.Configurer = (*environmentPlugin)(nil)
	_ app.Starter    = (*environmentPlugin)(nil)
	_ app.Stopper    = (*environmentPlugin)(nil)
)
