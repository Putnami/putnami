// Package toolchain resolves the runtime toolchains an extension declares
// against the workspace lock: it probes each candidate executable, records the
// resolution on the extension, derives the child environment a task runs with,
// and names the identity every cache key carries for the toolchains a job uses.
package toolchain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	model "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/sdk/extension/envkeys"
	"go.putnami.dev/sdk/extension/procstat"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey/framing"
	"go.putnami.dev/tooling/cli/internal/jobs/machineprobe"
	"go.putnami.dev/tooling/cli/internal/jobs/procdeadline"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/store"
)

const unavailableRuntimeToolchainIdentity = "unavailable"

// ToolchainProvisioningCommand is the well-known verb whose tasks install the
// workspace's language ecosystem. Its run can need a toolchain the machine does
// not hold: an extension pins no release of a toolchain the workspace does not
// declare yet, such as Go before a go.work names one, and a hosted or offline
// run installs no pinned archive. Its toolchain references therefore resolve
// as if optional: a missing pin, a missing host integrity or no matching
// candidate yields the unavailable identity instead of failing the run, so a
// workspace whose lock does not pin a toolchain yet can always be installed. A
// reference that a planned job of another command also requires resolves
// strictly, and a job of any other command never runs on a provisioning
// resolution while a lock exists (RequirePlannedRuntimeToolchains,
// EnsureJobRuntimeToolchains). The prepare toolchains of a local-source
// extension resolve the same way only in a run whose every active command is
// ToolchainProvisioningCommand (ProvisioningOnlyRun).
//
// extensionproto.WorkspaceFetchCommand, which a hosted run starts before the
// installers, resolves the same way (IsToolchainProvisioningCommand). So does
// ProjectSetupCommand.
const ToolchainProvisioningCommand = "workspace-install"

// ProjectSetupCommand is the job `putnami projects create` runs in the
// extension of the template it rendered. Its prepare stage writes the files a
// pin derives from (a new Go project's go.work) before any pin exists: create
// runs that stage when a toolchain the job requires does not resolve
// (UnresolvedRuntimeToolchainLocks), pins and installs it, then runs the job.
const ProjectSetupCommand = "project-setup"

// IsToolchainProvisioningCommand reports whether command, or the command a
// pipeline step job belongs to, is ToolchainProvisioningCommand,
// extensionproto.WorkspaceFetchCommand, which runs before it, or
// ProjectSetupCommand.
func IsToolchainProvisioningCommand(command string) bool {
	switch extensionproto.BaseCommandName(command) {
	case ToolchainProvisioningCommand, extensionproto.WorkspaceFetchCommand, ProjectSetupCommand:
		return true
	}
	return false
}

// ProvisioningOnlyRun reports whether the run's active commands, dependency
// closure included, are all ToolchainProvisioningCommand. Such a run starts no
// job or hook that another command's pin is meant to stop, so its extension
// runtimes may be prepared without a usable pin. A prepared runtime's digest
// carries the unavailable identity, so it is never served to a pinned run.
func ProvisioningOnlyRun(activeCommands map[string]bool) bool {
	provisioning := false
	for command, active := range activeCommands {
		if !active {
			continue
		}
		if !IsToolchainProvisioningCommand(command) {
			return false
		}
		provisioning = true
	}
	return provisioning
}

// runtimeToolchainMu guards every read and write of
// ExtensionDescription.RuntimeToolchains. Resolution normally completes in the
// single-threaded synchronization stage, but a hand-built or internal job can
// still reach EnsureJobRuntimeToolchains from a scheduler worker, and the same
// extension description is shared by every job that uses it. The critical
// sections are a map lookup or one probe, so serializing them also stops two
// workers from probing the same executable twice.
var runtimeToolchainMu sync.Mutex

// resolveRuntimeToolchainsForCommands resolves the requirements of the tasks
// the selected commands can run, before project selection, planning and every
// cache key. Resolving here rather than per job is what makes the resolved
// identity an INPUT to the key: a job that resolved its toolchain after the key
// was computed would be stored under an identity it did not run with.
//
// The scan is command-scoped, not manifest-scoped: a run that plans no task of
// an extension pays no probe for its toolchains.
func resolveRuntimeToolchainsForCommands(
	workspaceRoot string,
	exts []*model.ExtensionDescription,
	activeCommands map[string]bool,
	base []string,
) error {
	return resolveRuntimeToolchainsForCommandsContext(context.Background(), workspaceRoot, exts, activeCommands, base)
}

func resolveRuntimeToolchainsForCommandsContext(ctx context.Context, workspaceRoot string, exts []*model.ExtensionDescription, activeCommands map[string]bool, base []string) error {
	return ResolveRuntimeToolchainsForCommandsMode(ctx, workspaceRoot, exts, activeCommands, base, ResolveStrict)
}

// ResolveRuntimeToolchainsForCommandsMode resolves the aliases only
// ToolchainProvisioningCommand reaches as if optional, and every other one
// with mode.
func ResolveRuntimeToolchainsForCommandsMode(ctx context.Context, workspaceRoot string, exts []*model.ExtensionDescription, activeCommands map[string]bool, base []string, mode ToolchainResolutionMode) error {
	for _, ext := range exts {
		required, provisioning := commandRuntimeToolchainRefSets(ext, activeCommands)
		if err := resolveRuntimeToolchainRefs(ctx, workspaceRoot, ext, required, base, mode); err != nil {
			return err
		}
		if err := resolveRuntimeToolchainRefs(ctx, workspaceRoot, ext, provisioning, base, ResolveProvisioning); err != nil {
			return err
		}
	}
	return nil
}

// commandRuntimeToolchainRefs returns the sorted toolchain aliases the active
// commands of one extension can require, however each one resolves.
func commandRuntimeToolchainRefs(ext *model.ExtensionDescription, activeCommands map[string]bool) []string {
	required, provisioning := commandRuntimeToolchainRefSets(ext, activeCommands)
	refs := map[string]bool{}
	for _, ref := range append(required, provisioning...) {
		refs[ref] = true
	}
	return sortedRuntimeToolchainRefs(refs)
}

// CommandRuntimeToolchainRefs returns the sorted toolchain aliases that a run
// of the active commands of ext probes (commandRuntimeToolchainRefs).
func CommandRuntimeToolchainRefs(ext *model.ExtensionDescription, activeCommands map[string]bool) []string {
	return commandRuntimeToolchainRefs(ext, activeCommands)
}

// commandRuntimeToolchainRefSets returns the sorted toolchain aliases the
// active commands of one extension can require, split by how they resolve.
// provisioning holds the aliases only ToolchainProvisioningCommand reaches;
// required holds every other one, including an alias the provisioning command
// shares with another active command. The two sets never overlap.
//
// A command's own resolved definition carries its aliases only when its
// pipeline has a single step, so the pipeline steps are read as well and every
// reachable task contributes.
func commandRuntimeToolchainRefSets(ext *model.ExtensionDescription, activeCommands map[string]bool) (required, provisioning []string) {
	if ext == nil || ext.Runtime == nil || len(ext.Runtime.Toolchains) == 0 {
		return nil, nil
	}
	strict := map[string]bool{}
	lenient := map[string]bool{}
	for commandName, def := range ext.Jobs {
		if def == nil || !activeCommands[commandName] {
			continue
		}
		refs := strict
		if IsToolchainProvisioningCommand(commandName) {
			refs = lenient
		}
		for _, ref := range def.Toolchains {
			refs[ref] = true
		}
		for _, step := range def.PipelineSteps {
			task, declared := ext.Tasks[step.Task]
			if !declared {
				continue
			}
			for _, ref := range task.Toolchains {
				refs[ref] = true
			}
			for _, ref := range ext.Runtime.RunToolchains {
				refs[ref] = true
			}
		}
	}
	for ref := range strict {
		delete(lenient, ref)
	}
	return sortedRuntimeToolchainRefs(strict), sortedRuntimeToolchainRefs(lenient)
}

