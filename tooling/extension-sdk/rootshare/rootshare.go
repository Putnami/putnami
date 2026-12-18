// Package rootshare answers the reserved root-share call
// (wsproto.RootShareRequest) for an extension: for each asked root file, the
// digest of the part each asked project reads. Core keys a task on its
// project's share, and --impacted selects a project when its share differs
// between the diff base and the working tree, so one answer serves both.
//
// An extension names one Sharer per root file it lists in its workspace
// adapter's rootShares. Serve hands each asked file's bytes, which the request
// carries, to the file's sharer. A sharer errs wide: when it cannot digest one
// project's share, it answers UnattributedProject for it, and core keys and
// selects that project on the whole file; when it cannot digest any, because
// of the file itself, it answers UnattributedShare, and core keys and selects
// every asked project on the whole file.
package rootshare

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	wsproto "go.putnami.dev/protocol/workspace"
)

// Share is one root file core asks the shares of: its bytes and the projects
// the extension watches it for.
type Share struct {
	// Path is the file's name at the workspace root.
	Path string
	// Content is the file's bytes, as the request carries them.
	Content []byte
	// Projects are the asked project directories, sorted.
	Projects []string
}

// Sharer answers one root file: one share per asked project, each a digest
// or UnattributedProject, or UnattributedShare. Each share is a function of
// the file's bytes and its project alone, whatever other projects the Share
// asks.
type Sharer func(Share) wsproto.RootShareAnswer

// Serve handles the reserved root-share call, and reports handled=false for
// any other argv. A file no sharer is named for is answered UnattributedShare.
func Serve(args []string, stdin io.Reader, stdout io.Writer, sharers map[string]Sharer) (bool, error) {
	return wsproto.ServeRootShare(args, stdin, stdout, func(request wsproto.RootShareRequest) (wsproto.RootShareResult, error) {
		return Answer(request, sharers), nil
	})
}

// Answer answers request from the bytes it carries.
func Answer(request wsproto.RootShareRequest, sharers map[string]Sharer) wsproto.RootShareResult {
	result := wsproto.RootShareResult{Version: wsproto.RootShareProtocolVersion, Extension: request.Extension}
	for _, query := range request.Files {
		share := Share{Path: query.Path, Content: query.Content, Projects: query.Projects}
		sharer, ok := sharers[query.Path]
		if !ok {
			result.Files = append(result.Files, UnattributedShare(share, "this extension does not share out %s", query.Path))
			continue
		}
		result.Files = append(result.Files, sharer(share))
	}
	return result
}

// UnattributedShare answers that the extension cannot digest the share of any
// asked project, for a cause of the file itself, such as bytes it cannot
// parse, and why.
func UnattributedShare(share Share, format string, args ...any) wsproto.RootShareAnswer {
	return wsproto.RootShareAnswer{Path: share.Path, Unattributed: boundedReason(format, args...)}
}

// UnattributedProject answers that the extension cannot digest one asked
// project's share, such as a project the file does not list, and why.
func UnattributedProject(project string, format string, args ...any) wsproto.RootShare {
	return wsproto.RootShare{Project: project, Unattributed: boundedReason(format, args...)}
}

// boundedReason formats a reason and cuts it, on a character boundary, to the
// 4096 bytes the protocol allows.
func boundedReason(format string, args ...any) string {
	reason := fmt.Sprintf(format, args...)
	if len(reason) > 4096 {
		cut := 4093
		for cut > 0 && !utf8.RuneStart(reason[cut]) {
			cut--
		}
		reason = reason[:cut] + "..."
	}
	return reason
}

// Members decodes a JSON object into its members.
func Members(data []byte) (map[string]any, error) {
	members := map[string]any{}
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, err
	}
	if members == nil {
		return map[string]any{}, nil
	}
	return members, nil
}

// Digest builds one share digest from fields: each is length-prefixed, so no
// two field sequences write the same bytes.
type Digest struct {
	buf bytes.Buffer
}

// Field writes one field.
func (d *Digest) Field(field string) {
	d.buf.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
	d.buf.WriteString(field)
}

// Member writes a JSON member: its name and its decoded value re-encoded,
// which sorts the keys of every object it holds.
func (d *Digest) Member(name string, value any) {
	encoded, _ := json.Marshal(value) // a decoded JSON value always encodes
	d.Field("m:" + name)
	d.Field(string(encoded))
}

// Clone returns a digest that continues from what d holds.
func (d *Digest) Clone() *Digest {
	clone := &Digest{}
	clone.buf.Write(d.buf.Bytes())
	return clone
}

// Sum returns the lowercase hex SHA-256 of the fields written.
func (d *Digest) Sum() string {
	sum := sha256.Sum256(d.buf.Bytes())
	return hex.EncodeToString(sum[:])
}

// WorkspaceDocument shares out putnami.workspace.json for the extension named
// extension. A project's share holds every member but `$schema` and
// `includes`, among them the workspace's name and registries and every
// extension's options, which core reads for every project, and the
// `includes` entries that name the project's directory or one above it, or a
// glob that matches one of them, or lie below it: an entry added reaches the
// projects it names or holds, and any other change reaches every asked
// project. Core keeps every project when an entry is removed, which no share
// of a project in the tree records. An `includes` that is not a list of strings is shared whole.
// A document that does not parse is unattributed.
func WorkspaceDocument(extension string) Sharer {
	return func(share Share) wsproto.RootShareAnswer {
		members, err := Members(share.Content)
		if err != nil {
			return UnattributedShare(share, "%s does not parse: %v", share.Path, err)
		}
		entries, listed := stringList(members["includes"])
		common := &Digest{}
		common.Field("putnami.workspace.json/share/v1")
		names := make([]string, 0, len(members))
		for name := range members {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if name == "$schema" || name == "includes" && listed {
				continue
			}
			common.Member(name, members[name])
		}
		entries = slices.Compact(slices.Sorted(slices.Values(entries)))
		answer := wsproto.RootShareAnswer{Path: share.Path}
		for _, project := range share.Projects {
			digest := common.Clone()
			for _, entry := range entries {
				if entryNames(entry, project) || entryUnder(entry, project) {
					digest.Field("i:" + entry)
				}
			}
			answer.Shares = append(answer.Shares, wsproto.RootShare{Project: project, Digest: digest.Sum()})
		}
		return answer
	}
}

// entryUnder reports whether a directory entry lies below the project
// directory, which then holds the entry's projects.
func entryUnder(entry, project string) bool {
	entry = strings.TrimPrefix(path.Clean(strings.TrimSpace(entry)), "./")
	return project == "." || strings.HasPrefix(entry, project+"/")
}

// stringList reads a list of strings; an absent value is an empty list. It
// reports false for any other value.
func stringList(value any) ([]string, bool) {
	if value == nil {
		return nil, true
	}
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	list := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, false
		}
		list = append(list, text)
	}
	return list, true
}

// entryNames reports whether a directory entry, a path or a glob relative to
// the workspace root, names the project directory or one of its ancestors.
// "**" anywhere names every project.
func entryNames(entry, project string) bool {
	entry = strings.TrimSuffix(strings.TrimPrefix(path.Clean(strings.TrimSpace(entry)), "./"), "/")
	if entry == "." || strings.Contains(entry, "**") {
		return true
	}
	for dir := project; dir != "." && dir != "" && dir != "/"; dir = path.Dir(dir) {
		if dir == entry {
			return true
		}
		if matched, err := path.Match(entry, dir); err == nil && matched {
			return true
		}
	}
	return false
}
