package cli

// ResultV1SchemaID is the $id of the version-1 result-envelope JSON schema
// (schemas/result.json). The drift test keeps it in lock-step with ResultV1.
const ResultV1SchemaID = "https://putnami.dev/schemas/putnami-cli-result.json"

// Status values of ResultV1 and ResultV2.
const (
	StatusSuccess = "success"
	StatusFailure = "failure"
)

// ResultV1 is the version-1 envelope of a command's --output=json document. It
// is a read-only shape: no CLI writes it, and this package builds and writes
// only ResultV2. It decodes a document recorded by a CLI build published before
// version 2, which carries no protocolVersion member. See doc/02-result-v2.md
// § Migrating from version 1.
type ResultV1 struct {
	// Command is the full command path, e.g. "build" or "cloud status".
	Command string `json:"command"`
	// Status is StatusSuccess or StatusFailure.
	Status string `json:"status"`
	// Data is the command-specific payload (a run summary, a list, …).
	Data any `json:"data,omitempty"`
	// Error describes the failure when Status is StatusFailure.
	Error *ResultError `json:"error,omitempty"`
	// ExitCode is the process exit code the command returns.
	ExitCode int `json:"exitCode"`
}

// ResultError is the error member of a failed ResultV1 or ResultV2.
type ResultError struct {
	// Code is the stable error class: "usage" | "auth" | "api" | "failure".
	Code string `json:"code"`
	// Message is the human-readable failure message.
	Message string `json:"message"`
	// Next is the suggested next command or doc link the user can run to
	// recover, or empty.
	Next string `json:"next,omitempty"`
}
