package build

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/mod/modfile"
)

// tidyFailureFromInputs reports whether a `go mod tidy -diff` that could not
// resolve the module graph failed for a reason the check's key holds, so the
// skip it ends in may be recorded under that key: every failed lookup is a
// 404 or 410 answer of an http(s) proxy for a module that go.work, which the
// key holds, provides through a use or a replace. That is a module whose
// version the workspace's build takes from go.work, such as a framework
// release a go.work replace pins over a placeholder that no proxy serves.
//
// Any other failure is no verdict of the key: a connection, an authorization
// or a server error, a lookup a file:// proxy or a version control fetch
// failed, or an absent version of a module go.work does not provide, which a
// later publication or another host's module cache may resolve. The skip is
// then marked host-unsupported, so it is never recorded.
//
// The go command reports each failure as a statement that starts with "go: "
// and continues on tab-indented lines; the line that names the failed lookup
// holds the cause. Progress lines ("go: downloading", "go: finding",
// "go: extracting") are no failure.
func tidyFailureFromInputs(output string, provided map[string]bool) bool {
	var statements [][]string
	for _, line := range strings.Split(output, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			continue
		case strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " "):
			if len(statements) == 0 {
				return false
			}
			statements[len(statements)-1] = append(statements[len(statements)-1], line)
		case tidyProgressLine(line):
			continue
		default:
			statements = append(statements, []string{line})
		}
	}
	if len(statements) == 0 {
		return false
	}
	for _, statement := range statements {
		match := proxyAbsentVersion.FindStringSubmatch(statementCause(statement))
		if match == nil || !provided[match[1]] {
			return false
		}
	}
	return true
}

// statementCause is the line of a failure statement that names the failed
// lookup, `<module>@<version>: ...`: the server's own words, which the go
// command prints on the lines after it ("server response: ..."), are no
// cause. Without such a line, the cause is the statement's last line.
func statementCause(statement []string) string {
	for _, line := range statement {
		if lookupLine.MatchString(line) {
			return line
		}
	}
	return statement[len(statement)-1]
}

// lookupLine matches a line that reports a failed lookup of a module version.
var lookupLine = regexp.MustCompile(`(?:^|\s)[^\s@:]+@\S+: `)

// proxyAbsentVersion matches the cause of a lookup an http(s) proxy answered
// with 404 or 410, and captures the module path it looked up:
// `<module>@<version>: reading http(s)://...: 404 Not Found`.
var proxyAbsentVersion = regexp.MustCompile(`(?:^|\s)([^\s@:]+)@\S+: reading https?://\S+: (?:404|410)(?:\s|$)`)

// tidyProgressLine reports a line the go command prints while it resolves,
// which reports no failure.
func tidyProgressLine(line string) bool {
	for _, prefix := range []string{"go: downloading ", "go: finding ", "go: extracting ", "go: found "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

// goWorkProvidedModules returns the module paths the go.work at goWorkPath
// provides: the module of each directory it uses, and each module it
// replaces. Nil when there is no go.work or it does not parse.
func goWorkProvidedModules(goWorkPath string) map[string]bool {
	if goWorkPath == "" {
		return nil
	}
	data, err := os.ReadFile(goWorkPath)
	if err != nil {
		return nil
	}
	work, err := modfile.ParseWork(goWorkPath, data, nil)
	if err != nil {
		return nil
	}
	provided := map[string]bool{}
	for _, replace := range work.Replace {
		provided[replace.Old.Path] = true
	}
	for _, use := range work.Use {
		dir := use.Path
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(filepath.Dir(goWorkPath), filepath.FromSlash(dir))
		}
		goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			continue
		}
		if path := modfile.ModulePath(goMod); path != "" {
			provided[path] = true
		}
	}
	return provided
}
