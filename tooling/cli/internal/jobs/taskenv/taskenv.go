// Package taskenv decides the environment a task's process receives.
//
// A task is closed when its extension declares an environment catalog and the
// task is cached, fetches or installs the workspace's dependencies, or
// produces an invocation-scoped output another task binds. A closed task
// receives, of the inherited environment, only the machine base, the names
// its catalog classes machine or location, the names it classes source or
// credential when the task declares the network effect, the names the task's
// env inputs read, and the names its project declares as env inputs or
// capabilities. Then the CLI sets the settings the task reads, the catalog's
// fixed values, the empty credential locations of a task that reaches no
// network, TZ and LANG.
//
// Every other task, such as serve, run or publish, keeps the inherited
// environment: no task binds what it produces.
package taskenv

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

// MachineBase is what a closed task receives of the inherited environment
// whatever its catalog says, each name without effect on what a tool
// produces: the identity and home of the user, the temporary and runtime
// directories, the terminal, PATH (whose programs a catalog's pathTools key),
// the network proxies and trust stores, the container engine's address, the
// variables Putnami owns, and the Windows system names, which are unverified
// while Windows support is suspended.
var MachineBase = []string{
	"USER", "LOGNAME", "HOME", "SHELL", "TMPDIR", "TERM", "PATH",
	"http_proxy", "https_proxy", "no_proxy", "all_proxy",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	"XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
	"DBUS_SESSION_BUS_ADDRESS",
	"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "TESTCONTAINERS_*",
	"PUTNAMI_*",
	"SystemRoot", "ComSpec", "PATHEXT", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP",
}

// Fixed are the values every closed task receives.
var Fixed = map[string]string{
	"TZ":   "UTC",
	"LANG": "C.UTF-8",
}

// CredentialLocations are the values a closed task that declares no network
// effect receives, so the credential files their variables locate, by
// default under the home, are out of its reach. A directory value names a
// directory that holds nothing.
func CredentialLocations(workspaceRoot string) map[string]string {
	empty := filepath.Join(workspaceRoot, ".putnami", "no-credentials")
	return map[string]string{
		"NETRC":                       os.DevNull,
		"AWS_SHARED_CREDENTIALS_FILE": os.DevNull,
		"AWS_CONFIG_FILE":             os.DevNull,
		"KUBECONFIG":                  os.DevNull,
		"DOCKER_CONFIG":               empty,
		"CLOUDSDK_CONFIG":             empty,
		"AZURE_CONFIG_DIR":            empty,
	}
}

