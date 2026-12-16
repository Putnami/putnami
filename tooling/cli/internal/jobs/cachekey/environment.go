package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey/framing"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/store"
)

// What a cached task's key reads of the environment, beyond the `env` inputs
// it names: the settings of its extension's environment catalog that it
// reads, configured in `options["<extension>"].environment`; the registry
// entries it reads; the machine variables, machine files and PATH programs the
// catalog names; the test capabilities its project declares, by presence;
// and the catalog itself.

// environmentOptionKey is the member of an extension's option layer that
// holds the values of the catalog's settings.
const environmentOptionKey = extensionproto.EnvironmentOptionMember

// capabilitiesOptionKey is the member of an option layer that lists the
// variables a task receives as capabilities: by presence in its key, never by
// value.
const capabilitiesOptionKey = "capabilities"

// ErrEnvironmentRefused is the error a key returns when an inherited
// setting the task reads contradicts the value the workspace configures: the
// run must stop with the line to write instead, never run the task unkeyed.
var ErrEnvironmentRefused = errors.New("the environment contradicts the workspace configuration")

// FailsTheTask reports whether a key error fails the task rather than
// running it without the cache: an input selector that resolves nothing, or
// an inherited setting that contradicts the workspace configuration.
func FailsTheTask(err error) bool {
	return errors.Is(err, store.ErrInputSelector) || errors.Is(err, ErrEnvironmentRefused)
}

// absentValue is the value a setting, a registry entry or a path program
// folds when there is none.
const absentValue = "\x00absent"

// JobBaseEnv returns the environment job's process receives before its job
// context is added: this process's environment, which holds the offline
// signal of a hosted run, closed for a closed task (toolchain.ClosesTaskEnvironment); then the
// manifest's literal values that need no job context, and the CLI's
// directory and the task's toolchains first on PATH. It is what a key reads
// an environment value from, so the key and the process agree. A literal
// value that names a template variable depends on the job context; the task
// contract digest holds it.
func JobBaseEnv(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []string {
	executableDir := ""
	if executable, err := os.Executable(); err == nil && executable != "" {
		executableDir = filepath.Dir(executable)
	}
	return jobBaseEnv(nil, ws, job, executableDir)
}

// jobBaseEnv is JobBaseEnv, with the CLI's directory given: "" when it is
// unknown.
func jobBaseEnv(run *runEnvironment, ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, executableDir string) []string {
	env := inheritedJobEnv(run, ws, job, os.Environ())
	if job == nil || job.JobDef == nil {
		return env
	}
	names := make([]string, 0, len(job.JobDef.Env))
	for name := range job.JobDef.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if value := job.JobDef.Env[name]; !strings.Contains(value, "{") {
			env = append(env, name+"="+value)
		}
	}
	if executableDir != "" {
		path := executableDir
		if inherited := envLookup(env, "PATH"); inherited != "" {
			path += string(os.PathListSeparator) + inherited
		}
		env = append(env, "PATH="+path)
	}
	return toolchain.ApplyRuntimeToolchains(env, job.Extension, job.JobDef.Toolchains)
}

// InheritedJobEnv returns what job receives of inherited: all of it, or,
// for a closed task, the closed environment with the settings the
// task reads.
func InheritedJobEnv(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, inherited []string) []string {
	return inheritedJobEnv(nil, ws, job, inherited)
}

// inheritedJobEnv is InheritedJobEnv, filtering inherited once per run for
// the jobs that admit the same names (runEnvironment.admittedInherited).
func inheritedJobEnv(run *runEnvironment, ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, inherited []string) []string {
	if !toolchain.ClosesTaskEnvironment(job) {
		return inherited
	}
	req := toolchain.TaskEnvironmentRequest{
		Declared: append(optionLayerStrings(ws, job, "envInputs"), optionLayerStrings(ws, job, capabilitiesOptionKey)...),
		Settings: map[string]string{},
	}
	if ws != nil {
		req.WorkspaceRoot = ws.Root
		if job.Project != nil {
			req.ProjectRoot = filepath.Join(ws.Root, job.Project.Path)
		}
	}
	configured, _ := ConfiguredSettings(ws, job)
	if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
		for _, name := range policy.Key.Settings {
			if value, ok := configured[name]; ok {
				req.Settings[name] = value
			}
		}
	}
	return toolchain.ClosedTaskEnvironmentOf(job, run.admittedInherited(job, inherited, req.Declared), req)
}

// EnvironmentIdentity returns the key material job's environment contributes
// beyond its env inputs, or "" when its extension declares no catalog and
// the task reads no setting, no registry entry and no capability, so such a
// task keeps its key. env is JobBaseEnv(ws, job). An option that names a setting
// the catalog does not let the workspace configure is an error.
func EnvironmentIdentity(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, env []string) (string, error) {
	in, ok, err := gatherIdentityInputs(ws, job, env)
	if err != nil || !ok {
		return "", err
	}
	return in.identity(nil)
}

