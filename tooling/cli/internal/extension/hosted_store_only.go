package extension

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.putnami.dev/cli/model/workspace"

	extensionmodel "go.putnami.dev/cli/model/extension"
	cache "go.putnami.dev/protocol/cache"
	protocolcli "go.putnami.dev/protocol/cli"
	distribution "go.putnami.dev/protocol/distribution"
	registryproto "go.putnami.dev/protocol/registry"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/store"
)

// errNotFromTheStore is the reason a hosted run skips an extension that is
// neither installed from the artifact store nor one of the workspace's own path
// extensions.
var errNotFromTheStore = errors.New("a hosted run (--credential-fd) runs only extensions installed from the artifact store " +
	"and the workspace's own path extensions; pin this extension from the registry in the workspace lock, " +
	"or declare it by its path inside the workspace, such as \"/tools/my-extension\"")

// errInstalledPackage is the reason a hosted run skips an extension whose
// manifest directory lies inside a directory that a package manager installs
// into (installedPackagesDirName), whatever path declared it.
var errInstalledPackage = fmt.Errorf("a hosted run (--credential-fd) runs no extension from a %s directory; "+
	"pin this extension from the registry in the workspace lock", installedPackagesDirName)

// errPinnedBuildMissing is the reason a hosted run skips a workspace project
// whose manifest name a workspace config key pins (pinnedByName) when the
// pinned build did not load: the run never runs the project in its place.
var errPinnedBuildMissing = errors.New("a hosted run (--credential-fd) runs the build the workspace lock pins, " +
	"never the workspace project of the same name; pin this extension from the registry in the workspace lock and install it")

// errPathExtensionProvider is the reason a hosted run removes a provider
// capability from a path extension.
var errPathExtensionProvider = errors.New("a hosted run takes every provider from an extension installed from the artifact store, " +
	"or, in a source workspace, from a path extension whose runtime.prepare builds the runtime that ./putnamiw --print-engine prepares")

// hostedProviderCommands are the reserved commands through which an extension
// serves a provider capability: the CLI starts the provider for the whole run
// and hands it the run credential, a credential derived from it, or the run's
// evidence. registryproto.CredentialProviderCommand also serves the publish
// purpose and publication-v1, and distribution.ProviderCommandName serves the
// release sets a publish or a deploy resolves.
var hostedProviderCommands = []string{
	registryproto.CredentialProviderCommand,
	cache.ProviderCommandName,
	protocolcli.SessionReporterCommand,
	protocolcli.LogReporterCommand,
	distribution.ProviderCommandName,
}

// InArtifactStore reports whether ext is installed from the artifact store:
// it is not a local source, and its manifest directory resolves inside the
// artifact store of workspaceRoot and outside workspaceRoot. The store holds
// only artifacts the CLI downloaded and verified against the lock, so such an
// extension is registry code, never repository code.
func InArtifactStore(workspaceRoot string, ext *extensionmodel.ExtensionDescription) bool {
	path, ok := storeInstalledPath(store.ResolveArtifactStoreRoot(workspaceRoot), ext)
	if !ok {
		return false
	}
	if root, err := filepath.EvalSymlinks(workspaceRoot); err == nil && within(root, path) {
		return false
	}
	return true
}

// InStoreRoot reports whether ext is installed in the artifact store at
// storeRoot: it is not a local source, and its manifest directory resolves
// inside storeRoot. Unlike InArtifactStore, it knows no workspace, so it does
// not check that the store lies outside one; a hosted run's discovery already
// did (keepHostedExtensions).
func InStoreRoot(storeRoot string, ext *extensionmodel.ExtensionDescription) bool {
	_, ok := storeInstalledPath(storeRoot, ext)
	return ok
}

