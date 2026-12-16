// The task environment: the environment a task's process receives.
//
// A task is closed when it is cached, fetches or installs the workspace's
// dependencies, or produces an invocation-scoped output another task binds,
// whatever its extension declares. A closed task receives, of the inherited
// environment, only the machine base, the names its extension's catalog
// classes machine or location, the names it classes source or credential
// when the task declares the network effect, the names the task's env inputs
// read, and the names its project declares as env inputs or capabilities.
// Then the CLI sets the settings the task reads, the catalog's fixed values,
// the empty credential locations of a task that reaches no network, TZ and
// LANG. A task of an extension without a catalog receives the same, with no
// catalog name: an extension whose tools read a variable declares it.
//
// Every other task, such as serve, run, publish or a hook, keeps the
// inherited environment: no task binds what it produces.
package toolchain

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	extensionproto "go.putnami.dev/protocol/extension"
)

// machineBaseEnvironment is what a closed task receives of the inherited environment
// whatever its catalog says, each name without effect on what a tool
// produces: the identity and home of the user, the temporary and runtime
// directories, the terminal, PATH (whose programs a catalog's pathTools key),
// the network proxies and trust stores, the
// variables Putnami owns, and the Windows system names, which are unverified
// while Windows support is suspended.
var machineBaseEnvironment = []string{
	"USER", "LOGNAME", "HOME", "SHELL", "TMPDIR", "TERM", "PATH",
	"http_proxy", "https_proxy", "no_proxy", "all_proxy",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
	"DBUS_SESSION_BUS_ADDRESS",
	"PUTNAMI_*",
	"SystemRoot", "ComSpec", "PATHEXT", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP",
}

// fixedTaskEnvironment are the values every closed task receives.
var fixedTaskEnvironment = map[string]string{
	"TZ":   "UTC",
	"LANG": "C.UTF-8",
}

// emptyCredentialLocations are the values a closed task that declares no network
// effect receives, so the credential files their variables locate, by
// default under the home, are out of its reach. A directory value names a
// directory that holds nothing.
func emptyCredentialLocations(workspaceRoot string) map[string]string {
	empty := filepath.Join(workspaceRoot, ".putnami", "no-credentials")
	return map[string]string{
		"NETRC":                       os.DevNull,
		"AWS_SHARED_CREDENTIALS_FILE": os.DevNull,
		"AWS_CONFIG_FILE":             os.DevNull,
		"KUBECONFIG":                  os.DevNull,
		"CLOUDSDK_CONFIG":             empty,
		"AZURE_CONFIG_DIR":            empty,
	}
}

// ClosesTaskEnvironment reports whether job receives the closed environment.
func ClosesTaskEnvironment(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.JobDef == nil || job.Extension == nil {
		return false
	}
	if jobmodel.CanUseCache(job) {
		return true
	}
	switch extensionproto.BaseCommandName(job.CommandName()) {
	case extensionproto.WorkspaceFetchCommand, "workspace-install":
		return true
	}
	if declaration := jobmodel.TaskDeclarationOf(job); declaration != nil {
		for _, output := range declaration.Outputs {
			if output.EffectiveScope() == extensionproto.OutputScopeInvocation {
				return true
			}
		}
	}
	return false
}

// TaskReachesNetwork reports whether job's task declares the network effect.
func TaskReachesNetwork(job *jobmodel.ScheduledJob) bool {
	declaration := jobmodel.TaskDeclarationOf(job)
	return declaration != nil && slices.Contains(declaration.Effects, extensionproto.EffectNetwork)
}

// TaskEnvironmentRequest is what ClosedTaskEnvironment needs beyond the inherited environment.
type TaskEnvironmentRequest struct {
	// WorkspaceRoot and ProjectRoot expand the catalog's fixed values.
	WorkspaceRoot, ProjectRoot string
	// Declared are the names and patterns the project declares as env inputs
	// and capabilities.
	Declared []string
	// Settings are the values of the settings the task reads.
	Settings map[string]string
}

// ClosedTaskEnvironment returns the environment a closed job receives of inherited, with
// the values the CLI sets on it, last entry winning. A job of an extension
// without a catalog receives no catalog name or value.
func ClosedTaskEnvironment(job *jobmodel.ScheduledJob, inherited []string, req TaskEnvironmentRequest) []string {
	return ClosedTaskEnvironmentOf(job, AdmittedInherited(job, inherited, req.Declared), req)
}

