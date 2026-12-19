package extension

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
)

const (
	// RuntimeToolchainCandidatePath resolves a bare executable name from PATH.
	RuntimeToolchainCandidatePath = "path"
	// RuntimeToolchainCandidateEnvironment resolves below a declared environment root.
	RuntimeToolchainCandidateEnvironment = "environment"
	// RuntimeToolchainCandidateHome resolves below the user's home directory.
	RuntimeToolchainCandidateHome = "home"
	// RuntimeToolchainCandidatePutnamiHome resolves below Putnami's managed home.
	RuntimeToolchainCandidatePutnamiHome = "putnami-home"
	// RuntimeToolchainCandidateProvisioned resolves to the executable of the
	// archive the workspace lock pins for the host platform, unpacked below
	// Putnami's managed home. It takes no path and no environment name.
	RuntimeToolchainCandidateProvisioned = "provisioned"

	// RuntimeToolchainEnvironmentExecutable publishes the exact resolved executable.
	RuntimeToolchainEnvironmentExecutable = "executable"
	// RuntimeToolchainEnvironmentAncestor publishes an ancestor of the resolved executable.
	RuntimeToolchainEnvironmentAncestor = "ancestor"
	// RuntimeToolchainEnvironmentLiteral publishes a declared literal value.
	RuntimeToolchainEnvironmentLiteral = "literal"

	// RuntimeToolchainVersionToken expands to the workspace lock's exact version.
	RuntimeToolchainVersionToken = "{version}"
)

// RuntimeToolchain is a provider-neutral recipe for resolving one executable
// at the exact version pinned by the workspace lock. The declaration owns all
// executable, probe, and environment vocabulary; the CLI only interprets this
// closed shape.
type RuntimeToolchain struct {
	Lock        string                                 `json:"lock"`
	Optional    bool                                   `json:"optional,omitempty"`
	Candidates  []RuntimeToolchainCandidate            `json:"candidates"`
	Probe       RuntimeToolchainProbe                  `json:"probe"`
	Environment map[string]RuntimeToolchainEnvironment `json:"environment,omitempty"`
	PrependPath bool                                   `json:"prependPath,omitempty"`
	Settings    *RuntimeToolchainSettings              `json:"settings,omitempty"`
}

// RuntimeToolchainSettings declares the command whose standard output
// describes the settings that change what the toolchain produces under the
// environment it runs in, such as `go env GOFLAGS GOOS GOARCH`. The CLI runs
// Args on the resolved executable once per run, with the environment the
// toolchain's jobs receive, and keys every task that uses the toolchain on the
// answer, never the toolchain's identity. Declaring it requires
// protocol/cli.RuntimeToolchainSettingsContract.
type RuntimeToolchainSettings struct {
	Args []string `json:"args"`
	// Witness says the extension's runtime answers the reserved
	// toolchain-settings-witness call (go.putnami.dev/protocol/workspace) with
	// what the settings answer read: files by absolute path and programs
	// looked up on PATH, or that the answer cannot be held. The CLI asks it
	// after a run whose settings command ran and records the answer under
	// that witness, so a later run whose witness holds starts no settings
	// command. It raises no stamp (protocol/cli.ToolchainSettingsWitnessContract):
	// a reader below it drops the member and runs the command on every run.
	Witness bool `json:"witness,omitempty"`
}

// DeclaresRuntimeToolchainSettings reports whether a runtime toolchain of the
// manifest declares settings, which requires
// protocolcli.RuntimeToolchainSettingsContract.
func DeclaresRuntimeToolchainSettings(m *Manifest) bool {
	if m == nil || m.Runtime == nil {
		return false
	}
	for _, requirement := range m.Runtime.Toolchains {
		if requirement.Settings != nil {
			return true
		}
	}
	return false
}

