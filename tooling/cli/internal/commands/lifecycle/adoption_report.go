package lifecycle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/sdk/extension/procstat"
	"go.putnami.dev/tooling/cli/internal/git"
	"go.putnami.dev/tooling/cli/internal/iox"
)

// The adoption report: what init, or a project create, leaves unadopted in a
// repository it did not write, and how to adopt it. Each line names a file and
// the step that adopts it; the report changes nothing.

// configurationDir is the project directory whose files the application
// frameworks read as configuration.
const configurationDir = "conf"

// rootNotAdoptedLine is the report line of a root marker init found when the
// sync adopted no project: the workspace root is never a project, so a
// single-package repository adopts nothing until its package moves under a
// directory. A root marker beside adopted members, such as a workspace
// manifest, is not named. "" when there is nothing to name.
func rootNotAdoptedLine(root string, adopted []initDetection, adoptedProjects int) string {
	if adoptedProjects > 0 {
		return ""
	}
	for _, detection := range adopted {
		if detection.dir != "." {
			continue
		}
		for _, marker := range detection.language.Markers {
			if holdsAny(root, []string{marker}) {
				return fmt.Sprintf("%s at the root: the workspace root is not a project; move the package under a directory, such as apps/<name>, and list that path in the includes of %s, which putnami projects sync does", marker, wsproto.WorkspaceConfigFilename)
			}
		}
	}
	return ""
}

// machineLocalEnvironments are the environments whose configuration file
// overrides a machine's own settings and may hold credentials, as the
// TypeScript build's machine-local environments: their conf/.env.<environment>.yaml
// is meant to stay out of Git.
var machineLocalEnvironments = map[string]bool{"local": true, "prod": true}

// rootTSConfigLine is the report line of a root tsconfig.json that was there
// before init, when init rendered a TypeScript starter project: the starter
// extends the root tsconfig.json, which install writes from the extension's
// defaults only when there is none, so it takes that file's compiler options
// instead of Putnami's. A rebuilt workspace (--force) may hold the file an
// earlier install wrote, and an adoption without a starter keeps the base its
// projects already extend: neither is named. "" when there is nothing to name.
func rootTSConfigLine(root string, existedBefore, renderedStarter bool) string {
	if !existedBefore || !renderedStarter || !holdsAny(root, []string{rootTSConfig}) {
		return ""
	}
	if !slices.Contains(wsproto.Load(root).Extensions.Names(), typeScriptExtension) {
		return ""
	}
	return rootTSConfig + " at the root: it was there before init, and the new project extends it as its base instead of Putnami's; to take the Putnami base, fold its options into the tsconfig.json of the app it configures and remove it, then run putnami install, which writes the Putnami base"
}

// rootTSConfig is the configuration the TypeScript projects of a workspace
// extend.
const rootTSConfig = "tsconfig.json"

// typeScriptExtension is the extension that reads rootTSConfig.
const typeScriptExtension = "@putnami/typescript"

// projectConfigurationFiles are the committed configuration files of the
// project at rel that exist: conf/.env.yaml and each conf/.env.<environment>.yaml
// of an environment that is not machine-local. conf/.secrets.<environment>.yaml
// files are meant to stay out of Git and are not among them.
func projectConfigurationFiles(root, rel string) []string {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(rel), configurationDir))
	if err != nil {
		return nil
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, ".env.") || !strings.HasSuffix(name, ".yaml") {
			continue
		}
		if environment := strings.TrimSuffix(strings.TrimPrefix(name, ".env."), ".yaml"); machineLocalEnvironments[environment] {
			continue
		}
		files = append(files, path.Join(rel, configurationDir, name))
	}
	sort.Strings(files)
	return files
}

// ignoredConfigurationLines are the report lines of the committed
// configuration files of projects that Git ignores, each with the rule that
// hides it and the negation that commits it. A tracked file is committed
// already and is not named; outside a Git work tree, or when Git cannot
// answer, nothing is.
func ignoredConfigurationLines(ctx context.Context, root string, projects []string) []string {
	var candidates []string
	for _, project := range projects {
		if project == "" || project == "." {
			continue
		}
		candidates = append(candidates, projectConfigurationFiles(root, project)...)
	}
	if len(candidates) == 0 {
		return nil
	}
	rules, err := gitIgnoreRules(ctx, root, candidates)
	if err != nil || len(rules) == 0 {
		return nil
	}
	prefix := workTreePrefix(root)
	var lines []string
	for _, file := range candidates {
		rule, ok := rules[file]
		if !ok {
			continue
		}
		lines = append(lines, ignoredConfigurationLine(file, prefix, rule))
	}
	return lines
}