// AdmittedInherited returns the entries of inherited that reach a closed job
// whose project declares declared as env inputs and capabilities, in their
// order. It reads of job only its extension's catalog, whether its task
// declares the network effect and the env inputs its key reads, so jobs that
// share those share it.
func AdmittedInherited(job *jobmodel.ScheduledJob, inherited, declared []string) []string {
	catalog, network, envInputs := ClosedAdmission(job)
	out := make([]string, 0, len(inherited))
	for _, kv := range inherited {
		name, _, ok := strings.Cut(kv, "=")
		if ok && admitsInherited(catalog, network, envInputs, declared, name) {
			out = append(out, kv)
		}
	}
	return out
}

// ClosedAdmission returns what AdmittedInherited reads of job: its
// extension's catalog, whether its task declares the network effect, and
// the env inputs its key reads.
func ClosedAdmission(job *jobmodel.ScheduledJob) (*extensionproto.EnvironmentCatalog, bool, []string) {
	var catalog *extensionproto.EnvironmentCatalog
	if job.Extension != nil {
		catalog = job.Extension.Environment
	}
	var envInputs []string
	if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
		envInputs = policy.Key.Env
	}
	return catalog, TaskReachesNetwork(job), envInputs
}

// ClosedTaskEnvironmentOf is ClosedTaskEnvironment of the inherited entries
// AdmittedInherited returned: a new slice, admitted followed by the values
// the CLI sets on the job.
func ClosedTaskEnvironmentOf(job *jobmodel.ScheduledJob, admitted []string, req TaskEnvironmentRequest) []string {
	catalog, network, _ := ClosedAdmission(job)
	out := make([]string, len(admitted), len(admitted)+len(req.Settings)+16)
	copy(out, admitted)
	for _, name := range sortedEnvNames(req.Settings) {
		out = append(out, name+"="+req.Settings[name])
	}
	expand := strings.NewReplacer("{workspaceRoot}", req.WorkspaceRoot, "{projectRoot}", req.ProjectRoot)
	fixed := fixedOf(catalog)
	for _, name := range sortedEnvNames(fixed) {
		value := expand.Replace(fixed[name])
		out = append(out, name+"="+value)
	}
	if !network {
		locations := emptyCredentialLocations(req.WorkspaceRoot)
		if catalog != nil {
			for name, value := range catalog.CredentialLocations {
				locations[name] = expand.Replace(value)
			}
		}
		for _, name := range sortedEnvNames(locations) {
			out = append(out, name+"="+locations[name])
		}
	}
	for _, name := range sortedEnvNames(fixedTaskEnvironment) {
		out = append(out, name+"="+fixedTaskEnvironment[name])
	}
	return out
}

// admitsInherited reports whether an inherited name reaches a closed task.
func admitsInherited(catalog *extensionproto.EnvironmentCatalog, network bool, envInputs, declared []string, name string) bool {
	if matchesAnyName(machineBaseEnvironment, name) || slices.Contains(envInputs, name) || matchesAnyName(declared, name) {
		return true
	}
	variable, ok := catalog.Class(name)
	if !ok {
		return false
	}
	switch variable.Class {
	case extensionproto.EnvironmentClassMachine, extensionproto.EnvironmentClassLocation:
		return true
	case extensionproto.EnvironmentClassSource, extensionproto.EnvironmentClassCredential:
		return network
	}
	return false
}

// EnvironmentRefusals returns, for each inherited variable the catalog classes
// setting that the task reads and whose value differs from the one the task
// runs with, the line to write instead. A setting held in a native file is
// read by every task of the extension; any other only by a task whose key
// names it in reads. configured holds the values the task runs with: the
// configured ones, else the catalog's defaults (cachekey.ConfiguredSettings).
// An empty inherited value is no value. A machine variable is never refused.
func EnvironmentRefusals(ext *extensionmodel.ExtensionDescription, inherited []string, configured map[string]string, reads []string) []string {
	refusals := SettingRefusals(ext, inherited, configured, reads)
	if len(refusals) == 0 {
		return nil
	}
	lines := make([]string, len(refusals))
	for i, refusal := range refusals {
		lines[i] = refusal.Line
	}
	return lines
}

