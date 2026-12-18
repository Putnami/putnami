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
	"sort"
	"strings"

	"go.putnami.dev/sdk/extension/gitread"
	"go.putnami.dev/sdk/extension/procstat"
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
				return fmt.Sprintf("%s at the root: the workspace root is not a project; move the package under a directory, such as apps/<name>, then run putnami projects sync", marker)
			}
		}
	}
	return ""
}

// projectConfigurationFiles are the committed configuration files of the
// project at rel that exist: conf/.env.yaml and each conf/.env.<environment>.yaml.
// conf/.secrets.<environment>.yaml files are meant to stay out of Git and are
// not among them.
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
	if err != nil {
		return nil
	}
	var lines []string
	for _, file := range candidates {
		rule, ok := rules[file]
		if !ok {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: Git ignores it (%s), and Putnami reads it as committed configuration; commit it by adding the line !/%s to .gitignore", file, rule, file))
	}
	return lines
}

// gitIgnoreRules asks Git, in one call, which of paths its ignore rules
// exclude, and answers each excluded path with the rule that excludes it, as
// "<source>:<line> <pattern>". A path a negated rule matches is not excluded.
func gitIgnoreRules(ctx context.Context, root string, paths []string) (map[string]string, error) {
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
	rules := map[string]string{}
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
		rules[file] = fmt.Sprintf("%s:%s %s", source, line, pattern)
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
