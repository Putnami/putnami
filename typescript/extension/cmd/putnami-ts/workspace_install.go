package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	wsproto "go.putnami.dev/protocol/workspace"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/registrycred"
	"go.putnami.dev/typescript/extension/internal/pnpmworkspace"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

func runWorkspaceInstall(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	force := ctx.Params.Bool("force", false)
	hosted := registrycred.OfflineDependencies()

	// The repository chooses the installer: its packageManager, else its root
	// lockfile, else Bun.
	manager, err := detectPackageManager(ctx.WorkspaceRoot)
	if err != nil {
		return "FAILED", nil, err
	}
	if hosted && manager.Name == managerRush {
		return "FAILED", nil, errHostedRush
	}

	// The job installs no package manager: it runs the bun the CLI resolved,
	// which the CLI provisions under the Putnami home when the host holds
	// none, or the npm, pnpm or yarn the repository puts on PATH.
	managerBin, err := resolveManagerBin(manager)
	if err != nil {
		return "FAILED", nil, err
	}

	// A hosted run installs the committed manifests as they are: it writes no
	// file the repository commits, and workspace-fetch downloaded for these.
	if !hosted {
		if err := shapeWorkspaceManifests(ctx, emit, manager, managerBin); err != nil {
			return "FAILED", nil, err
		}
	}

	// pnpm reports success when it leaves a member out of the workspace, and
	// refuses a catalog: dependency with no entry without naming the project,
	// so check both once the manifests are shaped. A hosted run installs the
	// committed manifests the local install already checked.
	if !hosted && manager.Name == managerPNPM && len(ctx.WorkspaceProjects) > 0 {
		if err := checkPNPMMembersInstallable(ctx.WorkspaceRoot, typeScriptMembers(ctx.WorkspaceRoot, ctx.WorkspaceProjects)); err != nil {
			return "FAILED", nil, err
		}
	}

	// A project that joins a Bun workspace with its own pnpm, npm or Yarn
	// lockfile keeps the versions it resolved: bun install, which reads only
	// the root bun.lock, would resolve the member afresh from its ranges.
	if !hosted && manager.Name == managerBun {
		if err := seedBunLockFromMembers(ctx, emit, managerBin); err != nil {
			emit.Log("warn", "failed to seed bun.lock from the members' lockfiles: "+err.Error())
		}
	}

	// Refresh the user's credential for the private registries the scope
	// lines name, before the manager goes and reads from them. A hosted run
	// installs from the cache workspace-fetch filled, and a credential file in
	// the user's home is what a lifecycle script could read.
	if !hosted {
		refreshPutnamiNpmCredential(ctx, emit)
	}

	if force && manager.Name == managerYarn && manager.Berry {
		emit.Log("info", "yarn 2 and later have no forced reinstall: running a plain yarn install")
	}
	install := workspaceInstallInvocation(manager, force, hosted)
	label := manager.Name + " install"

	emit.PhaseStart("install")
	var opts []exec.Option
	if len(install.env) > 0 {
		opts = append(opts, exec.Env(install.env))
	}
	result, err := runBunWithin(context.Background(), label, managerBin, install.args, ctx.WorkspaceRoot, bunNetworkTimeout, opts...)
	if err != nil {
		emit.PhaseEnd("install", "failed")
		return "FAILED", nil, err
	}

	if !result.Success {
		emit.PhaseEnd("install", "failed")
		reportRegistryRefusal(emit, result.Stderr)
		emit.Log("error", label+" failed: "+managerFailureOutput(result))
		return "FAILED", nil, nil
	}

	// A successful pnpm install can leave a declared package unlinked
	// (unresolvedPNPMPackages): resolve once more, only then, and fail when one
	// still has no folder. A hosted run installs a lockfile it may not
	// change.
	if manager.Name == managerPNPM {
		members := typeScriptMembers(ctx.WorkspaceRoot, ctx.WorkspaceProjects)
		unresolved := unresolvedPNPMPackages(ctx.WorkspaceRoot, members)
		if len(unresolved) > 0 && !hosted {
			emit.Log("info", "pnpm left packages without a folder, so its lockfile is resolved again: "+describeUnresolved(unresolved))
			args := append(slices.Clone(install.args), pnpmResolveAgain...)
			result, err = runBunWithin(context.Background(), label, managerBin, args, ctx.WorkspaceRoot, bunNetworkTimeout, opts...)
			if err != nil {
				emit.PhaseEnd("install", "failed")
				return "FAILED", nil, err
			}
			if !result.Success {
				emit.PhaseEnd("install", "failed")
				reportRegistryRefusal(emit, result.Stderr)
				emit.Log("error", label+" failed: "+managerFailureOutput(result))
				return "FAILED", nil, nil
			}
			unresolved = unresolvedPNPMPackages(ctx.WorkspaceRoot, members)
		}
		if len(unresolved) > 0 {
			emit.PhaseEnd("install", "failed")
			fix := "run `pnpm install --fix-lockfile`"
			if hosted {
				fix = "run `putnami install` in a checkout and commit pnpm-lock.yaml"
			}
			return "FAILED", nil, fmt.Errorf("pnpm reported success and left packages without a folder: %s: %s",
				describeUnresolved(unresolved), fix)
		}

	}

	emit.PhaseEnd("install", "success")
	emit.Log("info", "Workspace dependencies installed with "+manager.label())
	if skew := putnamiReleaseSkew(ctx.WorkspaceRoot); skew != "" {
		emit.Diagnostic("warning", skew, "", 0)
	}

	return "OK", nil, nil
}

