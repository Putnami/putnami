package workspace

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"time"

	diag "go.putnami.dev/protocol/diagnostic"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/procstat"
	"go.putnami.dev/tooling/cli/internal/runcredential"
)

// The production ProbeProvider: one prepared extension runtime, asked once.
//
// It is deliberately the only place in core that knows a provider is a process.
// RunProbe, the merge, the digest and the snapshot all speak ProbeProvider, so
// the fixture providers the conformance suite uses and the real extension
// runtimes travel the same code path — which is what makes "one batched request
// per extension" checkable without spawning anything.
//
// Every failure here is CLASSIFIED before it leaves. A provider that could not
// be started is not the same problem as a provider that answered with garbage,
// and the recovery a user needs differs: the first is "install/repair the
// extension", the second is "the extension has a bug". Flattening both into an
// error string is what makes a broken workspace unrecoverable.

// defaultProbeTimeout bounds one provider's answer.
//
// It is generous relative to the measured ~0.18 s fixed process cost
// because a cold provider may read thousands of manifests, and stingy relative
// to a human's patience because an unbounded probe turns every command into a
// hang. A timeout is reported as ProbeFailureTimeout, never as a silently empty
// result: an empty answer drops dependency edges, and a dropped edge is a wrong
// build rather than a slow one.
const defaultProbeTimeout = 60 * time.Second

// ExecProbeProvider runs one extension executable as a metadata provider.
type ExecProbeProvider struct {
	// Extension is the provider's extension name. It must match the name the
	// answer is attributed to; RunProbe rejects a misrouted result.
	Extension string
	// Executable is the resolved runtime executable.
	Executable string
	// Resolve produces the executable on FIRST probe, when Executable is empty.
	//
	// It is what makes preparation lazy: a workspace whose snapshot validates
	// never calls it, so it never compiles a local extension only to discover
	// nothing changed. Preparation errors travel out unchanged — the runtime
	// primitive already classifies them, and "prepare failed" and "no runtime
	// declared" have different remedies.
	Resolve func() (string, error)
	// Args is the argv tail. Empty means the reserved control invocation of
	// the exchange: wsproto.ProbeControlArgs for Probe,
	// wsproto.ToolchainResolveControlArgs for ResolveToolchains,
	// wsproto.InputResolveControlArgs for ResolveInputs,
	// wsproto.RootImpactControlArgs for CompareRootFiles and
	// wsproto.RootShareControlArgs for ShareRootFiles.
	Args []string
	// Dir is the process working directory. It must be the workspace root:
	// every path in the exchange is repo-relative, so a provider that resolves
	// them against a different directory answers about a different tree.
	Dir string
	// Env is the child environment. Nil inherits the parent's.
	Env []string
	// Timeout bounds one answer. Zero means defaultProbeTimeout.
	Timeout time.Duration
	// Context scopes the run. Nil means context.Background().
	Context context.Context
	// PreparedBeforeRun says the provider's probe starts no repository code
	// (extension.StartsRepositoryCode): its extension is installed from the
	// artifact store, which is registry code, or this run starts its runtime
	// from the source build (extension.FromSourceBuild). Any other provider, a
	// local extension first of all, runs repository code, and Probe records
	// that before the spawn (runcredential.MarkRepositoryCodeStarted).
	PreparedBeforeRun bool
}

// Name is the provider's extension name.
func (p *ExecProbeProvider) Name() string { return p.Extension }

// Probe spawns the provider, writes one request, and reads one result.
func (p *ExecProbeProvider) Probe(request wsproto.ProbeRequest) (wsproto.ProbeResult, error) {
	executable, err := p.executable()
	if err != nil {
		return wsproto.ProbeResult{}, err
	}

	var payload bytes.Buffer
	if err := wsproto.EncodeProbeRequest(&payload, request); err != nil {
		return wsproto.ProbeResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension, "%v", err)
	}
	stdout, stderr, err := p.exchange(executable, wsproto.ProbeControlArgs(), &payload, "probe", "workspace probe of ")
	if err != nil {
		return wsproto.ProbeResult{}, err
	}

	data, err := wsproto.DecodeProbeDocument(stdout)
	if err != nil {
		return wsproto.ProbeResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension,
			"%v%s", err, formatProviderStderr(stderr))
	}

	result, diags := wsproto.ParseAndValidateProbeResult(data)
	if result == nil || diag.HasErrors(diags) {
		failure := wsproto.NewProbeFailure(wsproto.ProbeFailureInvalidResult, p.Extension,
			"probe answer rejected by the v%d contract", wsproto.ProbeProtocolVersion)
		failure.Diagnostics = diag.Errors(diags)
		return wsproto.ProbeResult{}, failure
	}
	return *result, nil
}

