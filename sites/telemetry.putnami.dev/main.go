// Command telemetry.putnami.dev is the anonymous Putnami CLI-usage telemetry
// receiver. It is an ordinary Putnami tenant workload — no
// control-plane coupling — that serves the standard OTLP/JSON logs endpoint
// POST /v1/logs on its own host, sanitizes each payload against the shared
// CLI-usage vocabulary (go.putnami.dev/protocol/telemetry/cliusage), and adds
// every accepted record to OTel counters that go.putnami.dev/telemetry pushes
// to the platform's collector. It keeps no record and no database. It is
// anonymous by design: no session, API key, or cookie, and it never persists a
// client IP.
package main

import (
	"os"
	"strings"

	"go.putnami.dev/app"
	"go.putnami.dev/config"
	"go.putnami.dev/logger"
	protocaps "go.putnami.dev/protocol/capabilities"
	ptelemetry "go.putnami.dev/telemetry"
)

// appName is the application name. It is also the provenance project stamped on
// every route in the described schema/http-routes.json, so the public route
// contract test can rebuild the artifact from the same name the runtime uses.
const appName = "telemetry-receiver"

// Settings is the receiver's operational configuration, declared as a framework
// config block so the platform supplies it at deploy time (the build extracts it
// into schema/config.json, which the workspace registers) while the same names
// keep working as environment variables locally.
type Settings struct {
	// TrustedProxies is the comma-separated allowlist of proxy addresses/CIDRs
	// whose X-Forwarded-For may be believed. Empty is the fail-safe default: the
	// direct peer is used, which over-throttles behind a shared proxy but never
	// honors a forgeable header.
	TrustedProxies string `json:"trustedProxies" env:"TELEMETRY_TRUSTED_PROXIES"`

	// PerIPPerMinute caps requests per client IP; zero uses the built-in default.
	PerIPPerMinute int `json:"perIpPerMinute" env:"TELEMETRY_PER_IP_PER_MINUTE"`

	// GlobalQPS caps total per-instance throughput; zero uses the built-in default.
	GlobalQPS int `json:"globalQps" env:"TELEMETRY_GLOBAL_QPS"`
}

// settingsSchema is the workload's config block. Its path is what appears in the
// published schema and in conf/*.yaml.
var settingsSchema = config.Config[Settings]("receiver")

func main() {
	log := logger.Default().Named(appName)

	cfg := loadConfig(log)

	a := app.New(appName)

	// The product outcome this workload implements, declared once. Proves maps
	// every contribution of the workload to the requirement it supports. The
	// build derives the evidence; nothing here asserts a stage.
	a.Feature(app.Feature{
		ID:      "telemetry-putnami-dev/cli-usage-receiver",
		Name:    "Anonymous CLI-usage telemetry receiver",
		Outcome: "Putnami maintainers read CLI usage, CI and coding-agent runs included, as platform metrics without the receiver ever keeping an event, a caller address, or an identifier, and a CLI run is never affected by whether the receiver answers",
		Owner:   "telemetry.putnami.dev",
		Proves: []app.FeatureProof{
			// The HTTP server that serves the declared surface, and nothing else.
			{
				Requirement:  "declared-surface-is-complete",
				Contribution: app.ContributionRef{Kind: protocaps.ContributionKindLifecycle, Subkind: "starter", Key: "http"},
			},
			{
				Requirement:  "declared-surface-is-complete",
				Contribution: app.ContributionRef{Kind: protocaps.ContributionKindLifecycle, Subkind: "stopper", Key: "http"},
			},
			// The two contracts of other domains the receiver references.
			{
				Requirement:  "the-receiver-imports-only-what-it-declares",
				Contribution: app.ContributionRef{Kind: protocaps.ContributionKindDomainAccess, Subkind: "reference", Key: protocolContractsImport.ID},
			},
			{
				Requirement:  "the-receiver-imports-only-what-it-declares",
				Contribution: app.ContributionRef{Kind: protocaps.ContributionKindDomainAccess, Subkind: "reference", Key: applicationRuntimeImport.ID},
			},
		},
	})

	// The counters push through the telemetry plugin the platform's collector
	// endpoint turns on. Without one, the receiver still accepts and counts,
	// and nothing leaves the process.
	if plugin := telemetryPlugin(); plugin != nil {
		a.Use(plugin)
	} else {
		log.Warn("no collector endpoint configured (" + ptelemetry.EnvOTLPEndpoint + "); the CLI-usage counters are not exported")
	}
	counters, err := newCLICounters(ptelemetry.Meter(meterName))
	if err != nil {
		log.Error("CLI-usage counters cannot be created", err)
		os.Exit(1)
	}

	// The domain's declared cross-domain access, enforced by a component and
	// recorded as describe evidence. A contract this workload cannot
	// enforce is a startup failure rather than a silently missing row: the whole
	// point is that the manifest and the code say the same thing.
	contracts, err := newDomainAccessPlugin()
	if err != nil {
		log.Error("domain access contracts are not enforceable", err)
		os.Exit(1)
	}
	a.Use(contracts)

	a.Use(newServer(cfg, counters))

	if err := a.ListenAndServe(); err != nil {
		log.Error("application failed", err)
		os.Exit(1)
	}
}

// telemetryPlugin is the telemetry the platform's collector endpoint turns
// on, pushing with a GCP ID token whose audience is the collector URL, or nil
// when the environment names no collector.
func telemetryPlugin() app.Plugin {
	return ptelemetry.FromEnvironment(ptelemetry.EnvironmentOptions{
		BearerTokenSource: ptelemetry.NewGCPIDTokenSource,
	})
}

// loadConfig resolves the workload settings through the framework config system
// (discovered conf/*.yaml, CONFIG_DATA, then the env tags above) and falls back
// to the built-in limits when a value is absent. A config load error is not
// fatal: the receiver starts on defaults rather than refusing to serve.
func loadConfig(log *logger.Logger) receiverConfig {
	settings, err := config.Load(settingsSchema)
	if err != nil {
		log.Warn("using default receiver settings: config load failed: " + err.Error())
		settings = Settings{}
	}

	cfg := receiverConfig{
		port:           8080, // ServerConfig honors the PORT env override
		trustedProxies: parseCSV(settings.TrustedProxies),
		perIPPerMinute: settings.PerIPPerMinute,
		globalQPS:      settings.GlobalQPS,
	}
	if cfg.perIPPerMinute <= 0 {
		cfg.perIPPerMinute = defaultPerIPPerMinute
	}
	if cfg.globalQPS <= 0 {
		cfg.globalQPS = defaultGlobalQPS
	}
	return cfg
}

func parseCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
