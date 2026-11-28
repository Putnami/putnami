// Command putnami-memory-store is the runtime of the @putnami/memory-store
// extension: a provider of the memory collaboration contract that keeps
// records in a directory (backend "file") or on a Git branch (backend "git"),
// as the workspace binding's settings choose.
//
// Usage:
//
//	putnami-memory-store __putnami runtime-info   (the runtime handshake)
//	putnami-memory-store provider                 (one routed ProviderRequest on stdin, one Response on stdout)
//
// It is never called directly: the workspace binds it in
// options.collaboration.memory and Putnami routes `putnami memory <operation>`
// and the host call collaboration.call to it.
package main

import (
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
	"go.putnami.dev/tooling/memory-store/internal/memory"
)

// extensionName must equal the manifest's name: core compares the runtime
// handshake against the manifest that declared the runtime.
const extensionName = "@putnami/memory-store"

// providerArg routes the executable to the collaboration provider.
const providerArg = "provider"

// runtimeVersion returns the version of the manifest this runtime is installed
// under, read at run time so the executable links no version of its own and
// its bytes move only with its code (CLI ADR 0139). A runtime outside an
// installed tree answers "".
var runtimeVersion = sync.OnceValue(func() string { return runtimeinfo.ExecutableVersion(extensionName) })

// run is main with its process dependencies passed in. It returns the exit
// code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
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
			fmt.Fprintf(stderr, "putnami-memory-store: %v\n", err)
			return 1
		}
		return 0
	case slices.Equal(args, []string{providerArg}):
		if err := collab.Serve(context.Background(), stdin, stdout, newHandlers()); err != nil {
			fmt.Fprintf(stderr, "putnami-memory-store: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(stderr, "putnami-memory-store: unknown invocation; this runtime answers "+providerArg+" only through a workspace binding")
	return 2
}

// newHandlers is the dispatch table of the provider bridge.
func newHandlers() map[collab.OperationKey]collab.Handler {
	return memory.New().Handlers()
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
