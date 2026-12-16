package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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

// ErrEnvironmentConfiguration is the error a key returns when an
// `options["<extension>"].environment` member names a setting the
// extension's catalog does not let the workspace configure, or holds no
// string: the run must stop before any task, never run one without the
// value (EnvironmentConfigurationErrors).
var ErrEnvironmentConfiguration = errors.New("an environment option the extension does not let the workspace configure")

// RunsWithoutKey reports whether a key error lets the task run without the
// cache rather than fail it: a Git read where Git manages no root, no
// repository or no git program (store.ErrUnmanagedGitInput). Every other key
// error fails the task.
func RunsWithoutKey(err error) bool {
	return errors.Is(err, store.ErrUnmanagedGitInput)
}

// ConfigurationError is an invalid `options["<extension>"].environment`
// member: Detail names the option and what is wrong with it, Source the
// configuration that holds it.
type ConfigurationError struct {
	// Source is workspaceConfigurationFiles for the workspace layer, or
	// "the configuration of project <name>" for a project's.
	Source string
	// Detail names the option and why the workspace cannot configure it.
	Detail string
	// Workspace says whether the workspace layer holds it.
	Workspace bool
}

// workspaceConfigurationFiles names where the workspace layer of an option
// comes from: the workspace's file merged over the user's, which
// wsproto.Load does not tell apart.
const workspaceConfigurationFiles = "putnami.workspace.json or ~/.putnami/config.json"

func (e *ConfigurationError) Error() string { return e.Detail + " (in " + e.Source + ")" }

func (e *ConfigurationError) Unwrap() error { return ErrEnvironmentConfiguration }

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
				digest, err := machineFileDigest(p, file)
				if err != nil {
					return "", err
				}
				if digest != machineFileAbsent {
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

// RunRefusal is one line of the diagnostic a run that refuses its
// environment stops with: the line to write instead, and the projects whose
// tasks meet it, which all run with the same value of the setting.
type RunRefusal struct {
	toolchain.SettingRefusal
	// Origin is where the value the projects run with comes from: the
	// catalog's default, the workspace configuration or each project's
	// putnami.json; "" when they run with none, or for a setting read from a
	// native file.
	Origin string
	// Projects are the names of the projects, sorted.
	Projects []string
}

// EnvironmentRefusals returns, sorted, one RunRefusal for each inherited
// setting that contradicts the value a task of planned reads through its key
// or its process (refusalScope), and each set of projects that run with the
// same value of it: the refusals each of those tasks' keys or identities
// would fail with, computed once for the run so it can stop before any task
// runs. Two projects that run the setting with different values, or with a
// value from different files, never share a line, so a line names one fix. A task whose settings cannot be resolved
// adds none: its key reports that itself.
func EnvironmentRefusals(ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob, inherited []string) []RunRefusal {
	type group struct {
		refusal  toolchain.SettingRefusal
		origin   string
		projects map[string]bool
	}
	groups := map[string]*group{}
	for _, job := range refusalScope(planned) {
		if job.Extension.Environment == nil {
			continue
		}
		var settings []string
		if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
			settings = policy.Key.Settings
		}
		configured, origins, err := configuredSettings(ws, job)
		if err != nil {
			continue
		}
		project := job.Project.Name
		if project == "" {
			project = job.Project.ID
		}
		for _, refusal := range toolchain.SettingRefusals(job.Extension, inherited, configured, settings) {
			// A setting read from a native file is refused whatever the
			// value the task runs with: its fix is the same everywhere.
			id, origin := refusal.Line, ""
			if !refusal.InFile {
				origin = origins[refusal.Name]
				id += "\x00" + strconv.FormatBool(refusal.Set) + "\x00" + refusal.Configured + "\x00" + origin
			}
			g := groups[id]
			if g == nil {
				g = &group{refusal: refusal, origin: origin, projects: map[string]bool{}}
				if refusal.InFile {
					g.refusal.Configured, g.refusal.Set = "", false
				}
				groups[id] = g
			}
			g.projects[project] = true
		}
	}
	out := make([]RunRefusal, 0, len(groups))
	for _, g := range groups {
		out = append(out, RunRefusal{SettingRefusal: g.refusal, Origin: g.origin, Projects: slices.Sorted(maps.Keys(g.projects))})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		if a, b := strings.Join(out[i].Projects, "\x00"), strings.Join(out[j].Projects, "\x00"); a != b {
			return a < b
		}
		return out[i].Origin < out[j].Origin
	})
	return out
}

