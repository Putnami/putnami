package extensions

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"sync"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/pkgmeta"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/layout"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/runcredential"
	"go.putnami.dev/tooling/cli/internal/template"
)

// artifactInstallOutcome is the kind-independent slice of an install result.
type artifactInstallOutcome struct {
	Version      string
	Integrity    string
	Integrities  map[string]string
	ManifestHash string
	Source       string
	FromCache    bool
	Changed      bool
	// Manifest is the installed extension manifest as a graph install reads
	// it, nil for a template or when the install left none to read.
	Manifest *extension.GraphManifest
	// VersionUnnamed reports a registry answer that did not name the version
	// it resolved (extension.InstallResult).
	VersionUnnamed bool
}

// lockEntryFor builds the lock entry to persist for a freshly installed
// artifact, merging the per-platform integrity map. Digests are version-bound,
// so a prior platform map is COPIED forward only when the version is unchanged;
// a version bump starts a fresh map, because reusing a digest across
// versions would hard-fail installs on that platform with an integrity
// mismatch.
//
// A fresh map holds only the platform this process installed on, so on its own
// this drops every other platform a shared lock had recorded. Restoring
// them, and adding every platform the registry publishes, is
// completeLockIntegrities' job — it RE-RESOLVES each missing platform at
// the entry's version rather than copying a stale digest, and is applied
// wherever the lock is written.
func lockEntryFor(prior lockfile.LockEntry, hadPrior bool, result *artifactInstallOutcome) lockfile.LockEntry {
	entry := lockfile.LockEntry{
		Version:      result.Version,
		Integrity:    result.Integrity,
		ManifestHash: result.ManifestHash,
		Source:       result.Source,
	}
	if hadPrior {
		// A cached (FromCache) install reports no version-pinned source; keep
		// the one already in the lock rather than wiping it.
		if entry.Source == "" {
			entry.Source = prior.Source
		}
		if prior.Version == result.Version {
			for platform, digest := range prior.Integrities {
				entry.SetPlatformIntegrity(platform, digest)
			}
			// The task-contract record (`migrate vnext --apply` writes it) is
			// version-bound exactly like the digests: the same version means the
			// same manifest bytes, so the record stays true and a reinstall must
			// not erase it — erasing would flap the `migrate vnext --check` CI
			// gate after every install.
			// A version BUMP deliberately resets it to "not recorded": the new
			// version's manifest may declare a different contract, and --check
			// prompting a re-record is the gate working, not flapping.
			entry.TaskContract = prior.TaskContract
		}
	}
	for platform, digest := range result.Integrities {
		entry.SetPlatformIntegrity(platform, digest)
	}
	return entry
}

// machineLocalRefresh reports whether entry, freshly installed, differs from the
// committed prior entry ONLY in what describes this machine's install of the
// same version: a per-platform digest the prior did not record (this host's
// own), and the source URL this host downloaded from. Every other member —
// the version, the manifest hash, the task-contract record, every digest the
// prior already recorded — is equal.
//
// Such an entry is not a change anybody requested. A hosted runner that
// rewrote the committed lock would make --impacted select every project that
// declares it.
//
// A prior entry with no per-platform map is never a refresh: its legacy scalar
// digest migrates into the map on the next install, which is a change to the
// committed format and is written.
func machineLocalRefresh(prior lockfile.LockEntry, hadPrior bool, entry lockfile.LockEntry) bool {
	if !hadPrior || len(prior.Integrities) == 0 || prior.Version != entry.Version {
		return false
	}
	for platform, digest := range prior.Integrities {
		if entry.Integrities[platform] != digest {
			return false
		}
	}
	return entry.ManifestHash == prior.ManifestHash &&
		entry.TaskContract == prior.TaskContract &&
		entry.ProtocolVersion == prior.ProtocolVersion
}

// refuseHostedLockChange fails a hosted install whose requested lock differs
// from the committed one: a configured artifact the lock does not pin, a
// moved version or a format the lock must migrate. A hosted run installs only
// what the committed lock pins, so the change must be made and
// committed by an install without the run credential.
func refuseHostedLockChange(wsRoot string, requested *lockfile.LockFile, ops artifactOps) error {
	if !runcredential.Hosted() || ops.materialize {
		return nil
	}
	changed, err := lockfile.DiffersFromDisk(wsRoot, requested)
	if err != nil || !changed {
		return err
	}
	return fmt.Errorf("%s: the committed %s does not pin the %s the workspace configures; a hosted run writes no lock, so run `putnami install` without %s and commit the lock",
		runcredential.Flag, lockfile.LockFilename, ops.plural, runcredential.Flag)
}

// writeRequestedLock persists an install's lock only when something a
// consumer requested changed: a new or removed entry, a moved version, a
// migrated format — requested, which holds every machine-local refresh at its
// committed value, differs from the file on disk. When it does, the whole
// installed lock is written, this host's newly verified digests included, so
// they ride along with a change that had to land anyway.
//
// When it does, complete runs first: it adds to installed the digests of the
// other platforms the registry publishes, so a lock an install writes records
// every platform. A missing platform alone is not a requested change, so a
// plain install of unchanged versions makes no registry request for it and
// writes nothing.
//
// When it does not, the committed file is left byte for byte as it is. The
// digests this host verified are not lost: it verified them against the
// registry's advertised integrity, and the next install that writes the lock,
// or `putnami extensions update`, records them.
func writeRequestedLock(wsRoot string, installed, requested *lockfile.LockFile, complete func()) error {
	changed, err := lockfile.DiffersFromDisk(wsRoot, requested)
	if err != nil || !changed {
		return err
	}
	if complete != nil {
		complete()
	}
	_, err = lockfile.WriteLockFileIfChanged(wsRoot, installed)
	return err
}

type ArtifactUpdateOptions struct {
	ConstraintOverride string
	DryRun             bool
}