// workspaceInstallArgs is the `bun install` argv. On a hosted run bun installs
// the committed bun.lock unchanged from the cache workspace-fetch filled:
// --frozen-lockfile fails instead of resolving anything the lock does not
// hold. Bun 1.4 has no offline mode and accepts an unknown flag such as
// `--offline` without effect, so the complete cache is what keeps the install
// off the registry; a package missing from it fails on a private registry for
// want of a credential.
func workspaceInstallArgs(force, hosted bool) []string {
	args := []string{"install"}
	if hosted {
		args = append(args, "--frozen-lockfile")
	}
	if force {
		args = append(args, "--force")
	}
	return args
}

// shapeWorkspaceManifests brings every workspace file the package manager
// reads to the state an install uses: the extension's devDependencies, the
// member list, the catalog entries, the packageManager declaration of a Bun
// workspace, tsconfig.json, biome.json and the .npmrc scope lines. Each step
// writes only what is missing or stale, and a configuration file or
// devDependency only when a member runs a job that reads it, so a second call
// rewrites nothing. A
// Rush repository gets no root package.json, and only the files the tasks
// read. A
// failure to create the root package.json, to list the members or to
// materialize biome.json is returned; the other steps log a warning and
// continue. managerBin is the executable of manager.
func shapeWorkspaceManifests(ctx *pctx.Context, emit *jsonl.Emitter, manager packageManager, managerBin string) error {
	// Rush reads no root package.json: it installs the projects rush.json
	// lists, and a root manifest would be one more package for the npm that
	// install-run-rush.js runs. Only the files the tasks read are shaped.
	if manager.Name != managerRush {
		if err := shapeRootPackageManifest(ctx, emit, manager, managerBin); err != nil {
			return err
		}
	}

	// Ensure workspace tsconfig.json exists.
	if err := ensureWorkspaceTsConfig(ctx, emit); err != nil {
		emit.Log("warn", "failed to ensure workspace tsconfig.json: "+err.Error())
	}

	// Materialize the formatter rules owned by this resolved extension with the
	// workspace-root role, so every project observes one stable configuration.
	if err := ensureWorkspaceBiomeConfig(ctx, emit); err != nil {
		return err
	}

	// Ensure workspace .npmrc maps every declared scope to its registry.
	if err := ensureWorkspaceNpmrc(ctx, emit); err != nil {
		emit.Log("warn", "failed to ensure workspace .npmrc: "+err.Error())
	}
	return nil
}

// shapeRootPackageManifest brings the root package.json, and the
// pnpm-workspace.yaml of pnpm, to the state an install uses: the extension's
// devDependencies, the member list, the catalog entries and the packageManager
// declaration of a Bun workspace.
func shapeRootPackageManifest(ctx *pctx.Context, emit *jsonl.Emitter, manager packageManager, managerBin string) error {
	// Create the root package.json when it is missing, so every step below
	// finds the file it shapes. A workspace with a TypeScript install has
	// asked for it.
	if err := ensureRootManifest(ctx, emit, manager); err != nil {
		return err
	}

	// Ensure workspace devDependencies declared by this extension are present.
	if err := ensureWorkspaceDevDeps(ctx, emit); err != nil {
		emit.Log("warn", "failed to ensure workspace devDependencies: "+err.Error())
	}

	// List every member where the manager reads them before it installs, so
	// a project created since the last `projects sync` is installed too. The
	// catalog seeding below reads the members from the same list.
	if err := ensureWorkspaceMembership(ctx, emit, manager); err != nil {
		return err
	}

	// Seed catalog entries for any catalog:-referenced @putnami/* package so a
	// freshly scaffolded catalog-first workspace installs before its first
	// `putnami upgrade --deps`. A seed on a channel the caller chose fails the
	// install when it fails.
	if err := ensureWorkspaceCatalog(ctx, emit, manager); err != nil {
		if catalogSeedChannel(ctx) != defaultCatalogSeedChannel {
			return fmt.Errorf("seed the workspace catalog: %w", err)
		}
		emit.Log("warn", "failed to ensure workspace catalog: "+err.Error())
	}

	// Skip the install scripts the toolchain makes useless, which a strict
	// pnpm install would otherwise stop on.
	if manager.Name == managerPNPM {
		if err := ensurePNPMSkippedBuilds(ctx, emit); err != nil {
			return fmt.Errorf("write the pnpm build policy: %w", err)
		}
	}

	// Declare the bun a Bun workspace installs with, so the lock written after
	// the installers pins the bun the task runtime probes. A workspace on
	// another manager already declares it, or names it by its lockfile.
	if manager.Name == managerBun {
		if err := ensureWorkspacePackageManager(ctx, emit, managerBin); err != nil {
			emit.Log("warn", "failed to declare the workspace packageManager: "+err.Error())
		}
	}
	return nil
}