// storeInstalledPath is the resolved manifest directory of ext when ext is
// not a local source and that directory lies inside storeRoot.
func storeInstalledPath(storeRoot string, ext *extensionmodel.ExtensionDescription) (string, bool) {
	if ext == nil || ext.LocalSource || ext.Path == "" {
		return "", false
	}
	path, err := filepath.EvalSymlinks(ext.Path)
	if err != nil {
		return "", false
	}
	resolvedStore, err := filepath.EvalSymlinks(storeRoot)
	if err != nil || !within(resolvedStore, path) {
		return "", false
	}
	return path, true
}

// within reports whether path is root or lies under it. Both are resolved.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

// WorkspacePathExtension reports whether ext is one of the workspace's own path
// extensions (pathExtensionRefusal).
func WorkspacePathExtension(workspaceRoot string, ext *extensionmodel.ExtensionDescription) bool {
	return pathExtensionRefusal(workspaceRoot, ext) == nil
}

// PreparedBySourceBuild reports whether the source build of workspaceRoot
// prepares the runtime of ext: the workspace lock records the workspace as the
// source of its CLI (lockfile.SourceWorkspace), ext is one of the workspace's
// own path extensions (WorkspacePathExtension), runtime.prepare builds its
// runtime, and it declares a provider command (hostedProviderCommands).
// `putnami extensions prepare`, which `./putnamiw --print-engine` runs after
// it builds the engine, prepares exactly these runtimes.
func PreparedBySourceBuild(workspaceRoot string, ext *extensionmodel.ExtensionDescription) bool {
	if ext == nil || ext.Runtime == nil || ext.Runtime.Prepare == nil || len(ProviderCommands(ext)) == 0 {
		return false
	}
	return sourceWorkspace(workspaceRoot) && WorkspacePathExtension(workspaceRoot, ext)
}

// FromSourceBuild reports whether this run holds the run credential and
// starts the runtime of ext from the source build (PreparedBySourceBuild). Such
// a run loads that runtime from the artifact store by the digest of the tested
// inputs, and never prepares it: the runner's source build is the one
// repository step before the gate, and in a source workspace the gate's engine
// is repository code that the same build produced.
func FromSourceBuild(workspaceRoot string, ext *extensionmodel.ExtensionDescription) bool {
	return runcredential.Hosted() && PreparedBySourceBuild(workspaceRoot, ext)
}

// StartsRepositoryCode reports whether starting the runtime of ext starts
// repository code: ext is neither installed from the artifact store
// (InArtifactStore) nor started from the source build (FromSourceBuild).
func StartsRepositoryCode(workspaceRoot string, ext *extensionmodel.ExtensionDescription) bool {
	return !InArtifactStore(workspaceRoot, ext) && !FromSourceBuild(workspaceRoot, ext)
}

// SourceWorkspace reports whether the workspace lock of workspaceRoot records
// the workspace as the source of its CLI: the workspaces whose runtimes
// `./putnamiw --print-engine` prepares before a hosted run.
func SourceWorkspace(workspaceRoot string) bool { return sourceWorkspace(workspaceRoot) }

// sourceWorkspace reports whether the workspace lock of workspaceRoot records
// the workspace as the source of its CLI. A lock that cannot be read records
// nothing.
func sourceWorkspace(workspaceRoot string) bool {
	if workspaceRoot == "" {
		return false
	}
	locked, err := lockfile.ReadLockFile(workspaceRoot)
	return err == nil && locked != nil && locked.CLI != nil && locked.CLI.IsWorkspaceSource()
}

// ProviderCommands returns the provider commands (hostedProviderCommands) that
// ext declares, as a command or as a job, in the order of
// hostedProviderCommands.
func ProviderCommands(ext *extensionmodel.ExtensionDescription) []string {
	if ext == nil {
		return nil
	}
	var commands []string
	for _, command := range hostedProviderCommands {
		_, declared := ext.Commands[command]
		_, hasJob := ext.Jobs[command]
		if declared || hasJob {
			commands = append(commands, command)
		}
	}
	return commands
}

