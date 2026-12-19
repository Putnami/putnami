package next

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/procstat"
)

// RunScriptCommand is the runtime command a profile step runs:
// {runtime} run-script <script>.
const RunScriptCommand = "run-script"

// Package managers run-script runs a script with.
const (
	ManagerNPM  = "npm"
	ManagerPNPM = "pnpm"
	ManagerYarn = "yarn"
	ManagerBun  = "bun"
)

// lockfileManagers are the lockfiles run-script looks for, in order, with the
// package manager each belongs to.
var lockfileManagers = []struct{ name, manager string }{
	{"pnpm-lock.yaml", ManagerPNPM},
	{"yarn.lock", ManagerYarn},
	{"bun.lock", ManagerBun},
	{"bun.lockb", ManagerBun},
	{"package-lock.json", ManagerNPM},
	{"npm-shrinkwrap.json", ManagerNPM},
}

// RunScript runs the script args[0] of the package.json in the working
// directory, the app's, with the package manager PackageManager names. An
// app with no such script passes with nothing run.
func RunScript(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 || args[0] == "" {
		return errors.New("run-script takes one script name")
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	return runScript(dir, args[0], stdout, stderr)
}

// execCommand starts the package manager; swapped in tests.
var execCommand = func(dir, program string, args []string, stdout, stderr io.Writer) error {
	cmd := exec.Command(program, args...) //nolint:gosec // the app's own package manager, running the app's own script
	cmd.Dir = dir
	cmd.Stdin = nil
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return procstat.Run(cmd)
}

func runScript(dir, script string, stdout, stderr io.Writer) error {
	m, err := readManifest(dir, ".")
	if err != nil {
		return fmt.Errorf("package.json: %w", err)
	}
	if m == nil {
		return fmt.Errorf("%s holds no package.json", dir)
	}
	if m.Scripts[script] == "" {
		_, _ = fmt.Fprintf(stdout, "package.json has no %s script: nothing to run\n", script)
		return nil
	}
	manager := PackageManager(dir)
	if err := execCommand(dir, manager, []string{"run", script}, stdout, stderr); err != nil {
		return fmt.Errorf("%s run %s: %w", manager, script, err)
	}
	return nil
}

// PackageManager names the package manager of the app in dir: the
// packageManager field of the nearest package.json that has one, else the
// manager of the nearest lockfile, each looked for from dir up to the
// workspace root (the directory of putnami.workspace.json) or the filesystem
// root, else npm.
func PackageManager(dir string) string {
	dirs := searchedDirs(dir)
	for _, current := range dirs {
		if m, err := readManifest(current, "."); err == nil && m != nil {
			name, _, _ := strings.Cut(m.PackageManager, "@")
			switch name {
			case ManagerNPM, ManagerPNPM, ManagerYarn, ManagerBun:
				return name
			}
		}
	}
	for _, current := range dirs {
		for _, lock := range lockfileManagers {
			if info, err := os.Stat(filepath.Join(current, lock.name)); err == nil && info.Mode().IsRegular() {
				return lock.manager
			}
		}
	}
	return ManagerNPM
}

// searchedDirs are dir and its parents up to the workspace root (the directory
// of putnami.workspace.json) or the filesystem root, nearest first.
func searchedDirs(dir string) []string {
	var dirs []string
	for current := dir; ; {
		dirs = append(dirs, current)
		if _, err := os.Stat(filepath.Join(current, wsproto.WorkspaceConfigFilename)); err == nil {
			return dirs
		}
		parent := filepath.Dir(current)
		if parent == current {
			return dirs
		}
		current = parent
	}
}