// ResolveRuntimeToolchainsForPreparation resolves the prepare toolchains of
// every local-source extension, strictly unless provisioning (see
// ProvisioningOnlyRun).
func ResolveRuntimeToolchainsForPreparation(ctx context.Context, workspaceRoot string, exts []*model.ExtensionDescription, base []string, provisioning bool) error {
	for _, ext := range exts {
		if ext == nil || ext.Runtime == nil || ext.Runtime.Prepare == nil || !ext.LocalSource {
			continue
		}
		if err := resolveRuntimeToolchainRefs(ctx, workspaceRoot, ext, ext.Runtime.Prepare.Toolchains, base, provisioningMode(provisioning)); err != nil {
			return err
		}
	}
	return nil
}

// EnsureJobRuntimeToolchains resolves what a job requires and the run has not
// resolved yet. RequirePlannedRuntimeToolchains calls it for each planned job
// before any key exists, which resolves the toolchains synchronization left
// unresolved (ResolveDeferred). At execution it is the backstop for a job
// neither stage covered — an internal job, or a plan a test builds by hand. Such
// a job has already been keyed without its toolchain identity, so the backstop
// keeps it correct; it does not replace resolveRuntimeToolchainsForCommands.
//
// A job of ToolchainProvisioningCommand resolves what is missing as if
// optional. A job of any other command resolves it strictly, and it also
// refuses a required toolchain the run already resolved unavailable once a lock
// exists: only a provisioning resolution produces that state, and it must not
// reach a command the missing pin is meant to stop.
func EnsureJobRuntimeToolchains(workspaceRoot string, job *jobs.ScheduledJob) error {
	if job == nil || job.Extension == nil || job.JobDef == nil || len(job.JobDef.Toolchains) == 0 {
		return nil
	}
	provisioning := IsToolchainProvisioningCommand(job.CommandName())
	runtimeToolchainMu.Lock()
	missing := make([]string, 0, len(job.JobDef.Toolchains))
	var unavailable []string
	for _, ref := range job.JobDef.Toolchains {
		resolution, ok := job.Extension.RuntimeToolchains[ref]
		switch {
		case !ok:
			missing = append(missing, ref)
		case !provisioning && !resolution.Available && requiredRuntimeToolchain(job.Extension, ref):
			unavailable = append(unavailable, ref)
		}
	}
	runtimeToolchainMu.Unlock()
	if len(missing) == 0 && len(unavailable) == 0 {
		return nil
	}
	if workspaceRoot == "" {
		return errors.New("resolve job runtime toolchains: workspace root is required")
	}
	if len(unavailable) > 0 {
		if err := refuseProvisioningRuntimeToolchains(workspaceRoot, job.Extension, unavailable); err != nil {
			return err
		}
	}
	return resolveRuntimeToolchainRefs(context.Background(), workspaceRoot, job.Extension, missing, os.Environ(), provisioningMode(provisioning))
}

// requiredRuntimeToolchain reports whether ext declares ref as a required
// toolchain. The caller holds runtimeToolchainMu.
func requiredRuntimeToolchain(ext *model.ExtensionDescription, ref string) bool {
	if ext.Runtime == nil {
		return false
	}
	requirement, declared := ext.Runtime.Toolchains[ref]
	return declared && !requirement.Optional
}

// refuseProvisioningRuntimeToolchains fails when a workspace lock exists: the
// required refs then resolved unavailable only because the provisioning command
// tolerated a missing or unusable pin. Without a lock, the unavailable identity
// is the bootstrap floor every command shares, and the job may run.
func refuseProvisioningRuntimeToolchains(workspaceRoot string, ext *model.ExtensionDescription, refs []string) error {
	locked, err := lockfile.ReadLockFile(workspaceRoot)
	if err != nil {
		return fmt.Errorf("read workspace lock for runtime toolchains: %w", err)
	}
	if locked == nil {
		return nil
	}
	ref := slices.Min(refs)
	return fmt.Errorf("resolve extension %q runtime toolchain %q: workspace lock has no usable %q pin; only %s and %s run without one",
		ext.Name, ref, ext.Runtime.Toolchains[ref].Lock, extensionproto.WorkspaceFetchCommand, ToolchainProvisioningCommand)
}

// resolveRuntimeToolchainsContext resolves refs of ext strictly against the
// workspace lock of workspaceRoot, probing candidates with base, and records
// each resolution on ext.
func resolveRuntimeToolchainsContext(ctx context.Context, workspaceRoot string, ext *model.ExtensionDescription, refs []string, base []string) error {
	return resolveRuntimeToolchainRefs(ctx, workspaceRoot, ext, refs, base, ResolveStrict)
}

// ToolchainResolutionMode is what a required toolchain the workspace lock does
// not satisfy becomes: no pin, no host integrity, or no matching candidate.
type ToolchainResolutionMode int

const (
	// ResolveStrict fails the resolution.
	ResolveStrict ToolchainResolutionMode = iota
	// ResolveProvisioning records the unavailable identity, as for an optional
	// toolchain (see ToolchainProvisioningCommand).
	ResolveProvisioning
	// ResolveDeferred records nothing. A command's toolchains resolve before
	// planning, so a run may reach an alias that no job it plans requires: an
	// extension with no project of its language plans no job.
	// RequirePlannedRuntimeToolchains fails the run only when a planned job
	// requires the alias.
	ResolveDeferred
)

// provisioningMode is ResolveProvisioning when provisioning holds, and
// ResolveStrict otherwise.
func provisioningMode(provisioning bool) ToolchainResolutionMode {
	if provisioning {
		return ResolveProvisioning
	}
	return ResolveStrict
}

// markRuntimeToolchainProbes records that the run starts repository code
// before it resolves a runtime toolchain of ext, unless ext is installed from
// the artifact store: a toolchain probe runs the candidate and arguments that
// the manifest of ext chooses, and the manifest of any other extension is
// repository content.
func markRuntimeToolchainProbes(workspaceRoot string, ext *model.ExtensionDescription) {
	if !extension.InStoreRoot(store.ResolveArtifactStoreRoot(workspaceRoot), ext) {
		runcredential.MarkRepositoryCodeStarted("runtime toolchain probe of " + ext.Name)
	}
}