// RuntimeToolchainCandidate declares one ordered location for the executable.
//
// A provisioned candidate names no location of its own. It resolves to
// <PutnamiHome>/toolchains/<lock>/<lock>-<version>/<executable>, where <lock>
// is the toolchain's lock identity, <version> the version the workspace lock
// pins for it, and <executable> the executable of the host platform's entry
// in that pin's archives. Path and Environment stay empty, so Path is omitted
// when it is empty: a provisioned candidate marshals without a "path" member,
// and every other candidate, whose path is required, marshals as before.
type RuntimeToolchainCandidate struct {
	From        string `json:"from"`
	Path        string `json:"path,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// RuntimeToolchainProbe must match the trimmed answer exactly after replacing
// {version} with the lock version. The answer is the standard output, or the
// standard error when the probe writes nothing to its standard output. Exact matching prevents adjacent
// versions such as 1.2.30 and 1.2.3 from sharing an identity.
type RuntimeToolchainProbe struct {
	Args        []string                   `json:"args,omitempty"`
	Expect      string                     `json:"expect"`
	Unset       []string                   `json:"unset,omitempty"`
	Environment map[string]string          `json:"environment,omitempty"`
	Self        *RuntimeToolchainProbeSelf `json:"self,omitempty"`
}

// RuntimeToolchainProbeSelf declares how a toolchain's binary names its own
// executable: a second probe, run with Args under the probe's environment in
// an empty directory of its own, answers one line that is an absolute path,
// and Path,
// when set, is a slash-separated path relative to that answer. The executable
// named is the answer joined with Path, or the answer itself.
//
// The CLI reads it from protocol/cli.ToolchainProbeSelfContract and records a
// toolchain outside the Putnami home's toolchains only when the executable
// named is the candidate's own file. A dispatcher names the toolchain it runs,
// another file, so it is probed once per run. Declare it only for a binary
// whose own file holds the version it answers, and whose answer names the
// file the kernel runs: an answer read from argv[0], as PHP's PHP_BINARY on
// Unix, names a dispatcher that execs the toolchain with its own argv. The member raises no stamp: a
// reader below that contract drops it and probes the binary once per run.
type RuntimeToolchainProbeSelf struct {
	Args []string `json:"args"`
	Path string   `json:"path,omitempty"`
}

// RuntimeToolchainEnvironment derives one child environment value from the
// resolved executable or an authored literal. Ancestor levels start at the
// executable itself: level 1 is its directory, level 2 its parent.
type RuntimeToolchainEnvironment struct {
	From   string `json:"from"`
	Levels int    `json:"levels,omitempty"`
	Value  string `json:"value,omitempty"`
}

func validateRuntimeToolchains(m *Manifest) []diag.Diagnostic {
	if m == nil {
		return nil
	}
	if m.Runtime == nil {
		for _, taskName := range sortedTaskNames(m.Tasks) {
			if len(m.Tasks[taskName].Toolchains) != 0 {
				return []diag.Diagnostic{diag.Errorf("runtime-not-declared", "tasks."+taskName+".toolchains",
					"task toolchains require a runtime declaration")}
			}
		}
		return nil
	}

	var diags []diag.Diagnostic
	aliases := make([]string, 0, len(m.Runtime.Toolchains))
	for alias := range m.Runtime.Toolchains {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		base := "runtime.toolchains." + alias
		if !validRuntimeIdentifier(alias) {
			diags = append(diags, diag.Errorf("invalid-value", base, "toolchain alias %q is invalid", alias))
		}
		diags = append(diags, validateRuntimeToolchain(base, m.Runtime.Toolchains[alias])...)
		diags = append(diags, validateProvisionedCandidates(base, m.Runtime.Toolchains[alias], m.Runtime.Resolves)...)
	}
	diags = append(diags, validateRuntimeToolchainRefs("runtime.runToolchains", m.Runtime.RunToolchains, m.Runtime.Toolchains)...)
	diags = append(diags, validateRuntimeResolves(m.Runtime.Resolves)...)
	if m.Runtime.Prepare != nil {
		diags = append(diags, validateRuntimeToolchainRefs("runtime.prepare.toolchains", m.Runtime.Prepare.Toolchains, m.Runtime.Toolchains)...)
	}
	for _, taskName := range sortedTaskNames(m.Tasks) {
		diags = append(diags, validateRuntimeToolchainRefs("tasks."+taskName+".toolchains", m.Tasks[taskName].Toolchains, m.Runtime.Toolchains)...)
	}
	return diags
}

func validateRuntimeToolchain(base string, requirement RuntimeToolchain) []diag.Diagnostic {
	var diags []diag.Diagnostic
	if !validRuntimeIdentifier(requirement.Lock) {
		diags = append(diags, diag.Errorf("invalid-value", base+".lock", "lock identity %q is invalid", requirement.Lock))
	}
	if len(requirement.Candidates) == 0 {
		diags = append(diags, diag.Errorf("required-field", base+".candidates", "at least one executable candidate is required"))
	}
	if len(requirement.Candidates) > 16 {
		diags = append(diags, diag.Errorf("limit-exceeded", base+".candidates", "at most 16 executable candidates are allowed"))
	}
	if len(requirement.Environment) > 32 {
		diags = append(diags, diag.Errorf("limit-exceeded", base+".environment", "at most 32 environment bindings are allowed"))
	}
	for i, candidate := range requirement.Candidates {
		field := fmt.Sprintf("%s.candidates[%d]", base, i)
		diags = append(diags, validateRuntimeToolchainCandidate(field, candidate)...)
	}
	if !singleRuntimeVersionTemplate(requirement.Probe.Expect) || len(requirement.Probe.Expect) > 256 {
		diags = append(diags, diag.Errorf("invalid-value", base+".probe.expect",
			"probe expectation must contain exactly one %s token", RuntimeToolchainVersionToken))
	}
	if len(requirement.Probe.Args) > 16 || len(requirement.Probe.Unset) > 16 || len(requirement.Probe.Environment) > 16 {
		diags = append(diags, diag.Errorf("limit-exceeded", base+".probe", "probe arguments and environment are bounded to 16 entries each"))
	}
	if requirement.Probe.Self != nil {
		diags = append(diags, validateRuntimeToolchainProbeSelf(base+".probe.self", *requirement.Probe.Self)...)
	}
	if requirement.Settings != nil {
		diags = append(diags, validateRuntimeToolchainSettings(base+".settings", *requirement.Settings)...)
	}
	for i, name := range requirement.Probe.Unset {
		if !validEnvironmentName(name) {
			diags = append(diags, diag.Errorf("invalid-value", fmt.Sprintf("%s.probe.unset[%d]", base, i), "invalid environment name %q", name))
		}
	}
	if duplicate := firstDuplicate(requirement.Probe.Unset); duplicate != "" {
		diags = append(diags, diag.Errorf("duplicate-value", base+".probe.unset", "environment name %q is declared more than once", duplicate))
	}
	for _, name := range sortedStringMapKeys(requirement.Probe.Environment) {
		if !validEnvironmentName(name) {
			diags = append(diags, diag.Errorf("invalid-value", base+".probe.environment."+name, "invalid environment name %q", name))
		}
		if !validRuntimeTemplate(requirement.Probe.Environment[name]) || len(requirement.Probe.Environment[name]) > 512 {
			diags = append(diags, diag.Errorf("invalid-value", base+".probe.environment."+name, "probe environment value contains an unknown token or exceeds 512 bytes"))
		}
	}
	for _, name := range sortedToolchainEnvironmentKeys(requirement.Environment) {
		field := base + ".environment." + name
		if !validEnvironmentName(name) {
			diags = append(diags, diag.Errorf("invalid-value", field, "invalid environment name %q", name))
		}
		binding := requirement.Environment[name]
		switch binding.From {
		case RuntimeToolchainEnvironmentExecutable:
			if binding.Levels != 0 || binding.Value != "" {
				diags = append(diags, diag.Errorf("invalid-value", field, "executable binding accepts neither levels nor value"))
			}
		case RuntimeToolchainEnvironmentAncestor:
			if binding.Levels < 1 || binding.Levels > 16 || binding.Value != "" {
				diags = append(diags, diag.Errorf("invalid-value", field, "ancestor binding requires levels from 1 to 16 and no value"))
			}
		case RuntimeToolchainEnvironmentLiteral:
			if binding.Levels != 0 {
				diags = append(diags, diag.Errorf("invalid-value", field, "literal binding accepts no levels"))
			}
			if !validRuntimeTemplate(binding.Value) || len(binding.Value) > 512 {
				diags = append(diags, diag.Errorf("invalid-value", field+".value", "literal contains an unknown token or exceeds 512 bytes"))
			}
		default:
			diags = append(diags, diag.Errorf("invalid-value", field+".from", "unknown environment binding source %q", binding.From))
		}
	}
	return diags
}

// validateRuntimeToolchainSettings checks a toolchain's settings: one to
// sixty-four arguments, each non-empty, at most 256 bytes and free of tokens.
func validateRuntimeToolchainSettings(field string, settings RuntimeToolchainSettings) []diag.Diagnostic {
	var diags []diag.Diagnostic
	if len(settings.Args) == 0 {
		diags = append(diags, diag.Errorf("required-field", field+".args", "settings need at least one argument"))
	}
	if len(settings.Args) > 64 {
		diags = append(diags, diag.Errorf("limit-exceeded", field+".args", "settings arguments are bounded to 64 entries"))
	}
	for i, arg := range settings.Args {
		if arg == "" || len(arg) > 256 || strings.ContainsAny(arg, "{}") {
			diags = append(diags, diag.Errorf("invalid-value", fmt.Sprintf("%s.args[%d]", field, i),
				"a settings argument must be non-empty, at most 256 bytes and hold no token"))
		}
	}
	return diags
}

// validateRuntimeToolchainProbeSelf checks a probe's self: one to sixteen
// arguments, and a path, when set, that stays below the answer it is joined
// to: relative, slash-separated, with no empty, "." or ".." segment and no
// token.
func validateRuntimeToolchainProbeSelf(field string, self RuntimeToolchainProbeSelf) []diag.Diagnostic {
	var diags []diag.Diagnostic
	if len(self.Args) == 0 {
		diags = append(diags, diag.Errorf("required-field", field+".args", "a self probe needs at least one argument"))
	}
	if len(self.Args) > 16 {
		diags = append(diags, diag.Errorf("limit-exceeded", field+".args", "self probe arguments are bounded to 16 entries"))
	}
	if self.Path == "" {
		return diags
	}
	valid := len(self.Path) <= 256 && !strings.ContainsAny(self.Path, "{}\\:") && !strings.HasPrefix(self.Path, "/")
	for _, segment := range strings.Split(self.Path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			valid = false
		}
	}
	if !valid {
		diags = append(diags, diag.Errorf("invalid-value", field+".path",
			"self path %q must be a relative slash-separated path of at most 256 bytes, with no empty, . or .. segment, no backslash, colon or token", self.Path))
	}
	return diags
}

// validateProvisionedCandidates checks the provisioned candidates of one
// toolchain: at most one, and only for a lock identity the same manifest lists
// in runtime.resolves. The archive a provisioned candidate unpacks comes from
// the lock entry that the extension's toolchain-resolve answer writes, so an
// extension that does not answer for the identity cannot rely on that entry
// recording an archive.
func validateProvisionedCandidates(base string, requirement RuntimeToolchain, resolves []string) []diag.Diagnostic {
	var diags []diag.Diagnostic
	seen := false
	for i, candidate := range requirement.Candidates {
		if candidate.From != RuntimeToolchainCandidateProvisioned {
			continue
		}
		field := fmt.Sprintf("%s.candidates[%d]", base, i)
		if seen {
			diags = append(diags, diag.Errorf("duplicate-value", field,
				"a toolchain lists at most one %q candidate", RuntimeToolchainCandidateProvisioned))
			continue
		}
		seen = true
		if validRuntimeIdentifier(requirement.Lock) && !slices.Contains(resolves, requirement.Lock) {
			diags = append(diags, diag.Errorf("unknown-reference", field,
				"a %q candidate requires runtime.resolves to list lock identity %q: add it there, so this extension answers the toolchain-resolve call that pins the archive the candidate unpacks",
				RuntimeToolchainCandidateProvisioned, requirement.Lock))
		}
	}
	return diags
}

func validateRuntimeToolchainCandidate(field string, candidate RuntimeToolchainCandidate) []diag.Diagnostic {
	if candidate.From == RuntimeToolchainCandidateProvisioned {
		var diags []diag.Diagnostic
		if candidate.Path != "" {
			diags = append(diags, diag.Errorf("invalid-value", field+".path",
				"a %q candidate accepts no path: the executable of the host platform's archive in the workspace lock names it",
				RuntimeToolchainCandidateProvisioned))
		}
		if candidate.Environment != "" {
			diags = append(diags, diag.Errorf("invalid-value", field+".environment",
				"candidate source %q accepts no environment name", candidate.From))
		}
		return diags
	}
	if strings.TrimSpace(candidate.Path) == "" || len(candidate.Path) > 512 {
		return []diag.Diagnostic{diag.Errorf("required-field", field+".path", "candidate path is required")}
	}
	switch candidate.From {
	case RuntimeToolchainCandidatePath:
		if candidate.Environment != "" || strings.ContainsAny(candidate.Path, `/\\`) || strings.Contains(candidate.Path, RuntimeToolchainVersionToken) {
			return []diag.Diagnostic{diag.Errorf("invalid-value", field, "PATH candidate must be a bare executable name")}
		}
	case RuntimeToolchainCandidateEnvironment:
		if !validEnvironmentName(candidate.Environment) {
			return []diag.Diagnostic{diag.Errorf("invalid-value", field+".environment", "environment-root candidate requires a valid environment name")}
		}
		if err := validateRuntimeCandidateRelativePath(candidate.Path); err != nil {
			return []diag.Diagnostic{diag.Errorf("invalid-runtime-path", field+".path", "%v", err)}
		}
	case RuntimeToolchainCandidateHome, RuntimeToolchainCandidatePutnamiHome:
		if candidate.Environment != "" {
			return []diag.Diagnostic{diag.Errorf("invalid-value", field+".environment", "candidate source %q accepts no environment name", candidate.From)}
		}
		if err := validateRuntimeCandidateRelativePath(candidate.Path); err != nil {
			return []diag.Diagnostic{diag.Errorf("invalid-runtime-path", field+".path", "%v", err)}
		}
	default:
		return []diag.Diagnostic{diag.Errorf("invalid-value", field+".from", "unknown candidate source %q", candidate.From)}
	}
	return nil
}

func validateRuntimeCandidateRelativePath(value string) error {
	expanded := strings.ReplaceAll(value, RuntimeToolchainVersionToken, "1.0.0")
	if strings.Contains(expanded, "{") || strings.Contains(expanded, "}") {
		return fmt.Errorf("candidate path contains an unknown template token")
	}
	if _, err := NormalizeRelativePath(expanded); err != nil {
		return fmt.Errorf("invalid candidate path %q: %w", value, err)
	}
	return nil
}

func validateRuntimeToolchainRefs(field string, refs []string, declarations map[string]RuntimeToolchain) []diag.Diagnostic {
	var diags []diag.Diagnostic
	seen := map[string]bool{}
	for i, ref := range refs {
		item := fmt.Sprintf("%s[%d]", field, i)
		if seen[ref] {
			diags = append(diags, diag.Errorf("duplicate-value", item, "toolchain reference %q is declared more than once", ref))
		}
		seen[ref] = true
		if !validRuntimeIdentifier(ref) {
			diags = append(diags, diag.Errorf("invalid-value", item, "invalid toolchain reference %q", ref))
		}
		if _, ok := declarations[ref]; !ok {
			diags = append(diags, diag.Errorf("unknown-reference", item, "toolchain %q is not declared by runtime.toolchains", ref))
		}
	}
	return diags
}

// Bounds of runtime.resolves. An entry is a workspace lock identity, which the
// workspace protocol caps at 128 bytes.
const (
	maxRuntimeResolves        = 16
	maxRuntimeResolveIdentity = 128
)

// validateRuntimeResolves checks runtime.resolves: each entry is a lock
// identity named once. An entry need not name one of the runtime's own
// toolchains, because the identities an extension answers pins for and the
// toolchains it runs are independent.
func validateRuntimeResolves(identities []string) []diag.Diagnostic {
	var diags []diag.Diagnostic
	if len(identities) > maxRuntimeResolves {
		diags = append(diags, diag.Errorf("limit-exceeded", "runtime.resolves",
			"runtime.resolves lists %d identities; at most %d are allowed", len(identities), maxRuntimeResolves))
	}
	seen := map[string]bool{}
	for i, identity := range identities {
		item := fmt.Sprintf("runtime.resolves[%d]", i)
		if seen[identity] {
			diags = append(diags, diag.Errorf("duplicate-value", item, "lock identity %q is listed more than once", identity))
		}
		seen[identity] = true
		if !validRuntimeIdentifier(identity) || len(identity) > maxRuntimeResolveIdentity {
			diags = append(diags, diag.Errorf("invalid-value", item,
				"lock identity %q must match ^[A-Za-z_][A-Za-z0-9_.-]*$ and be at most %d bytes", identity, maxRuntimeResolveIdentity))
		}
	}
	return diags
}

func validRuntimeIdentifier(value string) bool {
	for i, r := range value {
		if isASCIIAlpha(r) || r == '_' || (i > 0 && (isASCIIDigit(r) || r == '-' || r == '.')) {
			continue
		}
		return false
	}
	return value != ""
}

func validEnvironmentName(value string) bool {
	for i, r := range value {
		if r == '_' || isASCIIAlpha(r) || (i > 0 && isASCIIDigit(r)) {
			continue
		}
		return false
	}
	return value != ""
}

func isASCIIAlpha(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

func isASCIIDigit(r rune) bool { return r >= '0' && r <= '9' }

func validRuntimeTemplate(value string) bool {
	return !strings.Contains(strings.ReplaceAll(value, RuntimeToolchainVersionToken, ""), "{") &&
		!strings.Contains(strings.ReplaceAll(value, RuntimeToolchainVersionToken, ""), "}")
}

func singleRuntimeVersionTemplate(value string) bool {
	return strings.Count(value, RuntimeToolchainVersionToken) == 1 && validRuntimeTemplate(value)
}

func firstDuplicate(values []string) string {
	seen := map[string]bool{}
	for _, value := range values {
		if seen[value] {
			return value
		}
		seen[value] = true
	}
	return ""
}

func sortedTaskNames(tasks map[string]TaskDefinition) []string {
	names := make([]string, 0, len(tasks))
	for name := range tasks {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func sortedStringMapKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortedToolchainEnvironmentKeys(values map[string]RuntimeToolchainEnvironment) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
