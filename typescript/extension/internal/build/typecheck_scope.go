package build

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.putnami.dev/typescript/extension/internal/project"
)

// TsConfigScope is the top-level include and exclude of a project's own
// tsconfig.json, as written there, without the configs it extends. The test
// type-check leaves out the project files exclude lists, test files aside
// (Excludes), and reads every other TypeScript file of the project, whatever
// include lists: include only says why a file with a diagnostic was checked.
type TsConfigScope struct {
	Include []string
	Exclude []string
	// Found reports whether the project holds a readable tsconfig.json.
	Found bool
}

// ReadProjectTsConfigScope reads the include and exclude of the
// tsconfig.json at the root of projectPath. Only tsconfig.json is read: a
// tsconfig.app.json or tsconfig.lib.json that leaves the tests out describes
// a build, not the tests this check reads.
func ReadProjectTsConfigScope(projectPath string) TsConfigScope {
	data, err := os.ReadFile(filepath.Join(projectPath, "tsconfig.json")) //nolint:gosec // the project's tsconfig
	if err != nil {
		return TsConfigScope{}
	}
	var cfg struct {
		Include []string `json:"include"`
		Exclude []string `json:"exclude"`
	}
	if json.Unmarshal(project.StripJSONC(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})), &cfg) != nil {
		return TsConfigScope{}
	}
	return TsConfigScope{Include: cfg.Include, Exclude: cfg.Exclude, Found: true}
}

// testFilePattern matches the test files the runners discover: a .test or
// .spec file, and any file under __tests__, as Jest reads it. The exclude of
// tsconfig.json often leaves them out of a build; the test check reads them
// whatever it says.
var testFilePattern = regexp.MustCompile(`([._](test|spec)\.(ts|tsx|mts|cts)$)|((^|/)__tests__/.+\.(ts|tsx|mts|cts)$)`)

// IsTestFile reports whether the project file at rel is a test file, which the
// test check reads whatever the exclude of tsconfig.json says.
func IsTestFile(rel string) bool {
	return testFilePattern.MatchString(strings.TrimPrefix(filepath.ToSlash(rel), "./"))
}

// Excludes reports whether the test check leaves out the project file at rel:
// the exclude of the scope lists it and it is no test file.
func (s TsConfigScope) Excludes(rel string) bool {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	return !testFilePattern.MatchString(rel) && matchesAnyTsConfigPattern(s.Exclude, rel)
}

// Lists reports whether the include of the scope lists the file at rel, a
// slash-separated path relative to the project, and the check does not leave
// it out (Excludes): an excluded test file stays listed. A
// scope without include lists every file of the project, as tsc reads it.
func (s TsConfigScope) Lists(rel string) bool {
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "./")
	if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return false
	}
	if s.Excludes(rel) {
		return false
	}
	if s.Include == nil {
		return true
	}
	return matchesAnyTsConfigPattern(s.Include, rel)
}

func matchesAnyTsConfigPattern(patterns []string, rel string) bool {
	for _, pattern := range patterns {
		if tsConfigPatternRegexp(pattern).MatchString(rel) {
			return true
		}
	}
	return false
}

// tsConfigPatternRegexp compiles an include or exclude pattern the way tsc
// reads it: ** matches any number of directories, * and ? stay within one
// segment, and a pattern whose last segment has no wildcard and no extension
// names a directory, which holds every file under it.
func tsConfigPatternRegexp(pattern string) *regexp.Regexp {
	// tsconfig.json lies at the project root, so ${configDir} is the root.
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "${configDir}/")
	pattern = strings.TrimSuffix(strings.TrimPrefix(pattern, "./"), "/")
	var b strings.Builder
	b.WriteString("^")
	segments := strings.Split(pattern, "/")
	for i, segment := range segments {
		if segment == "**" {
			b.WriteString("(?:[^/]+/)*")
			continue
		}
		for _, r := range segment {
			switch r {
			case '*':
				b.WriteString("[^/]*")
			case '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(string(r)))
			}
		}
		if i < len(segments)-1 {
			b.WriteString("/")
		}
	}
	last := segments[len(segments)-1]
	if last == "**" || (!strings.ContainsAny(last, "*?") && filepath.Ext(last) == "") {
		b.WriteString("(?:/.*)?")
	}
	b.WriteString("$")
	return regexp.MustCompile(strings.ReplaceAll(b.String(), "(?:[^/]+/)*(?:/.*)?", "(?:.*)?"))
}