// identityInputs is everything EnvironmentIdentity reads of a job, its
// workspace and the process, beyond the machine files and PATH programs its
// catalog names: two jobs with equal inputs have the same identity while
// those stay as they are.
type identityInputs struct {
	ext  *extensionmodel.ExtensionDescription
	root string
	// settings and registries are what the task's key reads; entries holds
	// the project's registry entry of each of registries.
	settings, registries, entries []string
	capabilities                  []string
	configured                    map[string]string
	// env is the job's base environment and inherited this process's.
	env, inherited []string
}

// gatherIdentityInputs returns what job's environment identity reads, and
// false when it reads nothing: its extension declares no catalog and the task
// reads no setting, no registry entry and no capability.
func gatherIdentityInputs(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, env []string) (identityInputs, bool, error) {
	if job == nil || job.JobDef == nil || job.Extension == nil {
		return identityInputs{}, false, nil
	}
	in := identityInputs{ext: job.Extension, env: env}
	if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
		in.settings, in.registries = policy.Key.Settings, policy.Key.Registries
	}
	in.capabilities = optionLayerStrings(ws, job, capabilitiesOptionKey)
	configured, err := ConfiguredSettings(ws, job)
	if err != nil {
		return identityInputs{}, false, err
	}
	in.configured = configured
	if job.Extension.Environment == nil && len(in.settings) == 0 && len(in.registries) == 0 && len(in.capabilities) == 0 {
		return identityInputs{}, false, nil
	}
	if len(in.registries) > 0 {
		in.entries = make([]string, len(in.registries))
		for i, ecosystem := range in.registries {
			in.entries[i] = registryEntry(job, ecosystem)
		}
	}
	if ws != nil {
		in.root = ws.Root
	}
	in.inherited = os.Environ()
	return in, true, nil
}

// identity computes the environment identity of in, resolving PATH programs
// and digesting the catalog through run when it is not nil.
func (in identityInputs) identity(run *runEnvironment) (string, error) {
	catalog := in.ext.Environment
	if refusals := toolchain.EnvironmentRefusals(in.ext, in.inherited, in.configured, in.settings); len(refusals) > 0 {
		return "", fmt.Errorf("%w: %s", ErrEnvironmentRefused, strings.Join(refusals, "; "))
	}
	values := envMap(in.env)
	h := sha256.New()
	framing.HashField(h, "format", []byte("environment1"))
	framing.HashField(h, "catalog", []byte(run.catalogDigest(catalog)))
	for _, name := range in.settings {
		value, ok := in.configured[name]
		if !ok {
			value = absentValue
		}
		framing.HashField(h, "setting", []byte(name+"="+value))
	}
	for i, ecosystem := range in.registries {
		framing.HashField(h, "registries", []byte(ecosystem+"="+in.entries[i]))
	}
	root := in.root
	for _, kv := range machineVariables(catalog, values, root) {
		framing.HashField(h, "machine", []byte(kv))
	}
	if catalog != nil {
		// A machine file folds its content, never its place: an absent file
		// folds nothing, so two checkouts or two homes holding the same
		// files key alike.
		for i, file := range catalog.MachineFiles {
			for _, p := range resolveMachineFilePaths(file, in.env, root) {
				if digest := machineFileDigest(p, file); digest != machineFileAbsent {
					framing.HashField(h, "machine-file", []byte(fmt.Sprintf("%d=%s", i, digest)))
				}
			}
		}
		for _, tool := range catalog.PathTools {
			framing.HashField(h, "path-tool", []byte(tool+"="+placeOnMachine(run.resolvePathTool(tool, values["PATH"]), root, values["HOME"])))
		}
	}
	for _, name := range presentCapabilities(in.capabilities, values) {
		framing.HashField(h, "capability", []byte(name))
	}
	return "environment=" + hex.EncodeToString(h.Sum(nil)), nil
}

// EnvironmentRefusals returns, deduplicated and sorted, the line to write
// instead for each inherited setting that contradicts the value a cached task
// of planned reads: the refusals EnvironmentIdentity would fail each task's
// key with, computed once for the run so it can stop before any task runs. A
// task that keys no environment, or whose settings cannot be resolved, adds
// none: its key reports that itself.
func EnvironmentRefusals(ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob, inherited []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, job := range planned {
		if job == nil || job.JobDef == nil || job.Extension == nil || job.Extension.Environment == nil || !jobmodel.CanUseCache(job) {
			continue
		}
		var settings []string
		if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
			settings = policy.Key.Settings
		}
		configured, err := ConfiguredSettings(ws, job)
		if err != nil {
			continue
		}
		for _, line := range toolchain.EnvironmentRefusals(job.Extension, inherited, configured, settings) {
			if !seen[line] {
				seen[line] = true
				out = append(out, line)
			}
		}
	}
	sort.Strings(out)
	return out
}

