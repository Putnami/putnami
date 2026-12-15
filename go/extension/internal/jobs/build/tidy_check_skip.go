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
// skip it ends in may be recorded under that key: every failed lookup is for a
// module that go.work, which the key holds, provides through a use or a
// replace, and was refused by GOPROXY=off or by a 404 or 410 answer of an
// http(s) proxy. That is a module whose version the workspace's build takes
// from go.work, such as a framework release a go.work replace pins over a
// placeholder that no proxy serves.
//
// Any other failure is no verdict of the key: a lookup of a module go.work
// does not provide, which the module cache lacks, or a failure that names no
// lookup.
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
		match := refusedLookup.FindStringSubmatch(statementCause(statement))
		if match == nil || !providedLookup(match[1], match[2] != "", provided) {
			return false
		}
	}
	return true
}

// providedLookup reports whether go.work provides the path of a refused
// lookup. A lookup with a version names a module, which go.work provides only
// under that exact path. A lookup without one, as GOPROXY=off reports it, may
// name a package: `<module>/<package dir>` is provided when go.work provides
// the module that is the path itself or one of its leading path elements, at a
// "/" boundary, such as go.putnami.dev/protocol/features for
// go.putnami.dev/protocol/features/spectest.
func providedLookup(path string, versioned bool, provided map[string]bool) bool {
	if provided[path] {
		return true
	}
	if versioned {
		return false
	}
	for prefix := path; ; {
		slash := strings.LastIndex(prefix, "/")
		if slash <= 0 {
			return false
		}
		prefix = prefix[:slash]
		if provided[prefix] {
			return true
		}
	}
}

// failedLookupModules returns the module paths whose version lookup a go
// command reported failed, in order of first report.
func failedLookupModules(output string) []string {
	var modules []string
	seen := map[string]bool{}
	for _, match := range failedLookup.FindAllStringSubmatch(output, -1) {
		if !seen[match[1]] {
			seen[match[1]] = true
			modules = append(modules, match[1])
		}
	}
	return modules
}

// failedLookup matches a failed lookup of a module version and captures the
// module path.
var failedLookup = regexp.MustCompile(`(?m)(?:^|\s)([^\s@:]+)(?:@[^\s:]+: |: module lookup disabled by GOPROXY=off)`)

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

// refusedLookup matches the cause of a lookup GOPROXY=off refused, or an
// http(s) proxy answered with 404 or 410, and captures the module path it
// looked up, then its version when it names one: `<module or package>[@<version>]:
// module lookup disabled by GOPROXY=off` or `<module>@<version>: reading
// http(s)://...: 404 Not Found`.
var refusedLookup = regexp.MustCompile(`(?:^|\s)([^\s@:]+)(@\S+)?: (?:module lookup disabled by GOPROXY=off|reading https?://\S+: (?:404|410))(?:\s|$)`)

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