// InstallAction is one completed artifact-install operation. Install callbacks
// receive these values in stable artifact-name order after every concurrent
// worker has stopped and the lock update (when any) has been published.
type InstallAction struct {
	Kind      installActionKind
	Action    installActionVerb
	Name      string
	Version   string
	Source    string
	Status    installActionStatus
	FromCache bool
	Error     string
	// RequiredBy is the dependent a dependency resolved for, "" for an
	// extension the workspace declares.
	RequiredBy string
	// OldVersion is the version a dependency's lock entry pinned before the
	// install moved it.
	OldVersion string
	// Channel and ChannelVersion name the channel whose answer did not replace
	// the pin, and the build it serves (holdPin). Version is then the pin.
	Channel        string
	ChannelVersion string
}

type installActionKind string

const (
	InstallKindExtension installActionKind = "extension"
	InstallKindTemplate  installActionKind = "template"
)

type installActionVerb string

const installActionInstall installActionVerb = "install"

type installActionStatus string

const (
	InstallStatusInstalled installActionStatus = "installed"
	InstallStatusUpdated   installActionStatus = "updated"
	InstallStatusRestored  installActionStatus = "restored"
	InstallStatusCached    installActionStatus = "cached"
	InstallStatusLocal     installActionStatus = "local"
	InstallStatusFailed    installActionStatus = "failed"
)

// InstallOptions controls artifact install reporting. Out is the human stream;
// nil suppresses human lines. OnAction is never called concurrently.
type InstallOptions struct {
	OutputFormat string
	Out          io.Writer
	OnAction     func(InstallAction)
	// DeferInstallHooks installs the extension artifacts and runs no onInstall
	// hook. A hosted install runs its workspace-fetch between the two, then
	// the hooks (RunExtensionInstallHooksTo). Templates have no hooks.
	DeferInstallHooks bool
	// Records collects one record per artifact outcome under a structured
	// OutputFormat (WithActionRecords). Nil records nothing.
	Records *ActionRecords
}

const maxParallelArtifactInstalls = 4

// artifactOps parameterizes the install/update/remove command family over the
// artifact kind (extensions vs templates): naming, config map, lockfile
// accessors, and installer.
type artifactOps struct {
	// label is the singular kind name used in messages ("extension").
	label string
	// plural is the plural kind name used in messages ("extensions").
	plural string

	parseArg  func(arg string) (name, version string)
	configMap func(cfg *wsproto.Config) map[string]string

	lockGet func(lf *lockfile.LockFile, name string) (lockfile.LockEntry, bool)
	// lockNames returns the name of every entry of this kind the lock pins,
	// in name order. Nil limits a lock write's completion to the artifacts
	// the command installed (completeLockIntegrities).
	lockNames  func(lf *lockfile.LockFile) []string
	lockSet    func(lf *lockfile.LockFile, name string, entry lockfile.LockEntry)
	lockRemove func(lf *lockfile.LockFile, name string)

	install func(ctx context.Context, name, constraint string, lockEntry *lockfile.LockEntry) (*artifactInstallOutcome, error)
	resolve func(ctx context.Context, name, constraint string) (*artifactInstallOutcome, error)
	remove  func(name string) error
	// stableLink returns the path of the stable link install points at the
	// build of name, so an install of a build the pin keeps out can be undone
	// (installHoldingPin). Nil when the kind keeps no stable link.
	stableLink func(name string) string
	// installCommand is the command that installs one artifact of this scope
	// at an exact version, named in a hint. Empty means
	// "putnami <plural> install" (installCmd).
	installCommand string
	// configEdited reports a removal whose caller already removed the
	// artifact from the workspace config, so removeExtension prints no note
	// asking to.
	configEdited bool

	// localPlatform is the "os/arch" lock key this process installs for. Its
	// digest may only ever come from locally downloaded, hashed and verified
	// bytes, so the cross-platform completion never re-resolves it.
	localPlatform string
	// publishedPlatforms are the "os/arch" keys the registry publishes this
	// kind's archives under. A lock write records the digest of each one
	// (completeLockIntegrities). Nil records only the platforms a lock
	// already lists: a template is published under one key, whatever the host.
	publishedPlatforms []string
	// resolvePlatformIntegrity returns the archive digest the registry
	// advertises for name@version on a platform other than localPlatform. It is
	// how a lock records the platforms this process did not install for. Nil
	// disables the completion.
	resolvePlatformIntegrity func(ctx context.Context, name, version, goos, goarch string) (string, error)

	// priors records, when non-nil, the lock entry each artifact an update
	// installed replaced, so the completion before the write
	// (completeLockIntegrities) resolves every entry in one pass.
	priors map[string]lockPrior
	// unpublished remembers, on this machine, the platforms the registry
	// answered it serves no archive for, so each is asked for and reported
	// once. Nil remembers nothing.
	unpublished *unpublishedPlatforms
	// notices collects the warnings of a structured command
	// (--output=json|jsonl), which its result reports as workspaceWarnings.
	// Nil, or a human command, writes them to stderr.
	notices *ActionRecords
	// resolveTimeout bounds the registry round-trips of one completion. Zero
	// means defaultResolveTimeout.
	resolveTimeout time.Duration

	// records collects the outcome records of a structured update. Nil
	// records nothing.
	records *ActionRecords

	// installLocal handles workspace-local references and reports handled=true
	// when name is one; out receives the human-readable status line and a nil out
	// suppresses it. Nil when the kind has no local form.
	installLocal func(name string, out io.Writer) (handled bool, err error)

	// workspacePins returns the exact release each name pins in the workspace
	// file, and pinLiteral the string that pins name to version. Nil when the
	// kind keeps no pin in the workspace file.
	workspacePins func(config []byte) (map[string]workspacePin, error)
	pinLiteral    func(name, version string) string

	// graph reads the extension dependency graph from disk. Nil when the kind
	// or the scope has no graph.
	graph *graphOps

	// materialize marks the install as producing a packageable tree for another
	// platform and/or another store root (`--platform` / `--dest`)
	// rather than installing into this workspace. The committed lock is then
	// NOT written: the digests came out of it in the first place, so there is
	// nothing new to record, and writing would risk shrinking a shared lock to
	// whatever the materialization happened to touch.
	materialize bool
}

// installCmd returns the command that installs one artifact of these ops at an
// exact version.
func (ops artifactOps) installCmd() string {
	if ops.installCommand != "" {
		return ops.installCommand
	}
	return "putnami " + ops.plural + " install"
}