// ResolveToolchains asks the provider for its toolchain pins: it spawns the
// provider with the toolchain-resolve control invocation
// (wsproto.ToolchainResolveControlArgs) when Args is empty, writes one
// request, and reads one result. The executable, its preparation, the
// repository-code record, the timeout and the failure classes are Probe's.
//
// The result is returned only once it passes its own validation and the check
// against the request (wsproto.ValidateToolchainResolveAnswer). Any other
// answer is a ProbeFailureInvalidResult failure carrying the diagnostics.
func (p *ExecProbeProvider) ResolveToolchains(request wsproto.ToolchainResolveRequest) (wsproto.ToolchainResolveResult, error) {
	executable, err := p.executable()
	if err != nil {
		return wsproto.ToolchainResolveResult{}, err
	}

	var payload bytes.Buffer
	if err := wsproto.EncodeToolchainResolveRequest(&payload, request); err != nil {
		return wsproto.ToolchainResolveResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension, "%v", err)
	}
	stdout, stderr, err := p.exchange(executable, wsproto.ToolchainResolveControlArgs(), &payload, "toolchain-resolve", "toolchain-resolve of ")
	if err != nil {
		return wsproto.ToolchainResolveResult{}, err
	}

	data, err := wsproto.DecodeToolchainResolveDocument(stdout)
	if err != nil {
		return wsproto.ToolchainResolveResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension,
			"%v%s", err, formatProviderStderr(stderr))
	}

	result, diags := wsproto.ParseAndValidateToolchainResolveResult(data)
	if result != nil && !diag.HasErrors(diags) {
		diags = append(diags, wsproto.ValidateToolchainResolveAnswer(&request, result)...)
	}
	if result == nil || diag.HasErrors(diags) {
		failure := wsproto.NewProbeFailure(wsproto.ProbeFailureInvalidResult, p.Extension,
			"toolchain-resolve answer rejected by the v%d contract", wsproto.ToolchainResolveProtocolVersion)
		failure.Diagnostics = diag.Errors(diags)
		return wsproto.ToolchainResolveResult{}, failure
	}
	return *result, nil
}

// ResolveInputs asks the provider to expand input selectors: it spawns the
// provider with the input-resolve control invocation
// (wsproto.InputResolveControlArgs) when Args is empty, writes one request,
// and reads one result. The executable, its preparation, the repository-code
// record, the timeout and the failure classes are Probe's.
//
// The result is returned only once it passes its own validation and the check
// against the request (wsproto.ValidateInputResolveAnswer). Any other answer
// is a ProbeFailureInvalidResult failure carrying the diagnostics.
func (p *ExecProbeProvider) ResolveInputs(request wsproto.InputResolveRequest) (wsproto.InputResolveResult, error) {
	executable, err := p.executable()
	if err != nil {
		return wsproto.InputResolveResult{}, err
	}

	var payload bytes.Buffer
	if err := wsproto.EncodeInputResolveRequest(&payload, request); err != nil {
		return wsproto.InputResolveResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension, "%v", err)
	}
	stdout, stderr, err := p.exchange(executable, wsproto.InputResolveControlArgs(), &payload, "input-resolve", "input-resolve of ")
	if err != nil {
		return wsproto.InputResolveResult{}, err
	}

	data, err := wsproto.DecodeInputResolveDocument(stdout)
	if err != nil {
		return wsproto.InputResolveResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension,
			"%v%s", err, formatProviderStderr(stderr))
	}

	result, diags := wsproto.ParseAndValidateInputResolveResult(data)
	if result != nil && !diag.HasErrors(diags) {
		diags = append(diags, wsproto.ValidateInputResolveAnswer(&request, result)...)
	}
	if result == nil || diag.HasErrors(diags) {
		failure := wsproto.NewProbeFailure(wsproto.ProbeFailureInvalidResult, p.Extension,
			"input-resolve answer rejected by the v%d contract", wsproto.InputResolveProtocolVersion)
		failure.Diagnostics = diag.Errors(diags)
		return wsproto.InputResolveResult{}, failure
	}
	return *result, nil
}

