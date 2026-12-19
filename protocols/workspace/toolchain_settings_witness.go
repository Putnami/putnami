// Toolchain-settings-witness exchange: how the core ASKS an extension what a
// toolchain's settings answer read, and how the extension ANSWERS. The
// reasoning is recorded in
// protocols/extension/doc/adr/the-extension-names-what-a-settings-answer-read.md.
//
// It is the probe's exchange (probe_transport.go) under another control
// command: `<exe> __putnami toolchain-settings-witness`, one JSON document in
// on stdin, one out on stdout, both capped at MaxProbeDocumentBytes. The core
// runs it with the environment the settings command ran with, in an empty
// directory of its own as the settings command ran, so the extension reads
// the same variables and the same working directory the toolchain read.

package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// ToolchainSettingsWitnessControlCommand is the control command that asks an
// extension for the witness of a settings answer, under ProbeControlVerb.
const ToolchainSettingsWitnessControlCommand = "toolchain-settings-witness"

// ToolchainSettingsWitnessProtocolVersion versions both documents.
const ToolchainSettingsWitnessProtocolVersion = 1

// maxToolchainSettingsWitnessParts bounds the files and the lookups of one
// answer.
const maxToolchainSettingsWitnessParts = 256

// ToolchainSettingsWitnessControlArgs is the argv tail that invokes the call.
func ToolchainSettingsWitnessControlArgs() []string {
	return []string{ProbeControlVerb, ToolchainSettingsWitnessControlCommand}
}

// IsToolchainSettingsWitnessInvocation reports whether args (without argv[0])
// name the toolchain-settings-witness control call.
func IsToolchainSettingsWitnessInvocation(args []string) bool {
	return len(args) == 2 && args[0] == ProbeControlVerb && args[1] == ToolchainSettingsWitnessControlCommand
}

// ToolchainSettingsWitnessRequest names one settings command: the toolchain
// reference of the manifest, the absolute path of the resolved executable,
// and the declared settings arguments.
type ToolchainSettingsWitnessRequest struct {
	Version    int      `json:"version"`
	Toolchain  string   `json:"toolchain"`
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
}

// ToolchainSettingsWitnessResult is the extension's answer.
//
// Answer is the trimmed standard output the extension got when it ran the
// same command: the core records nothing when it differs from its own.
// Holdable false says the witness cannot express what the answer read, and
// Reason says why. Files are absolute paths the answer read, present or not.
// Lookups are program names the toolchain looks up on PATH, or absolute
// paths it checks.
type ToolchainSettingsWitnessResult struct {
	Version  int      `json:"version"`
	Answer   string   `json:"answer"`
	Holdable bool     `json:"holdable"`
	Reason   string   `json:"reason,omitempty"`
	Files    []string `json:"files,omitempty"`
	Lookups  []string `json:"lookups,omitempty"`
}

// ToolchainSettingsWitnessFunc is an extension's answer to one request. An
// error writes nothing to stdout.
type ToolchainSettingsWitnessFunc func(ToolchainSettingsWitnessRequest) (ToolchainSettingsWitnessResult, error)

// ValidateToolchainSettingsWitnessRequest checks a request.
func ValidateToolchainSettingsWitnessRequest(r ToolchainSettingsWitnessRequest) error {
	switch {
	case r.Version != ToolchainSettingsWitnessProtocolVersion:
		return fmt.Errorf("version %d, want %d", r.Version, ToolchainSettingsWitnessProtocolVersion)
	case r.Toolchain == "":
		return errors.New("toolchain is empty")
	case !filepath.IsAbs(r.Executable):
		return fmt.Errorf("executable %q is not an absolute path", r.Executable)
	case len(r.Args) == 0:
		return errors.New("args are empty")
	}
	return nil
}

