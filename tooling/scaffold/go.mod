module go.putnami.dev/tooling/scaffold/extension

go 1.25.7

require (
	go.putnami.dev/protocol/cli v0.0.0
	go.putnami.dev/protocol/diagnostic v0.0.0
	go.putnami.dev/protocol/extension v0.0.0
	go.putnami.dev/protocol/features v0.0.0
	go.putnami.dev/protocol/template v0.0.0
	go.putnami.dev/protocol/workspace v0.0.0
	go.putnami.dev/sdk/extension v0.0.0
)

require (
	go.putnami.dev/protocol/capabilities v0.0.0 // indirect
	go.putnami.dev/protocol/job v0.0.0 // indirect
	go.putnami.dev/protocol/runtime v0.0.0 // indirect
	golang.org/x/sys v0.44.0 // indirect
)

replace (
	go.putnami.dev/protocol/cli => ../../protocols/cli
	go.putnami.dev/protocol/diagnostic => ../../protocols/diagnostic
	go.putnami.dev/protocol/job => ../../protocols/job
	go.putnami.dev/protocol/runtime => ../../protocols/runtime
	go.putnami.dev/protocol/template => ../../protocols/template
	go.putnami.dev/protocol/workspace => ../../protocols/workspace
	go.putnami.dev/sdk/extension => ../extension-sdk
)

replace go.putnami.dev/protocol/extension => ../../protocols/extension

replace go.putnami.dev/protocol/capabilities => ../../protocols/capabilities

replace go.putnami.dev/protocol/features => ../../protocols/features
