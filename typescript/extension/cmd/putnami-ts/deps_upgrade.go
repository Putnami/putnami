package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	diag "go.putnami.dev/protocol/diagnostic"
	distribution "go.putnami.dev/protocol/distribution"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/catalog"
	"go.putnami.dev/typescript/extension/internal/pnpmworkspace"
)

var npmMetadataClient = &http.Client{Timeout: 30 * time.Second}
var exactNPMVersionPattern = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+([-.+][0-9A-Za-z.-]+)?$`)

const cliUserAgentEnv = "PUTNAMI_CLI_USER_AGENT"

// npmPackumentMaxBytes is the largest packument (the package metadata
// document) the dist-tag lookup reads, in decoded bytes. A packument lists
// every published version, so the bound sits far above any real one and only
// limits memory.
var npmPackumentMaxBytes int64 = 64 << 20

// npmPackumentAccept prefers the abbreviated packument, which carries
// dist-tags, and accepts the full one.
const npmPackumentAccept = "application/vnd.npm.install-v1+json; q=1.0, application/json; q=0.8, */*"

const upgradeReleaseSetParam = "releaseSet"

// The authority that produced the resolved versions, so the reported table says
// where they came from: a channel or branch tag is an npm dist-tag, an
// immutable snapshot is a release set, and an exact --version is neither.
const (
	npmDistTagSource    = "dist-tag"
	npmReleaseSetSource = "release-set"
	npmExactSource      = "exact"
)

func npmResolvedSource(setMode bool, target string) string {
	switch {
	case setMode:
		return npmReleaseSetSource
	case exactNPMVersion(target) != "":
		return npmExactSource
	default:
		return npmDistTagSource
	}
}

func runDepsUpgrade(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	// The upgrade reinstalls with the package manager the workspace install
	// runs (detectPackageManager), so it writes that manager's lockfile only.
	manager, err := detectPackageManager(ctx.WorkspaceRoot)
	if err != nil {
		return "FAILED", nil, err
	}
	if manager.Name == managerRush {
		return "FAILED", nil, errors.New("a Rush repository upgrades its dependencies with rush update, which @putnami/typescript does not run")
	}
	managerBin, err := resolveManagerBin(manager)
	if err != nil {
		return "FAILED", nil, err
	}

	wsRoot := ctx.WorkspaceRoot
	target := upgradeTarget(ctx)
	dryRun := ctx.Params.Bool("dry-run", false, "dryRun")

	// Everything below this line can reach the private registry: the dist-tag
	// metadata request, then the forced reinstall. Refresh the credential once,
	// here, rather than at each of them.
	refreshPutnamiNpmCredential(ctx, emit)

	// Collect @putnami/* dependencies actually referenced by the workspace and
	// its members. Only referenced packages are managed — the framework set is
	// no longer force-pinned, so a workspace carries version policy for exactly
	// the packages it uses. @putnami/cloud is the exception: a workspace with the
	// cloud extension configured also needs the npm runtime package kept current.
	emit.PhaseStart("scan")
	packages := collectPutnamiDeps(wsRoot, emit)
	if len(packages) == 0 {
		emit.Log("info", "No @putnami/* dependencies found")
		emit.PhaseEnd("scan", "success")
		return "OK", nil, nil
	}
	emit.Log("info", fmt.Sprintf("Found %d @putnami/* package(s) to upgrade", len(packages)))
	emit.PhaseEnd("scan", "success")

	resolvedVersions, releaseRef, setMode, err := resolveUpgradeNPMVersions(ctx, wsRoot, packages, target, emit)
	if err != nil {
		reportRegistryRefusal(emit, err.Error())
		emit.Diagnostic("error", "failed to resolve @putnami/* version: "+err.Error(), "", 0)
		return "FAILED", nil, nil
	}
	resolvedSource := npmResolvedSource(setMode, target)
	if setMode {
		emit.Log("info", fmt.Sprintf("Resolved release set %s (%s)", releaseRef.ID, releaseRef.Digest))
	} else {
		// Legacy selector mode skips a package the channel does not publish, and
		// warns about it. Release-set mode is fail-closed instead: its full member
		// map is the authority and a referenced package missing from it
		// invalidates the snapshot.
		packages = resolvedPackages(packages, resolvedVersions)
	}
	if len(packages) == 0 {
		emit.Log("info", "No @putnami/* packages resolved to a version")
		return "OK", nil, nil
	}
	logResolvedPutnamiVersions(emit, packages, resolvedVersions, resolvedSource)

	emit.PhaseStart("upgrade")
	var transaction *npmUpgradeTransaction
	if !dryRun {
		transaction, err = beginNPMUpgradeTransaction(wsRoot, manager)
		if err != nil {
			emit.PhaseEnd("upgrade", "failed")
			return "FAILED", nil, fmt.Errorf("snapshot npm metadata: %w", err)
		}
	}
	if err := pinWorkspacePutnamiDepsWithVersions(wsRoot, packages, resolvedVersions, dryRun, emit); err != nil {
		emit.PhaseEnd("upgrade", "failed")
		return "FAILED", nil, rollbackNPMUpgrade(transaction, err)
	}
	if dryRun {
		emit.PhaseEnd("upgrade", "success")
		return "OK", nil, nil
	}
	emit.PhaseEnd("upgrade", "success")

	emit.PhaseStart("install")
	install := workspaceInstallInvocation(manager, true, false)
	label := manager.Name + " install"
	var opts []exec.Option
	if len(install.env) > 0 {
		opts = append(opts, exec.Env(install.env))
	}
	result, err := runBunWithin(context.Background(), label, managerBin, install.args, wsRoot, bunNetworkTimeout, opts...)
	if err != nil {
		emit.PhaseEnd("install", "failed")
		return "FAILED", nil, rollbackNPMUpgrade(transaction, err)
	}

	if !result.Success {
		emit.PhaseEnd("install", "failed")
		reportRegistryRefusal(emit, result.Stderr)
		emit.Log("error", label+" failed: "+managerFailureOutput(result))
		if rollbackErr := rollbackNPMUpgrade(transaction, nil); rollbackErr != nil {
			return "FAILED", nil, rollbackErr
		}
		return "FAILED", nil, nil
	}

	emit.PhaseEnd("install", "success")
	transaction.commit()

	for _, pkg := range packages {
		emit.Log("info", fmt.Sprintf("✓ %s pinned to %s", pkg, resolvedVersions[pkg]))
	}

	return "OK", nil, nil
}

// npmEcosystem is the id of the ecosystem this extension owns. T10 promotes it
// to a declared profile in the manifest; here it is the value the probe writes
// and the deps upgrade reads back, in one place rather than four literals.
const npmEcosystem = "npm"

// resolveUpgradeNPMVersions consumes the orchestrator-resolved snapshot when
// present. It never queries npm dist-tags in set mode: one validated response
// supplies every package version, so a channel move during the job cannot mix
// releases. Absence preserves the legacy uniform/tag selector path.
func resolveUpgradeNPMVersions(ctx *pctx.Context, wsRoot string, packages []string, target string, emit *jsonl.Emitter) (map[string]string, distribution.ReleaseSetRef, bool, error) {
	raw, present := ctx.Params[upgradeReleaseSetParam]
	if !present {
		declared, err := npmRegistriesFrom(ctx.Params)
		if err != nil {
			return nil, distribution.ReleaseSetRef{}, false, err
		}
		versions, err := resolvePutnamiNPMVersions(context.Background(), wsRoot, declared, packages, target, emit)
		return versions, distribution.ReleaseSetRef{}, false, err
	}
	head, diagnostics := distribution.ParseAndValidateChannelHead(raw)
	if head == nil || diag.HasErrors(diagnostics) {
		return nil, distribution.ReleaseSetRef{}, true, fmt.Errorf("invalid release-set snapshot: %v", diagnostics)
	}
	if head.ReleaseSet == nil {
		return nil, distribution.ReleaseSetRef{}, true, fmt.Errorf("release-set snapshot %s carries no members", head.Ref.ID)
	}
	// The namespace is NOT compared to the workspace name. A consumer workspace
	// is not the publisher: a downstream consumer workspace consuming `putnami`
	// is the normal case, and requiring the two to match would keep every
	// consumer from upgrading.
	// The orchestrator already validated this response against the exact
	// request it made, namespace included.

	available := make(map[string]string)
	for _, member := range head.ReleaseSet.Members {
		if member.Ecosystem == npmEcosystem {
			available[member.Coordinate] = member.Version
		}
	}
	versions := make(map[string]string, len(packages))
	for _, name := range packages {
		version, ok := available[name]
		if !ok {
			return nil, distribution.ReleaseSetRef{}, true, fmt.Errorf("release set %s has no npm member for referenced package %q", head.Ref.ID, name)
		}
		versions[name] = version
	}
	return versions, head.Ref, true, nil
}

type npmUpgradeFileSnapshot struct {
	path    string
	data    []byte
	mode    os.FileMode
	existed bool
}

// npmUpgradeTransaction closes the root manifest, pnpm-workspace.yaml and the
// lockfiles of the workspace's package manager as one metadata unit. A manager
// may create a lockfile before failing, so an absent pre-upgrade file is as
// important to remember as an existing one.
type npmUpgradeTransaction struct {
	files  []npmUpgradeFileSnapshot
	active bool
}

// beginNPMUpgradeTransaction snapshots the root manifest, pnpm-workspace.yaml
// and the manager's lockfiles. extra names more files to put back, by
// absolute path, such as the member manifests a deps edit writes; one the root
// list already holds is ignored.
func beginNPMUpgradeTransaction(wsRoot string, manager packageManager, extra ...string) (*npmUpgradeTransaction, error) {
	transaction := &npmUpgradeTransaction{active: true}
	var paths []string
	for _, name := range append([]string{"package.json", pnpmworkspace.File}, manager.lockfiles()...) {
		paths = append(paths, filepath.Join(wsRoot, name))
	}
	for _, path := range extra {
		if !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	for _, path := range paths {
		info, err := os.Lstat(path)
		switch {
		case err == nil:
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return nil, fmt.Errorf("%s is not a regular metadata file", path)
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil, readErr
			}
			transaction.files = append(transaction.files, npmUpgradeFileSnapshot{path: path, data: data, mode: info.Mode().Perm(), existed: true})
		case os.IsNotExist(err):
			transaction.files = append(transaction.files, npmUpgradeFileSnapshot{path: path})
		default:
			return nil, err
		}
	}
	return transaction, nil
}

func (t *npmUpgradeTransaction) rollback() error {
	if t == nil || !t.active {
		return nil
	}
	t.active = false
	var firstErr error
	for _, file := range t.files {
		if !file.existed {
			if err := os.Remove(file.path); err != nil && !os.IsNotExist(err) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		temp, err := os.CreateTemp(filepath.Dir(file.path), ".putnami-upgrade-restore-*")
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		tempPath := temp.Name()
		if err = temp.Chmod(file.mode); err == nil {
			_, err = temp.Write(file.data)
		}
		if closeErr := temp.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tempPath, file.path)
		}
		if err != nil {
			_ = os.Remove(tempPath)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (t *npmUpgradeTransaction) commit() {
	if t != nil {
		t.active = false
	}
}

func rollbackNPMUpgrade(transaction *npmUpgradeTransaction, cause error) error {
	if rollbackErr := transaction.rollback(); rollbackErr != nil {
		if cause != nil {
			return fmt.Errorf("%w (and restore npm metadata: %w)", cause, rollbackErr)
		}
		return fmt.Errorf("restore npm metadata: %w", rollbackErr)
	}
	return cause
}

func upgradeTarget(ctx *pctx.Context) string {
	target := ctx.Params.String("putnami-version", "putnamiVersion")
	if target == "" {
		target = ctx.Params.String("putnami-channel", "putnamiChannel")
	}
	if target == "" || target == "stable" {
		target = "latest"
	}
	return target
}

// resolvePutnamiNPMVersion reads one package's dist-tag from the registry the
// workspace .npmrc names. A dist-tag IS the npm-native spelling of a release
// channel, so this is the whole channel lookup for the npm ecosystem — no
// release set, no namespace.
//
// Every failure names the package, the channel, the registry host and the HTTP
// status, because those four facts pick the fix: publish the channel, fix the
// credential, or fix the registry.
func resolvePutnamiNPMVersion(ctx context.Context, wsRoot string, declared npmRegistries, packageName, target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" || target == "stable" {
		target = "latest"
	}
	if v := exactNPMVersion(target); v != "" {
		return v, nil
	}
	packument, fail, err := readPutnamiNPMPackument(ctx, wsRoot, declared, packageName, target)
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(packument.DistTags[target])
	if version == "" {
		return "", &npmUnpublishedError{fail("no dist-tag with that name", http.StatusOK, nil)}
	}
	return version, nil
}

// npmPackument is what a lookup reads of a package's packument: its dist-tags
// and the versions it publishes.
type npmPackument struct {
	DistTags map[string]string
	Versions map[string]bool
}

// readPutnamiNPMPackument reads the dist-tags and the published versions of
// one package from the registry the workspace declares for it. target only
// names the dist-tag asked about in the errors; fail builds a further error in
// the same words.
func readPutnamiNPMPackument(ctx context.Context, wsRoot string, declared npmRegistries, packageName, target string) (npmPackument, func(string, int, error) error, error) {
	registry := resolvePutnamiNPMRegistry(wsRoot, declared, packageName)
	host := npmRegistryHost(registry)
	token := npmRegistryAuthToken(wsRoot, registry)
	fail := func(reason string, status int, cause error) error {
		message := fmt.Sprintf("dist-tag %q for %s: %s (registry %s", target, packageName, reason, host)
		if status != 0 {
			message += fmt.Sprintf(", HTTP %d", status)
		}
		if token == "" {
			message += ", no credential sent"
		}
		message += ")"
		if cause != nil {
			return fmt.Errorf("%s: %w", message, cause)
		}
		return errors.New(message)
	}
	escapedName := strings.ReplaceAll(url.PathEscape(packageName), "%40", "@")
	metadataURL := strings.TrimRight(registry, "/") + "/" + escapedName

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
	if err != nil {
		return npmPackument{}, fail, fail("cannot build the metadata request", 0, err)
	}
	setPutnamiUserAgent(req)
	req.Header.Set("Accept", npmPackumentAccept)
	// Anonymous metadata hides the versions a private registry only shows to an
	// authenticated client, which reports a published channel as missing. Present
	// the same _authToken npm itself would use.
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	// The registry is an explicit workspace .npmrc setting, not remote request
	// input. Private registries (including loopback in local development) are a
	// supported npm workflow and are pinned by the request tests.
	resp, err := npmMetadataClient.Do(req)
	if err != nil {
		return npmPackument{}, fail, fail("registry is unreachable", 0, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return npmPackument{}, fail, &npmUnpublishedError{fail("packument request failed", resp.StatusCode, nil)}
	}
	if resp.StatusCode != http.StatusOK {
		return npmPackument{}, fail, fail("packument request failed", resp.StatusCode, nil)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, npmPackumentMaxBytes+1))
	if err != nil {
		return npmPackument{}, fail, fail("packument is not readable", resp.StatusCode, err)
	}
	if int64(len(body)) > npmPackumentMaxBytes {
		return npmPackument{}, fail, fail(fmt.Sprintf("packument is larger than %d bytes", npmPackumentMaxBytes), resp.StatusCode, nil)
	}
	var metadata struct {
		DistTags map[string]string          `json:"dist-tags"`
		Versions map[string]json.RawMessage `json:"versions"`
	}
	if err := json.Unmarshal(body, &metadata); err != nil {
		return npmPackument{}, fail, fail("packument is not readable", resp.StatusCode, err)
	}
	packument := npmPackument{DistTags: metadata.DistTags, Versions: make(map[string]bool, len(metadata.Versions))}
	for version := range metadata.Versions {
		packument.Versions[version] = true
	}
	return packument, fail, nil
}

// npmUnpublishedError marks a package the registry answers as absent, or
// whose packument has no dist-tag for the channel. It is the only lookup
// failure the upgrade skips.
type npmUnpublishedError struct{ err error }

func (e *npmUnpublishedError) Error() string { return e.err.Error() }
func (e *npmUnpublishedError) Unwrap() error { return e.err }

func npmRegistryHost(registry string) string {
	parsed, err := url.Parse(strings.TrimSpace(registry))
	if err != nil || parsed.Host == "" {
		return strings.TrimSpace(registry)
	}
	return parsed.Host
}

// npmRegistryAuthToken finds the credential npm would use for this registry:
// the workspace .npmrc first, then the user's. Absent is the normal case for a
// public registry.
func npmRegistryAuthToken(wsRoot, registry string) string {
	parsed, err := url.Parse(strings.TrimSpace(registry))
	if err != nil || parsed.Host == "" {
		return ""
	}
	key := "//" + parsed.Host + strings.TrimRight(parsed.Path, "/") + "/:_authToken"
	for _, path := range npmrcFiles(wsRoot) {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		// ${NPM_TOKEN} reads the environment, as for the registry; a variable
		// that is unset leaves no credential.
		if token := parseNpmrc(string(data))[key]; token != "" {
			return token
		}
	}
	return ""
}

func resolvePutnamiNPMVersions(ctx context.Context, wsRoot string, declared npmRegistries, packages []string, target string, emit *jsonl.Emitter) (map[string]string, error) {
	versions := make(map[string]string, len(packages))
	var failures []string
	for _, pkg := range packages {
		version, err := resolvePutnamiNPMVersion(ctx, wsRoot, declared, pkg, target)
		var unpublished *npmUnpublishedError
		switch {
		case errors.As(err, &unpublished):
			emit.Diagnostic("warning", fmt.Sprintf("%s keeps its current version: %v", pkg, err), "", 0)
		case err != nil:
			failures = append(failures, err.Error())
		default:
			versions[pkg] = version
		}
	}
	// Any other lookup failure fails the whole resolution, before anything is
	// written.
	if len(failures) > 0 {
		return nil, fmt.Errorf("could not resolve %d @putnami/* package(s): %s", len(failures), strings.Join(failures, "; "))
	}
	if len(versions) == 0 && len(packages) > 0 {
		return nil, fmt.Errorf("no referenced @putnami/* package resolved %q", target)
	}
	return versions, nil
}

// resolvedPackages returns the subset of names that resolved to a concrete
// version, preserving the input order.
func resolvedPackages(packages []string, versions map[string]string) []string {
	out := make([]string, 0, len(packages))
	for _, name := range packages {
		if versions[name] != "" {
			out = append(out, name)
		}
	}
	return out
}

// logResolvedPutnamiVersions prints the resolved table. source names the
// protocol that answered ("dist-tag" for a channel, "release-set" for an
// immutable snapshot) so a reader knows which authority produced the versions
// before anything is written.
//
// The REVISION column is the source revision the version carries: versions are
// derived from git now, so an ordered pre-release ends in the commit it was cut
// from and that suffix is the only way to tell two builds of one base version
// apart. A stable version carries no revision and shows "-".
func logResolvedPutnamiVersions(emit *jsonl.Emitter, packages []string, versions map[string]string, source string) {
	for _, line := range renderUpgradeTable(packages, versions, source) {
		emit.Log("info", line)
	}
}

// upgradeTableColumns are the table's headers, in order.
var upgradeTableColumns = []string{"PACKAGE", "VERSION", "REVISION", "SOURCE"}

// renderUpgradeTable builds the resolved-version rows, header first, padded so
// the columns line up. It is separated from emission so the shape is testable
// without an emitter.
func renderUpgradeTable(packages []string, versions map[string]string, source string) []string {
	if len(packages) == 0 {
		return nil
	}
	rows := make([][]string, 0, len(packages)+1)
	rows = append(rows, upgradeTableColumns)
	for _, pkg := range packages {
		version := versions[pkg]
		rows = append(rows, []string{pkg, valueOrDash(version), npmVersionRevision(version), source})
	}

	widths := make([]int, len(upgradeTableColumns))
	for _, row := range rows {
		for i, cell := range row {
			if len(cell) > widths[i] {
				widths[i] = len(cell)
			}
		}
	}

	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		var b strings.Builder
		for i, cell := range row {
			if i > 0 {
				b.WriteString("  ")
			}
			b.WriteString(cell)
			if i < len(row)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-len(cell)))
			}
		}
		lines = append(lines, b.String())
	}
	return lines
}

// npmVersionRevision returns the source revision a resolved version carries:
// the trailing segment of its pre-release suffix, which is the commit the build
// was cut from. A stable version has no pre-release and yields "-".
func npmVersionRevision(version string) string {
	version = strings.TrimSpace(version)
	if build := strings.IndexByte(version, '+'); build >= 0 {
		version = version[:build]
	}
	dash := strings.LastIndexByte(version, '-')
	if dash < 0 || dash == len(version)-1 {
		return "-"
	}
	return version[dash+1:]
}

func setPutnamiUserAgent(req *http.Request) {
	if req.Header.Get("User-Agent") != "" {
		return
	}
	ua := strings.TrimSpace(os.Getenv(cliUserAgentEnv))
	if ua == "" {
		ua = "putnami-cli/dev"
	}
	req.Header.Set("User-Agent", ua)
}

func exactNPMVersion(target string) string {
	target = strings.TrimSpace(target)
	if !exactNPMVersionPattern.MatchString(target) {
		return ""
	}
	return strings.TrimPrefix(target, "v")
}

// resolvePutnamiNPMRegistry returns the registry that serves one package: the
// workspace `registries.npm.scopes` entry for the package's scope, else the
// registry the .npmrc files name for it, as npm reads them, else npm's own
// default registry. Every npm lookup of this extension reads it: upgrade --deps,
// the catalog seed on a channel and deps add.
//
// The DECLARATION wins over the .npmrc: the install writes the declared scope
// lines into the workspace .npmrc, and two readers of one generated file drift
// the moment one of them runs before the generator. A scope the declaration
// leaves open is the workspace's own .npmrc setting, such as a mirror, which
// the reinstall that follows the lookup reads too.
func resolvePutnamiNPMRegistry(wsRoot string, declared npmRegistries, packageName string) string {
	if registry := declared.registryForPackage(packageName); registry != "" {
		return registry
	}
	if registry := npmrcRegistry(wsRoot, packageName); registry != "" {
		return registry
	}
	return defaultNPMRegistry
}

// npmrcFiles are the .npmrc files npm reads for a workspace, most specific
// first: the workspace's own, then the user's.
func npmrcFiles(wsRoot string) []string {
	files := []string{filepath.Join(wsRoot, ".npmrc")}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		files = append(files, filepath.Join(home, ".npmrc"))
	}
	return files
}

// npmrcRegistry returns the registry the .npmrc files name for a package, as
// npm resolves it: the `@scope:registry` key of the package's scope from any
// file, else the `registry` key, each from the most specific file that sets
// it. A value that names an unset environment variable sets nothing. "" when
// no file names one.
func npmrcRegistry(wsRoot, packageName string) string {
	var settings []map[string]string
	for _, path := range npmrcFiles(wsRoot) {
		if data, err := os.ReadFile(path); err == nil {
			settings = append(settings, parseNpmrc(string(data)))
		}
	}
	keys := []string{"registry"}
	if scope := npmScopeOf(packageName); scope != "" {
		keys = []string{scope + ":registry", "registry"}
	}
	for _, key := range keys {
		for _, values := range settings {
			if value := values[key]; value != "" {
				return value
			}
		}
	}
	return ""
}

// npmrcVariable is an environment reference npm expands in an .npmrc value.
var npmrcVariable = regexp.MustCompile(`\$\{([^}]+)\}`)

// parseNpmrc reads the key=value lines of an .npmrc as npm does: it skips
// comment lines, ends an unquoted value at a ; or # comment, and expands
// ${NAME} from the environment, ${NAME?} to "" when it is unset. A value that
// names another unset variable sets nothing. A later line wins.
func parseNpmrc(text string) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if quoted := len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0]; quoted {
			value = value[1 : len(value)-1]
		} else if at := strings.IndexAny(value, ";#"); at >= 0 {
			value = strings.TrimSpace(value[:at])
		}
		unset := false
		value = npmrcVariable.ReplaceAllStringFunc(value, func(reference string) string {
			name := npmrcVariable.FindStringSubmatch(reference)[1]
			optional := strings.HasSuffix(name, "?")
			got := os.Getenv(strings.TrimSuffix(name, "?"))
			unset = unset || (got == "" && !optional)
			return got
		})
		if unset {
			value = ""
		}
		values[strings.TrimSpace(key)] = value
	}
	return values
}

// pinWorkspacePutnamiDeps writes the resolved version for every referenced
// @putnami/* package into the workspace root package.json.
//
// When the root declares a Bun catalog, the catalog is the single source of
// truth: versions are written there (and any catalog:-referenced package missing
// from the catalog is seeded so `bun install` does not fail), while the
// duplicated @putnami/* dependencies/overrides are stripped. Otherwise the
// legacy shape — exact-pinned root dependencies plus overrides — is maintained.
func pinWorkspacePutnamiDeps(wsRoot string, packages []string, version string, dryRun bool, emit *jsonl.Emitter) error {
	return pinWorkspacePutnamiDepsWithVersions(wsRoot, packages, packageVersionMap(packages, version), dryRun, emit)
}

func packageVersionMap(packages []string, version string) map[string]string {
	versions := make(map[string]string, len(packages))
	for _, name := range packages {
		versions[name] = version
	}
	return versions
}

func pinWorkspacePutnamiDepsWithVersions(wsRoot string, packages []string, versions map[string]string, dryRun bool, emit *jsonl.Emitter) error {
	pkgPath := filepath.Join(wsRoot, "package.json")
	pkg, order, err := readRootManifest(pkgPath)
	if err != nil {
		return err
	}

	if cats := parseCatalogModel(pkg); cats.present() {
		return pinViaCatalog(pkgPath, pkg, order, cats, packages, versions, dryRun, emit)
	}
	pnpmPath := pnpmWorkspaceFile(wsRoot)
	if data, err := os.ReadFile(pnpmPath); err == nil {
		pnpmCats, err := catalog.FromPNPMWorkspace(string(data))
		if err != nil {
			return err
		}
		if pnpmCats.Present() {
			return pinViaPNPMCatalog(pkgPath, pkg, order, pnpmPath, string(data), pnpmCats, packages, versions, dryRun, emit)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", pnpmworkspace.File, err)
	}
	return pinViaDependencies(pkgPath, pkg, order, packages, versions, dryRun, emit)
}

// pinViaPNPMCatalog is pinViaCatalog for a pnpm workspace, whose catalogs
// pnpm-workspace.yaml declares: each @putnami/* version is set in every
// catalog that holds the package, in place, or added to the default catalog,
// and the redundant root dependencies/overrides are removed. Every other line
// of pnpm-workspace.yaml is kept.
func pinViaPNPMCatalog(pkgPath string, pkg map[string]json.RawMessage, order []string, pnpmPath, text string, cats *catalog.Catalogs, packages []string, versions map[string]string, dryRun bool, emit *jsonl.Emitter) error {
	changed := false
	updated := text
	var seeds []pnpmworkspace.Seed
	for _, name := range packages {
		version := versions[name]
		selected := []string{}
		if _, ok := cats.Default[name]; ok {
			selected = append(selected, "")
		}
		named := make([]string, 0, len(cats.Named))
		for catalogName, entries := range cats.Named {
			if _, ok := entries[name]; ok {
				named = append(named, catalogName)
			}
		}
		sort.Strings(named)
		selected = append(selected, named...)
		if len(selected) == 0 {
			changed = true
			logVersionChange(emit, dryRun, "catalog", name, "", version)
			seeds = append(seeds, pnpmworkspace.Seed{Name: name, Version: version})
			continue
		}
		for _, catalogName := range selected {
			current, _ := cats.LookupIn(catalogName, name)
			if current == version {
				continue
			}
			changed = true
			logVersionChange(emit, dryRun, "catalog", name, current, version)
			var err error
			if updated, _, err = pnpmworkspace.SetCatalogEntry(updated, catalogName, name, version); err != nil {
				return err
			}
		}
	}
	if len(seeds) > 0 {
		var err error
		if updated, err = pnpmworkspace.AddCatalogEntries(updated, seeds); err != nil {
			return err
		}
	}

	depsChanged, err := stripPutnamiEntries(pkg, "dependencies", dryRun, emit)
	if err != nil {
		return err
	}
	overridesChanged, err := stripPutnamiEntries(pkg, "overrides", dryRun, emit)
	if err != nil {
		return err
	}
	if !changed && !depsChanged && !overridesChanged {
		emit.Log("info", pnpmworkspace.File+" catalog already pins @putnami/* dependencies")
		return nil
	}
	if dryRun {
		return nil
	}
	if changed {
		if err := os.WriteFile(pnpmPath, []byte(updated), 0644); err != nil {
			return fmt.Errorf("write %s: %w", pnpmworkspace.File, err)
		}
	}
	if depsChanged || overridesChanged {
		return writeRootManifest(pkgPath, pkg, order)
	}
	return nil
}

// pinViaCatalog updates @putnami/* versions inside the workspace catalog and
// removes the redundant root dependencies/overrides so the catalog stays the
// only version policy.
func pinViaCatalog(pkgPath string, pkg map[string]json.RawMessage, order []string, cats *catalogModel, packages []string, versions map[string]string, dryRun bool, emit *jsonl.Emitter) error {
	changed := false
	for _, name := range packages {
		version := versions[name]
		current, inCatalog := cats.lookup(name)
		switch {
		case !inCatalog:
			changed = true
			logVersionChange(emit, dryRun, "catalog", name, "", version)
			if !dryRun {
				cats.addToDefault(name, version)
			}
		case current != version:
			changed = true
			logVersionChange(emit, dryRun, "catalog", name, current, version)
			if !dryRun {
				cats.set(name, version)
			}
		}
	}

	depsChanged, err := stripPutnamiEntries(pkg, "dependencies", dryRun, emit)
	if err != nil {
		return err
	}
	overridesChanged, err := stripPutnamiEntries(pkg, "overrides", dryRun, emit)
	if err != nil {
		return err
	}
	changed = changed || depsChanged || overridesChanged

	if !changed {
		emit.Log("info", "Root catalog already pins @putnami/* dependencies")
		return nil
	}
	if dryRun {
		return nil
	}

	if err := cats.writeBack(pkg); err != nil {
		return err
	}
	return writeRootManifest(pkgPath, pkg, order)
}

// pinViaDependencies maintains the legacy (catalog-free) shape: each referenced
// @putnami/* package is exact-pinned in root dependencies, and that direct pin
// is the sole version policy. An override that duplicates a direct dependency at
// the same version is pure npm EOVERRIDE bait, so any redundant
// @putnami/* override is stripped rather than written — matching pinViaCatalog.
// Non-@putnami overrides are left untouched.
func pinViaDependencies(pkgPath string, pkg map[string]json.RawMessage, order []string, packages []string, versions map[string]string, dryRun bool, emit *jsonl.Emitter) error {
	deps := catalog.UnmarshalStringMap(pkg["dependencies"])
	if deps == nil {
		deps = make(map[string]string)
	}

	depsChanged := false
	for _, name := range packages {
		version := versions[name]
		if deps[name] != version {
			depsChanged = true
			logVersionChange(emit, dryRun, "dependency", name, deps[name], version)
			if !dryRun {
				deps[name] = version
			}
		}
	}

	// Drop redundant @putnami/* overrides (the EOVERRIDE trigger); the direct
	// dependency pin above already fixes the version.
	overridesChanged, err := stripPutnamiEntries(pkg, "overrides", dryRun, emit)
	if err != nil {
		return err
	}

	if !depsChanged && !overridesChanged {
		emit.Log("info", "Root package.json already pins @putnami/* dependencies")
		return nil
	}
	if dryRun {
		return nil
	}

	if depsChanged {
		depsJSON, err := marshalManifestValue(deps)
		if err != nil {
			return fmt.Errorf("marshal dependencies: %w", err)
		}
		pkg["dependencies"] = depsJSON
	}

	return writeRootManifest(pkgPath, pkg, order)
}

// logVersionChange emits a uniform "Pinned"/"Would set" line for a version
// transition in a given location (catalog, dependency, override).
func logVersionChange(emit *jsonl.Emitter, dryRun bool, where, name, current, version string) {
	verb := "Pinned"
	if dryRun {
		verb = "Would set"
	}
	emit.Log("info", fmt.Sprintf("%s %s %s: %s → %s", verb, where, name, valueOrDash(current), version))
}

func valueOrDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

// collectPutnamiDeps scans the root and every workspace member package.json for
// @putnami/* dependencies, excluding packages that are local workspace projects
// (which are resolved from source rather than the registry). Members are read
// from the "workspaces" field, so catalog:-referenced packages are detected
// regardless of directory depth.
func collectPutnamiDeps(wsRoot string, emit *jsonl.Emitter) []string {
	seen := make(map[string]bool)

	rootManifest := filepath.Join(wsRoot, "package.json")
	scanPackageJSON(rootManifest, seen)
	for _, dir := range workspaceMemberDirs(wsRoot) {
		if strings.Contains(dir, "node_modules") {
			continue
		}
		scanPackageJSON(filepath.Join(dir, "package.json"), seen)
	}

	// Manage every @putnami/* entry already declared in the workspace catalog,
	// even when no member imports it directly. A catalog entry is version policy
	// the workspace committed to; leaving an unreferenced one untouched lets it
	// drift stale on upgrade (the exact symptom that stranded catalog-only
	// packages at an old version). This mirrors the Go upgrader, which re-pins
	// every existing go.work replace rather than only referenced modules.
	scanCatalogPutnamiDeps(rootManifest, seen)

	// Exclude local workspace packages — they should not be fetched from the registry.
	for name := range collectWorkspacePackageNames(wsRoot) {
		if seen[name] {
			emit.Log("info", fmt.Sprintf("Skipping local workspace package %s", name))
			delete(seen, name)
		}
	}

	packages := make([]string, 0, len(seen))
	for name := range seen {
		packages = append(packages, name)
	}
	sort.Strings(packages)
	return packages
}

// scanCatalogPutnamiDeps records every @putnami/* package declared in the root
// package.json Bun catalog(s) — the default and any named catalogs, whether
// placed at the top level or nested under the workspaces object. Catalog entries
// are the workspace's committed version policy, so upgrade keeps them current
// regardless of whether a member currently imports them.
func scanCatalogPutnamiDeps(rootManifest string, seen map[string]bool) {
	pkg, _, err := readRootManifest(rootManifest)
	if err != nil {
		return
	}
	cats := parseCatalogModel(pkg)
	if cats.present() {
		for _, name := range cats.scopedNames(putnamiScopePrefix) {
			seen[name] = true
		}
		return
	}
	// A pnpm workspace declares its catalogs in pnpm-workspace.yaml.
	data, err := os.ReadFile(pnpmWorkspaceFile(filepath.Dir(rootManifest)))
	if err != nil {
		return
	}
	pnpmCats, err := catalog.FromPNPMWorkspace(string(data))
	if err != nil {
		return
	}
	for name := range pnpmCats.Default {
		if strings.HasPrefix(name, putnamiScopePrefix) {
			seen[name] = true
		}
	}
	for _, entries := range pnpmCats.Named {
		for name := range entries {
			if strings.HasPrefix(name, putnamiScopePrefix) {
				seen[name] = true
			}
		}
	}
}

// collectWorkspacePackageNames returns the set of package names declared by the
// local workspace members.
func collectWorkspacePackageNames(wsRoot string) map[string]bool {
	names := make(map[string]bool)
	for _, dir := range workspaceMemberDirs(wsRoot) {
		pkgData, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			continue
		}
		var pkg struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(pkgData, &pkg) == nil && pkg.Name != "" {
			names[pkg.Name] = true
		}
	}
	return names
}

// workspaceMemberDirs resolves the directories of the workspace members listed
// where the workspace's package manager reads them: the packages of
// pnpm-workspace.yaml for pnpm, the root package.json "workspaces" field
// otherwise, and the other list when that one declares none. It accepts both
// package.json forms, the array (["packages/*"]) and the object ({"packages":
// [...]}), and expands glob patterns the way Bun does; a pnpm exclusion (a
// pattern starting with "!") selects no directory. A pattern with a "**"
// segment, such as pnpm's "**", selects every directory at any depth that it
// matches and that holds a package.json, as the package manager does, less
// the exclusions the list names (recursiveMemberDirs). A directory is listed
// once.
func workspaceMemberDirs(wsRoot string) []string {
	patterns := workspaceMemberPatterns(wsRoot)
	var dirs []string
	seen := map[string]bool{}
	add := func(dir string) {
		if !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "!") {
			continue
		}
		if strings.Contains(pattern, "**") {
			for _, dir := range recursiveMemberDirs(wsRoot, patterns, pattern) {
				add(dir)
			}
			continue
		}
		pattern = filepath.FromSlash(pattern)
		full := filepath.Join(wsRoot, pattern)
		if strings.ContainsAny(pattern, "*?[") {
			matches, _ := filepath.Glob(full)
			for _, match := range matches {
				add(match)
			}
			continue
		}
		add(full)
	}
	return dirs
}

// recursiveMemberDirs returns the directories under wsRoot, the root itself
// excepted, below the literal leading segments of pattern, that pattern matches (matchMemberPattern), that the whole list
// patterns still includes once its exclusions apply, and that hold a
// package.json. The walk enters no node_modules and no directory whose name
// starts with a dot, which no wildcard of the package manager matches either.
func recursiveMemberDirs(wsRoot string, patterns []string, pattern string) []string {
	glob, _ := memberPattern(pattern)
	// The walk starts below the pattern's literal leading segments, such as
	// packages for "packages/**": nothing outside them can match.
	start := wsRoot
	for _, segment := range strings.Split(glob, "/") {
		if !literalMemberPattern(segment) || segment == "" {
			break
		}
		start = filepath.Join(start, segment)
	}
	var dirs []string
	_ = filepath.WalkDir(start, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() || path == wsRoot {
			return nil
		}
		if entry.Name() == "node_modules" || strings.HasPrefix(entry.Name(), ".") {
			return filepath.SkipDir
		}
		rel, relErr := filepath.Rel(wsRoot, path)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !matchMemberPattern(glob, rel) || !pnpmListIncludes(patterns, rel) {
			return nil
		}
		if _, statErr := os.Stat(filepath.Join(path, "package.json")); statErr == nil {
			dirs = append(dirs, path)
		}
		return nil
	})
	return dirs
}

// workspaceMemberPatterns returns the member entries of the list the
// workspace's package manager reads, as workspaceMemberDirs selects it.
func workspaceMemberPatterns(wsRoot string) []string {
	fromPNPM := func() ([]string, bool) {
		data, err := os.ReadFile(pnpmWorkspaceFile(wsRoot))
		if err != nil {
			return nil, false
		}
		patterns, declared, _ := pnpmworkspace.Packages(string(data))
		return patterns, declared && len(patterns) > 0
	}
	fromManifest := func() ([]string, bool) {
		data, err := os.ReadFile(filepath.Join(wsRoot, "package.json"))
		if err != nil {
			return nil, false
		}
		var root struct {
			Workspaces json.RawMessage `json:"workspaces"`
		}
		if json.Unmarshal(data, &root) != nil || len(root.Workspaces) == 0 {
			return nil, false
		}
		patterns := parseWorkspacePatterns(root.Workspaces)
		return patterns, len(patterns) > 0
	}
	first, second := fromManifest, fromPNPM
	if manager, _ := detectPackageManager(wsRoot); manager.listsMembersInPNPMWorkspace() {
		first, second = fromPNPM, fromManifest
	}
	patterns, ok := first()
	if !ok {
		patterns, _ = second()
	}
	return patterns
}

// parseWorkspacePatterns extracts the member glob patterns from a "workspaces"
// value in either the array or object ({"packages": [...]}) form.
func parseWorkspacePatterns(raw json.RawMessage) []string {
	var arr []string
	if json.Unmarshal(raw, &arr) == nil {
		return arr
	}
	var obj struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.Packages
	}
	return nil
}

func scanPackageJSON(path string, seen map[string]bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}

	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return
	}

	for name := range pkg.Dependencies {
		if strings.HasPrefix(name, "@putnami/") {
			seen[name] = true
		}
	}
	for name := range pkg.DevDependencies {
		if strings.HasPrefix(name, "@putnami/") {
			seen[name] = true
		}
	}
}