// EnvironmentRefusalMessage is the diagnostic a run that refuses its
// environment stops with: each refusal on its own line, then, for a run a
// task of another run started (nested), how to start it so it inherits none
// of the settings that run hands its tasks.
func EnvironmentRefusalMessage(refusals []string, nested bool) string {
	var b strings.Builder
	b.WriteString(ErrEnvironmentRefused.Error() + ":")
	var names []string
	for _, line := range refusals {
		b.WriteString("\n  " + line)
		if name, _, ok := strings.Cut(line, " is set in the environment"); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if nested && len(names) > 0 {
		b.WriteString("\n  This run was started from a task of another putnami run, whose task environment holds these settings; " +
			"start it without them, for example: env -u " + strings.Join(names, " -u ") + " putnami <command>")
	}
	return b.String()
}

// readsMachineEnvironment reports whether ext's catalog names machine
// values: machine variables, machine files or PATH programs, which a key
// reads from the machine rather than from the revision.
func readsMachineEnvironment(ext *extensionmodel.ExtensionDescription) bool {
	if ext == nil || ext.Environment == nil {
		return false
	}
	c := ext.Environment
	return len(c.NamesOfClass(extensionproto.EnvironmentClassMachine)) > 0 || len(c.MachineFiles) > 0 || len(c.PathTools) > 0
}

// ConfiguredSettings returns the values job's tasks run with for its
// extension's cataloged settings: the catalog's defaults, then
// `options["<extension>"].environment` of the workspace, then of the
// project, the later value winning. A name the
// catalog does not declare as a setting the workspace configures is an
// error that names the catalog, and for a setting held in a native file,
// the file and the entry to write instead.
func ConfiguredSettings(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) (map[string]string, error) {
	if job == nil || job.Extension == nil {
		return nil, nil
	}
	layers := extensionOptionLayers(ws, job)
	var sources []extensionmodel.ParamMap
	if ws != nil && ws.Config != nil {
		for _, layer := range layers {
			sources = append(sources, ws.Config.Options[layer])
		}
	}
	if job.Project != nil && job.Project.Config != nil {
		for _, layer := range layers {
			sources = append(sources, job.Project.Config.Options[layer])
		}
	}
	var configured map[string]string
	if catalog := job.Extension.Environment; catalog != nil {
		for name, variable := range catalog.Variables {
			if variable.Class == extensionproto.EnvironmentClassSetting && variable.File == "" && variable.Default != "" {
				if configured == nil {
					configured = map[string]string{}
				}
				configured[name] = variable.Default
			}
		}
	}
	for _, options := range sources {
		raw, ok := options[environmentOptionKey]
		if !ok || raw == nil {
			continue
		}
		table, ok := raw.(extensionmodel.ParamMap)
		if !ok {
			return nil, fmt.Errorf("options[%q].%s must be an object of setting names to strings", job.Extension.Name, environmentOptionKey)
		}
		for name, value := range table {
			if err := checkConfigurableSetting(job.Extension.Name, job.Extension.Environment, name); err != nil {
				return nil, err
			}
			text, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("options[%q].%s.%s must be a string", job.Extension.Name, environmentOptionKey, name)
			}
			if configured == nil {
				configured = map[string]string{}
			}
			configured[name] = text
		}
	}
	return configured, nil
}

func checkConfigurableSetting(extensionName string, catalog *extensionproto.EnvironmentCatalog, name string) error {
	if catalog == nil {
		return fmt.Errorf("options[%q].%s names %s, but %s declares no environment catalog",
			extensionName, environmentOptionKey, name, extensionName)
	}
	variable, ok := catalog.Class(name)
	switch {
	case !ok || variable.Class != extensionproto.EnvironmentClassSetting:
		return fmt.Errorf("options[%q].%s names %s, which the environment catalog of %s does not declare as a setting; settings: %s",
			extensionName, environmentOptionKey, name, extensionName,
			strings.Join(catalog.NamesOfClass(extensionproto.EnvironmentClassSetting), ", "))
	case variable.File != "":
		return fmt.Errorf("options[%q].%s names %s, which %s reads from its native file: write %s in %s instead",
			extensionName, environmentOptionKey, name, extensionName, variable.Entry, variable.File)
	}
	return nil
}

// extensionOptionLayers are the option layers an extension owns in a
// project: its name and the path reference the project declares it by.
func extensionOptionLayers(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) []string {
	layers := []string{job.Extension.Name}
	if ws == nil || job.Project == nil || job.Project.Config == nil {
		return layers
	}
	for _, ref := range job.Project.Config.Extensions {
		if ref != job.Extension.Name && strings.HasPrefix(ref, "/") && filepath.Join(ws.Root, ref) == job.Extension.Path {
			layers = append(layers, ref)
		}
	}
	return layers
}