// persistsLock reports whether an install through these ops should write the
// committed lock file. It is a method rather than an inline conjunction so the
// two independent reasons NOT to write it stay stated with their rationale.
func (ops artifactOps) persistsLock(ctx context.Context) bool {
	// A materialization only READ the lock's per-platform digests; there is
	// nothing new to record, and a write could shrink a shared lock.
	if ops.materialize {
		return false
	}
	// A hosted run installs from the committed lock and writes none of it; refuseHostedLockChange fails the install that would need to.
	if runcredential.Hosted() {
		return false
	}
	// An implicit first-use bootstrap restores workspace state ahead of
	// a read-only gate (build/test/lint). Writing this host's freshly-resolved
	// per-platform integrity into the committed putnami.lock.json would dirty
	// the tree on every fresh worktree/CI host whose os/arch the committed lock
	// does not already list. The artifacts are installed on disk
	// regardless; only an explicit install/upgrade writes the lock — and an
	// explicit install writes it only when a requested fact changed, never for
	// this host's digest alone (writeRequestedLock).
	return !shared.IsImplicitInstall(ctx)
}

func extensionOps(wsRoot string) artifactOps {
	return extensionOpsForTarget(wsRoot, extension.ArtifactTarget{})
}

// extensionOpsForTarget is extensionOps for a `--platform`/`--dest`
// materialization. A zero target yields exactly extensionOps.
func extensionOpsForTarget(wsRoot string, target extension.ArtifactTarget) artifactOps {
	installer := extension.NewInstaller(wsRoot)
	installer.Target = target
	ops := extensionOpsFor(wsRoot, installer)
	ops.materialize = target.Materializes()
	ops.graph = workspaceGraphOps(wsRoot)
	return ops
}

func extensionOpsFor(wsRoot string, installer *extension.Installer) artifactOps {
	return artifactOps{
		label:     "extension",
		plural:    "extensions",
		parseArg:  parseExtensionArg,
		configMap: shared.BuildExtensionMap,

		workspacePins: extensionWorkspacePins,
		pinLiteral:    extensionPinLiteral,
		lockGet: func(lf *lockfile.LockFile, name string) (lockfile.LockEntry, bool) {
			return lf.GetExtension(name)
		},
		lockNames: func(lf *lockfile.LockFile) []string {
			return slices.Sorted(maps.Keys(lf.Extensions))
		},
		lockSet: func(lf *lockfile.LockFile, name string, entry lockfile.LockEntry) {
			lf.SetExtension(name, entry)
		},
		lockRemove: func(lf *lockfile.LockFile, name string) {
			lf.RemoveExtension(name)
		},
		install: func(ctx context.Context, name, constraint string, lockEntry *lockfile.LockEntry) (*artifactInstallOutcome, error) {
			result, err := installer.Install(ctx, name, constraint, lockEntry)
			if err != nil {
				return nil, err
			}
			outcome := &artifactInstallOutcome{
				Version:        result.Version,
				Integrity:      result.Integrity,
				Integrities:    result.Integrities,
				ManifestHash:   result.ManifestHash,
				Source:         result.Source,
				FromCache:      result.FromCache,
				Changed:        result.Changed,
				VersionUnnamed: result.VersionUnnamed,
			}
			withGraphManifest(outcome, result.InstallDir, name)
			return outcome, nil
		},
		resolve: func(ctx context.Context, name, constraint string) (*artifactInstallOutcome, error) {
			result, err := installer.Resolve(ctx, name, constraint)
			if err != nil {
				return nil, err
			}
			return &artifactInstallOutcome{
				Version:   result.Version,
				Integrity: result.Integrity,
				Source:    result.Source,
			}, nil
		},
		remove: func(name string) error {
			return installer.Remove(name, "")
		},
		stableLink: func(name string) string {
			return layout.StableDir(installer.WorkspaceRoot, layout.Extensions, name)
		},
		localPlatform:      installer.Platform(),
		publishedPlatforms: extensionPublishedPlatforms(),
		unpublished:        newUnpublishedPlatforms(unpublishedPlatformsPath(wsRoot), extension.RedactRegistryURL(installer.ResolverURL)),
		resolvePlatformIntegrity: func(ctx context.Context, name, version, goos, goarch string) (string, error) {
			return installer.ResolveIntegrityForPlatform(ctx, name, version, goos, goarch)
		},
		installLocal: func(name string, out io.Writer) (bool, error) {
			localExt, err := resolveLocalExtensionRef(wsRoot, name)
			if err != nil {
				return false, err
			}
			if localExt == nil {
				return false, nil
			}
			if out != nil {
				printLocalExtension(out, name, localExt)
			}
			return true, nil
		},
	}
}

// extensionPublishedPlatforms returns the lock keys of the distribution matrix,
// the platforms every extension release is published under
// (pkgmeta.ArchivePlatforms). A platform outside it, such as windows/amd64,
// stays in a lock that already records it while the registry answers for it.
func extensionPublishedPlatforms() []string {
	platforms := pkgmeta.ArchivePlatforms()
	keys := make([]string, 0, len(platforms))
	for _, platform := range platforms {
		keys = append(keys, lockfile.PlatformKey(platform.GOOS, platform.GOARCH))
	}
	return keys
}

