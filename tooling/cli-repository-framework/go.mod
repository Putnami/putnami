// The CLI's tests that execute the TypeScript framework's sources run from
// this module, a sibling of @putnami/cli-repository, which shares its runner
// (go.putnami.dev/tooling/cli/repository/markedrun). Its module path is a
// child of the CLI's, as that project's is. Nothing publishes it.
module go.putnami.dev/tooling/cli/repositoryframework

go 1.25.7

require (
	go.putnami.dev/protocol/features v0.0.0
	go.putnami.dev/tooling/cli/repository v0.0.0
)

require (
	go.putnami.dev/protocol/capabilities v0.0.0 // indirect
	go.putnami.dev/protocol/cli v0.0.0 // indirect
	go.putnami.dev/protocol/codehost v0.0.0 // indirect
	go.putnami.dev/protocol/diagnostic v0.0.0 // indirect
	go.putnami.dev/protocol/evidence v0.0.0 // indirect
	go.putnami.dev/protocol/extension v0.0.0 // indirect
	go.putnami.dev/protocol/runtime v0.0.0 // indirect
	go.putnami.dev/protocol/workspace v0.0.0 // indirect
	go.putnami.dev/sdk/extension v0.0.0 // indirect
	go.putnami.dev/tooling/cli v0.0.0 // indirect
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

replace go.putnami.dev/tooling/cli/repository => ../cli-repository