// ValidateToolchainSettingsWitnessResult checks a result: a holdable answer
// names only absolute files and non-empty lookups without a NUL, and an
// unholdable one says why.
func ValidateToolchainSettingsWitnessResult(r ToolchainSettingsWitnessResult) error {
	if r.Version != ToolchainSettingsWitnessProtocolVersion {
		return fmt.Errorf("version %d, want %d", r.Version, ToolchainSettingsWitnessProtocolVersion)
	}
	if !r.Holdable {
		if strings.TrimSpace(r.Reason) == "" {
			return errors.New("an answer that is not holdable gives no reason")
		}
		return nil
	}
	if len(r.Files)+len(r.Lookups) > maxToolchainSettingsWitnessParts {
		return fmt.Errorf("%d parts; the contract caps them at %d", len(r.Files)+len(r.Lookups), maxToolchainSettingsWitnessParts)
	}
	for _, file := range r.Files {
		if !filepath.IsAbs(file) || strings.ContainsRune(file, 0) {
			return fmt.Errorf("file %q is not an absolute path", file)
		}
	}
	for _, name := range r.Lookups {
		if name == "" || strings.ContainsRune(name, 0) {
			return fmt.Errorf("lookup %q is empty or holds a NUL", name)
		}
		if strings.ContainsRune(name, '/') && !filepath.IsAbs(name) {
			return fmt.Errorf("lookup %q is a relative path", name)
		}
	}
	return nil
}

// EncodeToolchainSettingsWitnessRequest writes one request document, stamped
// and validated.
func EncodeToolchainSettingsWitnessRequest(w io.Writer, request ToolchainSettingsWitnessRequest) error {
	request.Version = ToolchainSettingsWitnessProtocolVersion
	if err := ValidateToolchainSettingsWitnessRequest(request); err != nil {
		return fmt.Errorf("toolchain-settings-witness request rejected: %w", err)
	}
	return writeControlDocument(w, request, "toolchain-settings-witness request")
}

// DecodeToolchainSettingsWitnessResult reads and validates one result
// document from r.
func DecodeToolchainSettingsWitnessResult(r io.Reader) (ToolchainSettingsWitnessResult, error) {
	var result ToolchainSettingsWitnessResult
	if err := readControlDocument(r, &result, "toolchain-settings-witness result"); err != nil {
		return result, err
	}
	if err := ValidateToolchainSettingsWitnessResult(result); err != nil {
		return result, fmt.Errorf("toolchain-settings-witness result rejected: %w", err)
	}
	return result, nil
}

// ServeToolchainSettingsWitness is the extension side. It reports
// handled=false when args do not name the call. It reads and validates the
// request, and validates the answer before a byte reaches stdout.
func ServeToolchainSettingsWitness(args []string, stdin io.Reader, stdout io.Writer, answer ToolchainSettingsWitnessFunc) (bool, error) {
	if !IsToolchainSettingsWitnessInvocation(args) {
		return false, nil
	}
	if answer == nil {
		return true, errors.New("workspace: toolchain-settings-witness invoked with no answer function")
	}
	var request ToolchainSettingsWitnessRequest
	if err := readControlDocument(stdin, &request, "toolchain-settings-witness request"); err != nil {
		return true, err
	}
	if err := ValidateToolchainSettingsWitnessRequest(request); err != nil {
		return true, fmt.Errorf("toolchain-settings-witness request rejected: %w", err)
	}
	result, err := answer(request)
	if err != nil {
		return true, err
	}
	result.Version = ToolchainSettingsWitnessProtocolVersion
	if err := ValidateToolchainSettingsWitnessResult(result); err != nil {
		return true, fmt.Errorf("toolchain-settings-witness answer rejected: %w", err)
	}
	return true, writeControlDocument(stdout, result, "toolchain-settings-witness result")
}

// readControlDocument strict-reads one bounded JSON document into v: an
// unknown member is an error, as is a second document.
func readControlDocument(r io.Reader, v any, what string) error {
	data, err := decodeControlDocument(r, what)
	if err != nil {
		return err
	}
	if err := decodeStrictControlDocument(data, v); err != nil {
		return fmt.Errorf("parse %s: %w", what, err)
	}
	return nil
}

// writeControlDocument writes v as one bounded JSON document and a newline.
func writeControlDocument(w io.Writer, v any, what string) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", what, err)
	}
	if len(data) > MaxProbeDocumentBytes {
		return fmt.Errorf("%s is %d bytes; the contract caps it at %d", what, len(data), MaxProbeDocumentBytes)
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write %s: %w", what, err)
	}
	return nil
}