func templateOps(wsRoot string) artifactOps {
	installer := template.NewInstaller(wsRoot)
	return artifactOps{
		label:     "template",
		plural:    "templates",
		parseArg:  parseTemplateArg,
		configMap: shared.BuildTemplateMap,

		workspacePins: templateWorkspacePins,
		pinLiteral:    templatePinLiteral,
		lockGet: func(lf *lockfile.LockFile, name string) (lockfile.LockEntry, bool) {
			return lf.GetTemplate(name)
		},
		lockSet: func(lf *lockfile.LockFile, name string, entry lockfile.LockEntry) {
			lf.SetTemplate(name, entry)
		},
		lockRemove: func(lf *lockfile.LockFile, name string) {
			lf.RemoveTemplate(name)
		},
		install: func(ctx context.Context, name, constraint string, lockEntry *lockfile.LockEntry) (*artifactInstallOutcome, error) {
			result, err := installer.Install(ctx, name, constraint, lockEntry)
			if err != nil {
				return nil, err
			}
			return &artifactInstallOutcome{
				Version:      result.Version,
				Integrity:    result.Integrity,
				Integrities:  result.Integrities,
				ManifestHash: result.ManifestHash,
				Source:       result.Source,
				FromCache:    result.FromCache,
				Changed:      result.Changed,
			}, nil
		},
		resolve: func(ctx context.Context, name, constraint string) (*artifactInstallOutcome, error) {
			result, err := installer.Resolve(ctx, name, constraint)
			if err != nil {
				return nil, err
			}
			return &artifactInstallOutcome{
				Version:   result.Version,
				Integrity: result.Integrity,
				Source:    result.Source,
			}, nil
		},
		remove: func(name string) error {
			return installer.Remove(name, "")
		},
		stableLink: func(name string) string {
			return layout.StableDir(installer.WorkspaceRoot, layout.Templates, name)
		},
		localPlatform: installer.Platform(),
		resolvePlatformIntegrity: func(ctx context.Context, name, version, goos, goarch string) (string, error) {
			return installer.ResolveIntegrityForPlatform(ctx, name, version, goos, goarch)
		},
	}
}

// localArtifactWriter returns the human status stream for a workspace-local
// artifact on the process-stdout paths: nil when a structured result owns
// stdout.
func localArtifactWriter(structuredOut bool) io.Writer {
	if structuredOut {
		return nil
	}
	return os.Stdout
}

// noteUnreadableLock explains a lock read the LISTING commands deliberately
// tolerate. Those commands keep working without a lock — they still show what
// config declares — but the INSTALLED column comes from the lock alone, so a
// read failure renders it blank, which is indistinguishable from "nothing is
// installed". A lock below the format floor makes that the DEFAULT rendering,
// so the reason is printed rather than inferred.
//
// It writes to stderr so a structured result on stdout stays machine-clean,
// and it never changes control flow: the caller carries on with a nil lock.
func noteUnreadableLock(err error) {
	if err == nil {
		return
	}
	iox.Fprintf(os.Stderr, "putnami: warning: %s could not be read, so installed versions are unknown: %v\n",
		lockfile.LockFilename, err)
}

// installArtifacts installs artifacts from the workspace config and lock file.
// If a specific name is given in args, only that artifact is installed/added.
// Pass --latest in args to ignore the lock file and resolve the latest versions.
// A structured outputFormat (--output=json|jsonl) suppresses the human
// progress lines.
//
// out is the human progress stream. It is a parameter because the first-use
// bootstrap installs with it pointed at stderr under --output=json|jsonl.
func installArtifacts(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, ops artifactOps, outputFormat string, out io.Writer) error {
	return installArtifactsWithOptions(ctx, wsRoot, cfg, args, ops, InstallOptions{
		OutputFormat: outputFormat,
		Out:          out,
	})
}

type artifactInstallWork struct {
	name       string
	constraint string
	prior      lockfile.LockEntry
	hadPrior   bool
	lockEntry  *lockfile.LockEntry
	local      bool
	localLine  string
	result     *artifactInstallOutcome
	err        error
	// requiredBy is the dependent of a dependency, "" for a root.
	requiredBy string
	// holdsPin keeps the prior pin when a channel answer is older than it, or
	// does not compare with it (installHoldingPin).
	holdsPin bool
	// held is the channel answer that did not replace the pin.
	held *heldPin
}

// installArtifactsWithOptions restores independent artifacts concurrently, but
// deliberately keeps every shared mutation outside the workers. Workers only
// install one artifact's bytes and stable link. The caller-owned lock and every
// output stream are merged by this goroutine in sorted name order afterwards.
func installArtifactsWithOptions(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, ops artifactOps, opts InstallOptions) error {
	structuredOut := protocolcli.OutputMode(opts.OutputFormat).IsStructured()
	humanOut := opts.Out
	if structuredOut {
		humanOut = nil
	}

	latest, filteredArgs := splitLatestInstallArg(args)
	var specificName, specificVersion string
	if len(filteredArgs) > 0 {
		specificName, specificVersion = ops.parseArg(filteredArgs[0])
	}

	lockFile, err := lockfile.ReadLockFile(wsRoot)
	if err != nil {
		return fmt.Errorf("read lock file: %w", err)
	}
	if lockFile == nil {
		lockFile = lockfile.NewLockFile()
	}

	artMap := ops.configMap(cfg)
	if specificName != "" {
		constraint := specificVersion
		if constraint == "" {
			constraint = "latest"
		}
		artMap[specificName] = constraint
	}
	if len(artMap) == 0 {
		if !structuredOut && opts.Out != nil {
			iox.Fprintf(opts.Out, "  No %s configured.\n", ops.plural)
		}
		return nil
	}

	persistLock := ops.persistsLock(ctx)
	ops.notices = opts.Records
	// The roots install first. With a graph, a key only the global
	// configuration declares installs after the graph, unless it names a graph
	// member (installGraphWork).
	var globalOnly map[string]bool
	if ops.graph != nil {
		globalOnly = ops.graph.globalOnly()
	}
	roots, deferred := splitGlobalOnly(artMap, globalOnly, specificName)
	work := prepareArtifactInstallWork(lockFile, roots, specificName, specificVersion, latest, ops, humanOut)
	runArtifactInstallWorkers(ctx, work, ops)
	graphFailed := false
	if ops.graph != nil {
		work, graphFailed = installGraphWork(ctx, cfg, lockFile, work, deferred, specificName, specificVersion, latest, persistLock, ops, humanOut, globalOnly, structuredOut)
	}

	requested := lockFile.Clone()
	actions, installed, cached, local, failed := mergeArtifactInstallWork(lockFile, requested, work, ops)
	if graphFailed {
		publishInstallActions(actions, work, opts, false)
		return graphFailure(work)
	}
	if err := refuseHostedLockChange(wsRoot, requested, ops); err != nil {
		publishInstallActions(actions, work, opts, false)
		return err
	}
	if persistLock {
		complete := func() { completeLockIntegrities(ctx, lockFile, work, ops, structuredOut) }
		if err := writeRequestedLock(wsRoot, lockFile, requested, complete); err != nil {
			publishInstallActions(actions, work, opts, false)
			return fmt.Errorf("write lock file: %w", err)
		}
	}
	// Publishing after the lock write ensures a successful action is never
	// exposed when the operation's final commit failed.
	publishInstallActions(actions, work, opts, true)

	if !structuredOut && opts.Out != nil {
		if local > 0 {
			iox.Fprintf(opts.Out, "\n  %d installed, %d cached, %d local, %d failed\n", installed, cached, local, failed)
		} else {
			iox.Fprintf(opts.Out, "\n  %d installed, %d cached, %d failed\n", installed, cached, failed)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d %s(s) failed to install", failed, ops.label)
	}
	// Only a command that reported its warnings records the platforms not to
	// ask for again: a structured one once its result is written.
	opts.Records.afterResult(ops.unpublished.save)
	return nil
}

func splitLatestInstallArg(args []string) (bool, []string) {
	var latest bool
	filtered := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--latest" {
			latest = true
			continue
		}
		filtered = append(filtered, arg)
	}
	return latest, filtered
}

