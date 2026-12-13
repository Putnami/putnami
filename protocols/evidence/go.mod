module go.putnami.dev/protocol/evidence

go 1.25.7

require (
	go.putnami.dev/protocol/codehost v0.0.0
	go.putnami.dev/protocol/diagnostic v0.0.0
	// features carries the verification observation a proof fragment holds;
	// its spectest binds the tests to the requirements they prove.
	go.putnami.dev/protocol/features v0.0.0
)

require go.putnami.dev/protocol/capabilities v0.0.0 // indirect

replace go.putnami.dev/protocol/capabilities => ../capabilities

replace go.putnami.dev/protocol/codehost => ../codehost

replace go.putnami.dev/protocol/diagnostic => ../diagnostic

replace go.putnami.dev/protocol/features => ../features