// pathExtensionRefusal returns nil when ext is one of the workspace's own path
// extensions: a local source the workspace declares by a path inside it, as a
// workspace project or a path-shaped `extensions` entry (RelPath), whose
// manifest directory resolves inside workspaceRoot and inside no directory
// that a package manager installs into (inInstalledPackages). Otherwise it
// returns the reason a hosted run skips ext: errInstalledPackage for such a
// directory, and errNotFromTheStore for any other extension, one loaded from
// an absolute path included.
func pathExtensionRefusal(workspaceRoot string, ext *extensionmodel.ExtensionDescription) error {
	if ext == nil || !ext.LocalSource || ext.RelPath == "" || ext.Path == "" {
		return errNotFromTheStore
	}
	root, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return errNotFromTheStore
	}
	path, err := filepath.EvalSymlinks(ext.Path)
	if err != nil || !within(root, path) {
		return errNotFromTheStore
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return errNotFromTheStore
	}
	if inInstalledPackages(root, rel) {
		return errInstalledPackage
	}
	return nil
}

// inInstalledPackages reports whether rel, a resolved path relative to the
// resolved workspace root, lies inside a directory that a package manager
// installs into: a component of rel named installedPackagesDirName, in any
// letter case, or a directory that is the same file as the installed packages
// directory of the workspace root, which a link inside the workspace can make
// the same.
func inInstalledPackages(root, rel string) bool {
	packages, packagesErr := os.Stat(filepath.Join(root, installedPackagesDirName))
	dir := root
	for _, component := range strings.Split(rel, string(os.PathSeparator)) {
		if strings.EqualFold(component, installedPackagesDirName) {
			return true
		}
		dir = filepath.Join(dir, component)
		if packagesErr != nil {
			continue
		}
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, packages) {
			return true
		}
	}
	return false
}

// declaredByPath reports whether ref, a workspace config `extensions` key or
// an `extensions install` argument, is path-shaped: it starts with "/", the
// repo-local shorthand ("/tools/x"), or with "./" ("./tools/x"). A hosted run
// reads any other key as an extension name, never as a workspace path.
func declaredByPath(ref string) bool {
	return strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "./")
}

// LoadWorkspacePathExtension loads the extension that ref, a path-shaped
// `extensions` entry or `extensions install` argument (declaredByPath), names
// inside workspaceRoot: "/tools/x" or "./tools/x". It returns the extension
// when it is one of the workspace's own path extensions
// (WorkspacePathExtension), and nil otherwise, for an absolute path or a path
// outside the workspace included.
func LoadWorkspacePathExtension(workspaceRoot, ref string) *extensionmodel.ExtensionDescription {
	if !declaredByPath(ref) {
		return nil
	}
	relPath, ok := workspace.NormalizeWorkspaceExtensionPath(ref)
	if !ok {
		return nil
	}
	ext, _ := tryLoadExtension(filepath.Join(workspaceRoot, relPath), ref, false)
	if ext == nil {
		return nil
	}
	ext.RelPath, ext.LocalSource = relPath, true
	if !WorkspacePathExtension(workspaceRoot, ext) {
		return nil
	}
	return ext
}

// RemovedCapability is a provider capability that discovery removed from an
// extension that loaded and runs (withoutProviderCapabilities): from one of the
// workspace's path extensions on a hosted run, or from a dependency the
// workspace does not declare on any run.
type RemovedCapability struct {
	// Extension is the name of the extension.
	Extension string
	// Path is its manifest directory.
	Path string
	// Command is the reserved command the extension declares
	// (hostedProviderCommands).
	Command string
	// RequiredBy is the dependent of a dependency, "" for a path extension.
	RequiredBy string
}

// Reason says that the extension does not serve the capability, and why.
func (r RemovedCapability) Reason() error {
	if r.RequiredBy != "" {
		return fmt.Errorf("extension %s, a dependency of %s, does not serve the %s capability: %w",
			r.Extension, r.RequiredBy, r.Command, errDependencyProvider)
	}
	return fmt.Errorf("%s: path extension %s does not serve the %s capability: %w",
		runcredential.Flag, r.Extension, r.Command, errPathExtensionProvider)
}

