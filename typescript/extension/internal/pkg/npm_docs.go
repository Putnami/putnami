package pkg

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"go.putnami.dev/typescript/extension/internal/git"
	"go.putnami.dev/typescript/extension/internal/project"
)

// docExcludedDirs are the doc/ subdirectories an npm package never carries:
// decision records and pages written for the repository's contributors stay in
// the repository.
var docExcludedDirs = map[string]bool{
	"adr":          true,
	"contributing": true,
}

// isPackagedDoc reports whether a path relative to the project's doc/
// directory, slash-separated, is user documentation the package carries.
func isPackagedDoc(rel string) bool {
	first, _, _ := strings.Cut(rel, "/")
	return !docExcludedDirs[first]
}

// docLinks locates the project in the web view of its repository: a link to
// a repository file the package does not hold points there. Its zero value
// locates nothing, and such a link is reduced to its text.
type docLinks struct {
	// root is the repository's file view at one revision, such as
	// https://github.com/<owner>/<repo>/blob/<ref>.
	root string
	// dir is the project's directory in the repository, slash-separated.
	dir string
}

// url returns the web view of a path relative to the project directory. The
// path may climb above the project, never above the repository root.
func (l docLinks) url(rel string) string {
	return l.root + path.Join("/", l.dir, rel)
}

var scpLikeURL = regexp.MustCompile(`^[\w.-]+@([\w.-]+):(.+)$`)

// repositoryDocLinks reads the package.json repository field, a string or an
// object with url and directory, as npm does: the directory is where the
// package.json the field belongs to sits in the repository, the repository
// root without one. A field inherited from the workspace root locates the
// workspace root, so the project sits at its project path below it. ref is
// the commit the package is packed from, HEAD when unknown. Only GitHub and
// GitLab, whose web view the link format is known for, are located.
func repositoryDocLinks(repository json.RawMessage, inherited bool, projectPath, ref string) docLinks {
	var url, directory string
	if json.Unmarshal(repository, &url) != nil {
		var object struct {
			URL       string `json:"url"`
			Directory string `json:"directory"`
		}
		if json.Unmarshal(repository, &object) != nil {
			return docLinks{}
		}
		url, directory = object.URL, object.Directory
	}
	url = webURL(url)
	if ref == "" {
		ref = "HEAD"
	}
	var root string
	switch {
	case strings.HasPrefix(url, "https://github.com/"):
		root = url + "/blob/" + ref
	case strings.HasPrefix(url, "https://gitlab.com/"):
		root = url + "/-/blob/" + ref
	default:
		return docLinks{}
	}
	directory = filepath.ToSlash(directory)
	if inherited {
		directory = path.Join(directory, filepath.ToSlash(projectPath))
	}
	return docLinks{root: root, dir: strings.Trim(path.Clean("/"+directory), "/")}
}

// webURL returns the https URL of a repository from the forms npm reads:
// https, git+https, ssh://, scp-like git@host:owner/repo, and the
// github:, gitlab: and owner/repo shorthands.
func webURL(url string) string {
	url = strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(url, "git+"), "/"), ".git")
	switch {
	case strings.HasPrefix(url, "github:"):
		return "https://github.com/" + strings.TrimPrefix(url, "github:")
	case strings.HasPrefix(url, "gitlab:"):
		return "https://gitlab.com/" + strings.TrimPrefix(url, "gitlab:")
	case strings.HasPrefix(url, "ssh://"):
		rest := strings.TrimPrefix(url, "ssh://")
		if _, host, ok := strings.Cut(rest, "@"); ok {
			rest = host
		}
		return "https://" + rest
	case scpLikeURL.MatchString(url):
		m := scpLikeURL.FindStringSubmatch(url)
		return "https://" + m[1] + "/" + m[2]
	case !strings.Contains(url, ":") && strings.Count(url, "/") == 1:
		return "https://github.com/" + url
	}
	return url
}