func prepareArtifactInstallWork(lockFile *lockfile.LockFile, artMap map[string]string, specificName, specificVersion string, latest bool, ops artifactOps, humanOut io.Writer) []artifactInstallWork {
	names := make([]string, 0, len(artMap))
	for name := range artMap {
		if specificName == "" || name == specificName {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	work := make([]artifactInstallWork, 0, len(names))
	for _, name := range names {
		item := artifactInstallWork{name: name, constraint: artMap[name]}
		if ops.installLocal != nil {
			var localOutput bytes.Buffer
			localWriter := io.Writer(&localOutput)
			if humanOut == nil {
				localWriter = nil
			}
			handled, err := ops.installLocal(name, localWriter)
			if err != nil {
				item.err = err
				work = append(work, item)
				continue
			}
			if handled {
				item.local = true
				item.localLine = localOutput.String()
				work = append(work, item)
				continue
			}
		}

		item.prior, item.hadPrior = ops.lockGet(lockFile, name)
		item.holdsPin = item.hadPrior
		explicitVersion := name == specificName && specificVersion != ""
		if !latest && !explicitVersion && item.hadPrior {
			locked := item.prior
			item.lockEntry = &locked
		}
		work = append(work, item)
	}
	return work
}

func runArtifactInstallWorkers(ctx context.Context, work []artifactInstallWork, ops artifactOps) {
	workerCount := len(work)
	if workerCount > maxParallelArtifactInstalls {
		workerCount = maxParallelArtifactInstalls
	}
	jobs := make(chan int)
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for i := range jobs {
				item := &work[i]
				if item.local || item.err != nil {
					continue
				}
				installHoldingPin(ctx, ops, item)
			}
		}()
	}
	for i := range work {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
}

// mergeArtifactInstallWork records every installed entry into lockFile, and
// into requested every entry except a machine-local refresh, which requested
// keeps at its prior value. The caller writes lockFile only when requested
// alone would change the file, and completes its other platforms' digests
// first (writeRequestedLock).
func mergeArtifactInstallWork(lockFile, requested *lockfile.LockFile, work []artifactInstallWork, ops artifactOps) ([]InstallAction, int, int, int, int) {
	actions := make([]InstallAction, 0, len(work))
	var installed, cached, local, failed int
	for i := range work {
		item := &work[i]
		switch {
		case item.err != nil:
			failed++
			actions = append(actions, installActionFor(ops, item, InstallStatusFailed))
		case item.local:
			local++
			actions = append(actions, installActionFor(ops, item, InstallStatusLocal))
		default:
			entry := lockEntryFor(item.prior, item.hadPrior, item.result)
			if machineLocalRefresh(item.prior, item.hadPrior, entry) {
				// Where this host downloaded the bytes from is not a fact about
				// the pin: keep the committed source whatever the transport.
				entry.Source = item.prior.Source
				ops.lockSet(requested, item.name, item.prior)
			} else {
				ops.lockSet(requested, item.name, entry)
			}
			ops.lockSet(lockFile, item.name, entry)
			status := InstallStatusInstalled
			if item.result.FromCache {
				cached++
				status = InstallStatusCached
				if item.result.Changed {
					status = InstallStatusRestored
				}
			} else {
				installed++
				if item.hadPrior && item.prior.Version != "" && item.prior.Version != item.result.Version {
					status = InstallStatusUpdated
				}
			}
			actions = append(actions, installActionFor(ops, item, status))
		}
	}
	return actions, installed, cached, local, failed
}

func installActionFor(ops artifactOps, item *artifactInstallWork, status installActionStatus) InstallAction {
	action := InstallAction{
		Kind:   installActionKind(ops.label),
		Action: installActionInstall,
		Name:   item.name,
		Status: status,
	}
	if item.result != nil {
		action.Version = item.result.Version
		action.Source = item.result.Source
		action.FromCache = item.result.FromCache
	}
	if item.err != nil {
		action.Error = item.err.Error()
	}
	if item.held != nil {
		action.Channel, action.ChannelVersion = item.held.channel, item.held.served
	}
	if item.requiredBy != "" {
		action.RequiredBy = item.requiredBy
		if item.result != nil && item.hadPrior && item.prior.Version != "" && item.prior.Version != item.result.Version {
			action.OldVersion = item.prior.Version
		}
	}
	return action
}

func publishInstallActions(actions []InstallAction, work []artifactInstallWork, opts InstallOptions, includeSuccess bool) {
	structuredOut := protocolcli.OutputMode(opts.OutputFormat).IsStructured()
	for i, action := range actions {
		if !includeSuccess && action.Status != InstallStatusFailed {
			continue
		}
		if opts.OnAction != nil {
			opts.OnAction(action)
		}
		if structuredOut {
			opts.Records.add(artifactActionEntry{
				Kind:           string(action.Kind),
				Action:         string(action.Action),
				Name:           action.Name,
				Version:        action.Version,
				OldVersion:     action.OldVersion,
				Source:         action.Source,
				FromCache:      action.FromCache,
				Status:         legacyInstallStatus(action.Status),
				Error:          action.Error,
				RequiredBy:     action.RequiredBy,
				Channel:        action.Channel,
				ChannelVersion: action.ChannelVersion,
			})
			continue
		}
		if opts.Out == nil && action.Status != InstallStatusFailed {
			continue
		}
		switch {
		case action.Status == InstallStatusFailed:
			iox.Fprintf(os.Stderr, "  ✗ %s: %s\n", action.Name, action.Error)
		case action.Status == InstallStatusLocal:
			iox.Fprintf(opts.Out, "%s", work[i].localLine)
		case work[i].held != nil:
			iox.Fprintf(opts.Out, "  ✓ %s@%s%s\n", action.Name, action.Version, requiredBySuffix(action.RequiredBy, "kept: "+work[i].held.note()))
		case action.OldVersion != "":
			iox.Fprintf(opts.Out, "  %s %s: %s → %s%s\n", moveMark(action.OldVersion, action.Version), action.Name, action.OldVersion, action.Version, requiredBySuffix(action.RequiredBy))
		case action.Status == InstallStatusCached || action.Status == InstallStatusRestored:
			iox.Fprintf(opts.Out, "  ✓ %s@%s%s\n", action.Name, action.Version, requiredBySuffix(action.RequiredBy, "cached"))
		default:
			iox.Fprintf(opts.Out, "  ✓ %s@%s%s\n", action.Name, action.Version, requiredBySuffix(action.RequiredBy))
		}
	}
}

func legacyInstallStatus(status installActionStatus) string {
	switch status {
	case InstallStatusRestored:
		return "cached"
	case InstallStatusUpdated:
		return "installed"
	default:
		return string(status)
	}
}

// updateArtifacts updates one or all artifacts to the latest compatible version.
// Under a structured outputFormat (--output=json|jsonl) it writes one result,
// "<plural> update", whose data is one record per artifact outcome, instead of
// the human-readable progress lines.
func updateArtifacts(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, ops artifactOps, opts ArtifactUpdateOptions, outputFormat string) error {
	return WithActionRecords(outputFormat, ops.plural+" update", func(records *ActionRecords) error {
		ops.records = records
		ops.notices = records
		return runArtifactUpdate(ctx, wsRoot, cfg, args, ops, opts, outputFormat)
	})
}

func runArtifactUpdate(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, ops artifactOps, opts ArtifactUpdateOptions, outputFormat string) error {
	structuredOut := protocolcli.OutputMode(outputFormat).IsStructured()
	// The entries the update installs, with the entry each replaced: the
	// completion before the write resolves them all in one pass.
	ops.priors = map[string]lockPrior{}
	var specificName string
	if len(args) > 0 {
		specificName, _ = ops.parseArg(args[0])
	}

	pins, err := readWorkspacePins(wsRoot, ops)
	if err != nil {
		return err
	}

	if opts.DryRun {
		return previewArtifactUpdates(ctx, wsRoot, cfg, specificName, ops, opts, pins, outputFormat)
	}

	lockFile, err := lockfile.ReadLockFile(wsRoot)
	if err != nil {
		return fmt.Errorf("read lock file: %w", err)
	}
	if lockFile == nil {
		lockFile = lockfile.NewLockFile()
	}

	artMap := ops.configMap(cfg)
	if len(artMap) == 0 {
		if !structuredOut {
			iox.Fprintf(os.Stdout, "  No %s configured.\n", ops.plural)
		}
		return nil
	}

	var updated int
	// moved maps each name whose workspace pin moves to its new release, and
	// replaced to the release it replaces.
	moved, replaced := map[string]string{}, map[string]string{}
	// roots are the declared artifacts this update installed, for the graph.
	var roots []artifactInstallWork
	update := func(name, constraint string) {
		declared := constraint
		if opts.ConstraintOverride != "" {
			constraint = opts.ConstraintOverride
		}

		if ops.installLocal != nil {
			// These two paths (`update`, its --dry-run preview) still render on the
			// process stdout; a nil writer suppresses their human output.
			handled, localErr := ops.installLocal(name, localArtifactWriter(structuredOut))
			if localErr != nil {
				if structuredOut {
					ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Status: "failed", Error: localErr.Error()})
				} else {
					iox.Fprintf(os.Stderr, "  ✗ %s: %v\n", name, localErr)
				}
				return
			}
			if handled {
				if structuredOut {
					ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Status: "local"})
				}
				roots = append(roots, artifactInstallWork{name: name, local: true})
				return
			}
		}

		// Resolve again by not passing the lock entry.
		item := artifactInstallWork{name: name, constraint: constraint}
		item.prior, item.hadPrior = ops.lockGet(lockFile, name)
		item.holdsPin = item.hadPrior
		installHoldingPin(ctx, ops, &item)
		if item.err != nil {
			if structuredOut {
				ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Status: "failed", Error: item.err.Error()})
			} else {
				iox.Fprintf(os.Stderr, "  ✗ %s: %v\n", name, item.err)
			}
			return
		}
		result := item.result
		roots = append(roots, artifactInstallWork{name: name, result: result})

		prior, hadPrior := item.prior, item.hadPrior
		oldVersion := prior.Version
		if item.held != nil {
			// The lock entry and the workspace pin stay as they are.
			if structuredOut {
				ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Version: oldVersion, Source: result.Source, FromCache: result.FromCache,
					Status: "kept", Channel: item.held.channel, ChannelVersion: item.held.served})
			} else {
				iox.Fprintf(os.Stdout, "  ✓ %s@%s (kept: %s)\n", name, oldVersion, item.held.note())
			}
			return
		}

		entry := lockEntryFor(prior, hadPrior, result)
		// A version bump starts a fresh per-platform map, and a lock an older
		// CLI wrote lists only the hosts that installed: the completion before
		// the write records every platform the registry publishes, so the lock
		// pins more than the platform that ran the update.
		ops.notePrior(name, prior, hadPrior)
		ops.lockSet(lockFile, name, entry)

		replacesPin := ""
		if movesWorkspacePin(pins, name, declared, result.Version) {
			moved[name] = result.Version
			replaced[name] = declared
			replacesPin = declared
		}
		globalPin := staleGlobalPin(pins, name, declared, result.Version)
		if globalPin != "" && !structuredOut {
			iox.Fprintf(os.Stderr, "  ! %s is pinned to %s outside %s (in the global putnami config); the lock now records %s, so update that pin by hand\n",
				name, globalPin, wsproto.WorkspaceConfigFilename, result.Version)
		}

		if oldVersion != "" && oldVersion != result.Version {
			if structuredOut {
				ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Version: result.Version, OldVersion: oldVersion, Source: result.Source, Status: "updated", ReplacesPin: replacesPin, GlobalPin: globalPin})
			} else {
				iox.Fprintf(os.Stdout, "  %s %s: %s → %s\n", moveMark(oldVersion, result.Version), name, oldVersion, result.Version)
			}
			updated++
		} else if structuredOut {
			ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Version: result.Version, OldVersion: oldVersion, Source: result.Source, FromCache: result.FromCache, Status: "up-to-date", ReplacesPin: replacesPin, GlobalPin: globalPin})
		} else {
			iox.Fprintf(os.Stdout, "  ✓ %s@%s (up to date)\n", name, result.Version)
		}
	}

	dependencies, err := updateDeclaredArtifacts(ctx, cfg, lockFile, artMap, specificName, ops, opts, structuredOut, update, func() []artifactInstallWork { return roots })
	if err != nil {
		return err
	}
	updated += dependencies

	// A workspace file that cannot be rendered stops the update before the
	// lock is written.
	renderedPins, err := renderWorkspacePins(wsRoot, ops, moved)
	if err != nil {
		return err
	}
	// An entry the update kept at its version, a held pin or one the command
	// did not name, completes too: the update writes the whole lock.
	completeLockIntegrities(ctx, lockFile, nil, ops, structuredOut)
	if err := lockfile.WriteLockFile(wsRoot, lockFile); err != nil {
		return fmt.Errorf("write lock file: %w", err)
	}
	if err := writeWorkspacePins(wsRoot, renderedPins, replaced, moved); err != nil {
		return err
	}

	if !structuredOut {
		for _, name := range sortedPinNames(moved) {
			iox.Fprintf(os.Stdout, "  %s %s pin %s: %s → %s\n", moveMark(replaced[name], moved[name]), wsproto.WorkspaceConfigFilename, name, replaced[name], moved[name])
		}
		if len(moved) > 0 {
			iox.Fprintf(os.Stdout, "\n  %d updated, %d pins moved in %s\n", updated, len(moved), wsproto.WorkspaceConfigFilename)
		} else {
			iox.Fprintf(os.Stdout, "\n  %d updated\n", updated)
		}
	}
	ops.records.afterResult(ops.unpublished.save)
	return nil
}