// ensureRootManifest writes the root package.json, as a private package named
// after the workspace with an empty member list, when the file is missing. The
// name is the workspace name of the job context, which core read from
// putnami.workspace.json, else the root directory's name. A pnpm workspace
// lists its members in pnpm-workspace.yaml, so its manifest has no workspaces.
// An existing file is never touched, so a second call rewrites nothing. The
// membership step fills the list.
func ensureRootManifest(ctx *pctx.Context, emit *jsonl.Emitter, manager packageManager) error {
	pkgPath := filepath.Join(ctx.WorkspaceRoot, "package.json")
	if _, err := os.Stat(pkgPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat package.json: %w", err)
	}
	pkg, order, err := newRootManifest(ctx, manager)
	if err != nil {
		return err
	}
	if err := writeRootManifest(pkgPath, pkg, order); err != nil {
		return err
	}
	emit.Log("info", "created package.json for the workspace "+string(pkg["name"]))
	return nil
}

// newRootManifest is the root package.json ensureRootManifest writes: a
// private package named after the workspace, with an empty member list unless
// manager lists its members in pnpm-workspace.yaml.
func newRootManifest(ctx *pctx.Context, manager packageManager) (map[string]json.RawMessage, []string, error) {
	name, err := marshalManifestValue(workspaceManifestName(ctx))
	if err != nil {
		return nil, nil, fmt.Errorf("marshal the workspace name: %w", err)
	}
	pkg := map[string]json.RawMessage{
		"name":    name,
		"private": json.RawMessage("true"),
	}
	order := []string{"name", "private"}
	if !manager.listsMembersInPNPMWorkspace() {
		pkg["workspaces"] = json.RawMessage("[]")
		order = append(order, "workspaces")
	}
	return pkg, order, nil
}

// workspaceManifestName is the workspace name of the job context, else the
// name of the workspace root directory.
func workspaceManifestName(ctx *pctx.Context) string {
	if ctx.Workspace.Name != "" {
		return ctx.Workspace.Name
	}
	return filepath.Base(ctx.WorkspaceRoot)
}

// ensureWorkspaceMembership writes the complete workspace membership in the
// job context where manager reads it, with the workspace-sync task's own code,
// so it writes the list `projects sync` writes. A context without the
// membership leaves the files alone: an unknown membership never rewrites the
// list. An unchanged list is not rewritten.
func ensureWorkspaceMembership(ctx *pctx.Context, emit *jsonl.Emitter, manager packageManager) error {
	if len(ctx.WorkspaceProjects) == 0 {
		return nil
	}
	change, err := syncWorkspaceMembers(ctx.WorkspaceRoot, manager, typeScriptMembers(ctx.WorkspaceRoot, ctx.WorkspaceProjects), false)
	if err != nil {
		return fmt.Errorf("write the workspace members: %w", err)
	}
	if change != nil {
		emit.Log("info", fmt.Sprintf("%s: %s %s → %s", change.Path, change.Field, change.Before, change.After))
	}
	return nil
}

// bunVersionTimeout bounds the `bun --version` probe that names the bun a
// workspace declares.
const bunVersionTimeout = 30 * time.Second

// ensureWorkspacePackageManager declares bunBin as the workspace root
// package.json's packageManager, as bun@<version>, when that manifest exists
// and declares none. The CLI pins the lock's bun toolchain from this field, and
// the task runtime runs only with a bun whose version equals that pin. An
// existing declaration is never changed, the root manifest keeps its key
// order, and a bun whose version is not a plain release (a canary build) is
// not declared, since no published release carries that version.
func ensureWorkspacePackageManager(ctx *pctx.Context, emit *jsonl.Emitter, bunBin string) error {
	pkgPath := filepath.Join(ctx.WorkspaceRoot, "package.json")
	if _, err := os.Stat(pkgPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat package.json: %w", err)
	}
	pkg, order, err := readRootManifest(pkgPath)
	if err != nil {
		return err
	}
	if _, declared := pkg["packageManager"]; declared {
		return nil
	}
	version, err := bunVersion(bunBin, ctx.WorkspaceRoot)
	if err != nil {
		return err
	}
	if !isPlainReleaseVersion(version) {
		emit.Log("warn", fmt.Sprintf("bun %q is not a release version: package.json declares no packageManager, so the lock pins no bun", version))
		return nil
	}
	declaration, err := marshalManifestValue("bun@" + version)
	if err != nil {
		return fmt.Errorf("marshal packageManager: %w", err)
	}
	pkg["packageManager"] = declaration
	if err := writeRootManifest(pkgPath, pkg, order); err != nil {
		return err
	}
	emit.Log("info", "declared packageManager bun@"+version+" in package.json")
	return nil
}