// CompareRootFiles asks the provider which projects changed root files
// reach: it spawns the provider with the root-impact control invocation
// (wsproto.RootImpactControlArgs) when Args is empty, writes one request, and
// reads one result. The executable, its preparation, the repository-code
// record, the timeout and the failure classes are Probe's.
//
// The result is returned only once it passes its own validation and the check
// against the request (wsproto.ValidateRootImpactAnswer). Any other answer is
// a ProbeFailureInvalidResult failure carrying the diagnostics.
func (p *ExecProbeProvider) CompareRootFiles(request wsproto.RootImpactRequest) (wsproto.RootImpactResult, error) {
	executable, err := p.executable()
	if err != nil {
		return wsproto.RootImpactResult{}, err
	}

	var payload bytes.Buffer
	if err := wsproto.EncodeRootImpactRequest(&payload, request); err != nil {
		return wsproto.RootImpactResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension, "%v", err)
	}
	stdout, stderr, err := p.exchange(executable, wsproto.RootImpactControlArgs(), &payload, "root-impact", "root-impact of ")
	if err != nil {
		return wsproto.RootImpactResult{}, err
	}

	data, err := wsproto.DecodeRootImpactDocument(stdout)
	if err != nil {
		return wsproto.RootImpactResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension,
			"%v%s", err, formatProviderStderr(stderr))
	}

	result, diags := wsproto.ParseAndValidateRootImpactResult(data)
	if result != nil && !diag.HasErrors(diags) {
		diags = append(diags, wsproto.ValidateRootImpactAnswer(&request, result)...)
	}
	if result == nil || diag.HasErrors(diags) {
		failure := wsproto.NewProbeFailure(wsproto.ProbeFailureInvalidResult, p.Extension,
			"root-impact answer rejected by the v%d contract", wsproto.RootImpactProtocolVersion)
		failure.Diagnostics = diag.Errors(diags)
		return wsproto.RootImpactResult{}, failure
	}
	return *result, nil
}

// ShareRootFiles asks the provider for the digest of each asked project's
// share of root files: it spawns the provider with the root-share control
// invocation (wsproto.RootShareControlArgs) when Args is empty, writes one
// request, and reads one result. The executable, its preparation, the
// repository-code record, the timeout and the failure classes are Probe's.
//
// The request is encoded before the executable is resolved, so a request the
// contract refuses, such as a file too large to send, prepares no runtime.
// The result is returned only once it passes its own validation and the check
// against the request (wsproto.ValidateRootShareAnswer). Any other answer is a
// ProbeFailureInvalidResult failure carrying the diagnostics.
func (p *ExecProbeProvider) ShareRootFiles(request wsproto.RootShareRequest) (wsproto.RootShareResult, error) {
	var payload bytes.Buffer
	if err := wsproto.EncodeRootShareRequest(&payload, request); err != nil {
		return wsproto.RootShareResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension, "%v", err)
	}
	executable, err := p.executable()
	if err != nil {
		return wsproto.RootShareResult{}, err
	}
	stdout, stderr, err := p.exchange(executable, wsproto.RootShareControlArgs(), &payload, "root-share", "root-share of ")
	if err != nil {
		return wsproto.RootShareResult{}, err
	}

	data, err := wsproto.DecodeRootShareDocument(stdout)
	if err != nil {
		return wsproto.RootShareResult{}, wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension,
			"%v%s", err, formatProviderStderr(stderr))
	}

	result, diags := wsproto.ParseAndValidateRootShareResult(data)
	if result != nil && !diag.HasErrors(diags) {
		diags = append(diags, wsproto.ValidateRootShareAnswer(&request, result)...)
	}
	if result == nil || diag.HasErrors(diags) {
		failure := wsproto.NewProbeFailure(wsproto.ProbeFailureInvalidResult, p.Extension,
			"root-share answer rejected by the v%d contract", wsproto.RootShareProtocolVersion)
		failure.Diagnostics = diag.Errors(diags)
		return wsproto.RootShareResult{}, failure
	}
	return *result, nil
}