// updateDeclaredArtifacts updates each declared artifact in name order, then
// resolves the graph's dependencies again from the roots it installed. With a
// graph, a key only the global configuration declares updates after the
// graph, unless it names a graph member. It returns how many dependencies
// moved.
func updateDeclaredArtifacts(ctx context.Context, cfg *wsproto.Config, lockFile *lockfile.LockFile, artMap map[string]string, specificName string, ops artifactOps, opts ArtifactUpdateOptions, structuredOut bool, update func(name, constraint string), roots func() []artifactInstallWork) (int, error) {
	var globalOnly map[string]bool
	if ops.graph != nil {
		globalOnly = ops.graph.globalOnly()
	}
	deferred := map[string]string{}
	for _, name := range sortedStringKeys(artMap) {
		if specificName != "" && name != specificName {
			continue
		}
		if globalOnly[name] && name != specificName {
			deferred[name] = artMap[name]
			continue
		}
		update(name, artMap[name])
	}
	moved := 0
	if ops.graph != nil {
		graph, dependencies, err := updateDependencies(ctx, cfg, lockFile, roots(), globalOnly, opts, ops, structuredOut)
		if err != nil {
			return 0, err
		}
		moved = dependencies
		for name := range graph.ignoredGlobalKeys(deferred, structuredOut) {
			delete(deferred, name)
		}
	}
	for _, name := range sortedStringKeys(deferred) {
		update(name, deferred[name])
	}
	return moved, nil
}

