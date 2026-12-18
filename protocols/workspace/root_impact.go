// Root-impact protocol v1.
//
// A provider's probe may list a file at the workspace root in a project's
// watchedFiles, such as a lockfile every package of the workspace resolves
// from. Core does not read such a file, so a change to it reaches every
// project that watches it. An extension that lists the file in its workspace
// adapter's rootImpact compares it instead: core sends the file's bytes at the
// diff base and the projects the extension watches it for, and the extension
// answers which of them read a changed part, reading the file as it stands in
// the working directory. When it cannot say, it answers why, and core keeps
// every project.
//
// The answer is a function of the request and the tree alone: it never
// depends on the environment, the time or the machine. The core runs the
// executable with the workspace root as its working directory and the probe's
// timeout.

package workspace

import (
	"fmt"
	"slices"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
)

// RootImpactProtocolVersion is the wire version of RootImpactRequest and
// RootImpactResult. Like the probe's, it travels in the payload, and a
// mismatch is rejected rather than guessed at.
const RootImpactProtocolVersion = 1

// maxRootImpactReasonBytes bounds the reason of an unattributed answer.
const maxRootImpactReasonBytes = 4096

// RootImpactRequest is the core's question to one extension: which of the
// projects it watches each changed root file for read a changed part.
type RootImpactRequest struct {
	// Version is RootImpactProtocolVersion.
	Version int `json:"version"`
	// Extension is the asked extension's name, echoed back in the result so a
	// misrouted answer is detectable.
	Extension string `json:"extension"`
	// Files are the changed root files, sorted by path, each asked once. At
	// least one.
	Files []RootImpactQuery `json:"files"`
}

// RootImpactQuery is one changed root file.
type RootImpactQuery struct {
	// Path is the file's name at the workspace root: one clean path segment.
	Path string `json:"path"`
	// Base is the file's bytes at the diff base. Empty when BaseAbsent is set,
	// or when the file was empty there.
	Base []byte `json:"base,omitempty"`
	// BaseAbsent is true when the file did not exist at the diff base. The
	// file as it stands in the working directory is the other side: it may be
	// absent too, when the change deleted it.
	BaseAbsent bool `json:"baseAbsent,omitempty"`
	// Projects are the directories, relative to the workspace root, of the
	// projects the extension watches the file for: "." for the root,
	// otherwise a clean relative slash path. Sorted, each named once, at
	// least one.
	Projects []string `json:"projects"`
}

// RootImpactResult is one extension's answer: one RootImpactAnswer per asked
// file, in request order.
type RootImpactResult struct {
	// Version is RootImpactProtocolVersion.
	Version int `json:"version"`
	// Extension is the answering extension's name.
	Extension string `json:"extension"`
	// Files answer the request's files, in request order.
	Files []RootImpactAnswer `json:"files"`
}

// RootImpactAnswer is the answer for one file: either the asked projects that
// read a changed part, or why the extension cannot attribute the change.
type RootImpactAnswer struct {
	// Path is the asked file's path, echoed back.
	Path string `json:"path"`
	// Projects are the asked projects that read a changed part of the file:
	// sorted, each named once. Empty when the change reaches none of them.
	Projects []string `json:"projects,omitempty"`
	// Unattributed says why the extension cannot attribute the change, such
	// as a file it cannot parse or a member it does not know. Core then keeps
	// every asked project. An unattributed answer names no project. At most
	// 4096 bytes.
	Unattributed string `json:"unattributed,omitempty"`
}

// cloneRootImpactRequest returns a deep copy, so an answer function that edits
// its request cannot change the request its answer is checked against.
func cloneRootImpactRequest(r RootImpactRequest) RootImpactRequest {
	r.Files = slices.Clone(r.Files)
	for i := range r.Files {
		r.Files[i].Base = slices.Clone(r.Files[i].Base)
		r.Files[i].Projects = slices.Clone(r.Files[i].Projects)
	}
	return r
}

// ParseRootImpactRequest strict-decodes a root-impact request.
func ParseRootImpactRequest(data []byte) (*RootImpactRequest, []diag.Diagnostic) {
	var r RootImpactRequest
	if err := decodeStrictControlDocument(data, &r); err != nil {
		return nil, []diag.Diagnostic{
			diag.Errorf("parse-error", "", "failed to parse root-impact request: %v", err),
		}
	}
	return &r, nil
}

