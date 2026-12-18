// Root-share protocol v1.
//
// A provider's probe may list a file at the workspace root in a project's
// watchedFiles, such as a lockfile every package of the workspace resolves
// from. Core does not read such a file, so it keys a task on the whole of it,
// a change to any part moves the key of every task that reads it, and
// --impacted selects every project that watches it. An extension that lists
// the file in its workspace adapter's rootShares digests it instead: core
// sends the file's bytes and the projects the extension watches it for, and
// the extension answers, for each of them, the digest of the part of the file
// that project reads. Core keys a task on its project's share, and --impacted
// selects a project when its share of the file at the diff base differs from
// its share in the tree, asking the same call for each side's bytes. When it cannot digest one
// project's share, such as a project the file does not list, it says why for
// that project, and core keys that project on the whole file. When it cannot
// digest any, because of the file itself, such as bytes it cannot parse, it
// says why for the file, and core keys every asked project on the whole file.
//
// Each share is a function of the file's bytes and its project alone,
// whatever other projects the request asks: it never reads the tree, the
// environment, the time or the machine, and a project asked alone gets the
// share it gets among others. So core may keep each project's share by the
// file's digest and ask it with any other projects. The core runs the
// executable with the workspace root as its working directory and the probe's
// timeout.

package workspace

import (
	"fmt"
	"slices"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
)

// RootShareProtocolVersion is the wire version of RootShareRequest and
// RootShareResult. Like the probe's, it travels in the payload, and a
// mismatch is rejected rather than guessed at.
const RootShareProtocolVersion = 1

// RootShareRequest is the core's question to one extension: the digest of the
// part of each root file each project it watches the file for reads.
type RootShareRequest struct {
	// Version is RootShareProtocolVersion.
	Version int `json:"version"`
	// Extension is the asked extension's name, echoed back in the result so a
	// misrouted answer is detectable.
	Extension string `json:"extension"`
	// Files are the asked root files, sorted by path, each asked once. At
	// least one.
	Files []RootShareQuery `json:"files"`
}

// RootShareQuery is one asked root file.
type RootShareQuery struct {
	// Path is the file's name at the workspace root: one clean path segment.
	Path string `json:"path"`
	// Content is the file's bytes, the ones core would otherwise key whole.
	// Empty when the file is empty.
	Content []byte `json:"content,omitempty"`
	// Projects are the directories, relative to the workspace root, of the
	// projects the extension watches the file for: "." for the root,
	// otherwise a clean relative slash path. Sorted, each named once, at
	// least one.
	Projects []string `json:"projects"`
}

// RootShareResult is one extension's answer: one RootShareAnswer per asked
// file, in request order.
type RootShareResult struct {
	// Version is RootShareProtocolVersion.
	Version int `json:"version"`
	// Extension is the answering extension's name.
	Extension string `json:"extension"`
	// Files answer the request's files, in request order.
	Files []RootShareAnswer `json:"files"`
}

// RootShareAnswer is the answer for one file: either one share per asked
// project, or why the extension cannot digest the share of any of them.
type RootShareAnswer struct {
	// Path is the asked file's path, echoed back.
	Path string `json:"path"`
	// Shares answer the asked projects: exactly one per asked project, sorted
	// by project. Absent when the answer is unattributed.
	Shares []RootShare `json:"shares,omitempty"`
	// Unattributed says why the extension cannot digest the share of any
	// asked project, for a cause of the file itself, such as bytes it cannot
	// parse or a member it does not know. Core then keys every asked project
	// on the whole file. An unattributed answer carries no share. At most 4096
	// bytes.
	Unattributed string `json:"unattributed,omitempty"`
}

// RootShare answers one asked project: the digest of the part of a root file
// it reads, or why the extension cannot digest it. It carries exactly one
// of Digest and Unattributed.
type RootShare struct {
	// Project is an asked project directory.
	Project string `json:"project"`
	// Digest is the lowercase hex SHA-256 of the project's share: it moves
	// exactly when that part of the file moves.
	Digest string `json:"digest,omitempty"`
	// Unattributed says why the extension cannot digest this project's share,
	// such as a project the file does not list. Core then keys this project
	// on the whole file, and every other project on its share. At most 4096
	// bytes.
	Unattributed string `json:"unattributed,omitempty"`
}