// projectDocLinks locates the packaged project: from the repository field of
// pkg, the package.json being published, which inherited the workspace root's
// field when the project's own source names none, at the full commit the
// package is packed from.
func projectDocLinks(pkg *project.PackageJSON, workspaceRoot, projRoot, projectPath string, versionInfo *git.VersionInfo) docLinks {
	repository, ok := pkg.Raw["repository"]
	if !ok {
		return docLinks{}
	}
	own := project.ReadPackageJSONSafe(filepath.Join(projRoot, "package.json"))
	inherited := own == nil || own.Raw["repository"] == nil
	ref := ""
	if versionInfo != nil {
		ref = git.FullCommit(workspaceRoot, versionInfo.SHA)
	}
	return repositoryDocLinks(repository, inherited, projectPath, ref)
}

// packagedMarkdown lists the markdown files copyReadme and copyDocFiles staged
// under the package directory, as slash-separated relative paths.
func packagedMarkdown(packageDir string) []string {
	var files []string
	for _, name := range []string{"README.md", "readme.md", "AI.md"} {
		if project.FileExists(filepath.Join(packageDir, name)) {
			files = append(files, name)
		}
	}
	_ = filepath.WalkDir(filepath.Join(packageDir, "doc"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		if rel, err := filepath.Rel(packageDir, p); err == nil {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	return files
}

// rewriteDocLinks gives every staged markdown file of the package links that
// resolve where the package is installed. A relative link whose target the
// package holds is kept; one whose target it does not hold, such as a
// specification, an ADR or a file above the project, points at the target in
// the repository links locates, or is reduced to its text when it locates
// nothing.
func rewriteDocLinks(packageDir, projectPath string, links docLinks) error {
	for _, rel := range packagedMarkdown(packageDir) {
		file := filepath.Join(packageDir, filepath.FromSlash(rel))
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		rewritten := rewriteMarkdownLinks(string(data), func(target string) (string, bool) {
			return resolveDocLink(packageDir, projectPath, path.Dir(rel), target, links)
		})
		if rewritten != string(data) {
			if err := os.WriteFile(file, []byte(rewritten), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolveDocLink returns the link a package's markdown file in dir carries for
// target, and false when the link is to be reduced to its text.
func resolveDocLink(packageDir, projectPath, dir, target string, links docLinks) (string, bool) {
	if !isRelativeLink(target) {
		return target, true
	}
	file, fragment, _ := strings.Cut(target, "#")
	if file == "" {
		return target, true
	}
	joined := path.Join(dir, file)
	if !strings.HasPrefix(joined, "../") && joined != ".." {
		if _, err := os.Stat(filepath.Join(packageDir, filepath.FromSlash(joined))); err == nil {
			return target, true
		}
	}
	// A link to a file of the workspace root the package holds at its own
	// root, such as the LICENSE copyLicenseFiles stages, stays in the package.
	if strings.HasPrefix(joined, "../") {
		atRoot := path.Join(filepath.ToSlash(projectPath), joined)
		if !strings.Contains(atRoot, "/") && strings.HasPrefix(atRoot, "LICENSE") {
			if _, err := os.Stat(filepath.Join(packageDir, atRoot)); err == nil {
				local := strings.Repeat("../", depth(dir)) + atRoot
				if fragment != "" {
					local += "#" + fragment
				}
				return local, true
			}
		}
	}
	if links.root == "" {
		return "", false
	}
	// The package keeps the project's layout, so the path relative to the
	// package root is the path relative to the project in the repository.
	link := links.url(joined)
	if fragment != "" {
		link += "#" + fragment
	}
	return link, true
}

// depth is the number of directories of a slash-separated relative directory.
func depth(dir string) int {
	if dir == "." || dir == "" {
		return 0
	}
	return strings.Count(dir, "/") + 1
}

func isRelativeLink(target string) bool {
	if target == "" || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "/") {
		return false
	}
	if i := strings.IndexAny(target, ":/#?"); i >= 0 && target[i] == ':' {
		return false // a scheme: https:, mailto:, data:
	}
	return true
}

var (
	// A link's text may wrap onto the next lines of its paragraph, and may
	// hold an image, as a linked badge does. Its destination is bare, or
	// between angle brackets.
	inlineLink = regexp.MustCompile(`(!?)\[((?:[^\[\]]|!\[[^\[\]]*\]\([^()\s]*\))*)\]\((<[^<>\n]*>|[^()\s<>]+)((?:\s+"[^"\n]*")?)\)`)
	// A link reference definition, CommonMark's: a label that is no footnote
	// (a GFM [^label]), a destination, then nothing or a title.
	referenceLink = regexp.MustCompile(`(?m)^([ \t]{0,3}\[[^\^\]\n][^\]\n]*\]:[ \t]*)(<[^<>\n]*>|\S+)([ \t]+(?:"[^"\n]*"|'[^'\n]*'|\([^()\n]*\)))?[ \t]*(\n|$)`)
	fenceLine     = regexp.MustCompile("^\\s*(`{3,}|~{3,})")
	codeSpan      = regexp.MustCompile("`[^`]*`")
)

// resolveDestination applies resolve to a link destination, keeping its angle
// brackets.
func resolveDestination(destination string, resolve func(string) (string, bool)) (string, bool) {
	if strings.HasPrefix(destination, "<") && strings.HasSuffix(destination, ">") {
		link, ok := resolve(destination[1 : len(destination)-1])
		return "<" + link + ">", ok
	}
	return resolve(destination)
}

// rewriteMarkdownLinks applies resolve to the target of every inline and
// reference link outside code. A link resolve rejects keeps its text; a
// rejected reference definition is removed.
func rewriteMarkdownLinks(markdown string, resolve func(string) (string, bool)) string {
	var out, prose []string
	flush := func() {
		if len(prose) > 0 {
			out = append(out, rewriteProse(strings.Join(prose, "\n"), resolve))
			prose = nil
		}
	}
	fence := ""
	for _, line := range strings.Split(markdown, "\n") {
		m := fenceLine.FindStringSubmatch(line)
		switch {
		case m != nil && fence == "":
			flush()
			fence = m[1]
			out = append(out, line)
		case fence != "":
			// A fence closes on a run of its character at least as long.
			if m != nil && m[1][0] == fence[0] && len(m[1]) >= len(fence) {
				fence = ""
			}
			out = append(out, line)
		default:
			prose = append(prose, line)
		}
	}
	flush()
	return strings.Join(out, "\n")
}

// rewriteProse rewrites the links of text outside fenced blocks, leaving code
// spans as they are.
func rewriteProse(text string, resolve func(string) (string, bool)) string {
	text = referenceLink.ReplaceAllStringFunc(text, func(definition string) string {
		m := referenceLink.FindStringSubmatch(definition)
		link, ok := resolveDestination(m[2], resolve)
		if !ok {
			return ""
		}
		return m[1] + link + m[3] + m[4]
	})
	spans := codeSpan.FindAllStringIndex(text, -1)
	inCode := func(at int) bool {
		for _, span := range spans {
			if at >= span[0] && at < span[1] {
				return true
			}
		}
		return false
	}
	var b strings.Builder
	last := 0
	for _, m := range inlineLink.FindAllStringSubmatchIndex(text, -1) {
		if inCode(m[0]) {
			continue
		}
		bang, label, target, title := text[m[2]:m[3]], text[m[4]:m[5]], text[m[6]:m[7]], text[m[8]:m[9]]
		// The image of a linked badge is a link of its own.
		label = rewriteProse(label, resolve)
		b.WriteString(text[last:m[0]])
		if link, ok := resolveDestination(target, resolve); ok {
			b.WriteString(bang + "[" + label + "](" + link + title + ")")
		} else {
			b.WriteString(label)
		}
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}