// resolveRuntimeToolchainRefs resolves refs against the workspace lock and
// records each resolution on ext. mode decides what a required ref the lock
// does not satisfy becomes.
func resolveRuntimeToolchainRefs(ctx context.Context, workspaceRoot string, ext *model.ExtensionDescription, refs []string, base []string, mode ToolchainResolutionMode) error {
	if len(refs) == 0 {
		return nil
	}
	if ext == nil || ext.Runtime == nil {
		return errors.New("resolve runtime toolchains: extension runtime is not declared")
	}
	markRuntimeToolchainProbes(workspaceRoot, ext)
	if err := lockRuntimeToolchains(ctx); err != nil {
		return err
	}
	defer runtimeToolchainMu.Unlock()
	locked, err := lockfile.ReadLockFile(workspaceRoot)
	if err != nil {
		return fmt.Errorf("read workspace lock for runtime toolchains: %w", err)
	}
	if ext.RuntimeToolchains == nil {
		ext.RuntimeToolchains = map[string]model.RuntimeToolchainResolution{}
	}
	unique := map[string]bool{}
	for _, ref := range refs {
		unique[ref] = true
	}
	if locked == nil {
		// A workspace with NO lock document has not been installed yet, and
		// `putnami install` / `deps install` are the commands that write the very
		// file a pin would come from. Refusing here would make the workspace
		// unbootstrappable. There is also no pin to violate: every reference
		// resolves to the unavailable identity, so the run is keyed — and its
		// prepared runtime digested — apart from any later pinned run, and the
		// bootstrap artifact can never be served to one.
		//
		// This is not the missing-pin case. A lock that EXISTS and does not pin a
		// required alias stays a hard failure below.
		for _, ref := range sortedRuntimeToolchainRefs(unique) {
			if _, exists := ext.RuntimeToolchains[ref]; exists {
				continue
			}
			requirement, declared := ext.Runtime.Toolchains[ref]
			if !declared {
				return fmt.Errorf("resolve extension %q runtime toolchain %q: declaration is missing", ext.Name, ref)
			}
			ext.RuntimeToolchains[ref] = unavailableRuntimeToolchainResolution(requirement, lockfile.LockEntry{})
		}
		return nil
	}
	for _, ref := range sortedRuntimeToolchainRefs(unique) {
		if _, exists := ext.RuntimeToolchains[ref]; exists {
			continue
		}
		requirement, declared := ext.Runtime.Toolchains[ref]
		if !declared {
			return fmt.Errorf("resolve extension %q runtime toolchain %q: declaration is missing", ext.Name, ref)
		}
		optional := requirement.Optional || mode == ResolveProvisioning
		deferred := !optional && mode == ResolveDeferred
		entry, pinned := locked.GetToolchain(requirement.Lock)
		if !pinned || strings.TrimSpace(entry.Version) == "" {
			if optional {
				ext.RuntimeToolchains[ref] = unavailableRuntimeToolchainResolution(requirement, entry)
				continue
			}
			if deferred {
				continue
			}
			return fmt.Errorf("resolve extension %q runtime toolchain %q: workspace lock has no exact %q pin: %s",
				ext.Name, ref, requirement.Lock, missingPinRemedy)
		}
		integrity := entry.IntegrityFor(runtime.GOOS, runtime.GOARCH)
		if strings.TrimSpace(integrity) == "" {
			if optional {
				ext.RuntimeToolchains[ref] = unavailableRuntimeToolchainResolution(requirement, entry)
				continue
			}
			if deferred {
				continue
			}
			return fmt.Errorf("resolve extension %q runtime toolchain %q: workspace lock has no integrity for %s", ext.Name, ref, machineprobe.HostPlatform())
		}
		resolution, rejections, found := resolveRuntimeToolchain(ctx, workspaceRoot, requirement, entry, base)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !found {
			detail := runtimeToolchainRejectionText(rejections)
			if optional {
				// An unavailable optional toolchain does not fail the run, so the
				// rejection reasons reach the user only through this warning. They
				// never enter the resolution or its identity.
				if requirement.Optional {
					slog.Warn("runtime toolchain: optional toolchain is unavailable; no candidate matched the locked version", //nolint:gosec // G706: each probe answer in detail is one line of at most 64 bytes, and slog quotes attribute values
						"extension", ext.Name, "toolchain", ref, "version", entry.Version, "rejections", detail)
				} else {
					// Installing the pinned toolchain can be what the provisioning
					// run is about to do, so nothing is wrong yet. Once the run
					// ended, ReportProvisionedRuntimeToolchains probes again and
					// warns only about a toolchain that is still missing.
					slog.Debug("runtime toolchain: "+ToolchainProvisioningCommand+" starts before the pinned toolchain is installed; no candidate matched the locked version", //nolint:gosec // G706: each probe answer in detail is one line of at most 64 bytes, and slog quotes attribute values
						"extension", ext.Name, "toolchain", ref, "version", entry.Version, "rejections", detail)
				}
				ext.RuntimeToolchains[ref] = unavailableRuntimeToolchainResolution(requirement, entry)
				continue
			}
			if deferred {
				continue
			}
			return newRuntimeToolchainMismatchError(ext.Name, ref, entry.Version, rejections)
		}
		resolution.Settings = runtimeToolchainSettings(ctx, store.ResolveArtifactStoreRoot(workspaceRoot), ext, ref, requirement, resolution, probeEnvironment(ext.Environment, base))
		ext.RuntimeToolchains[ref] = resolution
	}
	return validateResolvedRuntimeToolchainEnvironment(ext, refs)
}

// missingPinRemedy ends the error of a required runtime toolchain whose lock
// identity the workspace lock does not pin. `putnami install` asks the
// extensions that answer for the identity, and an answer that cannot pin it
// reports the declaration to write.
const missingPinRemedy = "run `putnami install`"

// ReportProvisionedRuntimeToolchains reports, once a run of
// ToolchainProvisioningCommand ended, on each required toolchain the run
// resolved unavailable while the lock pins it for this host: no candidate
// matched the pin when the run started, and installing it can be what the run
// did. Each is probed again. One that now resolves is reported at info level;
// one that still does not keeps the warning, with the rejected candidates. A
// run whose command dependency closure holds no provisioning command reports
// nothing: only provisioning resolves a pinned required toolchain unavailable.
// The resolutions the run used are not changed.
//
// The extensions are exts and those of the planned jobs, each once: a run that
// plans a copy of an extension resolves the copy its jobs carry.
func ReportProvisionedRuntimeToolchains(ctx context.Context, workspaceRoot string, exts []*model.ExtensionDescription, planned []*jobs.ScheduledJob, commands []string) {
	exts = slices.Clone(exts)
	for _, job := range planned {
		if job != nil && job.Extension != nil && !slices.Contains(exts, job.Extension) {
			exts = append(exts, job.Extension)
		}
	}
	if ctx.Err() != nil || !provisioningCommandActive(CommandDependencyClosure(exts, commands)) {
		return
	}
	locked, err := lockfile.ReadLockFile(workspaceRoot)
	if err != nil || locked == nil {
		return
	}
	type pending struct {
		extension, ref string
		requirement    extensionproto.RuntimeToolchain
		entry          lockfile.LockEntry
	}
	var probes []pending
	if err := lockRuntimeToolchains(ctx); err != nil {
		return
	}
	for _, ext := range exts {
		if ext == nil || ext.Runtime == nil {
			continue
		}
		for _, ref := range sortedRuntimeToolchainRefs(runtimeToolchainRefSet(ext.RuntimeToolchains)) {
			requirement, declared := ext.Runtime.Toolchains[ref]
			if !declared || requirement.Optional || ext.RuntimeToolchains[ref].Available {
				continue
			}
			entry, pinned := locked.GetToolchain(requirement.Lock)
			integrity := entry.IntegrityFor(runtime.GOOS, runtime.GOARCH)
			if !pinned || strings.TrimSpace(entry.Version) == "" || strings.TrimSpace(integrity) == "" {
				continue
			}
			markRuntimeToolchainProbes(workspaceRoot, ext)
			probes = append(probes, pending{extension: ext.Name, ref: ref, requirement: requirement, entry: entry})
		}
	}
	runtimeToolchainMu.Unlock()

	base := os.Environ()
	for _, probe := range probes {
		_, rejections, found := resolveRuntimeToolchain(ctx, workspaceRoot, probe.requirement, probe.entry, base)
		if ctx.Err() != nil {
			return
		}
		if found {
			slog.Info("runtime toolchain: "+ToolchainProvisioningCommand+" installed the pinned toolchain",
				"extension", probe.extension, "toolchain", probe.ref, "version", probe.entry.Version)
			continue
		}
		slog.Warn("runtime toolchain: the pinned toolchain is still unavailable after "+ToolchainProvisioningCommand+"; no candidate matched the locked version",
			"extension", probe.extension, "toolchain", probe.ref, "version", probe.entry.Version,
			"rejections", runtimeToolchainRejectionText(rejections))
	}
}