// Closes reports whether job receives the closed environment.
func Closes(job *jobmodel.ScheduledJob) bool {
	if job == nil || job.JobDef == nil || job.Extension == nil || job.Extension.Environment == nil {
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

// ReachesNetwork reports whether job's task declares the network effect.
func ReachesNetwork(job *jobmodel.ScheduledJob) bool {
	declaration := jobmodel.TaskDeclarationOf(job)
	return declaration != nil && slices.Contains(declaration.Effects, extensionproto.EffectNetwork)
}

// Request is what Closed needs beyond the inherited environment.
type Request struct {
	// WorkspaceRoot and ProjectRoot expand the catalog's fixed values.
	WorkspaceRoot, ProjectRoot string
	// Declared are the names and patterns the project declares as env inputs
	// and capabilities.
	Declared []string
	// Settings are the values of the settings the task reads.
	Settings map[string]string
}

// Closed returns the environment a closed job receives of inherited, with
// the values the CLI sets on it, last entry winning.
func Closed(job *jobmodel.ScheduledJob, inherited []string, req Request) []string {
	catalog := job.Extension.Environment
	network := ReachesNetwork(job)
	var envInputs []string
	if policy := job.JobDef.TaskCachePolicy; policy != nil && policy.Key != nil {
		envInputs = policy.Key.Env
	}
	out := make([]string, 0, len(inherited))
	for _, kv := range inherited {
		name, _, ok := strings.Cut(kv, "=")
		if ok && admits(catalog, network, envInputs, req.Declared, name) {
			out = append(out, kv)
		}
	}
	for _, name := range sortedNames(req.Settings) {
		out = append(out, name+"="+req.Settings[name])
	}
	for _, name := range sortedNames(catalog.Fixed) {
		value := strings.NewReplacer("{workspaceRoot}", req.WorkspaceRoot, "{projectRoot}", req.ProjectRoot).Replace(catalog.Fixed[name])
		out = append(out, name+"="+value)
	}
	if !network {
		locations := CredentialLocations(req.WorkspaceRoot)
		for name, value := range catalog.CredentialLocations {
			locations[name] = value
		}
		for _, name := range sortedNames(locations) {
			out = append(out, name+"="+locations[name])
		}
	}
	for _, name := range sortedNames(Fixed) {
		out = append(out, name+"="+Fixed[name])
	}
	return out
}

// admits reports whether an inherited name reaches a closed task.
func admits(catalog *extensionproto.EnvironmentCatalog, network bool, envInputs, declared []string, name string) bool {
	if matchesAny(MachineBase, name) || slices.Contains(envInputs, name) || matchesAny(declared, name) {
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

// Refusals returns, for each inherited variable the catalog classes setting
// whose value differs from the configured one, the line to write instead.
// configured holds the values the workspace configures; an empty inherited
// value is no value. A machine variable is never refused.
func Refusals(ext *extensionmodel.ExtensionDescription, inherited []string, configured map[string]string) []string {
	if ext == nil || ext.Environment == nil {
		return nil
	}
	var refusals []string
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
			refusals = append(refusals, name+" is set in the environment; "+ext.Name+" reads it from "+variable.File+": write "+variable.Entry+" there, and unset "+name)
			continue
		}
		if configured[name] == value {
			continue
		}
		refusals = append(refusals, name+" is set in the environment to "+quote(value)+"; "+ext.Name+" reads it from options["+quote(ext.Name)+"].environment."+name+
			" in putnami.workspace.json or the project's putnami.json: write it there, or unset "+name)
	}
	sort.Strings(refusals)
	return refusals
}

func quote(s string) string { return "\"" + s + "\"" }

func matchesAny(patterns []string, name string) bool {
	for _, pattern := range patterns {
		if extensionproto.MatchEnvironmentName(pattern, name) {
			return true
		}
	}
	return false
}

func sortedNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ProbeEnv returns the environment a toolchain's settings command of an
// extension that declares catalog runs with: what a closed task of the
// extension receives that names no task, project or workspace (the machine
// base, the catalog's machine and location names, its fixed values that name
// no root, TZ and LANG). Without a catalog it is inherited, unchanged.
func ProbeEnv(catalog *extensionproto.EnvironmentCatalog, inherited []string) []string {
	if catalog == nil {
		return inherited
	}
	out := make([]string, 0, len(inherited))
	for _, kv := range inherited {
		name, _, ok := strings.Cut(kv, "=")
		if ok && admits(catalog, false, nil, nil, name) {
			out = append(out, kv)
		}
	}
	for _, name := range sortedNames(catalog.Fixed) {
		if value := catalog.Fixed[name]; !strings.Contains(value, "{") {
			out = append(out, name+"="+value)
		}
	}
	for _, name := range sortedNames(Fixed) {
		out = append(out, name+"="+Fixed[name])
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

// PrepareEnv returns the environment an extension runtime's prepare command
// runs with: inherited without the Go settings that change a binary, and
// with GOENV=off, so neither the shell nor Go's environment file shapes the
// runtime.
func PrepareEnv(inherited []string) []string {
	out := make([]string, 0, len(inherited)+1)
	for _, kv := range inherited {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(goBuildSettings, name) && name != "GOENV" {
			out = append(out, kv)
		}
	}
	return append(out, "GOENV=off")
}
