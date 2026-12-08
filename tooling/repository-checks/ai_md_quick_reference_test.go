package repositorychecks

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The AI.md of a TypeScript framework package is a quick reference: at most
// 12 KiB, and its first section is `## Methods`, a table of what the package
// exports. Guides live beside it, under the package's doc/.

const quickReferenceMaxBytes = 12 << 10

var frameworkAIMD = regexp.MustCompile(`^typescript/framework/[^/]+/AI\.md$`)

// quickReferenceFindings returns why an AI.md is not a quick reference.
func quickReferenceFindings(repoPath, content string) []string {
	var findings []string
	if len(content) > quickReferenceMaxBytes {
		findings = append(findings, fmt.Sprintf("%s: %d bytes, over the %d of a quick reference", repoPath, len(content), quickReferenceMaxBytes))
	}
	first, table := "", false
	fenced := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			if first != "" {
				break
			}
			first = line
			continue
		}
		if first != "" && strings.HasPrefix(line, "|") {
			table = true
		}
	}
	switch {
	case first == "":
		findings = append(findings, repoPath+": no ## section; open with ## Methods")
	case first != "## Methods":
		findings = append(findings, fmt.Sprintf("%s: the first section is %q, not ## Methods", repoPath, first))
	case !table:
		findings = append(findings, repoPath+": ## Methods holds no table")
	}
	return findings
}

// quickReferences checks every framework AI.md among paths. read returns a
// file's content, or fs.ErrNotExist for a path the work tree deleted.
func quickReferences(paths []string, read func(string) (string, error)) (references int, findings []string, err error) {
	for _, repoPath := range paths {
		if !frameworkAIMD.MatchString(repoPath) {
			continue
		}
		content, readErr := read(repoPath)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return references, findings, readErr
		}
		references++
		findings = append(findings, quickReferenceFindings(repoPath, content)...)
	}
	return references, findings, nil
}

func TestAFrameworkAIMDIsAQuickReference(t *testing.T) {
	t.Parallel()
	root, paths := repositoryPaths(t)
	references, findings, err := quickReferences(paths, repositoryFileReader(root))
	if err != nil {
		t.Fatal(err)
	}
	if references == 0 {
		t.Fatal("no typescript/framework/*/AI.md: refusing a vacuous check")
	}
	for _, finding := range findings {
		t.Errorf("%s; move the guide content under the package's doc/", finding)
	}
}

func TestAnAIMDThatIsNoQuickReferenceIsRefused(t *testing.T) {
	t.Parallel()
	methods := "# @putnami/a\n\nIntro.\n\n## Methods\n\n| Export | Purpose |\n|---|---|\n| `a()` | A |\n\n## Guide\n"
	contents := map[string]string{
		"typescript/framework/good/AI.md":     methods,
		"typescript/framework/large/AI.md":    methods + strings.Repeat("x", quickReferenceMaxBytes),
		"typescript/framework/guide/AI.md":    "# @putnami/b\n\n## Getting started\n\n## Methods\n\n| a | b |\n",
		"typescript/framework/prose/AI.md":    "# @putnami/c\n\n## Methods\n\nEverything.\n\n## Table\n\n| a | b |\n",
		"typescript/framework/fenced/AI.md":   "# @putnami/d\n\n```md\n## Example\n```\n\n## Methods\n\n| a | b |\n",
		"typescript/framework/untitled/AI.md": "# @putnami/e\n\nNo section.\n",
		"typescript/framework/web/doc/AI.md":  "# Not a package AI.md\n",
		"typescript/extension/AI.md":          "# Not a framework package\n",
	}
	paths := make([]string, 0, len(contents))
	for repoPath := range contents {
		paths = append(paths, repoPath)
	}
	references, findings, err := quickReferences(paths, func(repoPath string) (string, error) {
		return contents[repoPath], nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if references != 6 {
		t.Errorf("counted %d references, want 6", references)
	}
	assertFindings(t, findings,
		fmt.Sprintf("typescript/framework/large/AI.md: %d bytes, over the 12288 of a quick reference", len(contents["typescript/framework/large/AI.md"])),
		`typescript/framework/guide/AI.md: the first section is "## Getting started", not ## Methods`,
		"typescript/framework/prose/AI.md: ## Methods holds no table",
		"typescript/framework/untitled/AI.md: no ## section; open with ## Methods",
	)
}
