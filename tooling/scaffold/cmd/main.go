// Command putnami-scaffold is the binary for the @putnami/scaffold extension. It
// packages content projects into distributable archives: project templates
// (putnami.template.json) that `putnami new` consumes, and content-only
// extensions (a putnami.extension.json that declares agentContent) whose agent
// content `putnami install` materializes into a workspace. Both are
// cross-language concerns, so they live in their own extension rather than in
// any single language ecosystem.
//
// Usage: putnami-scaffold <subcommand> [flags]
//
// Subcommands:
//
//	package-content     Package a template or a content-only extension into a distributable archive
//
// The CLI prepares this binary as the extension's runtime and runs it as
// {extensionRuntime}; it answers the reserved `__putnami runtime-info`
// handshake before any subcommand.
package main

import (
	"fmt"
	"io"
	"os"

	"go.putnami.dev/sdk/extension/cli"
	"go.putnami.dev/sdk/extension/runtimeinfo"

	"go.putnami.dev/tooling/scaffold/extension/internal/packaging"
)

const extensionName = "@putnami/scaffold"

func main() {
	if handled, err := runEntrypoint(os.Args[1:], os.Stdout, runSubcommands); handled && err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// runEntrypoint answers the runtime handshake, which carries no
// --putnamiContext, and otherwise dispatches the job. It reports whether it
// answered the handshake.
func runEntrypoint(args []string, stdout io.Writer, runSubcommands func()) (bool, error) {
	if handled, err := runtimeinfo.HandleFromManifest(args, stdout, extensionName); handled {
		return true, err
	}
	runSubcommands()
	return false, nil
}

func runSubcommands() {
	cli.RunSubcommand(map[string]cli.JobFunc{
		"package-content": packaging.Content,
	}, cli.WithSkipEmptyProject(false))
}
