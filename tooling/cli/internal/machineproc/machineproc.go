// Package machineproc is the machine process: one supervisor per
// machine and user, and behind it one engine worker per CLI build in use. A
// run that a worker serves is the same code as a run in its own process; the
// worker only keeps the process warm between runs. A run never depends on the
// machine process: any doubt, refusal or failure runs it in its own process.
package machineproc

import (
	"os"
	"os/exec"
	"runtime"
	"strings"

	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// ProtocolVersion is the version of the client ↔ supervisor and supervisor ↔
// worker protocols. It changes by addition only: a
// supervisor serves every version from 1 to its own. Version 2 adds the CPU
// admission of section 5.
const ProtocolVersion = 2

// Env turns the machine process on or off for one command: "on" or "off".
// It overrides the user's setting (Setting).
const Env = "PUTNAMI_MACHINE"

// SettleEnv set to "off" in a command's environment keeps the worker that
// serves it from settling it (settle_unix.go): the worker then holds the run
// only when the run itself executed nothing.
const SettleEnv = "PUTNAMI_MACHINE_SETTLE"

// inWorker is set in a worker: the commands it runs never go through the
// machine process again. It is no environment variable, which an env-input
// glob of a key could read.
var inWorker bool

// ReleaseDetached lets go of cmd, a process started detached from the run
// that started it (proctree.StartDetached), which outlives the run. A CLI
// process releases it: the process exits soon after, and the child's new
// parent reaps it when it ends. A worker outlives its runs, and a child it
// never waits stays a zombie until the worker exits, so a worker waits that
// child in the background instead. It waits that child
// alone, never any child, so no other wait of the process loses the status it
// expects.
func ReleaseDetached(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if inWorker {
		go func() { _ = cmd.Wait() }()
		return nil
	}
	return cmd.Process.Release()
}

// jobEnv is set in the environment of every job a run starts
// (scheduler.JobEnvironment): a CLI that sees it is a nested run.
const jobEnv = "PUTNAMI_JOB_NAME"

// Refusal codes a supervisor or worker answers.
const (
	CodeOutdated = "machine.supervisor_outdated"
	CodeIdentity = "machine.identity"
	CodeBusy     = "machine.busy"
	CodeStopping = "machine.stopping"
	CodeContext  = "machine.context"
	CodeTerminal = "machine.terminal"
)

// request is what a client sends the supervisor, and the supervisor the
// worker it routes a run to.
type request struct {
	Protocol int `json:"protocol"`
	// Op is "run", "status" or "stop"; from a supervisor to its worker, "run",
	// "grant" or "others".
	Op string `json:"op"`
	// Others is, with "others", how many other workers of the supervisor
	// serve a run.
	Others int `json:"others,omitempty"`
	// Grant is the acquire request a "grant" answers.
	Grant uint64 `json:"grant,omitempty"`
	// ShareMilli is the run's share of the machine when a "grant" was given,
	// in thousandths of a CPU: the most a subprocess of the run is granted.
	ShareMilli int `json:"shareMilli,omitempty"`
	// SupervisorProtocol is the protocol of the supervisor that forwards a run
	// to its worker: from admissionProtocol on, the worker may ask it for CPU.
	SupervisorProtocol int `json:"supervisorProtocol,omitempty"`
	// CPUShare is the client's CPU share setting, read from the client's own
	// Putnami home (ReadCPUShare): with CPUShareFair, the worker asks for CPU.
	CPUShare string `json:"cpuShare,omitempty"`
	// Build is the client's build identity (fileindex.BuildIdentity).
	Build string `json:"build,omitempty"`
	// Executable is the path of the client's executable, which the supervisor
	// starts as the worker of its build.
	Executable string `json:"executable,omitempty"`
	// The run's process context.
	Args  []string `json:"args,omitempty"`
	Env   []string `json:"env,omitempty"`
	Dir   string   `json:"dir,omitempty"`
	Umask int      `json:"umask,omitempty"`
	// Fingerprint is processFingerprint of the client: a worker whose own
	// differs refuses the run.
	Fingerprint string `json:"fingerprint,omitempty"`
	// Terminal says the client's stdin and stdout are a terminal: the worker
	// gives the run a pseudo-terminal whose master the client relays.
	Terminal bool `json:"terminal,omitempty"`
	// StderrTerminal says the client's stderr is that terminal too.
	StderrTerminal bool `json:"stderrTerminal,omitempty"`
}

// MemoryDecision is whether the last request a worker served could have been
// answered from memory, and why not.
type MemoryDecision struct {
	Time       string `json:"time"`
	Root       string `json:"root"`
	Answerable bool   `json:"answerable"`
	Reason     string `json:"reason"`
	// Answered says the scheduler answered every plan of the run from the
	// records the held run left, with no lookup, key or restore.
	Answered bool `json:"answered"`
	// PlanSkipped says the engine answered every run of the request from
	// what the held run loaded and planned: no workspace load, runtime
	// synchronization, probe, selection or plan.
	PlanSkipped bool `json:"planSkipped"`
	// VersionsHeld says every engine run of the request that would read the
	// version snapshot from Git took the one the held run read instead.
	VersionsHeld bool `json:"versionsHeld"`
	// FinalizersHeld says every engine run of the request that reached its
	// finalizers replayed what the held run's did, the spec gate's record
	// included, instead of running them.
	FinalizersHeld bool `json:"finalizersHeld"`
	// DispatchHeld says App.Run took what the held run's App.Run loaded
	// before it dispatched, the workspace configuration and the extensions
	// its dispatch discovered, instead of loading them.
	DispatchHeld bool `json:"dispatchHeld"`
	// Kept says the run that followed is held for the next request, or why
	// not.
	Kept string `json:"kept"`
	// Sampled is how many of the input record's sampled answers the run used
	// the worker collected again once the run returned, and SampledMillis
	// how long the checks took.
	Sampled       int   `json:"sampled,omitempty"`
	SampledMillis int64 `json:"sampledMillis,omitempty"`
	// Withdrawn names the sampled answer that differed from its collection
	// once the run returned: the worker discarded the input record and
	// withdrew every run it held. Empty when none differed.
	Withdrawn string `json:"withdrawn,omitempty"`
	// Settle says the request was the worker's own settling run: the request
	// it served last, run again answer-only once it returned, so that the
	// worker holds it.
	Settle bool `json:"settle,omitempty"`
	// ChangedTree says the worktree changed since the held run, and nothing
	// else the decision witnesses moved: the run's plans weighed the changed
	// paths against the held records. TasksAnswered counts the tasks they
	// answered from a record, and TasksKeyed those they keyed.
	ChangedTree   bool `json:"changedTree,omitempty"`
	TasksAnswered int  `json:"tasksAnswered,omitempty"`
	TasksKeyed    int  `json:"tasksKeyed,omitempty"`
	// DigestsAnswered counts the input digests the run's file index answered
	// from its record, and FilesRead the files it read.
	DigestsAnswered int `json:"digestsAnswered,omitempty"`
	FilesRead       int `json:"filesRead,omitempty"`
	// WorkspaceLoads counts the workspace loads the run computed: App.Run's
	// load before it dispatched a job command, and the load of each engine
	// run that computed its phases 1 to 3. PlansComputed counts those engine
	// runs, which planned too; an engine run that took what the held run
	// computed counts in neither.
	WorkspaceLoads int `json:"workspaceLoads,omitempty"`
	PlansComputed  int `json:"plansComputed,omitempty"`
	// Replanned says why an engine run offered the held run on a changed
	// tree loaded and planned: a changed path reached what its phases read.
	Replanned string `json:"replanned,omitempty"`
	// Reprobed names the providers the probe asked again, on a changed tree
	// whose changed paths include a metadata input of theirs, before an
	// engine run took what the held run loaded and planned.
	Reprobed []string `json:"reprobed,omitempty"`
	// ProjectsReloaded counts the project configurations an engine run read
	// again on a changed tree where only project configurations moved what
	// its phases read; it took the rest of what the held run loaded, and
	// counts in neither WorkspaceLoads nor PlansComputed. UnitsComputed counts
	// the per-project units its plan computed again, for the projects
	// ProjectsReplanned names, and UnitsReused those it took from the held
	// run.
	ProjectsReloaded  int      `json:"projectsReloaded,omitempty"`
	ProjectsReplanned []string `json:"projectsReplanned,omitempty"`
	UnitsComputed     int      `json:"unitsComputed,omitempty"`
	UnitsReused       int      `json:"unitsReused,omitempty"`
	// CacheLookups counts the tasks whose entry the run's plans looked up in
	// the store; a task answered from memory is not looked up.
	CacheLookups int `json:"cacheLookups,omitempty"`
}

// Reply answers a request.
type Reply struct {
	Protocol int    `json:"protocol"`
	OK       bool   `json:"ok"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
	// Status is the answer to a status request.
	Status *Status `json:"status,omitempty"`
}

// event is what a worker sends a client it serves.
type event struct {
	// Ready says the worker took the request and waits for the client's go:
	// a client that waited too long runs the command itself and never sends
	// it, so a command never runs twice.
	Ready bool `json:"ready,omitempty"`
	// Terminal says Ready carries the master of the run's pseudo-terminal.
	Terminal bool `json:"terminal,omitempty"`
	// Started says the run has begun.
	Started bool `json:"started,omitempty"`
	// Exit is the run's exit code, its last event.
	Exit *int `json:"exit,omitempty"`
	// Refused is a refusal before the run began; the client runs it itself.
	Refused string `json:"refused,omitempty"`
	// Lost says the worker ended during the run, after the supervisor ended
	// what the run had started: the client runs the command itself.
	Lost bool `json:"lost,omitempty"`
}

// clientSignal is what a client sends the worker that serves it: "go" once it
// read Ready, then "interrupt" or "terminate" as it receives them.
type clientSignal struct {
	Signal string `json:"signal"`
}

// control is what a worker and its supervisor exchange.
type control struct {
	Op string `json:"op"` // "ready", "done", "held", "acquire", "release"
	// HeldBytes is the worker's heap in use after a run; with "held", once
	// the run's garbage is collected.
	HeldBytes uint64 `json:"heldBytes,omitempty"`
	// ID names an acquire request, and the release that returns it.
	ID uint64 `json:"id,omitempty"`
	// CPUMilli is the CPU an acquire asks for, in thousandths of a CPU.
	CPUMilli int `json:"cpuMilli,omitempty"`
	// CapacityMilli is the CPU capacity the run's scheduler admits against.
	CapacityMilli int `json:"capacityMilli,omitempty"`
}

// Status describes the supervisor and its workers.
type Status struct {
	Protocol   int            `json:"protocol"`
	PID        int            `json:"pid"`
	Started    string         `json:"started"`
	Executable string         `json:"executable"`
	Workers    []WorkerStatus `json:"workers"`
}

// WorkerStatus describes one worker.
type WorkerStatus struct {
	Build      string `json:"build"`
	PID        int    `json:"pid"`
	Executable string `json:"executable"`
	Busy       bool   `json:"busy"`
	Runs       int    `json:"runs"`
	LastUsed   string `json:"lastUsed"`
	HeldBytes  uint64 `json:"heldBytes"`
}

// platform is the operating system the process runs on; a test sets another.
var platform = runtime.GOOS

// supported reports whether this platform has a machine process: Linux and
// macOS (Windows support is suspended).
func supported() bool {
	return platform == "linux" || platform == "darwin"
}

// hosted reports whether this process is a hosted run: it captured a run
// credential (`--credential-fd`).
var hosted = runcredential.Hosted

// Decision is whether a command may go through the machine process, and why
// not when it may not.
type Decision struct {
	Use    bool
	Reason string
}

// Decide is the machine process's switch for one command, from the
// environment getenv reads and the user's setting: off in CI, in a hosted or
// nested run, when PUTNAMI_MACHINE or the setting says off, and on platforms
// without one, whatever PUTNAMI_MACHINE or the setting says for the first
// four. defaultOn is the default when neither says.
func Decide(getenv func(string) string, setting string, defaultOn bool) Decision {
	switch {
	case !supported():
		return Decision{Reason: "platform"}
	case inWorker || getenv(jobEnv) != "":
		return Decision{Reason: "nested"}
	case hosted():
		return Decision{Reason: "hosted"}
	case inCI(getenv):
		return Decision{Reason: "ci"}
	}
	switch strings.ToLower(strings.TrimSpace(getenv(Env))) {
	case "off", "0", "false", "no":
		return Decision{Reason: "env"}
	case "on", "1", "true", "yes":
		return Decision{Use: true}
	}
	switch setting {
	case SettingOff:
		return Decision{Reason: "setting"}
	case SettingOn:
		return Decision{Use: true}
	}
	if !defaultOn {
		return Decision{Reason: "default"}
	}
	return Decision{Use: true}
}

// CIVariables are set by CI services; those that set none of them set CI.
var CIVariables = []string{"CI", "TF_BUILD", "JENKINS_URL", "BUILD_ID", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID", "BUILDKITE", "GITLAB_CI", "GITHUB_ACTIONS", "CIRCLECI", "BITBUCKET_BUILD_NUMBER"}

// inCI reports whether the command runs in a CI service.
func inCI(getenv func(string) string) bool {
	for _, name := range CIVariables {
		if truthy(getenv(name)) {
			return true
		}
	}
	return false
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// processEnv is the environment the process started with, before the CLI
// takes any variable out of it (SaveProcessContext).
var processEnv []string

// SaveProcessContext records the process's environment as it started. The
// client sends it to the worker, which runs the command with it: the CLI
// later removes variables it captures (reporter selections, credentials).
func SaveProcessContext() {
	processEnv = os.Environ()
}
