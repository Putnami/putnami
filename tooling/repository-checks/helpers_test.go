package repositorychecks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// workspaceManifest is the file that marks the repository root.
const workspaceManifest = "putnami.workspace.json"

// repositoryRoot walks up from the test's working directory, the project root,
// to the directory holding the workspace manifest.
func repositoryRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, workspaceManifest)); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no %s above the test working directory", workspaceManifest)
		}
		dir = parent
	}
}

// cliModuleRoot returns the root of the CLI module whose committed documents
// these checks read.
func cliModuleRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(repositoryRoot(t), filepath.FromSlash(cliModuleDir))
}

// projectRoot returns this project's own root.
func projectRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(repositoryRoot(t), filepath.FromSlash(ProjectDir))
}

// readRepositoryFile returns the contents of a repository-relative file.
func readRepositoryFile(t *testing.T, repoPath string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repositoryRoot(t), filepath.FromSlash(repoPath)))
	if err != nil {
		t.Fatalf("read %s: %v", repoPath, err)
	}
	return string(data)
}

// specFragmentDirEnv names the directory the test job collects spec-check
// observations from. The fragment written below is the observation shape of
// the features protocol's spectest package: this module imports nothing from
// the repository, so it writes the same document itself.
const specFragmentDirEnv = "PUTNAMI_SPEC_FRAGMENTS"

type specFragment struct {
	Feature     string `json:"feature"`
	Requirement string `json:"requirement"`
	Check       string `json:"check"`
	Status      string `json:"status"`
	File        string `json:"file"`
	Symbol      string `json:"symbol"`
}

// proves records that the calling test proves one check of a requirement of a
// feature. The test's outcome, read when it ends, is the observation's status:
// passed, failed or skipped. Without a collection directory it records
// nothing.
func proves(t *testing.T, feature, requirement, check string) {
	t.Helper()
	directory := os.Getenv(specFragmentDirEnv)
	if directory == "" {
		return
	}
	_, file, _, _ := runtime.Caller(1)
	symbol := t.Name()
	if index := strings.IndexByte(symbol, '/'); index >= 0 {
		symbol = symbol[:index]
	}
	fragment := specFragment{Feature: feature, Requirement: requirement, Check: check, File: file, Symbol: symbol}
	t.Cleanup(func() {
		switch {
		case t.Failed():
			fragment.Status = "failed"
		case t.Skipped():
			fragment.Status = "skipped"
		default:
			fragment.Status = "passed"
		}
		writeSpecFragment(directory, fragment)
	})
}

// writeSpecFragment publishes one fragment atomically under the digest of its
// bytes. A write failure is silent: a missing observation resolves as missing
// evidence, the fail-closed direction, and a full disk must not turn a green
// test red from inside its cleanup.
func writeSpecFragment(directory string, fragment specFragment) {
	encoded, err := json.Marshal(fragment)
	if err != nil {
		return
	}
	sum := sha256.Sum256(encoded)
	final := filepath.Join(directory, hex.EncodeToString(sum[:16])+".json")
	staging, err := os.CreateTemp(directory, ".fragment-*.tmp")
	if err != nil {
		return
	}
	name := staging.Name()
	_, writeErr := staging.Write(encoded)
	closeErr := staging.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(name)
		return
	}
	if err := os.Rename(name, final); err != nil {
		_ = os.Remove(name)
	}
}

// requireShell skips a test that runs a shell script where no POSIX shell is.
func requireShell(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable on this platform")
	}
}

// repositoryPaths returns the repository root and the paths of the candidate
// cut that the work tree holds.
func repositoryPaths(t *testing.T) (string, []string) {
	t.Helper()
	root := repositoryRoot(t)
	paths, err := candidatePathsOnly(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, paths
}

// repositoryFileReader reads a repository-relative path under root. A path the
// work tree deleted reads as fs.ErrNotExist.
func repositoryFileReader(root string) func(string) (string, error) {
	return func(path string) (string, error) {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		return string(data), err
	}
}

// isFixturePath reports whether a repository path lies under a testdata/ or
// fixtures/ directory, whose files only look like what the checks read.
func isFixturePath(path string) bool {
	for _, part := range strings.Split(path, "/") {
		if part == "testdata" || part == "fixtures" {
			return true
		}
	}
	return false
}

// packageManifest is the part of a package.json the checks read.
type packageManifest struct {
	Name                 string            `json:"name"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	BundleDependencies   bundledNames      `json:"bundleDependencies"`
	BundledDependencies  bundledNames      `json:"bundledDependencies"`
	PeerDependenciesMeta map[string]struct {
		Optional bool `json:"optional"`
	} `json:"peerDependenciesMeta"`
}

// bundledNames is a bundleDependencies field: a list of names, or a boolean
// that bundles the dependencies already listed and names no other package.
type bundledNames []string

func (names *bundledNames) UnmarshalJSON(data []byte) error {
	var all bool
	if json.Unmarshal(data, &all) == nil {
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*names = list
	return nil
}

// workflowLinesMatching returns, for each workflow among paths, the lines that
// pattern matches, as `path:line` findings. A workflow is any file under
// .github/workflows/.
func workflowLinesMatching(paths []string, read func(string) (string, error), pattern *regexp.Regexp) (workflows int, findings []string, err error) {
	for _, path := range paths {
		if !strings.HasPrefix(path, ".github/workflows/") {
			continue
		}
		content, readErr := read(path)
		if errors.Is(readErr, fs.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return workflows, findings, readErr
		}
		workflows++
		for number, line := range strings.Split(content, "\n") {
			if pattern.MatchString(line) {
				findings = append(findings, fmt.Sprintf("%s:%d: %s", path, number+1, strings.TrimSpace(line)))
			}
		}
	}
	return workflows, findings, nil
}

// assertFindings fails unless findings are exactly want, in any order.
func assertFindings(t *testing.T, findings []string, want ...string) {
	t.Helper()
	expected := make(map[string]bool, len(want))
	for _, finding := range want {
		expected[finding] = true
	}
	if len(findings) != len(expected) {
		t.Fatalf("findings = %q, want %q", findings, want)
	}
	for _, finding := range findings {
		if !expected[finding] {
			t.Errorf("unexpected finding %q; want %q", finding, want)
		}
	}
}
