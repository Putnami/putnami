package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	extensionmodel "go.putnami.dev/cli/model/extension"
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/features/spectest"
	registry "go.putnami.dev/protocol/registry"
	"go.putnami.dev/tooling/cli/internal/credentialprovider"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// A process that enables publish starts its credential provider where it
// installs it, before the first hook, locally as on a hosted run. One that
// enables only install starts it on the first download. The provider here is a shell that records its start and exits, so the start fails after
// the record, which the command tolerates as a lazy start would. The test
// installs a read credential source, so it is not parallel.
func TestPublishPurposeStartsTheProviderBeforeTheFirstHook(t *testing.T) {
	spectest.Proves(t, "cli/provider-publication", "ancestry-is-read-before-repository-code", "the-publish-purpose-starts-its-provider-before-the-first-hook")
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable on this platform")
	}
	if runcredential.Hosted() {
		t.Skip("a hosted test process starts every provider eagerly")
	}
	for _, tc := range []struct {
		name      string
		providers []string
		starts    bool
	}{
		{name: "publish", providers: []string{"publish"}, starts: true},
		{name: "install and publish", providers: []string{"install", "publish"}, starts: true},
		{name: "install", providers: []string{"install"}, starts: false},
	} {
		marker := filepath.Join(t.TempDir(), "started")
		provider := credentialDeclarer("@a/x")
		provider.Path = t.TempDir()
		provider.Jobs[registry.CredentialProviderCommand].Command = "/bin/sh"
		provider.Jobs[registry.CredentialProviderCommand].Args = []string{"-c", "printf started > '" + marker + "'"}
		stop, err := installCredentialProviders(tc.providers, providersFromFlag, t.TempDir(), nil, []*extensionmodel.ExtensionDescription{provider}, io.Discard)
		_, statErr := os.Stat(marker)
		stop()
		if err != nil {
			t.Fatalf("%s: install = %v", tc.name, err)
		}
		if started := statErr == nil; started != tc.starts {
			t.Errorf("%s: the provider started at install = %v, want %v", tc.name, started, tc.starts)
		}
	}

	// A provider that echoes publication-v1 without uploader-v1 fails the
	// command at install, before the first hook, as an invalid configuration
	// that names the extension to upgrade.
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "a-session-without-uploader-v1-fails-before-the-first-hook")
	provider := credentialDeclarer("@a/x")
	provider.Path = t.TempDir()
	provider.Jobs[registry.CredentialProviderCommand].Command = "/bin/sh"
	provider.Jobs[registry.CredentialProviderCommand].Args = []string{"-c", `read line; printf '%s\n' '{"protocolVersion":1,"id":1,"ok":true,"payload":{"protocolVersion":1,"capabilities":["credential-v1","publication-v1"]}}'; read line; printf '%s\n' '{"protocolVersion":1,"id":2,"ok":true}'`}
	stop, err := installCredentialProviders([]string{"publish"}, providersFromFlag, t.TempDir(), nil, []*extensionmodel.ExtensionDescription{provider}, io.Discard)
	stop()
	var required *credentialprovider.UploaderRequiredError
	if !errors.As(err, &required) || protocolcli.ExitCodeForError(err) != protocolcli.ExitUsage {
		t.Fatalf("install over a provider without uploader-v1 = %v, want an *UploaderRequiredError that exits %d", err, protocolcli.ExitUsage)
	}
	if !strings.Contains(err.Error(), "upgrade @a/x to a version that serves uploader-v1") {
		t.Fatalf("the refusal %q does not name the extension to upgrade", err)
	}
}

// registryClientModules are OCI registry client libraries and the Docker
// credential modules they bring. The core requires none of them.
var registryClientModules = []string{
	"github.com/google/go-containerregistry",
	"github.com/docker/cli",
	"github.com/docker/docker-credential-helpers",
	"oras.land/oras-go/v2",
}

// The engine sends every publication upload to its credential provider, so
// the core links no registry client: its go.mod requires none, directly or
// indirectly.
func TestTheCoreRequiresNoRegistryClient(t *testing.T) {
	t.Parallel()
	spectest.Proves(t, "cli/provider-publication", "uploads-go-to-the-credential-provider", "the-core-requires-no-registry-client")
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if len(fields) > 0 && slices.Contains(registryClientModules, fields[0]) {
			t.Errorf("go.mod requires %s; the core uploads through its credential provider and links no registry client", fields[0])
		}
	}
}
