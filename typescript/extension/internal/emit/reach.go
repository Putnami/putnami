package emit

import (
	"encoding/json"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// A dependency member's file that no dependent's test can reach leaves the
// manifest (ADR 0016, decision 5). A dependent's tests reach a dependency by
// importing its modules, which Bun resolves from specifiers, or by reading a
// file whose path a module spells. A file of the classes below is neither
// imported nor read by the code a package ships, by convention, so it is left
// out unless a file the manifest holds names it in a string literal. The
// project's own files all stay.

// testFilePattern finds a test module by its name, at any depth.
var testFilePattern = regexp.MustCompile(`\.(test|spec)\.(ts|tsx|mts|cts|js|jsx|mjs|cjs)$`)

// unreachableClass reports whether a member-relative slash path is a file a
// dependent's tests do not run or read by convention: a test module, a file
// under the member's top-level test or tests directory or under any
// __tests__ directory, the member's putnami.features.json and its top-level
// features, specs and decisions directories, and Markdown (.md). A generated
// .gen file is never of the class: it is written for the member's code.
func unreachableClass(rel string) bool {
	if strings.HasPrefix(rel, ".gen/") {
		return false
	}
	segments := strings.Split(rel, "/")
	dirs, base := segments[:len(segments)-1], segments[len(segments)-1]
	switch {
	case testFilePattern.MatchString(base),
		rel == "putnami.features.json",
		strings.HasSuffix(strings.ToLower(base), ".md"):
		return true
	}
	if len(dirs) > 0 {
		switch dirs[0] {
		case "test", "tests", "features", "specs", "decisions":
			return true
		}
	}
	for _, dir := range dirs {
		if dir == "__tests__" {
			return true
		}
	}
	return false
}

// scannedForReferences reports whether a held file can name another file in
// a way a test executes: a module, a JSON file, such as a package.json whose
// exports map a subpath to a file, or a bunfig.toml, whose preload Bun runs.
// A tsconfig is read for its paths alone (addTsconfig): its include and
// exclude lists say what tsc checks, not what a test loads.
func scannedForReferences(rel string) bool {
	lower := strings.ToLower(path.Base(rel))
	if isTsconfig(lower) {
		return false
	}
	if lower == "bunfig.toml" {
		return true
	}
	switch path.Ext(lower) {
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs", ".json":
		return true
	}
	return false
}

func isTsconfig(base string) bool {
	return strings.HasPrefix(base, "tsconfig") && strings.HasSuffix(base, ".json")
}

// literalPattern finds the string literals of a module or a JSON file: quoted
// strings on one line, and template literals, whose substitutions split them.
var literalPattern = regexp.MustCompile("'(?:[^'\\\\\\n]|\\\\.)*'|\"(?:[^\"\\\\\\n]|\\\\.)*\"|`(?:[^`\\\\]|\\\\.)*`")

// quotedPattern finds quoted strings alone. A lone backquote in a comment or
// a regular expression makes literalPattern read the code after it as a
// template literal; this pass and templatePattern still find the literals
// there.
var quotedPattern = regexp.MustCompile("'(?:[^'\\\\\\n]|\\\\.)*'|\"(?:[^\"\\\\\\n]|\\\\.)*\"")

// templatePattern finds template literals on one line, which the other
// passes miss after a lone backquote.
var templatePattern = regexp.MustCompile("`(?:[^`\\\\\\n]|\\\\.)*`")

var substitutionPattern = regexp.MustCompile(`\$\{[^}]*\}`)

// maxLiteral bounds the length of a literal part read as a path: a longer
// part is text, such as a rendered page held in a JSON file.
const maxLiteral = 4096

// literals returns the distinct parts of a file's string literals, read by
// both patterns, backslashes read as path separators. A template literal's
// substitutions split it into parts. A part that spans lines is prose, or a
// backquote in a comment, not a path, and so is a part over maxLiteral.
func literals(data []byte) []string {
	var out []string
	seen := map[string]bool{}
	for _, pattern := range []*regexp.Regexp{literalPattern, quotedPattern, templatePattern} {
		for _, match := range pattern.FindAll(data, -1) {
			body := string(match[1 : len(match)-1])
			for _, part := range substitutionPattern.Split(body, -1) {
				part = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(part, `\\`, "/"), `\`, "/"))
				if part == "" || len(part) > maxLiteral || strings.ContainsAny(part, "\n\r") || seen[part] {
					continue
				}
				seen[part] = true
				out = append(out, part)
			}
		}
	}
	return out
}

// references holds what the held files of a closure name, in workspace-relative
// slash paths.
type references struct {
	// packages maps a member's package name to its workspace-relative path.
	packages map[string]string
	// roots are the members' workspace-relative paths. A literal that names
	// a member root, or a directory above one, names a project, not the files
	// a read of it reaches: that read walks a computed tree.
	roots map[string]bool
	// paths are resolved paths: a file, a file without its extension, or a
	// directory whose files a read can reach.
	paths map[string]bool
	// suffixes are paths a literal spells without anchoring them: a path that
	// ends with one, segment-aligned, or lies below one, is named.
	suffixes map[string]bool
	// tails are the segment-aligned tails of those literals, up to depth
	// segments: a workspace path that one ends with, such as
	// "/home/me/ws/lib/specs", is named.
	tails map[string]bool
	// depth is the most segments a closure file's workspace path holds.
	depth int
	// basenames are single-segment literals that hold an extension.
	basenames map[string]bool
	// globs match a workspace-relative path, or any tail of it when the glob
	// is not anchored.
	globs []glob
}

type glob struct {
	re       *regexp.Regexp
	anchored bool
}

func newReferences(packages map[string]string, roots []string, depth int) *references {
	rootSet := map[string]bool{}
	for _, root := range roots {
		rootSet[root] = true
	}
	return &references{
		packages:  packages,
		roots:     rootSet,
		paths:     map[string]bool{},
		suffixes:  map[string]bool{},
		tails:     map[string]bool{},
		basenames: map[string]bool{},
		depth:     depth,
	}
}

// addFile records what a held file at the workspace-relative path from names:
// the literals of a scanned file, the paths of a tsconfig.
func (r *references) addFile(from string, data []byte) {
	switch base := strings.ToLower(path.Base(from)); {
	case isTsconfig(base):
		r.addTsconfig(from, data)
	case scannedForReferences(base):
		r.add(from, data)
	}
}

// add records the literals of a held file at the workspace-relative path from.
func (r *references) add(from string, data []byte) {
	dir := path.Dir(from)
	for _, literal := range literals(data) {
		r.addLiteral(dir, literal)
	}
}

func (r *references) addLiteral(dir, literal string) {
	relative := literal == "." || literal == ".." || strings.HasPrefix(literal, "./") || strings.HasPrefix(literal, "../")
	if relative && dotsOnly(literal) {
		// "..", "./" or "../..": a directory only a computed join completes.
		return
	}
	if strings.ContainsAny(literal, "*?") && !strings.ContainsAny(literal, " \t") {
		r.addGlob(dir, literal, relative)
		return
	}
	if relative {
		r.addPath(path.Join(dir, literal))
		// A read resolves a relative path from the working directory, not
		// from the module: "../lib/specs/a.json" in a test names any file
		// that path ends like.
		if tail := pathTail(literal); strings.Contains(tail, "/") {
			r.addSuffix(tail)
		}
		return
	}
	if r.addPackagePath(literal) {
		return
	}
	tail := pathTail(literal)
	switch {
	case strings.Contains(tail, "/"):
		r.addSuffix(tail)
	case tail != "" && tail != strings.Trim(literal, "/"):
		// "/../specs", appended to a computed directory, names a directory
		// or a file of that name wherever it lies.
		r.addSuffix(tail)
	case strings.Contains(tail, "."):
		r.basenames[tail] = true
	}
	// A single segment without a dot, slashes aside ("test", "/test",
	// "features/"), is a word, not a path: an import is relative or names a
	// package, and a read that reaches a file spells it, or a path of two
	// segments or more, or a glob. A directory a computed join completes
	// is the case ADR 0016 leaves to the dependent's filePatterns.
}

// pathTail is a literal's path after its last dot segment, without leading
// or trailing slashes: "../lib/specs/a.json" gives "lib/specs/a.json".
func pathTail(literal string) string {
	segments := strings.Split(literal, "/")
	start := 0
	for i, segment := range segments {
		if segment == "." || segment == ".." {
			start = i + 1
		}
	}
	return strings.Trim(path.Clean("/"+strings.Join(segments[start:], "/")), "/")
}

func (r *references) addSuffix(suffix string) {
	r.suffixes[suffix] = true
	segments := strings.Split(suffix, "/")
	first := 0
	if len(segments) > r.depth {
		first = len(segments) - r.depth
	}
	for i := first; i < len(segments); i++ {
		r.tails[strings.Join(segments[i:], "/")] = true
	}
}

// addTsconfig records the targets of a tsconfig's compilerOptions.paths, which
// Bun resolves at run time, from the tsconfig's baseUrl or its directory.
func (r *references) addTsconfig(from string, data []byte) {
	var config struct {
		CompilerOptions struct {
			BaseURL string              `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if json.Unmarshal(StripJSONC(data), &config) != nil {
		return
	}
	base := path.Join(path.Dir(from), filepath.ToSlash(config.CompilerOptions.BaseURL))
	for _, targets := range config.CompilerOptions.Paths {
		for _, target := range targets {
			target = filepath.ToSlash(target)
			if !strings.HasPrefix(target, "./") && !strings.HasPrefix(target, "../") {
				target = "./" + target
			}
			if strings.Contains(target, "*") {
				// A target Bun resolves is a path even when it holds only
				// dots and wildcards ("../*"), which addGlob would drop.
				pattern := path.Join(base, target)
				pattern = strings.ReplaceAll(strings.ReplaceAll(pattern, "**", "*"), "*", "**")
				r.globs = append(r.globs, glob{re: globRegexp(pattern), anchored: true})
				continue
			}
			r.addLiteral(base, target)
		}
	}
}

// addPackagePath records a specifier that names a closure member's subpath,
// such as "@scope/lib/test/helpers".
func (r *references) addPackagePath(literal string) bool {
	for name, root := range r.packages {
		if strings.HasPrefix(literal, name+"/") {
			if sub := strings.TrimPrefix(literal, name+"/"); !dotsOnly(sub) {
				r.addPath(path.Join(root, sub))
			}
			return true
		}
	}
	return false
}

func (r *references) addPath(p string) {
	r.paths[p] = true
	r.paths[stripExt(p)] = true
}

func (r *references) addGlob(dir, literal string, relative bool) {
	if !strings.ContainsFunc(literal, func(c rune) bool { return !strings.ContainsRune("*?{},./ ", c) }) {
		// "*/*" or "**": a media type or a bare wildcard names no file.
		return
	}
	if relative {
		// A relative pattern is a tsconfig paths target, a package.json
		// exports or imports pattern, or a read from the module: in the
		// first two, "*" matches slashes too, so every "*" crosses
		// directories here.
		pattern := path.Join(dir, literal)
		pattern = strings.ReplaceAll(strings.ReplaceAll(pattern, "**", "*"), "*", "**")
		if re := globRegexp(pattern); re != nil {
			r.globs = append(r.globs, glob{re: re, anchored: true})
		}
		return
	}
	literal = strings.TrimPrefix(literal, "/")
	if literal == "**" || strings.HasPrefix(literal, "**/") {
		// "**/*.json" matches below whatever root the code computes: the
		// root is the reference, as for a walk from a member root.
		return
	}
	if re := globRegexp(literal); re != nil {
		r.globs = append(r.globs, glob{re: re})
	}
}

// names reports whether a held literal names the file at the
// workspace-relative path p:
//   - a relative literal or a package subpath resolves to it, to it without
//     its extension (an import that omits it, or spells .js for a .ts
//     module), or to a directory below its member root that holds it;
//   - an unanchored path and it, or a directory below its member root that
//     holds it, end alike: one is a segment-aligned tail of the other;
//   - a single-segment literal is its basename;
//   - a glob matches it, or a tail of it when the glob is not anchored.
func (r *references) names(p string) bool {
	segments := strings.Split(p, "/")
	base := segments[len(segments)-1]
	if r.basenames[base] {
		return true
	}
	if r.paths[p] || r.paths[stripExt(p)] {
		return true
	}
	if r.tails[p] {
		return true
	}
	for i := range segments {
		if r.suffixes[strings.Join(segments[i:], "/")] {
			return true
		}
	}
	// A directory that holds the file names it when it lies below the
	// file's member root.
	for end := len(segments) - 1; end > 0; end-- {
		ancestor := strings.Join(segments[:end], "/")
		if r.roots[ancestor] {
			break
		}
		if r.paths[ancestor] || r.tails[ancestor] {
			return true
		}
		for i := range segments[:end] {
			if r.suffixes[strings.Join(segments[i:end], "/")] {
				return true
			}
		}
	}
	for _, g := range r.globs {
		if g.anchored {
			if g.re.MatchString(p) {
				return true
			}
			continue
		}
		for i := range segments {
			if g.re.MatchString(strings.Join(segments[i:], "/")) {
				return true
			}
		}
	}
	return false
}

func dotsOnly(p string) bool {
	for _, segment := range strings.Split(p, "/") {
		if segment != "" && segment != "." && segment != ".." {
			return false
		}
	}
	return true
}

func stripExt(p string) string {
	if ext := path.Ext(p); ext != "" && !strings.Contains(ext, "/") {
		return strings.TrimSuffix(p, ext)
	}
	return p
}

// globRegexp turns a glob into an anchored regexp: `**` crosses directories,
// `*` and `?` do not, and `{a,b}` is an alternation. A brace that does not
// close is a literal character. A glob it cannot compile matches every path.
func globRegexp(pattern string) *regexp.Regexp {
	braces := strings.Count(pattern, "{") == strings.Count(pattern, "}")
	var b strings.Builder
	b.WriteString("^")
	depth := 0
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case c == '*' && i+1 < len(pattern) && pattern[i+1] == '*':
			b.WriteString(".*")
			i++
			if i+1 < len(pattern) && pattern[i+1] == '/' {
				b.WriteString("/?")
				i++
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '{' && braces:
			depth++
			b.WriteString("(?:")
		case c == '}' && depth > 0:
			depth--
			b.WriteString(")")
		case c == ',' && depth > 0:
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return regexp.MustCompile(".*")
	}
	return re
}
