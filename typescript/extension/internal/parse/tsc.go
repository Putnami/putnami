package parse

import (
	"regexp"
	"strconv"
	"strings"
)

// TscDiagnostic represents a single TypeScript compiler diagnostic.
type TscDiagnostic struct {
	File     string `json:"file,omitempty"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message"`
	Category string `json:"category"` // error, warning, info
}

var tscLineRe = regexp.MustCompile(`^(.+)\((\d+),(\d+)\): (error|warning|info) (TS\d+): (.+)$`)
var tscNoLocRe = regexp.MustCompile(`^(error|warning|info) (TS\d+): (.+)$`)

// ParseTscOutput parses tsc command-line output into diagnostics.
// Supports two formats:
//   - file(line,col): category TScode: message
//   - category TScode: message (locationless errors)
//
// A diagnostic can span several lines: tsc prints the chain of its message,
// such as why two types are incompatible, on the indented lines that follow
// it. Those lines join the message, one per line and with their nesting, so a
// report shows the whole explanation and not its first sentence alone.
func ParseTscOutput(output string) []TscDiagnostic {
	var diagnostics []TscDiagnostic
	// continued is whether the previous line belongs to the last diagnostic,
	// so an indented line after it continues its message.
	continued := false

	for _, raw := range strings.Split(output, "\n") {
		raw = strings.TrimRight(raw, "\r")
		line := strings.TrimSpace(raw)
		if match := tscLineRe.FindStringSubmatch(line); match != nil {
			lineNum, _ := strconv.Atoi(match[2])
			colNum, _ := strconv.Atoi(match[3])

			diagnostics = append(diagnostics, TscDiagnostic{
				File:     match[1],
				Line:     lineNum,
				Column:   colNum,
				Category: match[4],
				Code:     match[5],
				Message:  strings.TrimSpace(match[6]),
			})
			continued = true
		} else if match := tscNoLocRe.FindStringSubmatch(line); match != nil {
			diagnostics = append(diagnostics, TscDiagnostic{
				Category: match[1],
				Code:     match[2],
				Message:  strings.TrimSpace(match[3]),
			})
			continued = true
		} else if continued && line != "" && raw != line && (raw[0] == ' ' || raw[0] == '\t') {
			// tsc indents the chain two spaces per level; dropping the first
			// level keeps the nesting, which tells overloads apart.
			last := &diagnostics[len(diagnostics)-1]
			last.Message += "\n" + strings.TrimRight(strings.TrimPrefix(raw, "  "), " \t")
		} else {
			continued = false
		}
	}

	return diagnostics
}
