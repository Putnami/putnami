// Root-impact transport: how the core ASKS an extension which projects a
// changed root file reaches and how the extension ANSWERS.
//
// root_impact.go fixes the shapes; this file fixes the exchange. It is the
// probe's exchange (probe_transport.go) under another control command:
//
//   - ONE reserved control invocation, `<exe> __putnami root-impact`, in the
//     namespace every core-initiated control call shares, so no task an
//     extension declares can shadow it.
//   - ONE JSON document in on stdin, ONE out on stdout, and stdout carries
//     nothing else. Human output belongs on stderr.
//   - BOUNDED. Both directions are capped at MaxProbeDocumentBytes.
//
// The core runs the executable with the workspace root as its working
// directory and the probe's timeout.

package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	diag "go.putnami.dev/protocol/diagnostic"
)

// RootImpactControlCommand is the control command that asks an extension to
// say which projects a changed root file reaches, under ProbeControlVerb.
const RootImpactControlCommand = "root-impact"

// RootImpactControlArgs is the argv tail that invokes an extension's
// root-impact comparison. Callers spawn `<executable>` with exactly these arguments.
func RootImpactControlArgs() []string {
	return []string{ProbeControlVerb, RootImpactControlCommand}
}

// IsRootImpactInvocation reports whether args (the executable's arguments,
// excluding argv[0]) name the reserved root-impact control call.
func IsRootImpactInvocation(args []string) bool {
	return len(args) == 2 && args[0] == ProbeControlVerb && args[1] == RootImpactControlCommand
}

// RootImpactFunc is an extension's answer to one request. Returning an
// error means the extension could not answer; ServeRootImpact then writes
// NOTHING to stdout, so the core sees "no result document" rather than a
// partial answer it might key a task on. A change the extension cannot
// attribute is not such an error: it answers it as the file's Unattributed.
type RootImpactFunc func(RootImpactRequest) (RootImpactResult, error)

// EncodeRootImpactRequest writes one request document. It is the core side
// of the exchange: it stamps the protocol version and validates the request
// before a byte is written, so a request the extension would reject is
// reported at its source. The files keep the caller's order, which the
// answer follows.
func EncodeRootImpactRequest(w io.Writer, request RootImpactRequest) error {
	request.Version = RootImpactProtocolVersion
	if diags := ValidateRootImpactRequest(&request); diag.HasErrors(diags) {
		return fmt.Errorf("root-impact request rejected by the v%d contract: %s",
			RootImpactProtocolVersion, formatProbeDiagnostics(diags))
	}
	data, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode root-impact request: %w", err)
	}
	if len(data) > MaxProbeDocumentBytes {
		return fmt.Errorf("root-impact request is %d bytes; the contract caps it at %d", len(data), MaxProbeDocumentBytes)
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write root-impact request: %w", err)
	}
	return nil
}

// DecodeRootImpactDocument reads exactly one bounded JSON document from r,
// with the rules of DecodeProbeDocument: trailing data and an empty or
// oversized document are errors.
func DecodeRootImpactDocument(r io.Reader) ([]byte, error) {
	return decodeControlDocument(r, "root-impact document")
}

// ServeRootImpact is the extension side of the exchange.
//
// It reports handled=false when args do not name the root-impact control
// call, so an extension binary can call it before its ordinary subcommand
// dispatch, as it calls ServeProbe. When it handles the call, the request is
// strict-parsed and validated first: an extension must never answer a
// question it could not fully read. The answer function receives a copy of
// the request.
//
// The answer is attributed, then validated on its own and against the
// request BEFORE a byte reaches stdout, so an answer the core would reject is
// reported to the extension author here. On any error stdout stays empty.
func ServeRootImpact(args []string, stdin io.Reader, stdout io.Writer, answer RootImpactFunc) (bool, error) {
	if !IsRootImpactInvocation(args) {
		return false, nil
	}
	if answer == nil {
		return true, errors.New("workspace: root-impact invoked with no answer function")
	}

	data, err := DecodeRootImpactDocument(stdin)
	if err != nil {
		return true, err
	}
	request, diags := ParseAndValidateRootImpactRequest(data)
	if diag.HasErrors(diags) {
		return true, fmt.Errorf("root-impact request rejected: %s", formatProbeDiagnostics(diags))
	}

	result, err := answer(cloneRootImpactRequest(*request))
	if err != nil {
		return true, err
	}
	result.Version = RootImpactProtocolVersion
	if result.Extension == "" {
		result.Extension = request.Extension
	}
	diags = append(ValidateRootImpactResult(&result), ValidateRootImpactAnswer(request, &result)...)
	if diag.HasErrors(diags) {
		return true, fmt.Errorf("root-impact answer rejected by the v%d contract: %s",
			RootImpactProtocolVersion, formatProbeDiagnostics(diags))
	}

	encoded, err := json.Marshal(result)
	if err != nil {
		return true, fmt.Errorf("encode root-impact result: %w", err)
	}
	if len(encoded) > MaxProbeDocumentBytes {
		return true, fmt.Errorf("root-impact result is %d bytes; the contract caps it at %d",
			len(encoded), MaxProbeDocumentBytes)
	}
	if _, err := stdout.Write(append(encoded, '\n')); err != nil {
		return true, fmt.Errorf("write root-impact result: %w", err)
	}
	return true, nil
}