// provisioningCommandActive reports whether ToolchainProvisioningCommand is
// among the active commands. A fetch alone installs no toolchain: the
// installers that run after it do, and their run reports.
func provisioningCommandActive(activeCommands map[string]bool) bool {
	for command, active := range activeCommands {
		if active && extensionproto.BaseCommandName(command) == ToolchainProvisioningCommand {
			return true
		}
	}
	return false
}

// runtimeToolchainRefSet returns the aliases resolutions records.
func runtimeToolchainRefSet(resolutions map[string]model.RuntimeToolchainResolution) map[string]bool {
	refs := make(map[string]bool, len(resolutions))
	for ref := range resolutions {
		refs[ref] = true
	}
	return refs
}

// runtimeToolchainRejection names one candidate the resolver considered and the
// reason it did not qualify.
type runtimeToolchainRejection struct {
	candidate string
	reason    string
	// err is the probe's error when the probe is the reason, and nil
	// otherwise.
	err error
}

// runtimeToolchainMismatchError is the failure of a required toolchain that no
// candidate qualified for. It unwraps to the error of each probe that failed,
// so a caller can tell a probe that timed out (errToolchainProbeTimeout), whose
// toolchain is there but slow, from a toolchain that is absent.
type runtimeToolchainMismatchError struct {
	message string
	probes  []error
}

func newRuntimeToolchainMismatchError(extensionName, ref, version string, rejections []runtimeToolchainRejection) error {
	detail := runtimeToolchainRejectionText(rejections)
	if detail != "" {
		detail = ": " + detail
	}
	err := &runtimeToolchainMismatchError{}
	for _, rejection := range rejections {
		if rejection.err != nil {
			err.probes = append(err.probes, rejection.err)
		}
	}
	err.message = fmt.Sprintf(
		"resolve extension %q runtime toolchain %q: no candidate matched locked version %q%s%s",
		extensionName, ref, version, runtimeToolchainInstallRemedy(err.probes), detail)
	return err
}

// runtimeToolchainInstallRemedy names the command that installs the release
// the lock pins, `putnami install`, which provisions it for a provisioned or a
// putnami-home candidate. It is "" when that command does not help: a probe
// that timed out found a toolchain that is there and slow, and a hosted run
// installs no toolchain, so its candidates find the release where the runner
// put it.
func runtimeToolchainInstallRemedy(probes []error) string {
	if runcredential.Hosted() {
		return ""
	}
	for _, probe := range probes {
		if errors.Is(probe, errToolchainProbeTimeout) {
			return ""
		}
	}
	return "; run `putnami install` to install it"
}

func (e *runtimeToolchainMismatchError) Error() string { return e.message }

func (e *runtimeToolchainMismatchError) Unwrap() []error { return e.probes }

// resolveRuntimeToolchain returns the first candidate that qualifies for the
// workspace lock's entry of requirement.Lock. When none does, it returns one
// rejection per considered candidate, in declaration order.
func resolveRuntimeToolchain(ctx context.Context, workspaceRoot string, requirement extensionproto.RuntimeToolchain, entry lockfile.LockEntry, base []string) (model.RuntimeToolchainResolution, []runtimeToolchainRejection, bool) {
	version := entry.Version
	rejections := make([]runtimeToolchainRejection, 0, len(requirement.Candidates))
	candidateEnv := runtimeToolchainCandidateEnv(workspaceRoot, base)
	insideWorkspace := hostedWorkspaceProgram(workspaceRoot)
	storeRoot := store.ResolveArtifactStoreRoot(workspaceRoot)
	toolchainsRoot := filepath.Join(PutnamiHome(workspaceRoot, candidateEnv), "toolchains")
	resolvedToolchainsRoot, rootErr := filepath.EvalSymlinks(toolchainsRoot)
	if rootErr != nil {
		resolvedToolchainsRoot = ""
	}
	for index, candidate := range requirement.Candidates {
		if ctx.Err() != nil {
			return model.RuntimeToolchainResolution{}, rejections, false
		}
		executable := runtimeToolchainCandidatePath(workspaceRoot, requirement.Lock, entry, candidate, candidateEnv)
		label := describeRuntimeToolchainCandidate(index, candidate, executable)
		reject := func(reason string) {
			rejections = append(rejections, runtimeToolchainRejection{candidate: label, reason: reason})
		}
		if executable == "" {
			reject(unexpandedCandidateReason(candidate, requirement.Lock, entry))
			continue
		}
		realExecutable, err := filepath.EvalSymlinks(executable)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				reject("path missing")
			} else {
				reject("path unresolvable: " + err.Error())
			}
			continue
		}
		if insideWorkspace(realExecutable) {
			reject("inside the workspace; a hosted run starts no program the repository controls")
			continue
		}
		if !runtimeExecutable(realExecutable) {
			reject("not executable")
			continue
		}
		// A release the Putnami home's toolchains hold answers from a record:
		// the candidate and the file it resolves to both lie there. Any other
		// candidate answers from a record only when its probe's self named that
		// same file (probeRuntimeToolchainVersion): a shim or a dispatcher whose
		// answer follows its configuration names another file, and is probed
		// once per run.
		home := resolvedToolchainsRoot != "" && underDirectory(toolchainsRoot, executable) &&
			underDirectory(resolvedToolchainsRoot, realExecutable)
		got, want, err := probeRuntimeToolchainVersion(ctx, storeRoot, home, realExecutable, requirement.Probe, version, base)
		if err != nil {
			rejections = append(rejections, runtimeToolchainRejection{candidate: label, reason: err.Error(), err: err})
			continue
		}
		if got != want {
			reject(fmt.Sprintf("version %q does not match locked %q", got, want))
			continue
		}
		environment, ok := deriveRuntimeToolchainEnvironment(realExecutable, version, requirement.Environment)
		if !ok {
			reject("environment bindings cannot be derived from the executable")
			continue
		}
		return model.RuntimeToolchainResolution{
			Available:   true,
			Executable:  realExecutable,
			Environment: environment,
			Identity:    runtimeToolchainIdentity(requirement, entry, true),
		}, nil, true
	}
	return model.RuntimeToolchainResolution{}, rejections, false
}