// ValidateRootImpactRequest checks the request's structural invariants.
// Diagnostics follow member order and files in wire order, so one request
// produces one report.
func ValidateRootImpactRequest(r *RootImpactRequest) []diag.Diagnostic {
	if r == nil {
		return []diag.Diagnostic{diag.Errorf("nil-request", "", "root-impact request is nil")}
	}
	var diags []diag.Diagnostic
	if r.Version != RootImpactProtocolVersion {
		diags = append(diags, diag.Errorf("invalid-root-impact-version", "version",
			"root-impact request version %d is not supported (want %d)", r.Version, RootImpactProtocolVersion))
	}
	if strings.TrimSpace(r.Extension) == "" {
		diags = append(diags, diag.Errorf("required-field", "extension",
			"root-impact request must name the asked extension"))
	}
	if len(r.Files) == 0 {
		diags = append(diags, diag.Errorf("required-field", "files",
			"root-impact request must ask about at least one file"))
	}
	for i, file := range r.Files {
		field := fmt.Sprintf("files[%d]", i)
		diags = append(diags, validateRootFilePath(field+".path", file.Path)...)
		if i > 0 && validRootFilePath(file.Path) && validRootFilePath(r.Files[i-1].Path) {
			switch previous := r.Files[i-1].Path; {
			case previous == file.Path:
				diags = append(diags, diag.Errorf("duplicate-value", field+".path",
					"file %q is asked more than once", file.Path))
			case previous > file.Path:
				diags = append(diags, diag.Errorf("invalid-order", field+".path",
					"file %q is asked after %q; files are sorted by path", file.Path, previous))
			}
		}
		if file.BaseAbsent && len(file.Base) != 0 {
			diags = append(diags, diag.Errorf("conflicting-field", field+".base",
				"file %q carries base bytes and baseAbsent; a file absent at the base has no bytes there", file.Path))
		}
		if len(file.Projects) == 0 {
			diags = append(diags, diag.Errorf("required-field", field+".projects",
				"file %q must name at least one project the extension watches it for", file.Path))
		}
		diags = append(diags, validateRootImpactProjects(field+".projects", file.Projects)...)
	}
	return diags
}

// ParseAndValidateRootImpactRequest combines strict parsing and validation.
func ParseAndValidateRootImpactRequest(data []byte) (*RootImpactRequest, []diag.Diagnostic) {
	r, diags := ParseRootImpactRequest(data)
	if diag.HasErrors(diags) {
		return nil, diags
	}
	return r, append(diags, ValidateRootImpactRequest(r)...)
}

// ParseRootImpactResult strict-decodes a root-impact result.
func ParseRootImpactResult(data []byte) (*RootImpactResult, []diag.Diagnostic) {
	var r RootImpactResult
	if err := decodeStrictControlDocument(data, &r); err != nil {
		return nil, []diag.Diagnostic{
			diag.Errorf("parse-error", "", "failed to parse root-impact result: %v", err),
		}
	}
	return &r, nil
}

// ValidateRootImpactResult checks a result on its own: the version, the
// attribution, and each answer's grammar. An answer carries either a reason
// and no project, or sorted unique project directories.
// ValidateRootImpactAnswer checks the result against the request it answers;
// a consumer runs both. Diagnostics come out in answer order.
func ValidateRootImpactResult(r *RootImpactResult) []diag.Diagnostic {
	if r == nil {
		return []diag.Diagnostic{diag.Errorf("nil-result", "", "root-impact result is nil")}
	}
	var diags []diag.Diagnostic
	if r.Version != RootImpactProtocolVersion {
		diags = append(diags, diag.Errorf("invalid-root-impact-version", "version",
			"root-impact result version %d is not supported (want %d)", r.Version, RootImpactProtocolVersion))
	}
	if strings.TrimSpace(r.Extension) == "" {
		diags = append(diags, diag.Errorf("required-field", "extension",
			"root-impact result must name the answering extension"))
	}
	if len(r.Files) == 0 {
		diags = append(diags, diag.Errorf("required-field", "files",
			"root-impact result must answer at least one file"))
	}
	for i, answer := range r.Files {
		field := fmt.Sprintf("files[%d]", i)
		diags = append(diags, validateRootFilePath(field+".path", answer.Path)...)
		if answer.Unattributed != "" {
			switch {
			case strings.TrimSpace(answer.Unattributed) == "":
				diags = append(diags, diag.Errorf("required-field", field+".unattributed",
					"file %q unattributed answer must say why", answer.Path))
			case len(answer.Unattributed) > maxRootImpactReasonBytes:
				diags = append(diags, diag.Errorf("limit-exceeded", field+".unattributed",
					"file %q reason is %d bytes; at most %d are allowed",
					answer.Path, len(answer.Unattributed), maxRootImpactReasonBytes))
			}
			if len(answer.Projects) != 0 {
				diags = append(diags, diag.Errorf("conflicting-field", field,
					"file %q answer is unattributed and names projects; an unattributed answer names none", answer.Path))
			}
			continue
		}
		diags = append(diags, validateRootImpactProjects(field+".projects", answer.Projects)...)
	}
	return diags
}

