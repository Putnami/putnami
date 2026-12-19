package toolchain

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	model "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/sdk/extension/envkeys"
	"go.putnami.dev/sdk/extension/procstat"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey/framing"
	"go.putnami.dev/tooling/cli/internal/jobs/procdeadline"
	"go.putnami.dev/tooling/cli/internal/store"
)

// toolchainSettingsOutputLimit caps the answer of a settings command. A list
// of a toolchain's settings is a few hundred bytes; an answer above this is no
// such list, and keys as a failure.
const toolchainSettingsOutputLimit = 64 << 10

// runtimeToolchainSettings runs the settings command requirement declares on
// the executable resolution names, the toolchain ref of ext, and returns the
// digest of its answer, or of the failure it met.
//
// It runs in an empty directory of its own, so no repository file shapes the
// answer, with the environment the toolchain's jobs receive: base with the
// resolution's environment bindings, and the executable's directory first on
// PATH when the declaration prepends it. A failure does not fail the run: the
// task it keys runs, and meets the same configuration itself. It is empty
// when the toolchain declares no settings.
//
// When the settings declare a witness, the answer recorded under storeRoot
// for the same command answers without a process while its witness holds
// (settings_witness.go), and an answer the command gives is kept on ctx for
// the run to ask the extension its witness (RecordRuntimeToolchainSettings).
func runtimeToolchainSettings(ctx context.Context, storeRoot string, ext *model.ExtensionDescription, ref string, requirement extensionproto.RuntimeToolchain, resolution model.RuntimeToolchainResolution, base []string) string {
	if requirement.Settings == nil || !resolution.Available {
		return ""
	}
	env := runtimeToolchainJobEnv(requirement, resolution, base)
	witnessed := witnessedSettingsCommand(storeRoot, ext, requirement, resolution.Executable, env)
	if answer, ok := witnessed.heldAnswer(); ok {
		return answeredRuntimeToolchainSettings(answer)
	}
	start := time.Now()
	dir, err := os.MkdirTemp("", "putnami-toolchain-settings-")
	if err != nil {
		return unansweredRuntimeToolchainSettings()
	}
	defer func() { _ = os.RemoveAll(dir) }()
	// The start is the earlier of the CLI's clock and the filesystem's, read
	// on the directory it just created.
	if info, err := os.Stat(dir); err == nil && info.ModTime().Before(start) {
		start = info.ModTime()
	}
	answer, err := runToolchainSettings(ctx, resolution.Executable, dir, requirement.Settings.Args, env)
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		witnessed.ran(ctx, ref, start, answer)
		return answeredRuntimeToolchainSettings(answer)
	case errors.As(err, &exitErr) && exitErr.Exited():
		// The command answered with a refusal, such as a GOFLAGS go cannot
		// parse: the refusal describes the configuration, so it keys like an
		// answer and a run under the same configuration hits. A command a
		// signal killed refused nothing, and gives no answer.
		h := sha256.New()
		framing.HashField(h, "refusal", []byte(err.Error()))
		return hex.EncodeToString(h.Sum(nil))
	default:
		// No answer describes this run's configuration: it shares no key.
		return unansweredRuntimeToolchainSettings()
	}
}

// answeredRuntimeToolchainSettings is the settings digest of answer, the
// trimmed standard output of a settings command that exited 0, whether the
// command ran in this run or its answer was recorded.
func answeredRuntimeToolchainSettings(answer string) string {
	h := sha256.New()
	framing.HashField(h, "answer", []byte(answer))
	return hex.EncodeToString(h.Sum(nil))
}

// unansweredRuntimeToolchainSettings is the settings digest of a run whose
// settings command gave no answer, because it did not start, timed out, kept
// its output open or was killed by a signal: a value of its own for each
// call, so the tasks it keys share no entry with any other run.
func unansweredRuntimeToolchainSettings() string {
	nonce := make([]byte, 32)
	_, _ = rand.Read(nonce)
	h := sha256.New()
	framing.HashField(h, "unanswered", nonce)
	return hex.EncodeToString(h.Sum(nil))
}

// runtimeToolchainJobEnv is the environment a job bound to one resolved
// toolchain receives from it, as applyRuntimeToolchainsContext builds it.
func runtimeToolchainJobEnv(requirement extensionproto.RuntimeToolchain, resolution model.RuntimeToolchainResolution, base []string) []string {
	env := append([]string(nil), base...)
	names := make([]string, 0, len(resolution.Environment))
	for name := range resolution.Environment {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		env = envkeys.Host.Set(env, name, resolution.Environment[name])
	}
	if requirement.PrependPath {
		dirs := []string{filepath.Dir(resolution.Executable)}
		env = envkeys.Host.Set(env, "PATH", minimalRuntimePath(envkeys.Host.Last(env, "PATH"), dirs))
	}
	return env
}