// refusalScope returns the jobs of planned whose environment a key or a
// process reads, each once: a cacheable job, whose key does; a keyless job
// whose identity a cacheable key folds (KeylessIdentities); a closed job
// (toolchain.ClosesTaskEnvironment), whose process receives the settings it
// reads, such as a dependency fetch or install or an invocation producer;
// and the invocation producer of each of those, whose key their key folds.
// Every other job keeps the inherited environment and receives no configured
// setting, so no value it reads contradicts one.
func refusalScope(planned []*jobmodel.ScheduledJob) []*jobmodel.ScheduledJob {
	keyless := KeylessIdentities(planned)
	seen := map[*jobmodel.ScheduledJob]bool{}
	var out []*jobmodel.ScheduledJob
	var add func(job *jobmodel.ScheduledJob)
	add = func(job *jobmodel.ScheduledJob) {
		if job == nil || job.JobDef == nil || job.Extension == nil || job.Project == nil || seen[job] {
			return
		}
		seen[job] = true
		out = append(out, job)
		add(job.InvocationProducer)
	}
	for _, job := range planned {
		if job == nil || job.JobDef == nil || job.Project == nil {
			continue
		}
		if jobmodel.CanUseCache(job) || keyless[job.Key()] || toolchain.ClosesTaskEnvironment(job) {
			add(job)
		}
	}
	return out
}

// maxNamedProjects is how many projects a line of the run's diagnostic names
// before it counts the others.
const maxNamedProjects = 10

// EnvironmentRefusalMessage is the diagnostic a run that refuses its
// environment stops with: each refusal on its own line, with the projects
// that meet it and, for a setting the workspace configures, the value they
// run with, then, for a run a task of another run started (nested), how to
// start it so it inherits none of the settings that run hands its tasks.
func EnvironmentRefusalMessage(refusals []RunRefusal, nested bool) string {
	var b strings.Builder
	b.WriteString(ErrEnvironmentRefused.Error() + ":")
	var names []string
	for _, refusal := range refusals {
		b.WriteString("\n  " + refusal.Line)
		b.WriteString("\n    " + refusalProjects(refusal))
		if !slices.Contains(names, refusal.Name) {
			names = append(names, refusal.Name)
		}
	}
	if nested && len(names) > 0 {
		b.WriteString("\n  This run was started from a task of another putnami run, whose task environment holds these settings; " +
			"start it without them, for example: env -u " + strings.Join(names, " -u ") + " putnami <command>")
	}
	return b.String()
}

// refusalProjects names the projects of refusal and, for a setting the
// workspace configures, the value they run with and the file it comes from: a
// configured value lives in the catalog or in a configuration file of the
// workspace or of the user who runs it, so it discloses nothing that user
// cannot read.
func refusalProjects(refusal RunRefusal) string {
	shown := refusal.Projects
	if len(shown) > maxNamedProjects {
		shown = shown[:maxNamedProjects]
	}
	noun, verb := "for project ", ", which runs it with "
	if len(refusal.Projects) > 1 {
		noun, verb = "for projects ", ", which run it with "
	}
	where := noun + strings.Join(shown, ", ")
	if more := len(refusal.Projects) - len(shown); more > 0 {
		where += fmt.Sprintf(" and %d more", more)
	}
	switch {
	case refusal.InFile:
		return where
	case !refusal.Set:
		return where + verb + "no value"
	}
	where += verb + quoteValue(refusal.Configured)
	switch refusal.Origin {
	case settingFromWorkspace:
		return where + ", from " + workspaceConfigurationFiles
	case settingFromProject:
		if len(refusal.Projects) > 1 {
			return where + ", each from its putnami.json"
		}
		return where + ", from its putnami.json"
	case settingFromDefault:
		return where + ", the catalog's default"
	}
	return where
}

func quoteValue(s string) string { return "\"" + s + "\"" }

// EnvironmentConfigurationErrors returns, sorted, one line for each invalid
// `options["<extension>"].environment` member a task of planned reads,
// cached or not: the option, the configuration that holds it and, for the
// workspace's, the projects whose tasks read it. Every such task's key fails
// with it (ConfiguredSettings), and its process would run without the value,
// so the run stops before any task runs.
func EnvironmentConfigurationErrors(ws *workspacemodel.Workspace, planned []*jobmodel.ScheduledJob) []string {
	type entry struct {
		err      *ConfigurationError
		projects []string
	}
	byLine := map[string]*entry{}
	seen := map[string]bool{}
	for _, job := range planned {
		if job == nil || job.Extension == nil || job.Project == nil {
			continue
		}
		pair := job.Extension.Name + "\x00" + job.Project.Name
		if seen[pair] {
			continue
		}
		seen[pair] = true
		var invalid *ConfigurationError
		if _, err := ConfiguredSettings(ws, job); !errors.As(err, &invalid) {
			continue
		}
		line := invalid.Error()
		found := byLine[line]
		if found == nil {
			found = &entry{err: invalid}
			byLine[line] = found
		}
		if !slices.Contains(found.projects, job.Project.Name) {
			found.projects = append(found.projects, job.Project.Name)
		}
	}
	out := make([]string, 0, len(byLine))
	for line, found := range byLine {
		if found.err.Workspace {
			line += ", read by " + projectList(found.projects)
		}
		out = append(out, line)
	}
	sort.Strings(out)
	return out
}

