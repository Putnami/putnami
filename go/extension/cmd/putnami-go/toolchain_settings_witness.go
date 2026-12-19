package main

import (
	"io"
	"os"

	"go.putnami.dev/go/extension/internal/toolchain"
	wsproto "go.putnami.dev/protocol/workspace"
)

// handleToolchainSettingsWitness answers core's reserved
// toolchain-settings-witness call: what the answer of the Go toolchain's
// settings command read. It is called before ordinary subcommand dispatch,
// like the toolchain-resolve call, and reports handled=false for every other
// argv.
//
// Core spawns it with the environment its settings command ran with, so the
// witness reads the variables the go command read.
func handleToolchainSettingsWitness(args []string, stdin io.Reader, stdout io.Writer) (bool, error) {
	return wsproto.ServeToolchainSettingsWitness(args, stdin, stdout, func(request wsproto.ToolchainSettingsWitnessRequest) (wsproto.ToolchainSettingsWitnessResult, error) {
		return toolchain.WitnessSettings(request, os.Environ()), nil
	})
}
