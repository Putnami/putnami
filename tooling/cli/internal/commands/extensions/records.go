package extensions

import (
	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
)

// ActionRecords collects the outcome records of a structured install or
// update, in the order the command reports them. A nil collector records
// nothing.
type ActionRecords struct {
	entries  []artifactActionEntry
	warnings []protocolcli.WorkspaceWarning
	// written runs once the result is written: what a command records only
	// after it reported its warnings.
	written []func()
}

// afterResult runs fn once the structured result that carries this
// collector's warnings is written, or at once without a collector, whose
// warnings already went to stderr. A command that fails writes no result, so
// fn never runs for it.
func (r *ActionRecords) afterResult(fn func()) {
	if r == nil {
		fn()
		return
	}
	r.written = append(r.written, fn)
}

// warn adds a warning the result reports under workspaceWarnings. A nil
// collector drops it.
func (r *ActionRecords) warn(code, message string) {
	if r == nil {
		return
	}
	r.warnings = append(r.warnings, protocolcli.WorkspaceWarning{Code: code, Message: message})
}

func (r *ActionRecords) add(entry artifactActionEntry) {
	if r == nil {
		return
	}
	r.entries = append(r.entries, entry)
}

// WithActionRecords runs run with a collector under a structured outputFormat
// (--output=json|jsonl) and, once run succeeds, writes the collected records as
// the result of command (shared.RecordsData). A failed run writes nothing, so
// the dispatcher's failure result is the only document on stdout. Outside a
// structured format run receives a nil collector and nothing is written.
func WithActionRecords(outputFormat, command string, run func(records *ActionRecords) error) error {
	if !protocolcli.OutputMode(outputFormat).IsStructured() {
		return run(nil)
	}
	records := &ActionRecords{}
	if err := run(records); err != nil {
		return err
	}
	if err := shared.WriteResult(outputFormat, command, shared.RecordsData(records.entries), records.warnings); err != nil {
		return err
	}
	for _, fn := range records.written {
		fn()
	}
	return nil
}
