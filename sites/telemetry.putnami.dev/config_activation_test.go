package main

import (
	"path/filepath"
	"runtime"
	"testing"

	"go.putnami.dev/config"
	ptelemetry "go.putnami.dev/telemetry"
)

// TestProductionBinaryHasNoRemoteConfigSource pins the contract: the
// receiver reads local YAML, CONFIG_DATA, and env — never an in-process
// config-server client. The deploy target injects the resolved receiver.*
// values as environment or CONFIG_DATA. A config-server source appearing here
// means the binary grew a dependency on one platform's private client.
func TestProductionBinaryHasNoRemoteConfigSource(t *testing.T) {
	t.Setenv("CONFIG_SERVER_URL", "https://config.putnami.test/api/configs/resolve?appName=telemetry&environment=prod&secretsMode=reveal")
	t.Setenv("CONFIG_SERVER_TOKEN", "test-token")

	for _, source := range config.DiscoverSources() {
		if source != nil && source.Name() == "config-server" {
			t.Fatal("the production binary registered a config-server source; the receiver must resolve config from env/CONFIG_DATA only")
		}
	}
}

// TestReceiverSettingsResolveFromEnvironment proves the deploy-injection path
// the cut relies on: every receiver.* value arrives as a plain environment
// variable and loadConfig resolves it without any remote source.
func TestReceiverSettingsResolveFromEnvironment(t *testing.T) {
	t.Setenv("TELEMETRY_TRUSTED_PROXIES", "10.0.0.0/8")
	t.Setenv("TELEMETRY_PER_IP_PER_MINUTE", "60")

	settings, err := config.Load(settingsSchema)
	if err != nil {
		t.Fatalf("load settings from env: %v", err)
	}
	if got, want := settings.TrustedProxies, "10.0.0.0/8"; got != want {
		t.Errorf("trusted proxies = %q, want the env-injected %q", got, want)
	}
	if got, want := settings.PerIPPerMinute, 60; got != want {
		t.Errorf("per-IP limit = %d, want the env-injected %d", got, want)
	}
}

// TestProductionConfigSetsTheAdmissionLimits pins the published production
// configuration: it names the admission limits and no proxy, so the receiver
// keys its limits on the direct peer until the platform supplies one.
func TestProductionConfigSetsTheAdmissionLimits(t *testing.T) {
	t.Setenv("TELEMETRY_TRUSTED_PROXIES", "")
	settings := loadProductionSettings(t)
	if settings.TrustedProxies != "" {
		t.Errorf("trusted proxies = %q, want empty", settings.TrustedProxies)
	}
	if settings.PerIPPerMinute != 600 || settings.GlobalQPS != 100 {
		t.Errorf("limits = %d per IP per minute and %d per second, want 600 and 100", settings.PerIPPerMinute, settings.GlobalQPS)
	}
}

// TestPlatformOTLPEndpointTurnsTheCountersOn proves the export path: the
// standard OTLP endpoint the deploying platform sets turns the telemetry plugin
// on, and without it the receiver exports nothing.
func TestPlatformOTLPEndpointTurnsTheCountersOn(t *testing.T) {
	t.Setenv(ptelemetry.EnvSDKDisabled, "")
	t.Setenv(ptelemetry.EnvOTLPEndpoint, "")
	if plugin := telemetryPlugin(); plugin != nil {
		t.Fatalf("telemetry plugin without a collector = %v, want nil", plugin)
	}
	t.Setenv(ptelemetry.EnvOTLPEndpoint, "https://collector.platform.example")
	if plugin := telemetryPlugin(); plugin == nil {
		t.Fatal("the platform's collector endpoint did not turn the telemetry plugin on")
	}
}

func loadProductionSettings(t *testing.T) Settings {
	t.Helper()
	_, testFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate config activation test source")
	}
	settings, err := config.Load(
		settingsSchema,
		config.NewYAMLFileSource(filepath.Join(filepath.Dir(testFile), "conf", "env.prod.yaml"), 50),
	)
	if err != nil {
		t.Fatalf("load production receiver config: %v", err)
	}
	return settings
}