// isPlainReleaseVersion reports whether version is MAJOR.MINOR.PATCH with
// decimal parts and no prerelease or build suffix.
func isPlainReleaseVersion(version string) bool {
	return toolchain.IsPlainBunRelease(version)
}

// ensureWorkspaceDevDeps reads workspaceDevDependencies from the extension
// manifest and adds to the workspace root package.json each missing entry a
// member needs (devDependencyNeeds), in sorted order when the existing
// entries are sorted.
func ensureWorkspaceDevDeps(ctx *pctx.Context, emit *jsonl.Emitter) error {
	// Read extension manifest.
	manifestPath := filepath.Join(ctx.Extension.Root, "putnami.extension.json")
	manifestData, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}

	var manifest struct {
		WorkspaceDevDeps map[string]string `json:"workspaceDevDependencies"`
	}
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}

	if len(manifest.WorkspaceDevDeps) == 0 {
		return nil
	}

	// Read workspace package.json, which ensureRootManifest has created, with
	// the order of its top-level keys.
	pkgPath := filepath.Join(ctx.WorkspaceRoot, "package.json")
	if _, err := os.Stat(pkgPath); err != nil {
		return fmt.Errorf("read package.json: %w", err)
	}
	pkg, order, err := readRootManifest(pkgPath)
	if err != nil {
		return err
	}

	// Parse existing devDependencies, with the order of their keys.
	devDeps := make(map[string]json.RawMessage)
	var devOrder []string
	if raw, ok := pkg["devDependencies"]; ok {
		if err := json.Unmarshal(raw, &devDeps); err != nil {
			return fmt.Errorf("parse devDependencies: %w", err)
		}
		if devOrder, err = topLevelKeyOrder(raw); err != nil {
			return fmt.Errorf("parse devDependencies key order: %w", err)
		}
	}

	// Add each missing dependency a member needs: where it sorts among the
	// existing ones when they are sorted, else after them, in name order.
	need := devDependencyNeeds(ctx)
	var added []string
	for name := range manifest.WorkspaceDevDeps {
		if _, exists := devDeps[name]; !exists && need.needs(name) {
			added = append(added, name)
		}
	}
	if len(added) == 0 {
		return nil
	}
	sort.Strings(added)
	devOrder = manifestKeyOrder(devDeps, devOrder)
	for _, name := range added {
		version, err := marshalManifestValue(manifest.WorkspaceDevDeps[name])
		if err != nil {
			return fmt.Errorf("marshal devDependency %s: %w", name, err)
		}
		devDeps[name] = version
		emit.Log("info", "adding workspace devDependency: "+name+"@"+manifest.WorkspaceDevDeps[name])
	}
	devOrder = pnpmworkspace.InsertSorted(devOrder, added)

	// Write back devDependencies; the root manifest and the devDependencies
	// keep the key order they were read in.
	devDepsJSON, err := marshalManifestValue(orderedRawObject{keys: manifestKeyOrder(devDeps, devOrder), values: devDeps})
	if err != nil {
		return fmt.Errorf("marshal devDependencies: %w", err)
	}
	pkg["devDependencies"] = devDepsJSON
	return writeRootManifest(pkgPath, pkg, order)
}

// ensureWorkspaceNpmrc renders the workspace .npmrc scope lines from the
// workspace `registries.npm.scopes` declaration — one `@<scope>:registry=<url>`
// line per declared scope.
//
// The declaration is the source of truth, so a scope line that points somewhere
// else is REPLACED rather than left alone: the workspace document is where a
// mirror is selected now, and a stale generated line silently sending installs
// to the previous registry is exactly the drift this section exists to remove.
// Lines the declaration says nothing about — a credential line, another scope,
// a bun setting — are preserved verbatim, in place.
func ensureWorkspaceNpmrc(ctx *pctx.Context, emit *jsonl.Emitter) error {
	declared, err := npmRegistriesFrom(ctx.Params)
	if err != nil {
		return err
	}
	scopes := declared.scopeNames()
	if len(scopes) == 0 {
		return nil
	}

	npmrcPath := filepath.Join(ctx.WorkspaceRoot, ".npmrc")
	existing, err := os.ReadFile(npmrcPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read .npmrc: %w", err)
	}

	updated, changed := applyNpmrcScopeLines(existing, declared, scopes)
	if !changed {
		return nil
	}
	if err := os.WriteFile(npmrcPath, updated, 0644); err != nil {
		return fmt.Errorf("write .npmrc: %w", err)
	}
	for _, scope := range scopes {
		emit.Log("info", "configured "+scope+" scope in workspace .npmrc → "+declared.Scopes[scope])
	}
	return nil
}

