package orchestration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// fakeGoConfigFile names, at the root of a fake Go root, the real go command
// the fake forwards to and the file it records each call in.
const fakeGoConfigFile = "putnami-fake-go.json"

// fakeGoConfig is the content of fakeGoConfigFile.
type fakeGoConfig struct {
	// Real is the go command of the real Go root.
	Real string `json:"real"`
	// Log is the file each call appends its record to, one JSON line each.
	Log string `json:"log"`
	// Test is the process of the test that runs the CLI in-process: the walk
	// up the process tree stops there, below the runtimes of any run that
	// started the test itself.
	Test int `json:"test"`
	// Tools is the real root's tool directory, pkg/tool/<GOOS>_<GOARCH>,
	// when the fake root also records the tools it names (runAsFakeTool).
	Tools string `json:"tools,omitempty"`
}

// goCallRecord is one call of the fake go command.
type goCallRecord struct {
	// Command is PUTNAMI_JOB_NAME of the nearest extension runtime the call
	// descends from: the command whose task started it. Empty for a call
	// outside any task.
	Command string `json:"command,omitempty"`
	// Runtime is that runtime's executable base name, then its arguments
	// before --putnamiContext, such as ["putnami-go", "test-identity"].
	// Empty for a call outside any task.
	Runtime []string `json:"runtime,omitempty"`
	// Detached reports a call that descends neither from a task nor from
	// the test process, such as a background process of an earlier run.
	Detached bool `json:"detached,omitempty"`
	// Tool names the Go tool the call started, such as compile or link, for a
	// record of runAsFakeTool. Empty for a go call.
	Tool string `json:"tool,omitempty"`
	// Args are the go command's or the tool's arguments.
	Args []string `json:"args"`
}

// runAsFakeGo is the fake go command of TestTheColdRunGoCallsHoldTheirLedger:
// the test binary, copied as bin/go of a fake Go root whose other entries
// link to the real root's. It runs when the binary is started as go, records
// the call and execs the real go command with GOROOT set to the fake root,
// which the call keeps when its caller set it, so every go command a run
// starts, the ones a Go tool starts included, is this one. It reports false
// when the binary is not started as go.
func runAsFakeGo() bool {
	if filepath.Base(os.Args[0]) != "go" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		fakeGoFail(err)
	}
	root := filepath.Dir(filepath.Dir(exe))
	config := recordFakeCall(root, goCallRecord{Args: os.Args[1:]})
	env := os.Environ()
	if os.Getenv("GOROOT") == "" {
		env = append(env, "GOROOT="+root)
	}
	fakeGoFail(execProgram(config.Real, append([]string{config.Real}, os.Args[1:]...), env))
	return true
}

// fakeTools are the Go tools a fake root records when asked: the compiler and
// the linker, the processes a build starts for each package and each binary.
var fakeTools = []string{"compile", "link"}

// runAsFakeTool is a recorded Go tool of a fake root: the test binary, copied
// as pkg/tool/<GOOS>_<GOARCH>/<tool>. It records the call and execs the real
// tool, which answers -V=full as it does, so the go command keys its build
// cache as with the real root. It reports false when the binary is not
// started as one of fakeTools.
func runAsFakeTool() bool {
	name := filepath.Base(os.Args[0])
	if !slices.Contains(fakeTools, name) {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		fakeGoFail(err)
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(exe))))
	config := recordFakeCall(root, goCallRecord{Tool: name, Args: os.Args[1:]})
	real := filepath.Join(config.Tools, name)
	fakeGoFail(execProgram(real, append([]string{real}, os.Args[1:]...), os.Environ()))
	return true
}

// recordFakeCall reads the configuration of the fake root at root, names the
// task the call descends from and appends the record to the log.
func recordFakeCall(root string, record goCallRecord) fakeGoConfig {
	data, err := os.ReadFile(filepath.Join(root, fakeGoConfigFile))
	if err != nil {
		fakeGoFail(err)
	}
	var config fakeGoConfig
	if err := json.Unmarshal(data, &config); err != nil {
		fakeGoFail(err)
	}
	record.Command, record.Runtime, record.Detached = taskAncestor(os.Getppid(), config.Test)
	line, err := json.Marshal(record)
	if err != nil {
		fakeGoFail(err)
	}
	log, err := os.OpenFile(config.Log, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		fakeGoFail(err)
	}
	// One write per record: the calls of one task may run at once.
	if _, err := log.Write(append(line, '\n')); err != nil {
		fakeGoFail(err)
	}
	if err := log.Close(); err != nil {
		fakeGoFail(err)
	}
	return config
}

// taskAncestor walks the process tree up from pid to the nearest extension
// runtime, a process started with --putnamiContext, and returns the command
// its environment names and its executable and arguments before that flag. A
// test binary or a tool the runtime started clears the job's variables from
// its children, so the command is read from the runtime itself. The walk stops
// at the test process stop: a call that reaches it with no runtime on the way
// is the engine's, and one that never reaches it is detached.
func taskAncestor(pid, stop int) (string, []string, bool) {
	for pid > 1 && pid != stop {
		cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
		if err != nil {
			return "", nil, true
		}
		argv := strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00")
		for i, arg := range argv {
			if arg != "--putnamiContext" || i == 0 {
				continue
			}
			runtime := append([]string{filepath.Base(argv[0])}, argv[1:i]...)
			return processEnv(pid, "PUTNAMI_JOB_NAME"), runtime, false
		}
		pid = parentPID(pid)
	}
	return "", nil, pid != stop
}

// processEnv is the value of name in the environment process pid started with.
func processEnv(pid int, name string) string {
	environ, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	for _, entry := range bytes.Split(environ, []byte{0}) {
		if value, ok := strings.CutPrefix(string(entry), name+"="); ok {
			return value
		}
	}
	return ""
}

// parentPID is the parent of process pid, or 0. The fourth field of
// /proc/<pid>/stat, counting the command name as one, is the parent; the name
// is in parentheses and may hold spaces, so the fields are read after its last
// closing one.
func parentPID(pid int) int {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0
	}
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 {
		return 0
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 2 {
		return 0
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0
	}
	return ppid
}

// fakeGoFail ends the fake go command on an error of its own.
func fakeGoFail(err error) {
	_, _ = fmt.Fprintf(os.Stderr, "fake go: %v\n", err)
	os.Exit(2)
}