// staleGlobalPin returns the exact release declared pins outside the
// workspace file — in the global putnami config — when version moves away
// from it, and "" otherwise. Only the workspace file is rewritten, so that pin
// disagrees with the lock until someone updates it by hand.
func staleGlobalPin(pins map[string]string, name, declared, version string) string {
	if _, inWorkspace := pins[name]; inWorkspace || !movesPin(declared, version) {
		return ""
	}
	return declared
}

func previewArtifactUpdates(ctx context.Context, wsRoot string, cfg *wsproto.Config, specificName string, ops artifactOps, opts ArtifactUpdateOptions, pins map[string]string, outputFormat string) error {
	structuredOut := protocolcli.OutputMode(outputFormat).IsStructured()
	artMap := ops.configMap(cfg)
	if len(artMap) == 0 {
		if !structuredOut {
			iox.Fprintf(os.Stdout, "  No %s configured.\n", ops.plural)
		}
		return nil
	}

	// A lock that cannot be read holds no pin; the update itself refuses it.
	lockFile, _ := lockfile.ReadLockFile(wsRoot)
	var resolved int
	moved := map[string]string{}
	for name, constraint := range artMap {
		if specificName != "" && name != specificName {
			continue
		}
		declared := constraint
		if opts.ConstraintOverride != "" {
			constraint = opts.ConstraintOverride
		}
		if ops.installLocal != nil {
			// These two paths (`update`, its --dry-run preview) still render on the
			// process stdout; a nil writer suppresses their human output.
			handled, localErr := ops.installLocal(name, localArtifactWriter(structuredOut))
			if localErr != nil {
				if structuredOut {
					ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Status: "failed", Error: localErr.Error()})
				} else {
					iox.Fprintf(os.Stderr, "  ✗ %s: %v\n", name, localErr)
				}
				continue
			}
			if handled {
				if structuredOut {
					ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Status: "local"})
				}
				continue
			}
		}
		if ops.resolve == nil {
			if structuredOut {
				ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Version: constraint, Status: "resolved"})
			} else {
				iox.Fprintf(os.Stdout, "  Would resolve %s@%s\n", name, constraint)
			}
			resolved++
			continue
		}
		result, err := ops.resolve(ctx, name, constraint)
		if err != nil {
			if structuredOut {
				ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Status: "failed", Error: err.Error()})
			} else {
				iox.Fprintf(os.Stderr, "  ✗ %s: %v\n", name, err)
			}
			continue
		}
		if prior, ok := lockedEntry(lockFile, ops, name); ok {
			if isUnnamedAnswer(result.Version) && channelHoldsPin(constraint, prior.Version) {
				// The answer names no build: only the download tells whether
				// it replaces the pin.
				if structuredOut {
					ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Version: constraint, Status: "resolved"})
				} else {
					iox.Fprintf(os.Stdout, "  Would resolve %s@%s: the channel names no build, so the update downloads it and keeps %s unless the build is newer\n",
						name, constraint, prior.Version)
				}
				resolved++
				continue
			}
			if held := holdPin(constraint, prior.Version, result.Version); held != nil {
				if structuredOut {
					ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Version: prior.Version, Status: "kept",
						Channel: held.channel, ChannelVersion: held.served})
				} else {
					iox.Fprintf(os.Stdout, "  Would keep %s@%s: %s\n", name, prior.Version, held.note())
				}
				resolved++
				continue
			}
		}
		replacesPin := ""
		if movesWorkspacePin(pins, name, declared, result.Version) {
			moved[name] = result.Version
			replacesPin = declared
		}
		globalPin := staleGlobalPin(pins, name, declared, result.Version)
		if globalPin != "" && !structuredOut {
			iox.Fprintf(os.Stderr, "  ! %s is pinned to %s outside %s (in the global putnami config); the update would record %s, so that pin would need updating by hand\n",
				name, globalPin, wsproto.WorkspaceConfigFilename, result.Version)
		}
		if structuredOut {
			ops.records.add(artifactActionEntry{Kind: ops.label, Action: "update", Name: name, Version: result.Version, Source: result.Source, Status: "resolved", ReplacesPin: replacesPin, GlobalPin: globalPin})
			resolved++
			continue
		}
		iox.Fprintf(os.Stdout, "  Would use %s@%s\n", name, result.Version)
		if replacesPin != "" {
			iox.Fprintf(os.Stdout, "  Would update %s pin %s: %s → %s\n", wsproto.WorkspaceConfigFilename, name, replacesPin, result.Version)
		}
		resolved++
	}
	if !structuredOut {
		iox.Fprintf(os.Stdout, "\n  %d resolved\n", resolved)
	}
	previewDependencyNote(wsRoot, cfg, ops, structuredOut)
	// The preview fails where the update would.
	_, err := renderWorkspacePins(wsRoot, ops, moved)
	return err
}

