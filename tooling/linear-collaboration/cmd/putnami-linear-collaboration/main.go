// Command putnami-linear-collaboration is the runtime of the
// @putnami/linear-collaboration extension: the Linear provider of the tasks
// collaboration contract, over the issues of one team.
//
// Usage:
//
//	putnami-linear-collaboration __putnami runtime-info   (the runtime handshake)
//	putnami-linear-collaboration provider                 (one routed ProviderRequest on stdin, one Response on stdout)
//
// It is never called directly: the workspace binds it in options.collaboration
// and Putnami routes `putnami tasks <operation>` and the host call
// collaboration.call to it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"sync"

	protocolcli "go.putnami.dev/protocol/cli"
	collab "go.putnami.dev/protocol/collaboration"
	runtimeproto "go.putnami.dev/protocol/runtime"
	"go.putnami.dev/sdk/extension/runtimeinfo"
	"go.putnami.dev/tooling/linear-collaboration/internal/provider"
)

// extensionName must equal the manifest's name: core compares the runtime
// handshake against the manifest that declared the runtime.
const extensionName = "@putnami/linear-collaboration"

// providerArg routes the executable to the collaboration provider.
const providerArg = "provider"

// runtimeVersion returns the version of the manifest this runtime is installed
// under, read at run time so the executable links no version of its own and
// its bytes move only with its code (CLI ADR 0139). A runtime outside an
// installed tree answers "".
var runtimeVersion = sync.OnceValue(func() string { return runtimeinfo.ExecutableVersion(extensionName) })

// run is main with its process dependencies passed in. It returns the exit
// code. The provider answer is written whole, after every credential the
// provider resolved has been redacted from it.
func run(args []string, p *provider.Provider, stdin io.Reader, stdout, stderr io.Writer) int {
	switch {
	case slices.Equal(args, []string{"__putnami", "runtime-info"}):
		if err := json.NewEncoder(stdout).Encode(runtimeproto.Info{
			Extension:       extensionName,
			Version:         runtimeVersion(),
			Platform:        runtime.GOOS + "/" + runtime.GOARCH,
			CLIContract:     protocolcli.CurrentContract,
			RuntimeProtocol: runtimeproto.MaxKnownProtocolVersion,
			RuntimeABI:      runtimeproto.RuntimeABIVersion,
		}); err != nil {
			fmt.Fprintf(stderr, "putnami-linear-collaboration: %v\n", err)
			return 1
		}
		return 0
	case slices.Equal(args, []string{providerArg}):
		p.Client.UserAgent = "putnami-linear-collaboration/" + runtimeVersion()
		var answer bytes.Buffer
		if err := collab.Serve(context.Background(), stdin, &answer, p.Handlers()); err != nil {
			fmt.Fprintln(stderr, "putnami-linear-collaboration: the request could not be read")
			return 1
		}
		if _, err := stdout.Write(p.Redact(answer.Bytes())); err != nil {
			return 1
		}
		return 0
	}
	fmt.Fprintln(stderr, "putnami-linear-collaboration: unknown invocation; this runtime answers "+providerArg+" only through a workspace binding")
	return 2
}

func main() {
	os.Exit(run(os.Args[1:], provider.New(), os.Stdin, os.Stdout, os.Stderr))
}
