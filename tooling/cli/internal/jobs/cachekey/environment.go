package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/sdk/extension/envkeys"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/cachekey/framing"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// What a cached task's key reads of the environment, beyond the `env` inputs
// it names: the settings of its extension's environment catalogue that it
// reads, configured in `options["<extension>"].environment`; the registry
// entries it reads; the machine variables, machine files and PATH programs the
// catalogue names; the test capabilities its project declares, by presence;
// and the catalogue itself.

// EnvironmentOptionKey is the member of an extension's option layer that
// holds the values of the catalogue's settings.
const EnvironmentOptionKey = extensionproto.EnvironmentOptionMember

// CapabilitiesOptionKey is the member of an option layer that lists the
// variables a task receives as capabilities: by presence in its key, never by
// value.
const CapabilitiesOptionKey = "capabilities"

// absentValue is the value a setting, a registry entry or a path program
// folds when there is none.
const absentValue = "\x00absent"

// JobBaseEnv returns the environment job's process receives before its job
// context is added: this process's environment, the manifest's literal
// values that need no job context, the CLI's directory and the task's
// toolchains first on PATH, and the hosted run's offline signal. It is what a
// key reads an environment value from, so the key and the process agree.
// A literal value that names a template variable depends on the job context;
// the task contract digest holds it.
func JobBaseEnv(job *jobmodel.ScheduledJob) []string {
	env := os.Environ()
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
			env = envkeys.Host.Set(env, name, value)
		}
	}
	if executable, err := os.Executable(); err == nil && executable != "" {
		env = toolchain.PrependPathWith(envkeys.Host, env, filepath.Dir(executable))
	}
	env = toolchain.ApplyRuntimeToolchains(env, job.Extension, job.JobDef.Toolchains)
	fetches := extensionproto.BaseCommandName(job.CommandName()) == extensionproto.WorkspaceFetchCommand
	return runcredential.ChildEnv(env, fetches)
}

// EnvironmentIdentity returns the key material job's environment contributes
// beyond its env inputs, or "" when its extension declares no catalogue and
// the task reads no setting, no registry entry and no capability, so such a
// task keeps its key. env is JobBaseEnv(job). An option that names a setting
// the catalogue does not let the workspace configure is an error.
func EnvironmentIdentity(ws *workspace.Workspace, job *jobmodel.ScheduledJob, env []string) (string, error) {
	if job == nil || job.JobDef == nil || job.Extension == nil {
		return "", nil
	}
	catalogue := job.Extension.Environment
	var settings, registries []string
	if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
		settings, registries = policy.Key.Settings, policy.Key.Registries
	}
	capabilities := optionLayerStrings(ws, job, CapabilitiesOptionKey)
	configured, err := ConfiguredSettings(ws, job)
	if err != nil {
		return "", err
	}
	if catalogue == nil && len(settings) == 0 && len(registries) == 0 && len(capabilities) == 0 {
		return "", nil
	}
	values := envMap(env)
	h := sha256.New()
	framing.HashField(h, "format", []byte("environment1"))
	framing.HashField(h, "catalogue", []byte(extensionproto.EnvironmentCatalogueDigest(catalogue)))
	for _, name := range settings {
		value, ok := configured[name]
		if !ok {
			value = absentValue
		}
		framing.HashField(h, "setting", []byte(name+"="+value))
	}
	for _, ecosystem := range registries {
		framing.HashField(h, "registries", []byte(ecosystem+"="+registryEntry(job, ecosystem)))
	}
	for _, kv := range machineVariables(catalogue, values) {
		framing.HashField(h, "machine", []byte(kv))
	}
	if catalogue != nil {
		root := ""
		if ws != nil {
			root = ws.Root
		}
		for i, file := range catalogue.MachineFiles {
			for _, p := range resolveMachineFilePaths(file, env, root) {
				framing.HashField(h, "machine-file", []byte(fmt.Sprintf("%d:%s=%s", i, p, machineFileDigest(p, file))))
			}
		}
		for _, tool := range catalogue.PathTools {
			framing.HashField(h, "path-tool", []byte(tool+"="+resolvePathTool(tool, values["PATH"])))
		}
	}
	for _, name := range presentCapabilities(capabilities, values) {
		framing.HashField(h, "capability", []byte(name))
	}
	return "environment=" + hex.EncodeToString(h.Sum(nil)), nil
}

