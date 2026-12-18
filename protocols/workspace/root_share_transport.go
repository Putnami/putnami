// Root-share transport: how the core ASKS an extension for the digest of each
// project's share of a root file and how the extension ANSWERS.
//
// root_share.go fixes the shapes; this file fixes the exchange. It is the
// probe's exchange (probe_transport.go) under another control command:
//
//   - ONE reserved control invocation, `<exe> __putnami root-share`, in the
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

// RootShareControlCommand is the control command that asks an extension for
// the digest of each project's share of a root file, under ProbeControlVerb.
const RootShareControlCommand = "root-share"

// RootShareControlArgs is the argv tail that invokes an extension's
// root-share digest. Callers spawn `<executable>` with exactly these arguments.
func RootShareControlArgs() []string {
	return []string{ProbeControlVerb, RootShareControlCommand}
}

// IsRootShareInvocation reports whether args (the executable's arguments,
// excluding argv[0]) name the reserved root-share control call.
func IsRootShareInvocation(args []string) bool {
	return len(args) == 2 && args[0] == ProbeControlVerb && args[1] == RootShareControlCommand
}

// RootShareFunc is an extension's answer to one request. Returning an error
// means the extension could not answer; ServeRootShare then writes NOTHING to
// stdout, so the core sees "no result document" rather than a partial answer
// it might key a task on. A file or a project the extension cannot share out
// is not such an error: it answers it as the file's or the share's
// Unattributed.
type RootShareFunc func(RootShareRequest) (RootShareResult, error)

// EncodeRootShareRequest writes one request document. It is the core side of
// the exchange: it stamps the protocol version and validates the request
// before a byte is written, so a request the extension would reject is
// reported at its source. The files keep the caller's order, which the answer
// follows.
func EncodeRootShareRequest(w io.Writer, request RootShareRequest) error {
	request.Version = RootShareProtocolVersion
	if diags := ValidateRootShareRequest(&request); diag.HasErrors(diags) {
		return fmt.Errorf("root-share request rejected by the v%d contract: %s",
			RootShareProtocolVersion, formatProbeDiagnostics(diags))
	}
	data, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode root-share request: %w", err)
	}
	if len(data) > MaxProbeDocumentBytes {
		return fmt.Errorf("root-share request is %d bytes; the contract caps it at %d", len(data), MaxProbeDocumentBytes)
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write root-share request: %w", err)
	}
	return nil
}

// DecodeRootShareDocument reads exactly one bounded JSON document from r,
// with the rules of DecodeProbeDocument: trailing data and an empty or
// oversized document are errors.
func DecodeRootShareDocument(r io.Reader) ([]byte, error) {
	return decodeControlDocument(r, "root-share document")
}

// ServeRootShare is the extension side of the exchange.
//
// It reports handled=false when args do not name the root-share control call,
// so an extension binary can call it before its ordinary subcommand dispatch,
// as it calls ServeProbe. When it handles the call, the request is
// strict-parsed and validated first: an extension must never answer a
// question it could not fully read. The answer function receives a copy of
// the request.
//
// The answer is attributed, then validated on its own and against the
// request BEFORE a byte reaches stdout, so an answer the core would reject is
// reported to the extension author here. On any error stdout stays empty.
func ServeRootShare(args []string, stdin io.Reader, stdout io.Writer, answer RootShareFunc) (bool, error) {
	if !IsRootShareInvocation(args) {
		return false, nil
	}
	if answer == nil {
		return true, errors.New("workspace: root-share invoked with no answer function")
	}

	data, err := DecodeRootShareDocument(stdin)
	if err != nil {
		return true, err
	}
	request, diags := ParseAndValidateRootShareRequest(data)
	if diag.HasErrors(diags) {
		return true, fmt.Errorf("root-share request rejected: %s", formatProbeDiagnostics(diags))
	}

	result, err := answer(cloneRootShareRequest(*request))
	if err != nil {
		return true, err
	}
	result.Version = RootShareProtocolVersion
	if result.Extension == "" {
		result.Extension = request.Extension
	}
	diags = append(ValidateRootShareResult(&result), ValidateRootShareAnswer(request, &result)...)
	if diag.HasErrors(diags) {
		return true, fmt.Errorf("root-share answer rejected by the v%d contract: %s",
			RootShareProtocolVersion, formatProbeDiagnostics(diags))
	}

	encoded, err := json.Marshal(result)
	if err != nil {
		return true, fmt.Errorf("encode root-share result: %w", err)
	}
	if len(encoded) > MaxProbeDocumentBytes {
		return true, fmt.Errorf("root-share result is %d bytes; the contract caps it at %d",
			len(encoded), MaxProbeDocumentBytes)
	}
	if _, err := stdout.Write(append(encoded, '\n')); err != nil {
		return true, fmt.Errorf("write root-share result: %w", err)
	}
	return true, nil
}