// optionLayerStrings returns the strings a list member of job's option
// layers holds, in the workspace and in the project, sorted and deduplicated.
func optionLayerStrings(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, key string) []string {
	if job == nil || job.JobDef == nil || job.Extension == nil || job.Project == nil || job.Project.Config == nil {
		return nil
	}
	layers := projectOptionLayers(ws, job)
	seen := map[string]bool{}
	var values []string
	add := func(options extensionmodel.ParamMap) {
		for _, value := range ParamStrings(options, key) {
			if value != "" && !seen[value] {
				seen[value] = true
				values = append(values, value)
			}
		}
	}
	if ws != nil && ws.Config != nil {
		for _, layer := range layers {
			add(ws.Config.Options[layer])
		}
	}
	if job.Project != nil && job.Project.Config != nil {
		for _, layer := range layers {
			add(job.Project.Config.Options[layer])
		}
	}
	sort.Strings(values)
	return values
}

// registryEntry returns the canonical encoding of the project's effective
// registry entry for ecosystem, or absentValue.
func registryEntry(job *jobmodel.ScheduledJob, ecosystem string) string {
	if job.Project == nil {
		return absentValue
	}
	raw, ok := job.Project.Registries[ecosystem]
	if !ok || len(raw) == 0 {
		return absentValue
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return string(raw)
	}
	return string(canonical)
}

// machineVariables returns, sorted, `NAME=value` for every variable of values
// the catalog classes machine, each mention of the workspace root or of the
// home in a value written `{workspaceRoot}` or `{home}`, so a value that
// names a place under either keys alike in every checkout and for every user.
func machineVariables(catalog *extensionproto.EnvironmentCatalog, values map[string]string, workspaceRoot string) []string {
	if catalog == nil {
		return nil
	}
	var replacements []string
	for _, place := range []struct{ root, token string }{{workspaceRoot, "{workspaceRoot}"}, {values["HOME"], "{home}"}} {
		if place.root == "" || !filepath.IsAbs(place.root) {
			continue
		}
		replacements = append(replacements, place.root, place.token)
		if real, err := filepath.EvalSymlinks(place.root); err == nil && real != place.root {
			replacements = append(replacements, real, place.token)
		}
	}
	placed := strings.NewReplacer(replacements...)
	var pairs []string
	for name, value := range values {
		if variable, ok := catalog.Class(name); ok && variable.Class == extensionproto.EnvironmentClassMachine {
			pairs = append(pairs, name+"="+placed.Replace(value))
		}
	}
	sort.Strings(pairs)
	return pairs
}

// presentCapabilities returns, sorted, the names of values that a declared
// capability names or matches and that are set to a non-empty value.
func presentCapabilities(declared []string, values map[string]string) []string {
	if len(declared) == 0 {
		return nil
	}
	var present []string
	for name, value := range values {
		if value == "" {
			continue
		}
		for _, capability := range declared {
			if extensionproto.MatchEnvironmentName(capability, name) {
				present = append(present, name)
				break
			}
		}
	}
	sort.Strings(present)
	return present
}

// resolvePathTool returns the real path of the program name the directories
// of pathList lead to first, or absentValue: the program a task finds on its
// PATH, whatever link leads to it.
func resolvePathTool(name, pathList string) string {
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			continue
		}
		if real, err := filepath.EvalSymlinks(candidate); err == nil {
			return real
		}
		return candidate
	}
	return absentValue
}

// placeOnMachine returns path relative to the workspace root, as
// `{workspaceRoot}/...`, when it lies inside it, else relative to home, as
// `{home}/...`, when it lies inside that, else path: a program the workspace
// or the user's home holds keys the same in every checkout and for every
// user, and a system program keys by where the system holds it.
func placeOnMachine(path, workspaceRoot, home string) string {
	for _, place := range []struct{ root, token string }{{workspaceRoot, "{workspaceRoot}"}, {home, "{home}"}} {
		if place.root == "" || !filepath.IsAbs(path) {
			continue
		}
		root := place.root
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
		if rel, err := filepath.Rel(root, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return place.token + "/" + filepath.ToSlash(rel)
		}
	}
	return path
}

// envMap returns env's values by name, the last entry of a name winning.
func envMap(env []string) map[string]string {
	values := make(map[string]string, len(env))
	for _, kv := range env {
		if name, value, ok := strings.Cut(kv, "="); ok {
			values[name] = value
		}
	}
	return values
}

// envLookup returns the value of name in env, the last entry winning.
func envLookup(env []string, name string) string {
	value := ""
	prefix := name + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			value = kv[len(prefix):]
		}
	}
	return value
}