// projectList names projects, sorted: each of them up to maxNamedProjects,
// then how many more there are.
func projectList(projects []string) string {
	sorted := slices.Clone(projects)
	sort.Strings(sorted)
	word := "project "
	if len(sorted) > 1 {
		word = "projects "
	}
	if len(sorted) > maxNamedProjects {
		return word + strings.Join(sorted[:maxNamedProjects], ", ") + fmt.Sprintf(" and %d more", len(sorted)-maxNamedProjects)
	}
	return word + strings.Join(sorted, ", ")
}

// EnvironmentConfigurationMessage is the diagnostic a run whose
// configuration holds invalid environment options stops with: each on its
// own line.
func EnvironmentConfigurationMessage(lines []string) string {
	return "the workspace configuration holds environment options no task can run with:\n  " + strings.Join(lines, "\n  ")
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
	configured, _, err := configuredSettings(ws, job)
	return configured, err
}

// Where a configured setting's value comes from (configuredSettings).
const (
	settingFromDefault   = "default"
	settingFromWorkspace = "workspace"
	settingFromProject   = "project"
)

// configuredSettings is ConfiguredSettings with, for each setting, where its
// value comes from: the catalog's default, the workspace configuration (the
// workspace's putnami.workspace.json merged over the user's
// ~/.putnami/config.json, which wsproto.Load does not tell apart) or the
// project's putnami.json.
func configuredSettings(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob) (map[string]string, map[string]string, error) {
	if job == nil || job.Extension == nil {
		return nil, nil, nil
	}
	type source struct {
		options extensionmodel.ParamMap
		origin  string
	}
	layers := extensionOptionLayers(ws, job)
	var sources []source
	if ws != nil && ws.Config != nil {
		for _, layer := range layers {
			sources = append(sources, source{ws.Config.Options[layer], settingFromWorkspace})
		}
	}
	if job.Project != nil && job.Project.Config != nil {
		for _, layer := range layers {
			sources = append(sources, source{job.Project.Config.Options[layer], settingFromProject})
		}
	}
	invalid := func(from source, detail string) error {
		err := &ConfigurationError{Source: workspaceConfigurationFiles, Detail: detail, Workspace: from.origin == settingFromWorkspace}
		if !err.Workspace {
			err.Source = "the configuration of project " + job.Project.Name
		}
		return err
	}
	var configured map[string]string
	origins := map[string]string{}
	if catalog := job.Extension.Environment; catalog != nil {
		for name, variable := range catalog.Variables {
			if variable.Class == extensionproto.EnvironmentClassSetting && variable.File == "" && variable.Default != "" {
				if configured == nil {
					configured = map[string]string{}
				}
				configured[name] = variable.Default
				origins[name] = settingFromDefault
			}
		}
	}
	for _, src := range sources {
		raw, ok := src.options[environmentOptionKey]
		if !ok || raw == nil {
			continue
		}
		table, ok := raw.(extensionmodel.ParamMap)
		if !ok {
			// An extension that catalogs no setting may name a command flag
			// `environment` (extensionproto.Manifest validation): the member
			// is then that flag's value, not a settings table.
			if len(job.Extension.Environment.NamesOfClass(extensionproto.EnvironmentClassSetting)) == 0 {
				continue
			}
			return nil, nil, invalid(src, fmt.Sprintf("options[%q].%s must be an object of setting names to strings", job.Extension.Name, environmentOptionKey))
		}
		// In name order, so a layer with two invalid members always names
		// the same one.
		names := make([]string, 0, len(table))
		for name := range table {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			value := table[name]
			if detail := checkConfigurableSetting(job.Extension.Name, job.Extension.Environment, name); detail != "" {
				return nil, nil, invalid(src, detail)
			}
			text, ok := value.(string)
			if !ok {
				return nil, nil, invalid(src, fmt.Sprintf("options[%q].%s.%s must be a string", job.Extension.Name, environmentOptionKey, name))
			}
			if configured == nil {
				configured = map[string]string{}
			}
			configured[name] = text
			origins[name] = src.origin
		}
	}
	return configured, origins, nil
}

// checkConfigurableSetting returns why the workspace cannot configure name
// for extensionName, or "" when it can.
func checkConfigurableSetting(extensionName string, catalog *extensionproto.EnvironmentCatalog, name string) string {
	if catalog == nil {
		return fmt.Sprintf("options[%q].%s names %s, but %s declares no environment catalog",
			extensionName, environmentOptionKey, name, extensionName)
	}
	variable, ok := catalog.Class(name)
	switch {
	case !ok || variable.Class != extensionproto.EnvironmentClassSetting:
		return fmt.Sprintf("options[%q].%s names %s, which the environment catalog of %s does not declare as a setting; settings: %s",
			extensionName, environmentOptionKey, name, extensionName,
			strings.Join(catalog.NamesOfClass(extensionproto.EnvironmentClassSetting), ", "))
	case variable.File != "":
		return fmt.Sprintf("options[%q].%s names %s, which %s reads from its native file: write %s in %s instead",
			extensionName, environmentOptionKey, name, extensionName, variable.Entry, variable.File)
	}
	return ""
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