// SettingRefusal is one refusal of EnvironmentRefusals with what decides its
// fix: the setting it names, and the value the task runs with.
type SettingRefusal struct {
	// Name is the refused variable and Line the line to write instead.
	Name, Line string
	// InFile reports a setting the tool reads from a native file, refused
	// whatever the value the task runs with.
	InFile bool
	// Configured is the value the task runs with, when Set.
	Configured string
	Set        bool
}

// SettingRefusals is EnvironmentRefusals with, for each line, the setting it
// names and the value the task runs with, sorted by line.
func SettingRefusals(ext *extensionmodel.ExtensionDescription, inherited []string, configured map[string]string, reads []string) []SettingRefusal {
	if ext == nil || ext.Environment == nil {
		return nil
	}
	var refusals []SettingRefusal
	for _, kv := range inherited {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || value == "" {
			continue
		}
		variable, cataloged := ext.Environment.Class(name)
		if !cataloged || variable.Class != extensionproto.EnvironmentClassSetting {
			continue
		}
		if variable.File != "" {
			refusals = append(refusals, SettingRefusal{Name: name, InFile: true,
				Line: name + " is set in the environment; " + ext.Name + " reads it from " + variable.File + ": write " + variable.Entry + " there, and unset " + name})
			continue
		}
		runsWith, set := configured[name]
		if !slices.Contains(reads, name) || runsWith == value {
			continue
		}
		refusals = append(refusals, SettingRefusal{Name: name, Configured: runsWith, Set: set,
			Line: name + " is set in the environment to " + quoteSetting(value) + "; " + ext.Name + " reads it from options[" + quoteSetting(ext.Name) + "].environment." + name +
				" in putnami.workspace.json or the project's putnami.json: write it there, or unset " + name})
	}
	sort.SliceStable(refusals, func(i, j int) bool { return refusals[i].Line < refusals[j].Line })
	return refusals
}

// fixedOf returns the catalog's fixed values, none without a catalog.
func fixedOf(catalog *extensionproto.EnvironmentCatalog) map[string]string {
	if catalog == nil {
		return nil
	}
	return catalog.Fixed
}

func quoteSetting(s string) string { return "\"" + s + "\"" }

func matchesAnyName(patterns []string, name string) bool {
	for _, pattern := range patterns {
		if extensionproto.MatchEnvironmentName(pattern, name) {
			return true
		}
	}
	return false
}

func sortedEnvNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// probeEnvironment returns the environment a toolchain's settings command of
// an extension with catalog runs with: what a closed task of the extension
// receives that names no task, project or workspace (the machine base, the
// catalog's machine and location names, its fixed values that name no root,
// TZ and LANG). A nil catalog names nothing.
func probeEnvironment(catalog *extensionproto.EnvironmentCatalog, inherited []string) []string {
	out := make([]string, 0, len(inherited))
	for _, kv := range inherited {
		name, _, ok := strings.Cut(kv, "=")
		if ok && admitsInherited(catalog, false, nil, nil, name) {
			out = append(out, kv)
		}
	}
	probeFixed := fixedOf(catalog)
	for _, name := range sortedEnvNames(probeFixed) {
		if value := probeFixed[name]; !strings.Contains(value, "{") {
			out = append(out, name+"="+value)
		}
	}
	for _, name := range sortedEnvNames(fixedTaskEnvironment) {
		out = append(out, name+"="+fixedTaskEnvironment[name])
	}
	return out
}

// goBuildSettings are the Go settings that change the binary a go build
// writes. The CLI builds an extension's runtime without them, so the runtime
// is a function of the sources its digest reads.
var goBuildSettings = []string{
	"GOFLAGS", "GOEXPERIMENT", "GOFIPS140", "GO111MODULE", "GODEBUG",
	"GOOS", "GOARCH", "GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS", "GOMIPS64",
	"GOPPC64", "GORISCV64", "GOWASM", "GO_EXTLINK_ENABLED",
	"CGO_ENABLED", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS",
	"CC", "CXX", "FC", "AR", "PKG_CONFIG", "GCCGO",
}

// RuntimePrepareEnvironment returns the environment an extension runtime's prepare command
// runs with: inherited without the Go settings that change a binary, and
// with GOENV=off, so neither the shell nor Go's environment file shapes the
// runtime.
func RuntimePrepareEnvironment(inherited []string) []string {
	out := make([]string, 0, len(inherited)+1)
	for _, kv := range inherited {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(goBuildSettings, name) && name != "GOENV" {
			out = append(out, kv)
		}
	}
	return append(out, "GOENV=off")
}
