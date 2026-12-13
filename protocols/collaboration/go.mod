module go.putnami.dev/protocol/collaboration

go 1.25.7

require (
	go.putnami.dev/protocol/diagnostic v0.0.0
	go.putnami.dev/protocol/extension v0.0.0
	// features is TEST-ONLY: spectest binds the conformance tests to the
	// requirements of collaboration/provider-contract.
	go.putnami.dev/protocol/features v0.0.0
	// job is TEST-ONLY: it pins the provider request's Selection against the
	// job context's (drift_test.go).
	go.putnami.dev/protocol/job v0.0.0
)

require (
	go.putnami.dev/protocol/cli v0.0.0 // indirect
	go.putnami.dev/protocol/workspace v0.0.0 // indirect
)

replace go.putnami.dev/protocol/capabilities => ../capabilities

replace go.putnami.dev/protocol/cli => ../cli

replace go.putnami.dev/protocol/diagnostic => ../diagnostic

replace go.putnami.dev/protocol/extension => ../extension

replace go.putnami.dev/protocol/features => ../features

replace go.putnami.dev/protocol/job => ../job

replace go.putnami.dev/protocol/workspace => ../workspace