// applyNpmrcScopeLines rewrites the managed scope lines of an .npmrc, in place
// where one already exists and appended in declared order otherwise, and
// reports whether anything moved.
func applyNpmrcScopeLines(existing []byte, declared npmRegistries, scopes []string) ([]byte, bool) {
	wanted := make(map[string]string, len(scopes))
	for _, scope := range scopes {
		wanted[npmScopeRegistryPrefix(scope)] = npmScopeRegistryLine(scope, declared.Scopes[scope])
	}

	var lines [][]byte
	if len(existing) > 0 {
		lines = bytes.Split(existing, []byte{'\n'})
		// Match line-oriented file semantics: a final newline terminates the
		// preceding line; it does not introduce another empty line.
		if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
			lines = lines[:len(lines)-1]
		}
	}

	var out [][]byte
	written := make(map[string]bool, len(wanted))
	changed := false
	for _, line := range lines {
		prefix := managedScopePrefix(strings.TrimSpace(string(line)), wanted)
		if prefix == "" {
			out = append(out, append([]byte(nil), line...))
			continue
		}
		if written[prefix] {
			// A second line for the same scope is a duplicate the generator
			// left behind; one declaration yields exactly one line.
			changed = true
			continue
		}
		written[prefix] = true
		if string(line) != wanted[prefix] {
			changed = true
		}
		out = append(out, []byte(wanted[prefix]))
	}
	for _, scope := range scopes {
		prefix := npmScopeRegistryPrefix(scope)
		if written[prefix] {
			continue
		}
		changed = true
		out = append(out, []byte(wanted[prefix]))
	}

	var buf bytes.Buffer
	for _, line := range out {
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), changed
}

// managedScopePrefix returns the managed prefix a line carries, or "" when the
// line is none of this extension's business.
func managedScopePrefix(line string, wanted map[string]string) string {
	for prefix := range wanted {
		if strings.HasPrefix(line, prefix) {
			return prefix
		}
	}
	return ""
}

// ensureWorkspaceTsConfig writes a workspace tsconfig.json that holds the
// compiler options of the extension's default config when none exists and a
// member reads it (devDependencyNeed.needsRootTSConfig). The file extends
// nothing under .putnami, which Git ignores: a fresh clone type-checks after
// its package manager's install alone. A root file that only extends the
// extension's config under .putnami, as earlier installs wrote it, is
// rewritten the same way; any other existing file is kept.
func ensureWorkspaceTsConfig(ctx *pctx.Context, emit *jsonl.Emitter) error {
	tsconfigPath := filepath.Join(ctx.WorkspaceRoot, "tsconfig.json")
	existing, err := os.ReadFile(tsconfigPath)
	switch {
	case err == nil:
		if !extendsOnlyUnderPutnamiDir(ctx.WorkspaceRoot, existing) {
			return nil
		}
	case !os.IsNotExist(err):
		return fmt.Errorf("read tsconfig.json: %w", err)
	}
	if !devDependencyNeeds(ctx).needsRootTSConfig() {
		return nil
	}

	shipped, err := os.ReadFile(filepath.Join(ctx.Extension.Root, "config", "tsconfig.json"))
	if err != nil {
		return fmt.Errorf("read extension tsconfig.json: %w", err)
	}
	content, err := workspaceTsConfig(shipped)
	if err != nil {
		return fmt.Errorf("parse extension tsconfig.json: %w", err)
	}
	if err := os.WriteFile(tsconfigPath, content, 0644); err != nil {
		return fmt.Errorf("write tsconfig.json: %w", err)
	}

	if existing != nil {
		emit.Log("info", "rewrote workspace tsconfig.json with the extension defaults, which no longer extends a file under .putnami")
	} else {
		emit.Log("info", "created workspace tsconfig.json from extension defaults")
	}
	return nil
}

// workspaceTsConfigDroppedKeys are the members of the extension's default
// config that hold paths relative to the file itself: at the workspace root
// they would widen a project's sources to the whole workspace, so the root
// file leaves them to each project's own tsconfig.
var workspaceTsConfigDroppedKeys = []string{`"rootDir":`, `"include":`, `"exclude":`}

