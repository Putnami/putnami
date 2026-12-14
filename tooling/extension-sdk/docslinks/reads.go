package docslinks

import (
	"net/url"
	"path/filepath"
	"sort"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
)

// AnchoredTargets returns the Markdown files whose headings the check reads
// when it checks the document file, whose bytes are source: each file a
// relative link of source names with an anchor. file is an absolute path
// inside root; each target is relative to root in slash form, sorted, and
// named once. A link that names file itself, leaves root, holds a backslash
// or does not decode names no target here, as the check reads no other file
// for it.
//
// The check reads the bytes of these files and nothing else besides the
// documents: whether any other target exists is a fact of the candidate cut.
// A task that keys its documents, their anchored targets and the listing of
// the cut holds everything the verdict reads.
func AnchoredTargets(root, file string, source []byte) []string {
	root = filepath.Clean(root)
	seen := map[string]bool{}
	for _, link := range extractLinks(source) {
		target := link.target
		if target == "" || schemePattern.MatchString(target) || strings.HasPrefix(target, "/") {
			continue
		}
		destination, anchor, _ := strings.Cut(unescapePunctuation(target), "#")
		destination, _, _ = strings.Cut(destination, "?")
		if anchor == "" || destination == "" || strings.Contains(destination, `\`) {
			continue
		}
		decoded, err := url.PathUnescape(destination)
		if err != nil || decoded == "" {
			continue
		}
		resolved := filepath.Join(filepath.Dir(file), filepath.FromSlash(decoded))
		rel, inside := within(root, resolved)
		if !inside || rel == "." || !isMarkdown(resolved) || resolved == filepath.Clean(file) {
			continue
		}
		rel = filepath.ToSlash(rel)
		if wsproto.IsNamedOnlyInput(rel) {
			continue
		}
		seen[rel] = true
	}
	targets := make([]string, 0, len(seen))
	for rel := range seen {
		targets = append(targets, rel)
	}
	sort.Strings(targets)
	return targets
}