// cloneRootShareRequest returns a deep copy, so an answer function that edits
// its request cannot change the request its answer is checked against.
func cloneRootShareRequest(r RootShareRequest) RootShareRequest {
	r.Files = slices.Clone(r.Files)
	for i := range r.Files {
		r.Files[i].Content = slices.Clone(r.Files[i].Content)
		r.Files[i].Projects = slices.Clone(r.Files[i].Projects)
	}
	return r
}

// ParseRootShareRequest strict-decodes a root-share request.
func ParseRootShareRequest(data []byte) (*RootShareRequest, []diag.Diagnostic) {
	var r RootShareRequest
	if err := decodeStrictControlDocument(data, &r); err != nil {
		return nil, []diag.Diagnostic{
			diag.Errorf("parse-error", "", "failed to parse root-share request: %v", err),
		}
	}
	return &r, nil
}

// ValidateRootShareRequest checks the request's structural invariants.
// Diagnostics follow member order and files in wire order, so one request
// produces one report.
func ValidateRootShareRequest(r *RootShareRequest) []diag.Diagnostic {
	if r == nil {
		return []diag.Diagnostic{diag.Errorf("nil-request", "", "root-share request is nil")}
	}
	var diags []diag.Diagnostic
	if r.Version != RootShareProtocolVersion {
		diags = append(diags, diag.Errorf("invalid-root-share-version", "version",
			"root-share request version %d is not supported (want %d)", r.Version, RootShareProtocolVersion))
	}
	if strings.TrimSpace(r.Extension) == "" {
		diags = append(diags, diag.Errorf("required-field", "extension",
			"root-share request must name the asked extension"))
	}
	if len(r.Files) == 0 {
		diags = append(diags, diag.Errorf("required-field", "files",
			"root-share request must ask about at least one file"))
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
		if len(file.Projects) == 0 {
			diags = append(diags, diag.Errorf("required-field", field+".projects",
				"file %q must name at least one project the extension watches it for", file.Path))
		}
		diags = append(diags, validateRootShareProjects(field+".projects", file.Projects)...)
	}
	return diags
}

// ParseAndValidateRootShareRequest combines strict parsing and validation.
func ParseAndValidateRootShareRequest(data []byte) (*RootShareRequest, []diag.Diagnostic) {
	r, diags := ParseRootShareRequest(data)
	if diag.HasErrors(diags) {
		return nil, diags
	}
	return r, append(diags, ValidateRootShareRequest(r)...)
}

// ParseRootShareResult strict-decodes a root-share result.
func ParseRootShareResult(data []byte) (*RootShareResult, []diag.Diagnostic) {
	var r RootShareResult
	if err := decodeStrictControlDocument(data, &r); err != nil {
		return nil, []diag.Diagnostic{
			diag.Errorf("parse-error", "", "failed to parse root-share result: %v", err),
		}
	}
	return &r, nil
}