// workspaceTsConfig renders the extension's default config as the workspace
// root's: the same file, in its own layout, without the path members
// (workspaceTsConfigDroppedKeys). Each of those sits on one line of the
// shipped file; a comma left before a closing brace is removed.
func workspaceTsConfig(shipped []byte) ([]byte, error) {
	lines := strings.Split(string(shipped), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if slices.ContainsFunc(workspaceTsConfigDroppedKeys, func(key string) bool { return strings.HasPrefix(trimmed, key) }) {
			continue
		}
		kept = append(kept, line)
	}
	for i := range kept {
		next := nextNonBlank(kept, i+1)
		if next != "" && (next[0] == '}' || next[0] == ']') {
			kept[i] = strings.TrimSuffix(strings.TrimRight(kept[i], " \t"), ",")
		}
	}
	content := []byte(strings.Join(kept, "\n"))
	if !json.Valid(content) {
		return nil, fmt.Errorf("the rendered root tsconfig.json is not valid JSON")
	}
	return content, nil
}

// nextNonBlank returns the trimmed first non-blank line of lines from index
// from on, or "" when there is none.
func nextNonBlank(lines []string, from int) string {
	for _, line := range lines[from:] {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// extendsOnlyUnderPutnamiDir reports whether a root tsconfig.json holds
// nothing but an extends of a file under the workspace's .putnami directory,
// as the install wrote it before the root file held the options itself.
func extendsOnlyUnderPutnamiDir(root string, data []byte) bool {
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil || len(config) != 1 {
		return false
	}
	extends, ok := config["extends"].(string)
	if !ok || filepath.IsAbs(extends) {
		return false
	}
	rel, err := filepath.Rel(filepath.Join(root, ".putnami"), filepath.Join(root, filepath.FromSlash(extends)))
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..")
}

// codeBiomeConfigShadowed is the diagnostic code of the warning that a root
// biome.json hides the root biome.jsonc beside it.
const codeBiomeConfigShadowed = "typescript.biome_config_shadowed"

// ensureWorkspaceBiomeConfig projects the extension-owned nested default into
// a workspace-root configuration when a member lints with Biome
// (devDependencyNeed.needsBiomeConfig). A workspace-authored configuration,
// biome.json or biome.jsonc, is always preserved and gets no second file
// beside it, and a workspace whose lints run another tool gets none: a tool
// such as ultracite picks its linter from the first configuration it finds.
//
// A root that holds both files reads the biome.json alone, as Biome does: the
// install then warns, since an earlier install wrote a biome.json beside a
// biome.jsonc, which still hides it.
func ensureWorkspaceBiomeConfig(ctx *pctx.Context, emit *jsonl.Emitter) error {
	workspaceConfig := filepath.Join(ctx.WorkspaceRoot, "biome.json")
	var present []string
	for _, name := range toolchain.BiomeConfigNames {
		if _, err := os.Stat(filepath.Join(ctx.WorkspaceRoot, name)); err == nil {
			present = append(present, name)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat workspace %s: %w", name, err)
		}
	}
	if len(present) == len(toolchain.BiomeConfigNames) {
		emit.DiagnosticWithCode("warning", "the workspace root holds both biome.json and biome.jsonc: Biome and the lint read biome.json and ignore biome.jsonc. "+
			"An earlier install wrote a biome.json beside a biome.jsonc; remove the file whose rules you do not use", "biome.json", 0, 0, codeBiomeConfigShadowed)
	}
	if len(present) > 0 {
		return nil
	}
	if !devDependencyNeeds(ctx).needsBiomeConfig() {
		return nil
	}
	extensionConfig := filepath.Join(ctx.Extension.Root, "config", "biome.json")
	content, err := os.ReadFile(extensionConfig)
	if err != nil {
		return fmt.Errorf("read extension biome.json: %w", err)
	}
	workspaceContent, err := workspaceBiomeConfig(content)
	if err != nil {
		return fmt.Errorf("parse extension biome.json: %w", err)
	}
	if err := os.WriteFile(workspaceConfig, workspaceContent, 0644); err != nil {
		return fmt.Errorf("write workspace biome.json: %w", err)
	}
	emit.Log("info", "created workspace biome.json from extension defaults")
	return nil
}

// workspaceBiomeConfig keeps the resolved extension's formatter and lint rules
// intact while changing only the role of the config. The shipped default is a
// nested fallback and therefore declares root:false; the materialized file is
// the workspace root and must declare root:true. It is rendered in the
// shipped file's own layout, which Biome formats: every other byte stays the
// shipped one, so the workspace's own Biome check passes it unchanged.
func workspaceBiomeConfig(extensionContent []byte) ([]byte, error) {
	var config map[string]json.RawMessage
	if err := json.Unmarshal(extensionContent, &config); err != nil {
		return nil, err
	}
	if config == nil {
		return nil, fmt.Errorf("configuration must be a JSON object")
	}
	config["root"] = json.RawMessage("true")
	return wsproto.RenderConfigFile(config, extensionContent)
}

// defaultCatalogSeedChannel is the channel a catalog seed reads when the
// caller chose none.
const defaultCatalogSeedChannel = "latest"

// catalogSeedChannel is the channel the caller chose for this install through
// the putnami-channel job option, the option deps-upgrade reads its channel
// from. `putnami init` sets it when it resolves on a channel other than
// latest. Absent, empty and stable all read latest.
func catalogSeedChannel(ctx *pctx.Context) string {
	channel := strings.TrimSpace(ctx.Params.String("putnami-channel", "putnamiChannel"))
	if channel == "" || channel == "stable" {
		return defaultCatalogSeedChannel
	}
	return channel
}

// ensureWorkspaceCatalog seeds the workspace catalog with any @putnami/* package
// that a member references through the "catalog:" protocol but that is missing
// from the referenced catalog: in the root package.json for Bun, and in
// pnpm-workspace.yaml for pnpm (ensurePNPMWorkspaceCatalog). Both fail the
// install when a catalog dependency has no catalog entry, so this keeps freshly
// scaffolded catalog-first packages installable before the first `putnami
// upgrade --deps`. npm and Yarn read no catalog and get no seed. Existing
// catalog entries (including non-Putnami ones such as react) are never touched.
//
// On latest, a missing entry is seeded with the "latest" dist-tag; deps-upgrade
// later pins it to the resolved release. On any other channel
// (catalogSeedChannel), a missing entry is seeded with the exact version the
// channel's dist-tag names for that package on the registry the workspace
// declares, never with the channel name: the workspace then installs that
// release and follows no channel. A package the channel does not name fails
// the seed, and nothing is written; the seed never reads latest instead.
func ensureWorkspaceCatalog(ctx *pctx.Context, emit *jsonl.Emitter, manager packageManager) error {
	if !manager.readsCatalogs() {
		return nil
	}
	refs := collectCatalogPutnamiRefs(ctx.WorkspaceRoot)
	if len(refs) == 0 {
		return nil
	}
	if manager.Name == managerPNPM {
		return ensurePNPMWorkspaceCatalog(ctx, emit, refs)
	}

	pkgPath := filepath.Join(ctx.WorkspaceRoot, "package.json")
	pkg, order, err := readRootManifest(pkgPath)
	if err != nil {
		return err
	}
	cats := parseCatalogModel(pkg)

	var missing []catalogPutnamiRef
	for _, ref := range refs {
		if _, ok := cats.lookupIn(ref.catalog, ref.name); !ok {
			missing = append(missing, ref)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	channel := catalogSeedChannel(ctx)
	seeds, err := catalogSeedVersions(ctx, emit, missing, channel)
	if err != nil {
		return err
	}

	added := make([]string, 0, len(missing))
	for _, ref := range missing {
		cats.addToCatalog(ref.catalog, ref.name, seeds[ref.name])
		added = append(added, ref.label()+"@"+seeds[ref.name])
	}
	sort.Strings(added)
	for _, entry := range added {
		emit.Log("info", "seeding workspace catalog entry: "+entry)
	}
	if err := cats.writeBack(pkg); err != nil {
		return err
	}
	return writeRootManifest(pkgPath, pkg, order)
}

// catalogSeedVersions returns the catalog entry to seed for each missing
// package: the "latest" dist-tag on latest, and on any other channel the exact
// version the channel's dist-tag names for the package
// (resolvePutnamiNPMVersion). The channel lookup reads the registry before the
// install refreshes the user's credential, so it refreshes it first, as
// deps-upgrade does before its own lookup.
func catalogSeedVersions(ctx *pctx.Context, emit *jsonl.Emitter, missing []catalogPutnamiRef, channel string) (map[string]string, error) {
	seeds := make(map[string]string, len(missing))
	if channel == defaultCatalogSeedChannel {
		for _, ref := range missing {
			seeds[ref.name] = defaultCatalogSeedChannel
		}
		return seeds, nil
	}

	declared, err := npmRegistriesFrom(ctx.Params)
	if err != nil {
		return nil, err
	}
	refreshPutnamiNpmCredential(ctx, emit)
	for _, ref := range missing {
		if _, ok := seeds[ref.name]; ok {
			continue
		}
		version, err := resolvePutnamiNPMVersion(context.Background(), ctx.WorkspaceRoot, declared, ref.name, channel)
		if err != nil {
			reportRegistryRefusal(emit, err.Error())
			return nil, err
		}
		seeds[ref.name] = version
	}
	return seeds, nil
}

type catalogPutnamiRef struct {
	name    string
	catalog string
}

func (r catalogPutnamiRef) key() string {
	return r.catalog + "\x00" + r.name
}

func (r catalogPutnamiRef) label() string {
	if r.catalog == "" {
		return r.name
	}
	return r.name + " (catalog:" + r.catalog + ")"
}

// collectCatalogPutnamiRefs returns the sorted set of @putnami/* package names
// that workspace members reference through the "catalog:" protocol, preserving
// the selected catalog for named refs such as "catalog:framework".
func collectCatalogPutnamiRefs(wsRoot string) []catalogPutnamiRef {
	seen := make(map[string]catalogPutnamiRef)
	for _, dir := range workspaceMemberDirs(wsRoot) {
		if strings.Contains(dir, "node_modules") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err != nil {
			continue
		}
		var pkg struct {
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if json.Unmarshal(data, &pkg) != nil {
			continue
		}
		for _, set := range []map[string]string{pkg.Dependencies, pkg.DevDependencies} {
			for name, spec := range set {
				catalogName, ok := catalogNameFromSpec(spec)
				if strings.HasPrefix(name, putnamiScopePrefix) && ok {
					ref := catalogPutnamiRef{name: name, catalog: catalogName}
					seen[ref.key()] = ref
				}
			}
		}
	}

	out := make([]catalogPutnamiRef, 0, len(seen))
	for _, ref := range seen {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].catalog != out[j].catalog {
			return out[i].catalog < out[j].catalog
		}
		return out[i].name < out[j].name
	})
	return out
}

func catalogNameFromSpec(spec string) (string, bool) {
	if !strings.HasPrefix(spec, catalogProtocol) {
		return "", false
	}
	return strings.TrimPrefix(spec, catalogProtocol), true
}

// pnpmReleaseAgeKey and pnpmReleaseAgeExcludeKey are the pnpm settings that
// refuse a package published less than a given age ago, and the packages
// exempt from that refusal.
const (
	pnpmReleaseAgeKey        = "minimumReleaseAge"
	pnpmReleaseAgeExcludeKey = "minimumReleaseAgeExclude"
)

// ensurePNPMWorkspaceCatalog seeds each missing reference of refs in
// pnpm-workspace.yaml, where pnpm reads its catalogs: the default `catalog` for
// a bare catalog: and `catalogs.<name>` for catalog:<name>. The seed is the one
// catalogSeedVersions picks for Bun. A seed on a channel other than latest
// also adds @putnami/* to minimumReleaseAgeExclude when the file sets a
// minimum release age. Every other line of the file is kept, and a file that
// holds every reference is not rewritten.
func ensurePNPMWorkspaceCatalog(ctx *pctx.Context, emit *jsonl.Emitter, refs []catalogPutnamiRef) error {
	path := pnpmWorkspaceFile(ctx.WorkspaceRoot)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", pnpmworkspace.File, err)
	}
	cats, err := pnpmworkspace.ReadCatalogs(string(data))
	if err != nil {
		return err
	}
	var missing []catalogPutnamiRef
	for _, ref := range refs {
		if _, ok := pnpmCatalog(cats, ref.catalog)[ref.name]; !ok {
			missing = append(missing, ref)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	channel := catalogSeedChannel(ctx)
	seeds, err := catalogSeedVersions(ctx, emit, missing, channel)
	if err != nil {
		return err
	}
	entries := make([]pnpmworkspace.Seed, 0, len(missing))
	added := make([]string, 0, len(missing))
	for _, ref := range missing {
		entries = append(entries, pnpmworkspace.Seed{Catalog: ref.catalog, Name: ref.name, Version: seeds[ref.name]})
		added = append(added, ref.label()+"@"+seeds[ref.name])
	}
	updated, err := pnpmworkspace.AddCatalogEntries(string(data), entries)
	if err != nil {
		return err
	}
	// A release of a channel other than latest is hours old, and pnpm refuses
	// a package younger than the workspace's minimum release age: the seed
	// excludes the @putnami scope from that gate, when the file sets one.
	if channel != defaultCatalogSeedChannel && (pnpmworkspace.Declares(updated, pnpmReleaseAgeKey) || pnpmworkspace.Declares(updated, pnpmReleaseAgeExcludeKey)) {
		excluded, changed, err := pnpmworkspace.AddListItem(updated, pnpmReleaseAgeExcludeKey, putnamiScopePrefix+"*")
		if err != nil {
			// The catalog entries still install: only the release-age exemption
			// is left to the repository.
			emit.Log("warn", "add "+putnamiScopePrefix+"* to "+pnpmReleaseAgeExcludeKey+" yourself: "+err.Error())
		} else if changed {
			updated = excluded
			emit.Log("info", "excluding "+putnamiScopePrefix+"* from the minimum release age in "+pnpmworkspace.File+": the "+channel+" channel publishes recent releases")
		}
	}
	sort.Strings(added)
	for _, entry := range added {
		emit.Log("info", "seeding "+pnpmworkspace.File+" catalog entry: "+entry)
	}
	if err := os.WriteFile(path, []byte(updated), 0644); err != nil {
		return fmt.Errorf("write %s: %w", pnpmworkspace.File, err)
	}
	return nil
}
