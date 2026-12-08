package features

import (
	"fmt"
	"sort"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
)

// A native spec reads in two minutes: SpecWordLimit bounds the words of its
// outcomes, non-goals and requirement texts. The specs that were longer when
// the bound arrived are listed, each with a ceiling, in one committed
// workspace-root allowance, each with its current count as its ceiling. A
// listed spec cannot grow: it may not exceed its ceiling, a ceiling must
// equal the spec's count, so a shortened spec lowers it, and an entry whose
// spec fits the bound, or no longer exists, is an error until it is removed.
// Adding an entry or raising a ceiling is a reviewed edit of the file.

const (
	// SpecWordLimit is the most words a native spec may hold without an
	// allowance entry.
	SpecWordLimit = 500
	// SpecLengthAllowanceFilename is the workspace-root file that lists the
	// specs allowed over SpecWordLimit.
	SpecLengthAllowanceFilename = "specs.length-allowance.json"
	// SpecLengthAllowanceProtocolVersion selects the allowance wire contract.
	SpecLengthAllowanceProtocolVersion = 1
	// SpecLengthAllowanceSchemaURL is the published JSON schema for the file.
	SpecLengthAllowanceSchemaURL = "https://putnami.dev/schemas/putnami-spec-length-allowance.json"
	// specLengthAllowanceMaxEntries bounds one committed allowance.
	specLengthAllowanceMaxEntries = 4096
)

// SpecLengthAllowance lists the native specs allowed over SpecWordLimit, by
// workspace-relative path, each with the most words it may hold.
type SpecLengthAllowance struct {
	// Schema identifies the JSON Schema used to author the allowance.
	Schema string `json:"$schema,omitempty"`
	// ProtocolVersion selects the exact allowance wire contract version.
	ProtocolVersion int `json:"protocolVersion"`
	// Specs maps a spec path to its word ceiling.
	Specs map[string]int `json:"specs"`
}

// SpecWords counts the words of a spec: the runs of non-space characters of
// its outcomes, non-goals and requirement texts. Identifiers, the feature
// reference and decision links are not prose and do not count.
func SpecWords(spec *Spec) int {
	if spec == nil {
		return 0
	}
	words := 0
	for _, statement := range spec.Outcomes {
		words += len(strings.Fields(statement))
	}
	for _, statement := range spec.NonGoals {
		words += len(strings.Fields(statement))
	}
	for _, requirement := range spec.Requirements {
		for _, sentence := range requirement.Text {
			words += len(strings.Fields(sentence))
		}
	}
	return words
}

// ParseSpecLengthAllowance strictly parses and validates one allowance.
func ParseSpecLengthAllowance(data []byte) (*SpecLengthAllowance, []diag.Diagnostic) {
	if err := requireExactProtocolVersion(data, SpecLengthAllowanceProtocolVersion); err != nil {
		return nil, []diag.Diagnostic{versionOrParseDiagnostic(err)}
	}
	var allowance SpecLengthAllowance
	if err := decodeStrictJSON(data, &allowance); err != nil {
		return nil, []diag.Diagnostic{parseDiagnostic(err)}
	}
	if err := rejectExplicitNulls(data); err != nil {
		return nil, []diag.Diagnostic{parseDiagnostic(err)}
	}
	if diagnostics := ValidateSpecLengthAllowance(&allowance); diag.HasErrors(diagnostics) {
		return nil, diagnostics
	}
	return &allowance, nil
}