// ValidateRootShareResult checks a result on its own: the version, the
// attribution, and each answer's grammar. An answer carries either a reason
// and no share, or at least one share, sorted by project, each project named
// once with either a lowercase hex SHA-256 digest or a reason.
// ValidateRootShareAnswer checks the result against the request it answers; a
// consumer runs both. Diagnostics come out in answer order.
func ValidateRootShareResult(r *RootShareResult) []diag.Diagnostic {
	if r == nil {
		return []diag.Diagnostic{diag.Errorf("nil-result", "", "root-share result is nil")}
	}
	var diags []diag.Diagnostic
	if r.Version != RootShareProtocolVersion {
		diags = append(diags, diag.Errorf("invalid-root-share-version", "version",
			"root-share result version %d is not supported (want %d)", r.Version, RootShareProtocolVersion))
	}
	if strings.TrimSpace(r.Extension) == "" {
		diags = append(diags, diag.Errorf("required-field", "extension",
			"root-share result must name the answering extension"))
	}
	if len(r.Files) == 0 {
		diags = append(diags, diag.Errorf("required-field", "files",
			"root-share result must answer at least one file"))
	}
	for i, answer := range r.Files {
		field := fmt.Sprintf("files[%d]", i)
		diags = append(diags, validateRootFilePath(field+".path", answer.Path)...)
		if answer.Unattributed != "" {
			diags = append(diags, validateRootShareReason(field+".unattributed", fmt.Sprintf("file %q answer", answer.Path), answer.Unattributed)...)
			if len(answer.Shares) != 0 {
				diags = append(diags, diag.Errorf("conflicting-field", field,
					"file %q answer is unattributed and carries shares; an unattributed answer carries none", answer.Path))
			}
			continue
		}
		if len(answer.Shares) == 0 {
			diags = append(diags, diag.Errorf("required-field", field+".shares",
				"file %q answer must give a share per asked project or say why it cannot", answer.Path))
			continue
		}
		projects := make([]string, len(answer.Shares))
		for k, share := range answer.Shares {
			projects[k] = share.Project
		}
		diags = append(diags, validateRootShareProjects(field+".shares", projects)...)
		for k, share := range answer.Shares {
			item := fmt.Sprintf("%s.shares[%d]", field, k)
			switch {
			case share.Unattributed != "":
				diags = append(diags, validateRootShareReason(item+".unattributed", fmt.Sprintf("project %q share", share.Project), share.Unattributed)...)
				if share.Digest != "" {
					diags = append(diags, diag.Errorf("conflicting-field", item,
						"project %q share is unattributed and carries a digest; an unattributed share carries none", share.Project))
				}
			case share.Digest == "":
				diags = append(diags, diag.Errorf("required-field", item+".digest",
					"project %q share must give a digest or say why it cannot", share.Project))
			case !sha256HexPattern.MatchString(share.Digest):
				diags = append(diags, diag.Errorf("invalid-digest", item+".digest",
					"project %q share digest %q must be a lowercase hex SHA-256", share.Project, share.Digest))
			}
		}
	}
	return diags
}

// validateRootShareReason checks an unattributed reason of subject, a file's
// answer or a project's share: at least one non-space character, at most
// maxRootShareReasonBytes bytes.
func validateRootShareReason(field, subject, reason string) []diag.Diagnostic {
	switch {
	case strings.TrimSpace(reason) == "":
		return []diag.Diagnostic{diag.Errorf("required-field", field, "%s is unattributed and must say why", subject)}
	case len(reason) > maxRootShareReasonBytes:
		return []diag.Diagnostic{diag.Errorf("limit-exceeded", field,
			"%s reason is %d bytes; at most %d are allowed", subject, len(reason), maxRootShareReasonBytes)}
	}
	return nil
}

// ParseAndValidateRootShareResult combines strict parsing and standalone
// validation.
func ParseAndValidateRootShareResult(data []byte) (*RootShareResult, []diag.Diagnostic) {
	r, diags := ParseRootShareResult(data)
	if diag.HasErrors(diags) {
		return nil, diags
	}
	return r, append(diags, ValidateRootShareResult(r)...)
}

// ValidateRootShareAnswer checks result as the answer to request: it is
// attributed to the asked extension, it answers every asked file in request
// order, and each answer that is not unattributed as a whole gives exactly one
// share per project its file was asked for, none other.
//
// It checks only the relation between the two documents and expects each to
// have passed its own validation. Diagnostics come out in file order.
func ValidateRootShareAnswer(request *RootShareRequest, result *RootShareResult) []diag.Diagnostic {
	if request == nil {
		return []diag.Diagnostic{diag.Errorf("nil-request", "", "root-share request is nil")}
	}
	if result == nil {
		return []diag.Diagnostic{diag.Errorf("nil-result", "", "root-share result is nil")}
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
		if answer.Unattributed != "" {
			continue
		}
		given := make([]string, 0, len(answer.Shares))
		for k, share := range answer.Shares {
			given = append(given, share.Project)
			if !slices.Contains(asked.Projects, share.Project) {
				diags = append(diags, diag.Errorf("invalid-value", fmt.Sprintf("%s.shares[%d].project", field, k),
					"project %q was not asked for file %q", share.Project, asked.Path))
			}
		}
		for _, project := range asked.Projects {
			if !slices.Contains(given, project) {
				diags = append(diags, diag.Errorf("required-field", field+".shares",
					"file %q answer gives no share for asked project %q", asked.Path, project))
			}
		}
	}
	return diags
}

// maxRootShareReasonBytes bounds the reason of an unattributed answer or
// share.
const maxRootShareReasonBytes = 4096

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

// validateRootShareProjects checks a project list: each "." or a clean
// relative slash path, sorted, named once.
func validateRootShareProjects(field string, projects []string) []diag.Diagnostic {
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
