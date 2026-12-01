package proxy

import (
	"slices"
	"strings"
)

const (
	// labelMaxBytes bounds one segment of a name, as DNS bounds a label.
	labelMaxBytes = 63
	// nameMaxBytes bounds a full name, as DNS bounds a name.
	nameMaxBytes = 253
)

// Project is a project the names derive from: its id and its workspace path,
// such as /go/samples/application.
type Project struct {
	ID   string
	Path string
}

// Names are the two names of a member, neither declared.
type Names struct {
	// Full is the workspace path's segments in reverse order joined by a dot,
	// empty when the member has none.
	Full string `json:"full,omitempty"`
	// FullWithheld says why the member has no full name.
	FullWithheld string `json:"fullWithheld,omitempty"`
	// Short is the last segment alone, empty unless it is unique among the
	// serveable projects.
	Short string `json:"short,omitempty"`
	// ShortSharedWith lists the other projects whose last segment is the
	// same, sorted; they withhold the short name.
	ShortSharedWith []string `json:"shortSharedWith,omitempty"`
}

// DeriveNames derives the names of each member from the workspace paths.
// serveable is every serveable project of the workspace: a short name is
// given only when no other of them shares the last segment. members are the
// projects of the run: two of them that get the same full name both go
// without it. The result maps each member's project id to its names.
func DeriveNames(serveable, members []Project) map[string]Names {
	names := make(map[string]Names, len(members))
	fullOwners := map[string][]string{}
	for _, member := range members {
		var n Names
		segments := pathSegments(member.Path)
		if len(segments) == 0 {
			n.FullWithheld = "the project is at the workspace root"
		} else {
			full := strings.Join(reversed(segments), ".")
			if len(full) > nameMaxBytes {
				n.FullWithheld = "the name is longer than 253 bytes"
			} else {
				n.Full = full
				fullOwners[full] = append(fullOwners[full], member.ID)
			}
		}
		names[member.ID] = n
	}
	for full, owners := range fullOwners {
		if len(owners) < 2 {
			continue
		}
		slices.Sort(owners)
		for _, id := range owners {
			n := names[id]
			n.Full = ""
			n.FullWithheld = "the name " + full + " is shared with " + strings.Join(others(owners, id), ", ")
			names[id] = n
		}
	}

	lastOwners := map[string][]string{}
	seen := map[string]bool{}
	for _, project := range slices.Concat(serveable, members) {
		if seen[project.ID] {
			continue
		}
		seen[project.ID] = true
		if last := lastSegment(project.Path); last != "" {
			lastOwners[last] = append(lastOwners[last], project.ID)
		}
	}
	for _, member := range members {
		last := lastSegment(member.Path)
		if last == "" {
			continue
		}
		owners := lastOwners[last]
		n := names[member.ID]
		if len(owners) == 1 {
			n.Short = last
		} else {
			slices.Sort(owners)
			n.ShortSharedWith = others(owners, member.ID)
		}
		names[member.ID] = n
	}
	return names
}

// URLs are the front proxy's URLs of a member, full name first. A short name
// equal to the full name, as for a project at the top of the workspace, is
// listed once.
func (n Names) URLs(frontPort int) []string {
	var urls []string
	for i, name := range []string{n.Full, n.Short} {
		if name != "" && (i == 0 || name != n.Full) {
			urls = append(urls, nameURL(name, frontPort))
		}
	}
	return urls
}

// pathSegments normalizes the segments of a workspace path.
func pathSegments(path string) []string {
	var segments []string
	for _, raw := range strings.Split(path, "/") {
		if raw == "" || raw == "." {
			continue
		}
		segments = append(segments, label(raw))
	}
	return segments
}

func lastSegment(path string) string {
	segments := pathSegments(path)
	if len(segments) == 0 {
		return ""
	}
	return segments[len(segments)-1]
}

// label lowercases a segment, replaces every byte outside [a-z0-9-] with a
// hyphen and cuts it to 63 bytes.
func label(segment string) string {
	out := make([]byte, 0, len(segment))
	for i := 0; i < len(segment) && len(out) < labelMaxBytes; i++ {
		c := segment[i]
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
		default:
			c = '-'
		}
		out = append(out, c)
	}
	return string(out)
}

func reversed(segments []string) []string {
	out := slices.Clone(segments)
	slices.Reverse(out)
	return out
}

func others(ids []string, self string) []string {
	out := make([]string, 0, len(ids)-1)
	for _, id := range ids {
		if id != self {
			out = append(out, id)
		}
	}
	return out
}