// probeRuntimeToolchainVersion runs probe on executable under base, with the
// variables probe unsets removed, the variables it sets added with {version}
// expanded to version, and the executable's directory first on PATH. It
// returns the probe's answer and the answer version requires.
//
// The answer is read once per binary identity (identifyProbe): from the
// process's memo, or from the record under storeRoot, the artifact store
// root, which may be empty to read and write no record. A record is read and
// written for home, a release the Putnami home's toolchains hold, and for a
// probe that declares self: when no record answers, the self probe runs once
// after the version probe succeeds, and the answer is recorded only when self
// names executable itself (checkSelf). A probe that succeeded is kept in
// memory; one that failed is not.
func probeRuntimeToolchainVersion(ctx context.Context, storeRoot string, home bool, executable string, probe extensionproto.RuntimeToolchainProbe, version string, base []string) (got, want string, err error) {
	want = strings.ReplaceAll(probe.Expect, extensionproto.RuntimeToolchainVersionToken, version)
	if probe.Self != nil {
		// The self check runs the executable from an empty directory.
		if executable, err = filepath.Abs(executable); err != nil {
			return "", want, fmt.Errorf("probe failed: %w", err)
		}
	}
	probeEnv := append([]string(nil), base...)
	unset := slices.Sorted(slices.Values(probe.Unset))
	for _, name := range unset {
		probeEnv = envkeys.Host.Remove(probeEnv, name)
	}
	set := make([]string, 0, len(probe.Environment))
	for name, value := range probe.Environment {
		expanded := strings.ReplaceAll(value, extensionproto.RuntimeToolchainVersionToken, version)
		probeEnv = envkeys.Host.Set(probeEnv, name, expanded)
		set = append(set, name+"="+expanded)
	}
	slices.Sort(set)
	probeEnv = PrependPathWith(envkeys.Host, probeEnv, filepath.Dir(executable))
	identity, keep := identifyProbe(executable, probe.Args, set, unset, probeEnv, probe.Self)
	recordRoot := ""
	if home || probe.Self != nil {
		recordRoot = storeRoot
	}
	state := probeUnknown
	if keep {
		var answer string
		if answer, state = recordedProbeAnswer(recordRoot, identity); state == probeAnswered {
			return answer, want, nil
		}
	}
	// The version probe that decides whether the candidate qualifies runs in
	// the working directory, which its identity names: a version manager's
	// shim answers the version the workspace pins from there.
	got, err = probeRuntimeToolchainAnswer(ctx, executable, "", probe.Args, probeEnv,
		procdeadline.HostProcessDeadline(runtimeToolchainProbeTimeout(ctx)), toolVersionMaxLen)
	if err != nil || !keep {
		return got, want, err
	}
	keepProbeAnswer(identity, got)
	switch {
	case recordRoot == "" || !identity.native:
	case home:
		recordProbeAnswer(recordRoot, identity, got)
	case state != probeNamesOther:
		switch checkSelf(ctx, executable, *probe.Self, probe.Args, probeEnv, identity, got) {
		case selfNamesExecutable:
			recordProbeAnswer(recordRoot, identity, got)
		case selfNamesOther:
			recordNamesOther(recordRoot, identity)
		}
	}
	return got, want, nil
}

// describeRuntimeToolchainCandidate names a candidate by its 1-based position,
// its declared source and path, and the host path it expanded to, if any. A
// provisioned candidate declares no path, so none is named.
func describeRuntimeToolchainCandidate(index int, candidate extensionproto.RuntimeToolchainCandidate, executable string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "candidate %d (%s", index+1, candidate.From)
	if candidate.Environment != "" {
		b.WriteString(" " + candidate.Environment)
	}
	if candidate.From == extensionproto.RuntimeToolchainCandidateProvisioned {
		b.WriteString(")")
	} else {
		fmt.Fprintf(&b, " %q)", candidate.Path)
	}
	if executable != "" {
		b.WriteString(" at " + executable)
	}
	return b.String()
}

// runtimeToolchainRejectionText renders one "<candidate>: <reason>" entry per
// rejection, separated by "; ", in the order given. It is empty when there are
// no rejections.
func runtimeToolchainRejectionText(rejections []runtimeToolchainRejection) string {
	parts := make([]string, 0, len(rejections))
	for _, rejection := range rejections {
		parts = append(parts, rejection.candidate+": "+rejection.reason)
	}
	return strings.Join(parts, "; ")
}

// runtimeToolchainWorkspaceRootEnv names the workspace root in the environment
// every job receives (BuildEnvVars).
const runtimeToolchainWorkspaceRootEnv = "PUTNAMI_WORKSPACE_ROOT"

// hostedWorkspaceProgram returns the test a hosted run applies to a resolved
// candidate before it probes it: true when the program lies inside the
// workspace, whose files the repository controls. The probe runs before the
// fetch jobs and the resolution serves every later job, so a hosted run takes
// its toolchains from outside the workspace only. A relative path resolves
// against the engine's working directory, as the probe starts it, and a path
// the test cannot place counts as inside. Without the run credential, the test
// accepts every candidate.
func hostedWorkspaceProgram(workspaceRoot string) func(string) bool {
	if !runcredential.Hosted() || workspaceRoot == "" {
		return func(string) bool { return false }
	}
	root, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		root = filepath.Clean(workspaceRoot)
	}
	return func(path string) bool {
		abs, err := filepath.Abs(path)
		if err != nil {
			return true
		}
		rel, err := filepath.Rel(root, abs)
		return err != nil || rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
	}
}

// runtimeToolchainCandidateEnv is the environment candidates expand against:
// base with runtimeToolchainWorkspaceRootEnv set to this workspace's root, as
// its jobs receive it, or unset without one. An `environment` candidate below
// that variable finds a toolchain an extension installed inside the workspace.
// A value inherited from a parent job never applies.
func runtimeToolchainCandidateEnv(workspaceRoot string, base []string) []string {
	env := append([]string(nil), base...)
	if workspaceRoot == "" {
		return envkeys.Host.Remove(env, runtimeToolchainWorkspaceRootEnv)
	}
	return envkeys.Host.Set(env, runtimeToolchainWorkspaceRootEnv, workspaceRoot)
}

// runtimeToolchainCandidatePath expands candidate against base to a host path,
// or to "" (unexpandedCandidateReason). entry is the workspace lock's entry of
// the lock identity lock. A provisioned candidate expands to the executable of
// the host platform's archive in entry, unpacked in its provisioned folder
// (ProvisionedExecutable), with no suffix added: the archive names the file.
func runtimeToolchainCandidatePath(workspaceRoot, lock string, entry lockfile.LockEntry, candidate extensionproto.RuntimeToolchainCandidate, base []string) string {
	if candidate.From == extensionproto.RuntimeToolchainCandidateProvisioned {
		archive, err := provisionedArchive(lock, entry, machineprobe.HostPlatform())
		if err != nil {
			return ""
		}
		return filepath.Join(provisionedFolder(PutnamiHome(workspaceRoot, base), lock, entry.Version), filepath.FromSlash(archive.Executable))
	}
	rel := filepath.FromSlash(strings.ReplaceAll(candidate.Path, extensionproto.RuntimeToolchainVersionToken, entry.Version))
	var path string
	switch candidate.From {
	case extensionproto.RuntimeToolchainCandidatePath:
		path = lookupRuntimePath(base, rel)
	case extensionproto.RuntimeToolchainCandidateEnvironment:
		if root := strings.TrimSpace(envkeys.Host.Last(base, candidate.Environment)); root != "" {
			path = filepath.Join(root, rel)
		}
	case extensionproto.RuntimeToolchainCandidateHome:
		if root := runtimeHomeDir(base); root != "" {
			path = filepath.Join(root, rel)
		}
	case extensionproto.RuntimeToolchainCandidatePutnamiHome:
		path = filepath.Join(PutnamiHome(workspaceRoot, base), rel)
	}
	return WithExecutableSuffix(runtime.GOOS, path)
}