// ParseAndValidateRootImpactResult combines strict parsing and standalone
// validation.
func ParseAndValidateRootImpactResult(data []byte) (*RootImpactResult, []diag.Diagnostic) {
	r, diags := ParseRootImpactResult(data)
	if diag.HasErrors(diags) {
		return nil, diags
	}
	return r, append(diags, ValidateRootImpactResult(r)...)
}

// ValidateRootImpactAnswer checks result as the answer to request: it is
// attributed to the asked extension, it answers every asked file in request
// order, and each answer names only projects its file was asked for.
//
// It checks only the relation between the two documents and expects each to
// have passed its own validation. Diagnostics come out in file order.
func ValidateRootImpactAnswer(request *RootImpactRequest, result *RootImpactResult) []diag.Diagnostic {
	if request == nil {
		return []diag.Diagnostic{diag.Errorf("nil-request", "", "root-impact request is nil")}
	}
	if result == nil {
		return []diag.Diagnostic{diag.Errorf("nil-result", "", "root-impact result is nil")}
	}
	var diags []diag.Diagnostic
	if result.Extension != request.Extension {
		diags = append(diags, diag.Errorf("invalid-value", "extension",
			"answer is attributed to extension %q; the request asked %q", result.Extension, request.Extension))
	}
	if len(result.Files) != len(request.Files) {
		diags = append(diags, diag.Errorf("invalid-value", "files",
			"answer carries %d files; the request asks %d, each answered in request order",
			len(result.Files), len(request.Files)))
	}
	for i := range min(len(result.Files), len(request.Files)) {
		asked, answer := request.Files[i], result.Files[i]
		field := fmt.Sprintf("files[%d]", i)
		if answer.Path != asked.Path {
			diags = append(diags, diag.Errorf("invalid-value", field+".path",
				"answer %d is for file %q; the request asks %q at that position", i, answer.Path, asked.Path))
			continue
		}
		for k, project := range answer.Projects {
			if !slices.Contains(asked.Projects, project) {
				diags = append(diags, diag.Errorf("invalid-value", fmt.Sprintf("%s.projects[%d]", field, k),
					"project %q was not asked for file %q", project, asked.Path))
			}
		}
	}
	return diags
}

// validRootFilePath reports whether p names one entry at the workspace root:
// a clean relative path of one segment.
func validRootFilePath(p string) bool {
	return inputPathRE.MatchString(p) && !strings.Contains(p, "/")
}

// validateRootFilePath checks one root file path.
func validateRootFilePath(field, p string) []diag.Diagnostic {
	switch {
	case p == "":
		return []diag.Diagnostic{diag.Errorf("required-field", field, "file must name its path at the workspace root")}
	case !validRootFilePath(p):
		return []diag.Diagnostic{diag.Errorf("invalid-path", field,
			"file %q must be one entry at the workspace root: one clean path segment", p)}
	}
	return nil
}

// validateRootImpactProjects checks a project list: each "." or a clean
// relative slash path, sorted, named once.
func validateRootImpactProjects(field string, projects []string) []diag.Diagnostic {
	var diags []diag.Diagnostic
	for k, project := range projects {
		item := fmt.Sprintf("%s[%d]", field, k)
		if project != ProbeRootPath && !inputPathRE.MatchString(project) {
			diags = append(diags, diag.Errorf("invalid-path", item,
				"project %q must be %q or a clean relative slash path inside the workspace", project, ProbeRootPath))
			continue
		}
		if k > 0 {
			switch previous := projects[k-1]; {
			case previous == project:
				diags = append(diags, diag.Errorf("duplicate-value", item, "project %q is listed more than once", project))
			case previous > project:
				diags = append(diags, diag.Errorf("invalid-order", item,
					"project %q is listed after %q; projects are sorted", project, previous))
			}
		}
	}
	return diags
}
