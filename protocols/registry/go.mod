module go.putnami.dev/protocol/registry

go 1.25.7

require (
	go.putnami.dev/protocol/diagnostic v0.0.0
	go.putnami.dev/protocol/distribution v0.0.0
	go.putnami.dev/protocol/extension v0.0.0
	// features is TEST-ONLY: spectest binds the conformance tests to the
	// requirements of registry/credential-seam-contract.
	go.putnami.dev/protocol/features v0.0.0
	go.putnami.dev/protocol/runtime v0.0.0
)

require (
	go.putnami.dev/protocol/cli v0.0.0 // indirect
	go.putnami.dev/protocol/workspace v0.0.0 // indirect
)

replace go.putnami.dev/protocol/capabilities => ../capabilities

replace go.putnami.dev/protocol/cli => ../cli

replace go.putnami.dev/protocol/diagnostic => ../diagnostic

replace go.putnami.dev/protocol/distribution => ../distribution

replace go.putnami.dev/protocol/extension => ../extension

replace go.putnami.dev/protocol/features => ../features

replace go.putnami.dev/protocol/runtime => ../runtime

// The v0.1 series predates the open-source cut: its sources will not exist in
// the public repository, whose history starts at the v0.2.0 initial commit.
// The range starts at the -0 prerelease floor so the v0.1.x-<sha> candidate
// versions are covered too (a prerelease sorts below its release).
retract [v0.1.0-0, v0.1.99999] // Pre-open-source builds; public history starts at v0.2.0.

replace go.putnami.dev/protocol/workspace => ../workspace