// ProviderCause explains why no extension of d serves command, for the
// message of a run that needs that provider: each extension discovery removed
// command from (RemovedCapabilities), then the extensions discovery
// could not load (SkippedProviderCause). It returns "" when neither applies,
// and for a nil d.
func (d *DiscoveryResult) ProviderCause(command string) string {
	if d == nil {
		return ""
	}
	var causes []string
	for _, removed := range d.RemovedCapabilities {
		if removed.Command == command {
			causes = append(causes, removed.Reason().Error())
		}
	}
	slices.Sort(causes)
	if cause := extensionmodel.SkippedProviderCause(d.Skipped); cause != "" {
		causes = append(causes, cause)
	}
	return strings.Join(causes, "; ")
}

// OnlyFromPathExtensions returns each capability command that discovery
// removed from one of the workspace's path extensions (RemovedCapability with
// no RequiredBy), sorted by extension name, when no extension of d.Extensions
// declares command. It returns nil when an extension that stays serves
// command, when no path extension lost it, and for a nil d.
func (d *DiscoveryResult) OnlyFromPathExtensions(command string) []RemovedCapability {
	if d == nil {
		return nil
	}
	var removed []RemovedCapability
	for _, capability := range d.RemovedCapabilities {
		if capability.Command == command && capability.RequiredBy == "" {
			removed = append(removed, capability)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	for _, ext := range d.Extensions {
		if slices.Contains(ProviderCommands(ext), command) {
			return nil
		}
	}
	slices.SortFunc(removed, func(a, b RemovedCapability) int { return strings.Compare(a.Extension, b.Extension) })
	return removed
}

// keepHostedExtensions returns the extensions a hosted run may run, a skip
// record for each extension it drops, and each provider capability it removes
// from an extension it keeps. It keeps whole an extension installed from the
// artifact store (InArtifactStore) and one whose runtime the source build
// prepared (PreparedBySourceBuild). It keeps any other of the workspace's own
// path extensions (WorkspacePathExtension) without its provider capabilities
// (withoutProviderCapabilities): a hosted run starts its runtime only after
// custody ended, and every handoff of the run credential happens before. It
// skips every other extension, with the reason pathExtensionRefusal gives. A
// run that holds no run credential keeps every extension.
func keepHostedExtensions(workspaceRoot string, extensions []*extensionmodel.ExtensionDescription) ([]*extensionmodel.ExtensionDescription, []extensionmodel.SkippedExtension, []RemovedCapability) {
	if !runcredential.Hosted() {
		return extensions, nil, nil
	}
	kept := extensions[:0:0]
	var skipped []extensionmodel.SkippedExtension
	var removed []RemovedCapability
	for _, ext := range extensions {
		if InArtifactStore(workspaceRoot, ext) || PreparedBySourceBuild(workspaceRoot, ext) {
			kept = append(kept, ext)
			continue
		}
		if refusal := pathExtensionRefusal(workspaceRoot, ext); refusal != nil {
			skipped = append(skipped, extensionmodel.SkippedExtension{
				Ref: ext.Name, Name: ext.Name, Path: ext.Path, Version: ext.Version,
				Reason: refusal,
			})
			continue
		}
		removed = append(removed, withoutProviderCapabilities(ext)...)
		kept = append(kept, ext)
	}
	return kept, skipped, removed
}

// withoutProviderCapabilities removes from ext every provider capability it
// declares (hostedProviderCommands): the command, its visibility and its job.
// It returns each capability it removed. Every other command and job of ext
// stays.
func withoutProviderCapabilities(ext *extensionmodel.ExtensionDescription) []RemovedCapability {
	var removed []RemovedCapability
	for _, command := range hostedProviderCommands {
		_, declared := ext.Commands[command]
		_, hasJob := ext.Jobs[command]
		if !declared && !hasJob {
			continue
		}
		delete(ext.Commands, command)
		delete(ext.CommandVisibility, command)
		delete(ext.Jobs, command)
		removed = append(removed, RemovedCapability{Extension: ext.Name, Path: ext.Path, Command: command})
	}
	return removed
}