// underDirectory reports whether path, cleaned and as written, lies below dir.
func underDirectory(dir, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// WithExecutableSuffix adds ".exe" to a Windows path that has no extension. An
// empty path stays empty: the candidate expanded to nothing, and
// unexpandedCandidateReason says why.
func WithExecutableSuffix(goos, path string) string {
	if goos == "windows" && path != "" && filepath.Ext(path) == "" {
		return path + ".exe"
	}
	return path
}

// unexpandedCandidateReason says why candidate expanded to no path on this
// host: the variable it is relative to has no value, PATH holds no such
// program, no home directory resolves, or the workspace lock's entry of the
// lock identity lock records no archive a provisioned candidate can name.
func unexpandedCandidateReason(candidate extensionproto.RuntimeToolchainCandidate, lock string, entry lockfile.LockEntry) string {
	switch candidate.From {
	case extensionproto.RuntimeToolchainCandidateEnvironment:
		return "environment variable " + candidate.Environment + " is not set"
	case extensionproto.RuntimeToolchainCandidatePath:
		return "no executable on PATH"
	case extensionproto.RuntimeToolchainCandidateHome:
		return "no home directory is set"
	case extensionproto.RuntimeToolchainCandidateProvisioned:
		if _, err := provisionedArchive(lock, entry, machineprobe.HostPlatform()); err != nil {
			return err.Error()
		}
	}
	return "path missing"
}

// PutnamiHome returns the Putnami home of a command that runs in workspaceRoot
// with env: PUTNAMI_HOME, else .putnami under the user's home directory, else
// .putnami under workspaceRoot. It is the directory a putnami-home candidate
// of a runtime toolchain is relative to and the one a provisioned toolchain is
// unpacked below, so everything the CLI reads or writes beside a toolchain
// resolves the home through it.
func PutnamiHome(workspaceRoot string, env []string) string {
	if root := strings.TrimSpace(envkeys.Host.Last(env, "PUTNAMI_HOME")); root != "" {
		return filepath.Clean(root)
	}
	if home := runtimeHomeDir(env); home != "" {
		return filepath.Join(home, ".putnami")
	}
	return filepath.Join(workspaceRoot, ".putnami")
}

// runtimeHomeDir resolves the home directory a `home` candidate is relative to.
// The child environment wins when it names one, so a curated environment stays
// authoritative and a test can pin the answer. os.UserHomeDir is the fallback:
// $HOME alone is empty on Windows, where the value lives in %USERPROFILE%, and
// it is also empty in a stripped environment, which would silently skip the
// candidate instead of finding the tool.
func runtimeHomeDir(env []string) string {
	if home := strings.TrimSpace(envkeys.Host.Last(env, runtimeHomeEnvName())); home != "" {
		return filepath.Clean(home)
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Clean(home)
}

// runtimeHomeEnvName is the variable os.UserHomeDir reads on this platform, so
// an environment-supplied home and the fallback never disagree about which
// variable carries it.
func runtimeHomeEnvName() string {
	if runtime.GOOS == "windows" {
		return "USERPROFILE"
	}
	return "HOME"
}

func lookupRuntimePath(env []string, name string) string {
	for _, dir := range filepath.SplitList(envkeys.Host.Last(env, "PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if runtime.GOOS == "windows" && filepath.Ext(candidate) == "" {
			candidate += ".exe"
		}
		if runtimeExecutable(candidate) {
			return candidate
		}
	}
	return ""
}

func runtimeExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0)
}

// errToolchainProbeTimeout marks a runtime toolchain probe that did not exit
// within its deadline. The candidate is there and may only be slow, so a
// caller does not take the failure for an absent toolchain.
var errToolchainProbeTimeout = errors.New("probe timed out")

// toolchainProbeTimeoutKey is the context key WithToolchainProbeTimeout sets.
type toolchainProbeTimeoutKey struct{}

// runtimeToolchainProbeTimeout is the deadline of a runtime toolchain probe
// that runs under ctx: the one WithToolchainProbeTimeout set, else
// toolVersionProbeTimeout.
func runtimeToolchainProbeTimeout(ctx context.Context) time.Duration {
	if timeout, ok := ctx.Value(toolchainProbeTimeoutKey{}).(time.Duration); ok && timeout > 0 {
		return timeout
	}
	return toolVersionProbeTimeout
}

// probeRuntimeToolchainAnswer runs path with args under deadline, in dir, or in
// the CLI's working directory when dir is empty, and returns its
// trimmed one-line answer: the standard output, or the standard error when the
// probe writes nothing to its standard output. A warning a program writes to
// its standard error beside a version on its standard output is not part of
// the answer. The error states why the answer cannot identify a version: a
// timeout (errToolchainProbeTimeout), a failed start, a failed exit, output
// that stays open after the probe exits, or an answer that is empty, too long,
// or spans several lines.
// maxLen is the longest answer it accepts.
func probeRuntimeToolchainAnswer(ctx context.Context, path, dir string, args, env []string, deadline procdeadline.ProcessDeadline, maxLen int) (string, error) {
	probeCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stdout := &boundedBuffer{limit: toolVersionProbeOutputLimit}
	stderr := &boundedBuffer{limit: toolVersionProbeOutputLimit}
	cmd := exec.CommandContext(probeCtx, path, args...)
	cmd.Env = env
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = toolVersionProbeWaitDelay
	if err := procstat.Start(cmd); err != nil {
		return "", fmt.Errorf("probe failed to start: %w", err)
	}
	timing, err := procdeadline.WaitUnderDeadline(cmd, deadline, cancel)
	procstat.Exited(procstat.Classify(cmd.Path), cmd.ProcessState)
	if err != nil {
		if ctx.Err() == nil && errors.Is(context.Cause(probeCtx), procdeadline.ErrProcessDeadline) {
			return "", probeTimeout(deadline, timing)
		}
		if errors.Is(err, exec.ErrWaitDelay) {
			return "", fmt.Errorf("probe output stayed open after exit (wait delay %s)", toolVersionProbeWaitDelay)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("probe failed: %w", exitErr)
		}
		return "", fmt.Errorf("probe failed: %w", err)
	}
	out := stdout
	if strings.TrimSpace(string(stdout.buf)) == "" && !stdout.truncated {
		out = stderr
	}
	if out.truncated {
		return "", fmt.Errorf("probe output too long (over %d bytes)", toolVersionProbeOutputLimit)
	}
	value := strings.TrimSpace(string(out.buf))
	switch {
	case value == "":
		return "", errors.New("probe output empty")
	case len(value) > maxLen:
		return "", fmt.Errorf("probe output too long (%d bytes, limit %d)", len(value), maxLen)
	case strings.ContainsAny(value, "\r\n"):
		return "", errors.New("probe output malformed (more than one line)")
	}
	return value, nil
}