// ValidateSpecLengthAllowance validates one allowance in isolation: each
// entry names a canonical spec path and a ceiling above SpecWordLimit.
func ValidateSpecLengthAllowance(input *SpecLengthAllowance) []diag.Diagnostic {
	if input == nil {
		return []diag.Diagnostic{diag.Errorf(ErrorCodeParseError, "", "spec length allowance is nil")}
	}
	var diagnostics []diag.Diagnostic
	if input.ProtocolVersion != SpecLengthAllowanceProtocolVersion {
		diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidProtocolVersion, "protocolVersion",
			"protocolVersion %d is not supported (want %d)", input.ProtocolVersion, SpecLengthAllowanceProtocolVersion))
	}
	if input.Specs == nil {
		diagnostics = append(diagnostics, diag.Errorf(ErrorCodeParseError, "specs", "specs is required and must be an object"))
	}
	if len(input.Specs) > specLengthAllowanceMaxEntries {
		diagnostics = append(diagnostics, diag.Errorf(ErrorCodeParseError, "specs", "specs must hold at most %d entries", specLengthAllowanceMaxEntries))
	}
	for _, specPath := range sortedKeys(input.Specs) {
		field := "specs." + specPath
		if !specSourcePattern.MatchString(specPath) {
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeInvalidPath, field, "an allowance entry must name a canonical specs/<name>.json path"))
		}
		if ceiling := input.Specs[specPath]; ceiling <= SpecWordLimit {
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeSpecTooLong, field, "an allowance ceiling must exceed %d words, not %d", SpecWordLimit, ceiling))
		}
	}
	sortDiagnostics(diagnostics)
	return diagnostics
}

// MarshalSpecLengthAllowance encodes the canonical wire form of an allowance,
// with the published schema URL stamped and its entries in path order.
func MarshalSpecLengthAllowance(allowance *SpecLengthAllowance) ([]byte, error) {
	if allowance == nil {
		return nil, fmt.Errorf("spec length allowance is nil")
	}
	out := *allowance
	out.Schema = SpecLengthAllowanceSchemaURL
	if out.Specs == nil {
		out.Specs = map[string]int{}
	}
	return marshalCanonical(&out)
}

// ValidateSpecLengths refuses each native spec over SpecWordLimit that the
// allowance does not list, or whose count differs from the ceiling its entry
// records, and
// each entry whose spec fits the limit or is not among the sources. A nil
// allowance lists nothing. External specs are read from formats Putnami does
// not author and are not bounded here. Every finding names the spec path, so
// a caller attributes it to the project that owns that path.
func ValidateSpecLengths(specSources []SpecSource, allowance *SpecLengthAllowance) []diag.Diagnostic {
	var listed map[string]int
	if allowance != nil {
		listed = allowance.Specs
	}
	native := make(map[string]bool, len(specSources))
	var diagnostics []diag.Diagnostic
	for _, source := range specSources {
		if source.External || source.Spec == nil {
			continue
		}
		native[source.Path] = true
		words := SpecWords(source.Spec)
		ceiling, isListed := listed[source.Path]
		switch {
		case words <= SpecWordLimit && isListed:
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeSpecTooLong, source.Path,
				"spec holds %d words, within the %d-word limit; remove its entry from %s", words, SpecWordLimit, SpecLengthAllowanceFilename))
		case words <= SpecWordLimit:
		case !isListed:
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeSpecTooLong, source.Path,
				"spec holds %d words, over the %d-word limit; keep its outcomes, acceptance examples and budgets, and move the rest to the code", words, SpecWordLimit))
		case words > ceiling:
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeSpecTooLong, source.Path,
				"spec holds %d words, over the %d its entry in %s allows; a listed spec cannot grow", words, ceiling, SpecLengthAllowanceFilename))
		case words < ceiling:
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeSpecTooLong, source.Path,
				"spec holds %d words, under the %d its entry in %s records; lower the entry to %d so the spec cannot grow back", words, ceiling, SpecLengthAllowanceFilename, words))
		}
	}
	for _, specPath := range sortedKeys(listed) {
		if !native[specPath] {
			diagnostics = append(diagnostics, diag.Errorf(ErrorCodeSpecTooLong, specPath,
				"no native spec is at this path; remove its entry from %s", SpecLengthAllowanceFilename))
		}
	}
	sort.SliceStable(diagnostics, func(i, j int) bool { return diagnostics[i].Field < diagnostics[j].Field })
	return diagnostics
}
