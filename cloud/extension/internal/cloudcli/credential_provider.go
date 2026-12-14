package cloudcli

import (
	stdcontext "context"
	"time"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"

	deliverycli "go.putnami.dev/cloud/extension/internal/deliverycli"
	distributioncli "go.putnami.dev/cloud/extension/internal/distributioncli"
	registry "go.putnami.dev/protocol/registry"
)

// credentialProviderRequestTimeout bounds each auth-server request of the
// developer-machine read credential. The server bounds the whole answer.
const credentialProviderRequestTimeout = 10 * time.Second

// credentialProvider serves the engine's credential-provider RPC. Delivery
// owns the server and the hosted run's install credential; Distribution owns
// the developer machine's registry bearer. This command joins the two, since
// neither domain library may import the other.
//
// The protocol owns stdout, so the developer-machine source runs with an IO
// that writes nothing to it. Its own warnings are dropped as well: they are not
// redacted, and the server reports the source's error on stderr in a bounded,
// redacted line. The server's ctx reaches the source, so a read the server
// stopped waiting for stops too, and stores nothing.
func credentialProvider(params map[string]any, workspaceRoot string, env map[string]string, ioctx clicore.IO) error {
	return deliverycli.CredentialProvider(env, providerReadSource(params, workspaceRoot, env, ioctx))
}

// providerReadSource is the developer machine's read credential: the source
// the credential provider answers the read purpose from, and the one this
// extension's own commands download private artifacts with.
func providerReadSource(params map[string]any, workspaceRoot string, env map[string]string, ioctx clicore.IO) deliverycli.ReadCredentialSource {
	client := *clientOrDefault(ioctx.Client)
	client.Timeout = credentialProviderRequestTimeout
	quiet := clicore.IO{
		Env:    env,
		Stdout: func(string) {},
		Stderr: func(string) {},
		Client: &client,
		Now:    nowOrDefault(ioctx.Now),
	}
	return func(ctx stdcontext.Context) (*registry.Credential, error) {
		return distributioncli.ProviderReadCredential(ctx, params, workspaceRoot, env, quiet)
	}
}
