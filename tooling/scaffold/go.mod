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
	go.putnami.dev/protocol/codehost => ../../protocols/codehost
	go.putnami.dev/protocol/diagnostic => ../../protocols/diagnostic
	go.putnami.dev/protocol/evidence => ../../protocols/evidence
	go.putnami.dev/protocol/job => ../../protocols/job
	go.putnami.dev/protocol/runtime => ../../protocols/runtime
	go.putnami.dev/protocol/template => ../../protocols/template
	go.putnami.dev/protocol/workspace => ../../protocols/workspace
	go.putnami.dev/sdk/extension => ../extension-sdk
)

replace go.putnami.dev/protocol/oci => ../../protocols/oci

replace go.putnami.dev/protocol/put => ../../protocols/put

replace go.putnami.dev/protocol/registry => ../../protocols/registry

replace go.putnami.dev/protocol/extension => ../../protocols/extension

replace go.putnami.dev/protocol/database => ../../protocols/database

replace go.putnami.dev/protocol/events => ../../protocols/events

replace go.putnami.dev/protocol/infra => ../../protocols/infra

replace go.putnami.dev/protocol/storage => ../../protocols/storage

replace go.putnami.dev/protocol/capabilities => ../../protocols/capabilities

replace go.putnami.dev/protocol/distribution => ../../protocols/distribution

replace go.putnami.dev/protocol/features => ../../protocols/features

replace go.putnami.dev/protocol/architecture => ../../protocols/architecture

replace go.putnami.dev/protocol/gomod => ../../protocols/gomod