// removeArtifact removes an artifact from the lock file and disk.
//
// The lock read is CHECKED, like install's and update's, and it is checked
// BEFORE anything is deleted. Removal is a two-sided edit — drop the lock entry,
// then drop the bytes — and swallowing the read error performed only the second
// side: the artifact vanished from disk while the lock kept pinning it, and the
// command printed success. That is not a corner case: every lock below the
// format floor fails this read with an *OutdatedVersionError.
func removeArtifact(wsRoot string, args []string, ops artifactOps) error {
	if len(args) == 0 {
		return fmt.Errorf("%s name required", ops.label)
	}
	name := args[0]

	lockFile, err := lockfile.ReadLockFile(wsRoot)
	if err != nil {
		return fmt.Errorf("read lock file: %w", err)
	}
	if lockFile != nil {
		ops.lockRemove(lockFile, name)
		if err := lockfile.WriteLockFile(wsRoot, lockFile); err != nil {
			return fmt.Errorf("write lock file: %w", err)
		}
	}

	if err := ops.remove(name); err != nil {
		return fmt.Errorf("remove %s: %w", ops.label, err)
	}

	iox.Fprintf(os.Stdout, "  ✓ Removed %s\n", name)
	iox.Fprintf(os.Stdout, "  Note: update putnami.workspace.json %s field manually\n", ops.plural)
	return nil
}

// artifactListEntry is one record of a structured list result.
type artifactListEntry struct {
	Name       string `json:"name"`
	Constraint string `json:"constraint,omitempty"`
	Installed  string `json:"installed,omitempty"`
	Source     string `json:"source"`
	// RequiredBy are the extensions that require a dependency.
	RequiredBy []string `json:"requiredBy,omitempty"`
	// RemovedCapabilities are the reserved provider commands a dependency
	// does not serve.
	RemovedCapabilities []string `json:"removedCapabilities,omitempty"`
}

// artifactActionEntry is one record of a structured install or update result.
// Status is one of: installed, cached, updated, "up-to-date", kept, local,
// resolved, failed. Action is "install" or "update".
type artifactActionEntry struct {
	Kind       string `json:"kind"`   // "extension" | "template"
	Action     string `json:"action"` // "install" | "update"
	Name       string `json:"name"`
	Version    string `json:"version,omitempty"`
	OldVersion string `json:"oldVersion,omitempty"`
	Source     string `json:"source,omitempty"`
	FromCache  bool   `json:"fromCache,omitempty"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
	// ReplacesPin is the exact release putnami.workspace.json pinned for Name
	// that Version replaces there (or, on a dry run, would replace).
	ReplacesPin string `json:"replacesPin,omitempty"`
	// GlobalPin is the exact release the global putnami config pins for Name
	// that Version moves away from. That file is not edited, so the pin
	// disagrees with the lock until someone updates it.
	GlobalPin string `json:"globalPin,omitempty"`
	// RequiredBy is the dependent a dependency resolved for.
	RequiredBy string `json:"requiredBy,omitempty"`
	// Channel and ChannelVersion name the channel whose answer did not
	// replace the pin, and the build it serves (holdPin). Version is then the
	// pin, and an update reports status kept.
	Channel        string `json:"channel,omitempty"`
	ChannelVersion string `json:"channelVersion,omitempty"`
}