// exchange runs executable once with payload on its stdin and returns what it
// wrote. Args, when set, replaces controlArgs. what names the exchange in a
// failure message, and custody prefixes the extension name in the
// repository-code record.
//
// A failure to run is classified: the deadline as ProbeFailureTimeout, a
// missing or non-executable file as ProbeFailureUnavailable, and any other
// exit as ProbeFailureTransport carrying the provider's stderr.
func (p *ExecProbeProvider) exchange(executable string, controlArgs []string, payload *bytes.Buffer, what, custody string) (*bytes.Buffer, string, error) {
	parent := p.Context
	if parent == nil {
		parent = context.Background()
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = defaultProbeTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	args := p.Args
	if len(args) == 0 {
		args = controlArgs
	}
	if !p.PreparedBeforeRun {
		runcredential.MarkRepositoryCodeStarted(custody + p.Extension)
	}
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = p.Dir
	cmd.Env = p.Env
	cmd.Stdin = payload

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := procstat.Run(cmd, procstat.Control); err != nil {
		// The deadline is checked first: a killed process reports a generic
		// signal error, and reporting that instead of the timeout would send
		// the user looking for a crash that never happened.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, "", wsproto.NewProbeFailure(wsproto.ProbeFailureTimeout, p.Extension,
				"%s did not answer within %s", what, timeout)
		}
		// "The provider could not be STARTED" and "the provider ran and failed"
		// need different remedies — repair the extension versus fix its bug —
		// so they are classified apart. A missing or non-executable file is
		// reported by exec as a lookup error for a bare name and as a path
		// error for a resolved path; both mean the same thing here.
		var notFound *exec.Error
		if errors.As(err, &notFound) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return nil, "", wsproto.NewProbeFailure(wsproto.ProbeFailureUnavailable, p.Extension,
				"could not start %s: %v", executable, err)
		}
		return nil, "", wsproto.NewProbeFailure(wsproto.ProbeFailureTransport, p.Extension,
			"%s exited with an error: %v%s", what, err, formatProviderStderr(stderr.String()))
	}
	return &stdout, stderr.String(), nil
}

// executable resolves the provider's runtime, preparing it on first use.
// A resolution failure is classified as provider-unavailable unless it already
// carries a probe classification of its own.
func (p *ExecProbeProvider) executable() (string, error) {
	if resolved := strings.TrimSpace(p.Executable); resolved != "" {
		return resolved, nil
	}
	if p.Resolve == nil {
		return "", wsproto.NewProbeFailure(wsproto.ProbeFailureUnavailable, p.Extension,
			"no prepared runtime executable is resolved for this provider")
	}
	resolved, err := p.Resolve()
	if err != nil {
		var failure *wsproto.ProbeFailure
		if errors.As(err, &failure) {
			return "", failure
		}
		return "", wsproto.NewProbeFailure(wsproto.ProbeFailureUnavailable, p.Extension,
			"could not prepare the provider runtime: %v", err)
	}
	if strings.TrimSpace(resolved) == "" {
		return "", wsproto.NewProbeFailure(wsproto.ProbeFailureUnavailable, p.Extension,
			"runtime preparation produced no executable")
	}
	p.Executable = resolved
	return resolved, nil
}

// formatProviderStderr appends a provider's own diagnostics to a failure
// message, trimmed and bounded. The provider's stderr is usually the ACTUAL
// cause ("cannot find module", "permission denied"); dropping it leaves the
// user with an exit status.
func formatProviderStderr(stderr string) string {
	trimmed := strings.TrimSpace(stderr)
	if trimmed == "" {
		return ""
	}
	const maxStderr = 4096
	if len(trimmed) > maxStderr {
		trimmed = trimmed[:maxStderr] + "…"
	}
	return ": " + trimmed
}