// probeTimeout reports a probe whose deadline fired, with the time the
// deadline did not count. A mismatch joins the reasons of its candidates with
// "; ", so the text holds none.
func probeTimeout(deadline procdeadline.ProcessDeadline, timing procdeadline.ProcessTiming) error {
	if timing.UncountedPastBound {
		return fmt.Errorf("%w at its %s bound on time not counted: %s",
			errToolchainProbeTimeout, deadline.Uncounted, timing.Uncounted())
	}
	return fmt.Errorf("%w after %s: %s", errToolchainProbeTimeout, deadline.Run, timing.Uncounted())
}

func deriveRuntimeToolchainEnvironment(executable, version string, bindings map[string]extensionproto.RuntimeToolchainEnvironment) (map[string]string, bool) {
	environment := make(map[string]string, len(bindings))
	for name, binding := range bindings {
		var value string
		switch binding.From {
		case extensionproto.RuntimeToolchainEnvironmentExecutable:
			value = executable
		case extensionproto.RuntimeToolchainEnvironmentAncestor:
			value = executable
			for range binding.Levels {
				parent := filepath.Dir(value)
				if parent == value {
					return nil, false
				}
				value = parent
			}
		case extensionproto.RuntimeToolchainEnvironmentLiteral:
			value = strings.ReplaceAll(binding.Value, extensionproto.RuntimeToolchainVersionToken, version)
		default:
			return nil, false
		}
		environment[name] = value
	}
	return environment, true
}

func validateResolvedRuntimeToolchainEnvironment(ext *model.ExtensionDescription, refs []string) error {
	values := map[string]string{}
	for _, ref := range refs {
		resolution, ok := ext.RuntimeToolchains[ref]
		if !ok || !resolution.Available {
			continue
		}
		for name, value := range resolution.Environment {
			if previous, exists := values[name]; exists && previous != value {
				return fmt.Errorf("resolve extension %q runtime toolchains: requirements assign conflicting values to environment %q", ext.Name, name)
			}
			values[name] = value
		}
	}
	return nil
}

// ApplyRuntimeToolchains builds the child environment of a subprocess bound to
// the given resolved toolchains.
//
// The child's PATH is minimal in the only sense PATH can express safely: the
// resolved directories come first, in declaration order, and each inherited
// directory appears once after them. The bare name of a pinned tool therefore
// always resolves to the executable the lock pinned, and the declaration's own
// environment bindings (a compiler root, a toolchain mode, an install root) pin
// it a second time for the tools that read those instead of PATH.
//
// Removing the inherited directories that still offer that name was measured
// and rejected: a shared `bin` directory carries hundreds of unrelated tools
// beside the pinned one — on this workspace's own gate, dropping the directory
// holding `go` also dropped `gpg`, and every signed `git commit` in a test
// fixture failed. PATH cannot hide one file from a directory, so the choice is
// between the pinned tool winning and every co-located tool staying reachable;
// this takes both by ordering, and pays for it by not defending against a child
// that rebuilds PATH from scratch — which no longer inherits ours anyway.
func ApplyRuntimeToolchains(base []string, ext *model.ExtensionDescription, refs []string) []string {
	env, _ := applyRuntimeToolchainsContext(context.Background(), base, ext, refs)
	return env
}

func applyRuntimeToolchainsContext(ctx context.Context, base []string, ext *model.ExtensionDescription, refs []string) ([]string, error) {
	if ext == nil || ext.Runtime == nil || len(refs) == 0 {
		return append([]string(nil), base...), nil
	}
	env := append([]string(nil), base...)
	ordered := append([]string(nil), refs...)
	sort.Strings(ordered)
	var resolvedDirs []string
	if err := lockRuntimeToolchains(ctx); err != nil {
		return nil, err
	}
	for _, ref := range ordered {
		resolution, ok := ext.RuntimeToolchains[ref]
		if !ok {
			continue
		}
		declaration := ext.Runtime.Toolchains[ref]
		if !resolution.Available {
			// An optional toolchain that no candidate satisfied publishes its
			// executable bindings EMPTY rather than leaving the ambient value in
			// place. The task then chooses another operation or fails naming the
			// tool; it never runs against a binary the lock did not pin.
			for name, binding := range declaration.Environment {
				if binding.From == extensionproto.RuntimeToolchainEnvironmentExecutable {
					env = envkeys.Host.Set(env, name, "")
				}
			}
			continue
		}
		if declaration.PrependPath {
			resolvedDirs = append(resolvedDirs, filepath.Dir(resolution.Executable))
		}
		for name, value := range resolution.Environment {
			env = envkeys.Host.Set(env, name, value)
		}
	}
	runtimeToolchainMu.Unlock()
	if len(resolvedDirs) == 0 {
		return env, nil
	}
	return envkeys.Host.Set(env, "PATH", minimalRuntimePath(envkeys.Host.Last(env, "PATH"), resolvedDirs)), nil
}

// ProviderRuntimeEnvironment applies the same already-resolved toolchain
// environment as ordinary tasks to an engine-owned provider subprocess.
// Call SynchronizeExtensionRuntimesForCommands before constructing the launch.
func ProviderRuntimeEnvironment(ctx context.Context, base []string, ext *model.ExtensionDescription, refs []string) ([]string, error) {
	return applyRuntimeToolchainsContext(ctx, base, ext, refs)
}

// lockRuntimeToolchains takes runtimeToolchainMu, or returns ctx's error once
// ctx is done first. A context that is never done, such as the background
// context every cache key applies the toolchains with, waits on the mutex
// itself: polling it slept each contended worker 10ms, which serialized the
// keys of an unchanged run's tasks behind one another.
func lockRuntimeToolchains(ctx context.Context) error {
	if ctx.Done() == nil {
		runtimeToolchainMu.Lock()
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if runtimeToolchainMu.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(runtimeToolchainPoll):
		}
	}
}

// runtimeToolchainPoll is how long lockRuntimeToolchains waits between two
// tries of a context that can be done.
var runtimeToolchainPoll = 10 * time.Millisecond

// ProviderExecutable resolves a bare command against its prepared child PATH.
// os/exec otherwise resolves it against the parent's PATH before assigning Env.
//
// On Unix the lookup is the native runtime toolchain resolver's. On Windows it
// is the rule os/exec applies there, run against the child's PATH and PATHEXT:
// a bare provider name such as npx finds npx.cmd, as it did when os/exec
// resolved it.
func ProviderExecutable(command string, env []string) (string, error) {
	return providerExecutable(command, env, runtime.GOOS)
}

func providerExecutable(command string, env []string, goos string) (string, error) {
	if strings.ContainsAny(command, "/\\") {
		return command, nil
	}
	path := ""
	if goos == "windows" {
		path = lookupWindowsProviderPath(env, command)
	} else {
		path = lookupRuntimePath(env, command)
	}
	if path == "" {
		return "", fmt.Errorf("provider executable %q is unavailable in its prepared PATH", command)
	}
	return path, nil
}