// readsMachineEnvironment reports whether ext's catalogue names machine
// values: machine variables, machine files or PATH programs, which a key
// reads from the machine rather than from the revision.
func readsMachineEnvironment(ext *extension.ExtensionDescription) bool {
	if ext == nil || ext.Environment == nil {
		return false
	}
	c := ext.Environment
	return len(c.NamesOfClass(extensionproto.EnvironmentClassMachine)) > 0 || len(c.MachineFiles) > 0 || len(c.PathTools) > 0
}

// ConfiguredSettings returns the values job's project configures for its
// extension's catalogued settings: `options["<extension>"].environment` of
// the workspace, then of the project, the project's value winning. A name the
// catalogue does not declare as a setting the workspace configures is an
// error that names the catalogue, and for a setting held in a native file,
// the file and the entry to write instead.
func ConfiguredSettings(ws *workspace.Workspace, job *jobmodel.ScheduledJob) (map[string]string, error) {
	if job == nil || job.Extension == nil {
		return nil, nil
	}
	layers := extensionOptionLayers(ws, job)
	var sources []map[string]any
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
	for _, options := range sources {
		raw, ok := options[EnvironmentOptionKey]
		if !ok || raw == nil {
			continue
		}
		table, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("options[%q].%s must be an object of setting names to strings", job.Extension.Name, EnvironmentOptionKey)
		}
		for name, value := range table {
			if err := checkConfigurableSetting(job.Extension.Name, job.Extension.Environment, name); err != nil {
				return nil, err
			}
			text, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("options[%q].%s.%s must be a string", job.Extension.Name, EnvironmentOptionKey, name)
			}
			if configured == nil {
				configured = map[string]string{}
			}
			configured[name] = text
		}
	}
	return configured, nil
}

func checkConfigurableSetting(extensionName string, catalogue *extensionproto.EnvironmentCatalogue, name string) error {
	if catalogue == nil {
		return fmt.Errorf("options[%q].%s names %s, but %s declares no environment catalogue",
			extensionName, EnvironmentOptionKey, name, extensionName)
	}
	variable, ok := catalogue.Class(name)
	switch {
	case !ok || variable.Class != extensionproto.EnvironmentClassSetting:
		return fmt.Errorf("options[%q].%s names %s, which the environment catalogue of %s does not declare as a setting; settings: %s",
			extensionName, EnvironmentOptionKey, name, extensionName,
			strings.Join(catalogue.NamesOfClass(extensionproto.EnvironmentClassSetting), ", "))
	case variable.File != "":
		return fmt.Errorf("options[%q].%s names %s, which %s reads from its native file: write %s in %s instead",
			extensionName, EnvironmentOptionKey, name, extensionName, variable.Entry, variable.File)
	}
	return nil
}

// extensionOptionLayers are the option layers an extension owns in a
// project: its name and the path reference the project declares it by.
func extensionOptionLayers(ws *workspace.Workspace, job *jobmodel.ScheduledJob) []string {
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
func optionLayerStrings(ws *workspace.Workspace, job *jobmodel.ScheduledJob, key string) []string {
	if job == nil || job.JobDef == nil || job.Extension == nil || job.Project == nil || job.Project.Config == nil {
		return nil
	}
	layers := projectOptionLayers(ws, job)
	seen := map[string]bool{}
	var values []string
	add := func(options map[string]any) {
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
// the catalogue classes machine.
func machineVariables(catalogue *extensionproto.EnvironmentCatalogue, values map[string]string) []string {
	if catalogue == nil {
		return nil
	}
	var pairs []string
	for name, value := range values {
		if variable, ok := catalogue.Class(name); ok && variable.Class == extensionproto.EnvironmentClassMachine {
			pairs = append(pairs, name+"="+value)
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