// ignoreRule is the rule Git answers for an ignored path: the file that holds
// it, relative to the root of the work tree unless it lies outside it, its
// line and its pattern.
type ignoreRule struct {
	source, line, pattern string
}

// workTreePrefix is the path of root below the root of its Git work tree,
// "" at the work tree root, with a trailing slash otherwise.
func workTreePrefix(root string) string {
	top, err := git.WorkTreeRoot(root)
	if err != nil || top == "" {
		return ""
	}
	resolvedTop, err1 := filepath.EvalSymlinks(top)
	resolvedRoot, err2 := filepath.EvalSymlinks(root)
	if err1 != nil || err2 != nil {
		return ""
	}
	rel, err := filepath.Rel(resolvedTop, resolvedRoot)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	return filepath.ToSlash(rel) + "/"
}

// ignoredConfigurationLine is the report line of file, relative to the
// workspace root, which Git ignores by rule. prefix is the workspace root below
// the work tree root. The negation goes in the .gitignore that holds the
// rule, relative to that file's directory, since a deeper .gitignore wins over
// a shallower one; a rule from outside the work tree's .gitignore files is
// overridden by the work tree root's. A rule that ignores a parent directory
// is named as one to narrow: Git re-includes no file under an ignored
// directory.
func ignoredConfigurationLine(file, prefix string, rule ignoreRule) string {
	source := workspacePath(rule.source, prefix)
	where := fmt.Sprintf("%s:%s %s", source, rule.line, rule.pattern)
	pattern := strings.TrimSuffix(rule.pattern, "/")
	if matched, _ := path.Match(path.Base(pattern), path.Base(file)); strings.HasSuffix(rule.pattern, "/") || !matched {
		return fmt.Sprintf("%s: Git ignores its directory (%s), and Putnami reads it as committed configuration; narrow that rule in %s, since Git commits no file under an ignored directory", file, where, source)
	}
	inTree := prefix + file
	gitignore, negation := workspacePath(".gitignore", prefix), "!/"+inTree
	if path.Base(rule.source) == ".gitignore" && !path.IsAbs(rule.source) && !strings.HasPrefix(rule.source, "..") {
		dir := path.Dir(rule.source)
		gitignore = source
		if dir != "." {
			negation = "!/" + strings.TrimPrefix(inTree, dir+"/")
		}
	}
	return fmt.Sprintf("%s: Git ignores it (%s), and Putnami reads it as committed configuration; commit it by adding the line %s to %s, after that rule", file, where, negation, gitignore)
}

// workspacePath is rel, a path relative to the root of the work tree, as a
// path relative to the workspace root that lies at prefix below it, the
// frame of every other path the report names. A path outside the work tree,
// such as a global excludes file, is kept as Git gave it.
func workspacePath(rel, prefix string) string {
	if prefix == "" || path.IsAbs(rel) || filepath.IsAbs(rel) {
		return rel
	}
	if trimmed, ok := strings.CutPrefix(rel, prefix); ok {
		return trimmed
	}
	return strings.Repeat("../", strings.Count(prefix, "/")) + rel
}

// gitIgnoreRules asks Git, in one call, which of paths its ignore rules
// exclude, and answers each excluded path with the rule that excludes it. A
// path a negated rule matches is not excluded.
func gitIgnoreRules(ctx context.Context, root string, paths []string) (map[string]ignoreRule, error) {
	var stdin bytes.Buffer
	for _, p := range paths {
		stdin.WriteString(p)
		stdin.WriteByte(0)
	}
	cmd := exec.CommandContext(ctx, gitread.Executable(), "-c", "core.fsmonitor=false", "check-ignore", "-v", "-z", "--stdin")
	cmd.Dir = root
	cmd.Env = gitread.RepositoryEnvironment(os.Environ())
	cmd.Stdin = &stdin
	out, err := procstat.Output(cmd, procstat.Git)
	rules := map[string]ignoreRule{}
	if err != nil {
		var exit *exec.ExitError
		// Exit 1 is Git's documented "none of the paths are ignored".
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return rules, nil
		}
		return nil, fmt.Errorf("git check-ignore: %w", err)
	}
	// -v -z answers four fields per path: source, line, pattern, path.
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+3 < len(fields); i += 4 {
		source, line, pattern, file := fields[i], fields[i+1], fields[i+2], fields[i+3]
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		rules[file] = ignoreRule{source: source, line: line, pattern: pattern}
	}
	return rules, nil
}

// printNotAdopted writes the adoption report lines under a heading, or
// nothing when there are none.
func printNotAdopted(w io.Writer, lines []string) {
	if len(lines) == 0 {
		return
	}
	iox.Fprintln(w, "  Not adopted:")
	for _, line := range lines {
		iox.Fprintf(w, "    %s\n", line)
	}
	iox.Fprintln(w)
}