// defaultWindowsPathExt is the extension list os/exec uses on Windows when
// PATHEXT is unset or empty.
const defaultWindowsPathExt = ".com;.exe;.bat;.cmd"

// lookupWindowsProviderPath is exec.LookPath's Windows rule applied to env: each
// PATH directory in order, and in each one the name as written when it already
// has an extension, then the name with each PATHEXT extension in order.
// Variable names compare without regard to case, as Windows compares them.
func lookupWindowsProviderPath(env []string, name string) string {
	keys := envkeys.Keys{Fold: true}
	exts := windowsPathExts(keys.Last(env, "PATHEXT"))
	for _, dir := range filepath.SplitList(keys.Last(env, "PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if filepath.Ext(name) != "" && windowsExecutableFile(candidate) {
			return candidate
		}
		for _, ext := range exts {
			if windowsExecutableFile(candidate + ext) {
				return candidate + ext
			}
		}
	}
	return ""
}

// windowsPathExts parses PATHEXT the way os/exec does on Windows: lower case,
// empty entries skipped, and a missing leading dot added.
func windowsPathExts(value string) []string {
	if value == "" {
		value = defaultWindowsPathExt
	}
	var exts []string
	for _, ext := range strings.Split(strings.ToLower(value), ";") {
		if ext == "" {
			continue
		}
		if ext[0] != '.' {
			ext = "." + ext
		}
		exts = append(exts, ext)
	}
	return exts
}

// windowsExecutableFile is the Windows executable test: a file, not a
// directory. Windows has no executable bit; PATHEXT decides what runs.
func windowsExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// minimalRuntimePath returns path with the resolved directories first and each
// remaining directory kept once, in its inherited order. A later duplicate can
// never be reached, so carrying it only makes the child's environment longer
// and its PATH harder to read in a failure report.
func minimalRuntimePath(path string, resolvedDirs []string) string {
	kept := make([]string, 0, len(resolvedDirs)+8)
	seen := make(map[string]bool, len(resolvedDirs)+8)
	for _, dir := range append(append([]string(nil), resolvedDirs...), filepath.SplitList(path)...) {
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		kept = append(kept, dir)
	}
	return strings.Join(kept, string(filepath.ListSeparator))
}

// RuntimeToolchainIdentityForRefs returns the cache-key identity of refs of
// ext: each alias, in sorted order, with the identity it resolved to, or
// "unresolved". It is empty when refs is.
func RuntimeToolchainIdentityForRefs(ext *model.ExtensionDescription, refs []string) string {
	if ext == nil || len(refs) == 0 {
		return ""
	}
	ordered := append([]string(nil), refs...)
	sort.Strings(ordered)
	parts := make([]string, 0, len(ordered))
	runtimeToolchainMu.Lock()
	defer runtimeToolchainMu.Unlock()
	for _, ref := range ordered {
		resolution, ok := ext.RuntimeToolchains[ref]
		if !ok {
			parts = append(parts, ref+"=unresolved")
			continue
		}
		parts = append(parts, ref+"="+resolution.Identity)
	}
	return strings.Join(parts, ";")
}

// LockedRuntimeToolchainIdentityForRefs returns the identity that
// RuntimeToolchainIdentityForRefs gives once refs of ext resolved strictly,
// computed from the workspace lock of workspaceRoot alone. It starts no probe,
// so it runs no program the manifest of ext chooses. It fails where a strict
// resolution fails on the lock: no lock, or a required alias with no exact pin
// or no integrity for this host. An optional alias the lock does not pin takes
// the unavailable identity a resolution records. An optional alias the lock
// pins is taken as available, so it does not match a runtime prepared where
// no candidate matched that pin.
func LockedRuntimeToolchainIdentityForRefs(workspaceRoot string, ext *model.ExtensionDescription, refs []string) (string, error) {
	if ext == nil || len(refs) == 0 {
		return "", nil
	}
	if ext.Runtime == nil {
		return "", errors.New("runtime toolchains: extension runtime is not declared")
	}
	locked, err := lockfile.ReadLockFile(workspaceRoot)
	if err != nil {
		return "", fmt.Errorf("read workspace lock for runtime toolchains: %w", err)
	}
	if locked == nil {
		return "", fmt.Errorf("extension %q runtime toolchains: the workspace has no lock", ext.Name)
	}
	ordered := append([]string(nil), refs...)
	sort.Strings(ordered)
	parts := make([]string, 0, len(ordered))
	for _, ref := range ordered {
		requirement, declared := ext.Runtime.Toolchains[ref]
		if !declared {
			return "", fmt.Errorf("extension %q runtime toolchain %q: declaration is missing", ext.Name, ref)
		}
		entry, pinned := locked.GetToolchain(requirement.Lock)
		available := lockedAvailable(entry, pinned)
		if !available && !requirement.Optional {
			return "", fmt.Errorf("extension %q runtime toolchain %q: workspace lock has no exact %q pin with an integrity for %s",
				ext.Name, ref, requirement.Lock, machineprobe.HostPlatform())
		}
		parts = append(parts, ref+"="+runtimeToolchainIdentity(requirement, entry, available))
	}
	return strings.Join(parts, ";"), nil
}

// runtimeToolchainIdentity is the cache-key identity of requirement resolved
// against entry, the workspace lock's entry of its lock identity, on this
// host: the declaration, the version, the platform, the host's integrity and
// whether a candidate qualified. A declaration with a provisioned candidate
// also binds the executable of the host's archive, the file of the pinned
// archive that candidate runs, which the declaration does not name.
func runtimeToolchainIdentity(requirement extensionproto.RuntimeToolchain, entry lockfile.LockEntry, available bool) string {
	h := sha256.New()
	declaration, _ := json.Marshal(requirement)
	framing.HashField(h, "declaration", declaration)
	framing.HashField(h, "version", []byte(entry.Version))
	framing.HashField(h, "platform", []byte(machineprobe.HostPlatform()))
	framing.HashField(h, "integrity", []byte(entry.IntegrityFor(runtime.GOOS, runtime.GOARCH)))
	if declaresProvisionedCandidate(requirement) {
		framing.HashField(h, "executable", []byte(entry.Archives[machineprobe.HostPlatform()].Executable))
	}
	availability := unavailableRuntimeToolchainIdentity
	if available {
		availability = "available"
	}
	framing.HashField(h, "availability", []byte(availability))
	return hex.EncodeToString(h.Sum(nil))
}

func unavailableRuntimeToolchainResolution(requirement extensionproto.RuntimeToolchain, entry lockfile.LockEntry) model.RuntimeToolchainResolution {
	return model.RuntimeToolchainResolution{Identity: runtimeToolchainIdentity(requirement, entry, false)}
}

// declaresProvisionedCandidate reports whether requirement lists a provisioned
// candidate.
func declaresProvisionedCandidate(requirement extensionproto.RuntimeToolchain) bool {
	return slices.ContainsFunc(requirement.Candidates, func(candidate extensionproto.RuntimeToolchainCandidate) bool {
		return candidate.From == extensionproto.RuntimeToolchainCandidateProvisioned
	})
}

func sortedRuntimeToolchainRefs(refs map[string]bool) []string {
	ordered := make([]string, 0, len(refs))
	for ref := range refs {
		ordered = append(ordered, ref)
	}
	sort.Strings(ordered)
	return ordered
}