// runToolchainSettings runs path with args in dir under env and the probe's
// deadline, and returns its trimmed standard output. The error states why
// there is no answer: a timeout, a failed start, a failed exit with what the
// command wrote to its standard error, output that stays open after exit, or
// an answer over toolchainSettingsOutputLimit.
func runToolchainSettings(ctx context.Context, path, dir string, args, env []string) (string, error) {
	deadline := procdeadline.HostProcessDeadline(runtimeToolchainProbeTimeout(ctx))
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stdout := &boundedBuffer{limit: toolchainSettingsOutputLimit}
	stderr := &boundedBuffer{limit: toolVersionProbeOutputLimit}
	cmd := exec.CommandContext(runCtx, path, args...)
	cmd.Env = env
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = toolVersionProbeWaitDelay
	if err := procstat.Start(cmd); err != nil {
		return "", fmt.Errorf("settings failed to start: %w", err)
	}
	timing, err := procdeadline.WaitUnderDeadline(cmd, deadline, cancel)
	procstat.Exited(procstat.Classify(cmd.Path), cmd.ProcessState)
	if err != nil {
		if ctx.Err() == nil && errors.Is(context.Cause(runCtx), procdeadline.ErrProcessDeadline) {
			return "", probeTimeout(deadline, timing)
		}
		if errors.Is(err, exec.ErrWaitDelay) {
			return "", fmt.Errorf("settings output stayed open after exit (wait delay %s)", toolVersionProbeWaitDelay)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("settings failed: %w: %s", exitErr, strings.TrimSpace(string(stderr.buf)))
		}
		return "", fmt.Errorf("settings failed: %w", err)
	}
	if stdout.truncated {
		return "", fmt.Errorf("settings output too long (over %d bytes)", toolchainSettingsOutputLimit)
	}
	return strings.TrimSpace(string(stdout.buf)), nil
}

// runtimeToolchainSettingsForRefs returns the settings key of refs of ext:
// each alias whose resolution carries settings, in sorted order, with their
// digest. It is empty when no alias of refs declares settings, so the key of
// a task whose toolchains declare none is unchanged.
func runtimeToolchainSettingsForRefs(ext *model.ExtensionDescription, refs []string) string {
	if ext == nil || len(refs) == 0 {
		return ""
	}
	ordered := append([]string(nil), refs...)
	sort.Strings(ordered)
	runtimeToolchainMu.Lock()
	defer runtimeToolchainMu.Unlock()
	var parts []string
	for _, ref := range ordered {
		if resolution, ok := ext.RuntimeToolchains[ref]; ok && resolution.Settings != "" {
			parts = append(parts, ref+"="+resolution.Settings)
		}
	}
	return strings.Join(parts, ";")
}

// RefreshRuntimeToolchainSettings asks again the settings of every available
// toolchain of exts that declares them, and of every extension a job of
// planned binds, and stores the new answer on the resolution. A run the
// machine worker answers from memory reuses the resolutions of an earlier
// run, which keep the answer of that run: Go's environment file may have
// changed since, and no witness of the held run sees it. It asks each
// toolchain once, as a resolution does, under the records of the artifact
// store of workspaceRoot: a witness that holds answers without a process.
func RefreshRuntimeToolchainSettings(ctx context.Context, workspaceRoot string, exts []*model.ExtensionDescription, planned []*jobs.ScheduledJob, base []string) {
	storeRoot := store.ResolveArtifactStoreRoot(workspaceRoot)
	seen := map[*model.ExtensionDescription]bool{}
	all := slices.Clone(exts)
	for _, job := range planned {
		if job != nil {
			all = append(all, job.Extension)
		}
	}
	for _, ext := range all {
		if ext == nil || ext.Runtime == nil || seen[ext] {
			continue
		}
		seen[ext] = true
		runtimeToolchainMu.Lock()
		pending := map[string]model.RuntimeToolchainResolution{}
		for ref, resolution := range ext.RuntimeToolchains {
			if requirement := ext.Runtime.Toolchains[ref]; requirement.Settings != nil && resolution.Available {
				pending[ref] = resolution
			}
		}
		runtimeToolchainMu.Unlock()
		for _, ref := range slices.Sorted(maps.Keys(pending)) {
			resolution := pending[ref]
			resolution.Settings = runtimeToolchainSettings(ctx, storeRoot, ext, ref, ext.Runtime.Toolchains[ref], resolution, probeEnvironment(ext.Environment, base))
			runtimeToolchainMu.Lock()
			ext.RuntimeToolchains[ref] = resolution
			runtimeToolchainMu.Unlock()
		}
	}
}
