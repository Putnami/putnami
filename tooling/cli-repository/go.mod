// The CLI's tests that read this repository are run from a sibling module, not
// a sibling directory of the CLI's own packages, so `go test ./...` inside
// tooling/cli never runs them. The module path is a CHILD of the CLI's on
// purpose: Go scopes `internal` visibility by import path, so
// go.putnami.dev/tooling/cli/repository may import
// go.putnami.dev/tooling/cli/internal/.... Nothing publishes this module.
module go.putnami.dev/tooling/cli/repository

go 1.25.7

require (
	go.putnami.dev/protocol/features v0.0.0
	go.putnami.dev/protocol/workspace v0.0.0
	go.putnami.dev/sdk/extension v0.0.0
	go.putnami.dev/tooling/cli v0.0.0
)

require (
	go.putnami.dev/protocol/capabilities v0.0.0 // indirect
	go.putnami.dev/protocol/cli v0.0.0 // indirect
	go.putnami.dev/protocol/codehost v0.0.0 // indirect
	go.putnami.dev/protocol/diagnostic v0.0.0 // indirect
	go.putnami.dev/protocol/evidence v0.0.0 // indirect
	go.putnami.dev/protocol/extension v0.0.0 // indirect
	go.putnami.dev/protocol/runtime v0.0.0 // indirect
	golang.org/x/sys v0.44.0 // indirect
)

replace (
	go.putnami.dev/protocol/capabilities => ../../protocols/capabilities
	go.putnami.dev/protocol/cli => ../../protocols/cli
	go.putnami.dev/protocol/diagnostic => ../../protocols/diagnostic
	go.putnami.dev/protocol/extension => ../../protocols/extension
	go.putnami.dev/protocol/features => ../../protocols/features
	go.putnami.dev/protocol/runtime => ../../protocols/runtime
	go.putnami.dev/protocol/workspace => ../../protocols/workspace
	go.putnami.dev/sdk/extension => ../extension-sdk
)

replace go.putnami.dev/tooling/cli => ../cli

replace go.putnami.dev/protocol/codehost => ../../protocols/codehost

replace go.putnami.dev/protocol/evidence => ../../protocols/evidence
