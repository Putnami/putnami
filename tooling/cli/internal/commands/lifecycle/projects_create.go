package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	extensionmodel "go.putnami.dev/cli/model/extension"
	protocolcli "go.putnami.dev/protocol/cli"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	"go.putnami.dev/tooling/cli/internal/commands/extensions"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/jobs/toolchain"
	"go.putnami.dev/tooling/cli/internal/jsonutil"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/template"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

type createFlags struct {
	template string
	path     string
	force    bool
	// channel is the release channel the create resolves on, "" for latest.
	// No argument sets it: ProjectsCreate resolves --channel before parsing,
	// and the create of init receives init's channel.
	channel string
}

// ProjectsCreate scaffolds a new project from an extension template, then runs
// the project-setup job of the project's extensions (setUpProject). It
// resolves on the workspace's channel (createChannel): the template
// install it falls back to, the project-setup job and the workspace installers
// read that channel. On a channel, it then runs the workspace installers, so
// the packages the new project adds, such as the catalog entries a TypeScript
// install seeds, resolve on that channel and not on the latest a later install
// reads; a failed install names the create to run again. env runs
// the job, and the workspace installers when a toolchain the job requires does
// not resolve and the lock pins it once the job's prepare stage wrote its
// source. When the toolchain pins phase or those installers fail and the setup
// still succeeds, the project is kept, and create exits non-zero naming the
// command that finishes the install, as `init --project` does. When the setup
// fails, the project is kept and create exits non-zero naming the create
// command to run again with --force.
func ProjectsCreate(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, env LifecycleEnv) error {
	channel, args, err := createChannel(wsRoot, args)
	if err != nil {
		return err
	}
	env.channel = channel
	if channel != "" {
		iox.Fprintf(os.Stdout, "  Channel: %s\n", channel)
	}
	created, err := createProjectFiles(ctx, wsRoot, cfg, args, env)
	if err != nil {
		return err
	}
	printNotAdopted(os.Stdout, ignoredConfigurationLines(ctx, wsRoot, []string{created.path}))
	// On a channel, the create to run again is the next step of a failed
	// install: a bare `putnami deps install` resolves on latest.
	retry := func() string {
		name, flags, _ := parseProjectsCreateArgs(args)
		flags.channel = channel
		return projectsCreateRetryCommand(name, flags, flags.path)
	}
	if channel != "" && created.installErr == nil {
		if installErr := DepsInstall(ctx, wsRoot, wsproto.Load(wsRoot), "", "", env); installErr != nil {
			return protocolcli.WithNext(
				fmt.Errorf("install workspace dependencies on %s after creating %s: %w%s", channel, created.name, installErr,
					starterRegistryHint(wsRoot, created.extension)),
				retry())
		}
	}
	if created.installErr != nil {
		// A failed toolchain pins phase names its own next step, which deps
		// install, which runs no such phase, cannot take.
		next := protocolcli.SuggestedNext(created.installErr)
		if next == "" && channel != "" {
			next = retry()
		}
		if next == "" {
			next = "putnami deps install"
		}
		return protocolcli.WithNext(
			fmt.Errorf("install workspace dependencies after creating %s: %w", created.name, created.installErr),
			next)
	}
	return nil
}

// canaryBuild matches the version of a canary build: a prerelease that carries
// the time and the commit it was built from, such as
// 0.8.0-20261222150103-bedf64841.
var canaryBuild = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+-[0-9]{14}-[0-9a-f]{7,40}$`)

// canaryChannel is the channel canary builds are published on.
const canaryChannel = "canary"

// createChannel is the channel a create resolves on, "" for latest, and args
// without the channel flag. --channel and PUTNAMI_CHANNEL choose it. Without
// them it is canary when the lock pins an extension at a canary build: the
// workspace records no channel, and a stable template would not match the
// extensions it is rendered beside. Otherwise it is the channel init would
// resolve on (ResolveChannelFlag).
func createChannel(wsRoot string, args []string) (string, []string, error) {
	channel, rest, err := ResolveChannelFlag(args)
	if err != nil {
		return "", nil, err
	}
	if len(rest) != len(args) || os.Getenv(initChannelEnv) != "" {
		return channel, rest, nil
	}
	lock, err := lockfile.ReadLockFile(wsRoot)
	if err != nil || lock == nil {
		return channel, rest, nil
	}
	for _, entry := range lock.Extensions {
		if canaryBuild.MatchString(entry.Version) {
			return canaryChannel, rest, nil
		}
	}
	return channel, rest, nil
}

// pinMissingToolchains runs the toolchain pins phase when a job of the
// template's extension extName, such as its member sync, its build or its
// tests, requires a toolchain that does not resolve, such as the Bun of the
// first TypeScript project. It then runs the workspace installers when it
// pinned one. A create on a channel runs the installers itself once the
// project is a member. It returns the failure of the pins or of the installers.
func pinMissingToolchains(ctx context.Context, wsRoot, extName string, env LifecycleEnv) error {
	ext := loadedExtension(ctx, wsRoot, wsproto.Load(wsRoot), extName)
	if ext == nil {
		return nil
	}
	unresolved, err := toolchain.UnresolvedRuntimeToolchainLocks(ctx, wsRoot, ext, slices.Collect(maps.Keys(ext.Jobs)), os.Environ())
	if err != nil {
		return fmt.Errorf("resolve the toolchains of %s: %w", extName, err)
	}
	if len(unresolved) == 0 {
		return nil
	}
	pins, err := resolveToolchainPins(ctx, wsRoot, env)
	if err != nil {
		return err
	}
	pinned := append(slices.Clone(pins.Added), pins.Changed...)
	if len(pinned) == 0 || env.channel != "" {
		return nil
	}
	slices.Sort(pinned)
	iox.Fprintf(env.out(), "  The workspace lock now pins %s; running the workspace installers…\n", strings.Join(pinned, ", "))
	return DepsInstall(shared.WithImplicitInstall(ctx), wsRoot, wsproto.Load(wsRoot), "", "", env)
}

// createInitProjectFiles is the create `putnami init --project` runs. A
// failure of the installers the setup ran, after which the project exists,
// returns as an initInstallError, which init reports as an install failure,
// not as a create to run again (initializeProject).
func createInitProjectFiles(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, env LifecycleEnv) error {
	return initCreateError(createProjectFiles(ctx, wsRoot, cfg, args, env))
}

// initCreateError is the error init's create returns for a create's result:
// the create's own failure, else the failure of the installers its setup ran,
// as an initInstallError, else nil.
func initCreateError(created createdProject, err error) error {
	if err != nil {
		return err
	}
	if created.installErr != nil {
		return initInstallError{err: created.installErr}
	}
	return nil
}

// initInstallError is the failure of the workspace installers that the setup
// of the project `putnami init --project` created ran. The project exists.
type initInstallError struct{ err error }

func (e initInstallError) Error() string { return e.err.Error() }
func (e initInstallError) Unwrap() error { return e.err }

// createdProject is a project createProjectFiles rendered and listed in the
// workspace config.
type createdProject struct {
	name string
	// path is the project's workspace-relative path.
	path string
	// extension is the extension of the template the project was created from.
	extension string
	// installErr is the failure of the lock step or the workspace installers
	// the setup ran to install a toolchain it needed, after which the setup
	// succeeded.
	installErr error
}

// createProjectFiles renders a template into a new project directory, lists
// the project and its extension in the workspace config, and runs the
// project-setup job of the project's extensions.
func createProjectFiles(ctx context.Context, wsRoot string, cfg *wsproto.Config, args []string, env LifecycleEnv) (createdProject, error) {
	name, flags, err := parseProjectsCreateArgs(args)
	if err != nil {
		return createdProject{}, err
	}
	flags.channel = env.channel

	// Discover templates
	projectPaths := discoverProjectPaths(wsRoot)

	templates, err := template.DiscoverTemplates(wsRoot, projectPaths)
	if err != nil {
		return createdProject{}, fmt.Errorf("discover templates: %w", err)
	}

	// Find the template
	foundTemplate := template.FindByName(templates, flags.template)

	// If not found locally, try installing it
	if foundTemplate == nil {
		iox.Fprintf(os.Stdout, "  Template %q not found locally, attempting install…\n", flags.template)
		// A create on a channel installs on that channel; any other create
		// installs as the workspace configures the template.
		if installErr := extensions.TemplatesInstall(ctx, wsRoot, cfg, []string{shared.ChannelArtifact(flags.template, env.channel)}, ""); installErr == nil {
			// Re-discover after install
			templates, _ = template.DiscoverTemplates(wsRoot, projectPaths)
			foundTemplate = template.FindByName(templates, flags.template)
		}
	}

	if foundTemplate == nil {
		iox.Fprintf(os.Stderr, "  Template %q not found.\n\n  Available templates:\n", flags.template)
		for _, tpl := range templates {
			iox.Fprintf(os.Stderr, "    %-25s %s\n", tpl.Name, tpl.Description)
		}
		return createdProject{}, cmderr.NotFoundf("template not found: %s", flags.template)
	}

	// Determine target path
	projectPath, err := resolveProjectPath(name, flags.path)
	if err != nil {
		return createdProject{}, err
	}
	targetDir := filepath.Join(wsRoot, projectPath)
	if _, err := os.Stat(targetDir); err == nil && !flags.force {
		return createdProject{}, fmt.Errorf("directory already exists: %s (use --force to overwrite)", targetDir)
	}

	// The template's extension runs the project-setup job: install it before
	// a file is written, so a failed install leaves no project behind.
	if err := installTemplateExtension(ctx, wsRoot, foundTemplate.Extension, env); err != nil {
		return createdProject{}, protocolcli.WithNext(
			fmt.Errorf("install extension %s, which the template %s needs: %w", foundTemplate.Extension, flags.template, err),
			"putnami extensions install "+shared.ChannelArtifact(foundTemplate.Extension, env.channel))
	}

	// Compute template variables
	vars := template.RenderVars{
		ProjectName:           name,
		ProjectPath:           projectPath,
		ProjectModule:         template.NormalizeProjectModule(name),
		PutnamiVersion:        "latest",
		WorkspaceRelativePath: workspaceRelativePath(projectPath),
	}
	// Copy template files
	if err := template.RenderDir(foundTemplate.Path, targetDir, vars); err != nil {
		return createdProject{}, fmt.Errorf("copy template: %w", err)
	}

	// Ensure the project's config lists the extension that provided the template.
	// Templates may omit this, but the job matcher requires it.
	if err := shared.EnsureProjectExtension(targetDir, foundTemplate.Extension); err != nil {
		return createdProject{}, fmt.Errorf("update project config: %w", err)
	}

	// Register the project in putnami.workspace.json
	if err := addProjectToWorkspaceConfig(wsRoot, projectPath); err != nil {
		iox.Fprintf(os.Stderr, "  Warning: could not update workspace config: %v\n", err)
	}

	// Ensure the workspace config lists the extension (needed for job matching)
	if err := ensureWorkspaceExtension(wsRoot, foundTemplate.Extension); err != nil {
		iox.Fprintf(os.Stderr, "  Warning: could not update workspace extensions: %v\n", err)
	}

	// The memoized workspace predates the project and the config writes above.
	// The jobs run from here on (project-setup, the workspace-install it may
	// need, and init's next install) must plan over the new project, or they
	// match nothing.
	workspace.InvalidateLoadCache(wsRoot)

	// The registries init declares for the template's language serve its
	// packages on every channel, where npmjs.org carries only promoted
	// releases: on a channel, a workspace that lacks one, such as an adopted
	// monorepo, gets it before the setup or an install resolves on it.
	if env.channel != "" {
		if err := declareStarterRegistries(wsRoot, foundTemplate.Extension); err != nil {
			return createdProject{}, err
		}
	}

	installErr, err := setUpProject(ctx, wsRoot, projectPath, env)
	if err == nil && installErr == nil {
		installErr = pinMissingToolchains(ctx, wsRoot, foundTemplate.Extension, env)
	}
	if err != nil {
		if installErr != nil {
			err = errors.Join(err, fmt.Errorf("install workspace dependencies: %w", installErr))
		}
		return createdProject{}, protocolcli.WithNext(fmt.Errorf("set up project %s: %w", name, err),
			projectsCreateRetryCommand(name, flags, projectPath))
	}
	created := createdProject{name: name, path: projectPath, extension: foundTemplate.Extension, installErr: installErr}

	// The sync task of the template's extension lists the new project where
	// its package manager reads the members, as an install does, so a `deps
	// add` that follows resolves its package in the workspace, never on a
	// registry. Like `projects sync`, that task may also align the package
	// names of other projects with their scope's namePattern. It runs after
	// the setup, which pins the toolchains of an extension that declares one.
	// The project exists by then: a failed sync, such as one whose toolchain
	// no lock pins yet, warns and names the install, which pins it and lists
	// the members.
	if err := syncCreatedProject(ctx, wsRoot, foundTemplate.Extension, env); err != nil {
		iox.Fprintf(os.Stderr, "  Warning: %s is not listed as a package manager member yet (%v); run putnami install\n", name, err)
	}

	iox.Fprintf(os.Stdout, "  Created project %s from template %s (%s)\n", name, flags.template, foundTemplate.Extension)
	iox.Fprintf(os.Stdout, "  Path: %s\n", targetDir)
	return created, nil
}

// syncCreatedProject runs the workspace sync task of the extension extName
// over the membership that now holds the created project, with the display of
// the create. It plans the task of no other extension: one whose language has
// no project yet, and so no toolchain pin, would fail the run. An extension
// that declares no sync task runs nothing.
func syncCreatedProject(ctx context.Context, wsRoot, extName string, env LifecycleEnv) error {
	cfg := wsproto.Load(wsRoot)
	adapters := discoverWorkspaceAdapters(ctx, wsRoot, cfg)
	if adapters.discoveryErr != nil {
		return adapters.discoveryErr
	}
	adapters.adapters = slices.DeleteFunc(adapters.adapters, func(a workspaceAdapter) bool {
		return a.ext == nil || a.ext.Name != extName
	})
	workspace.InvalidateLoadCache(wsRoot)
	var providers []*extensionmodel.ExtensionDescription
	for _, adapter := range adapters.adapters {
		providers = append(providers, adapter.ext)
	}
	for _, command := range adapters.syncCommands() {
		result, err := runWorkspaceJob(ctx, env, WorkspaceJobRequest{
			WorkspaceRoot: wsRoot,
			Config:        cfg,
			Job:           command,
			Providers:     providers,
			Display:       env.Display,
			OnAction:      env.OnAction,
		})
		if err != nil {
			return fmt.Errorf("%s: %w", command, err)
		}
		if result.Outcome == WorkspaceJobFailed {
			return fmt.Errorf("%s failed", command)
		}
	}
	return nil
}

func parseProjectsCreateArgs(args []string) (string, createFlags, error) {
	if len(args) < 1 {
		return "", createFlags{}, fmt.Errorf("usage: projects create <name> --template <template>")
	}

	name := args[0]
	flags := createFlags{}

	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--template":
			if i+1 < len(args) {
				flags.template = args[i+1]
				i++
			}
		case "--path":
			if i+1 < len(args) {
				flags.path = args[i+1]
				i++
			}
		case "--force":
			flags.force = true
		}
	}

	if flags.template == "" {
		return "", createFlags{}, cmderr.Usagef("--template flag is required")
	}

	return name, flags, nil
}

// declareStarterRegistries adds to the workspace config each registry entry
// the starter of extension declares and the workspace lacks, keeping every
// declared entry, and says what it added.
func declareStarterRegistries(wsRoot, extension string) error {
	for _, starter := range initStarters {
		if starter.packageName != extension {
			continue
		}
		missing := missingInitRegistries(wsproto.Load(wsRoot), starter)
		if len(missing) == 0 {
			return nil
		}
		if err := recordInitAdoption(wsRoot, extension, "", nil, false, nil, missing); err != nil {
			return fmt.Errorf("declare the registries of %s in %s: %w", extension, wsproto.WorkspaceConfigFilename, err)
		}
		for _, ecosystem := range sortedRegistryKeys(missing) {
			iox.Fprintf(os.Stdout, "  ✓ Declared registries.%s %s in %s\n", ecosystem, missing[ecosystem], wsproto.WorkspaceConfigFilename)
		}
		workspace.InvalidateLoadCache(wsRoot)
	}
	return nil
}

// starterRegistryHint names, for a failed install on a channel, each registry
// entry the starter of extension declares that the workspace declares
// otherwise: an entry is kept whole, never merged, so the person adds what the
// starter maps to it. "" when the workspace declares each one as the starter.
func starterRegistryHint(wsRoot, extension string) string {
	cfg := wsproto.Load(wsRoot)
	var hints []string
	for _, starter := range initStarters {
		if starter.packageName != extension {
			continue
		}
		for _, ecosystem := range sortedRegistryKeys(starter.registries) {
			declared, ok := cfg.Registries[ecosystem]
			if ok && compactJSON(declared) == compactJSON(starter.registries[ecosystem]) {
				continue
			}
			hints = append(hints, fmt.Sprintf("registries.%s keeps its own value, and %s installs from %s: add what it maps to %s, then create again",
				ecosystem, extension, compactJSON(starter.registries[ecosystem]), wsproto.WorkspaceConfigFilename))
		}
	}
	if len(hints) == 0 {
		return ""
	}
	return "; " + strings.Join(hints, "; ")
}

// compactJSON is raw without insignificant whitespace, or raw itself when it
// is not JSON.
func compactJSON(raw json.RawMessage) string {
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return string(raw)
	}
	return out.String()
}

// projectsCreateRetryCommand is the command that creates the project again,
// on the same channel, over the directory a failed create left behind.
func projectsCreateRetryCommand(name string, flags createFlags, projectPath string) string {
	flags.force = true
	return projectsCreateCommand(name, flags, projectPath)
}

// projectsCreateCommand is the create command flags describe.
func projectsCreateCommand(name string, flags createFlags, projectPath string) string {
	command := "putnami projects create " + name + " --template " + flags.template
	if flags.path != "" {
		command += " --path " + projectPath
	}
	if flags.channel != "" {
		command += " --channel " + flags.channel
	}
	if flags.force {
		command += " --force"
	}
	return command
}

func defaultProjectPath(name string) string {
	return strings.ReplaceAll(name, "@", "")
}

// resolveProjectPath returns the workspace-relative project path in slash form.
// The path is written to putnami.workspace.json and go.work, which every host
// of the workspace reads, so a --path typed on Windows records no backslash.
func resolveProjectPath(name, customPath string) (string, error) {
	if customPath == "" {
		return defaultProjectPath(name), nil
	}
	// On Windows, a path rooted without a drive (\apps\api) and a path relative
	// to a drive (C:api) are not absolute, and neither is inside the workspace.
	if filepath.IsAbs(customPath) || filepath.VolumeName(customPath) != "" || strings.HasPrefix(filepath.ToSlash(customPath), "/") {
		return "", fmt.Errorf("--path must be relative to the workspace")
	}

	projectPath := filepath.ToSlash(filepath.Clean(customPath))
	if projectPath == "." || projectPath == "" || projectPath == ".." || strings.HasPrefix(projectPath, "../") {
		return "", fmt.Errorf("--path must stay within the workspace")
	}
	return projectPath, nil
}

func workspaceRelativePath(projectPath string) string {
	depth := len(strings.Split(filepath.Clean(projectPath), string(filepath.Separator)))
	return strings.TrimRight(strings.Repeat("../", depth), "/")
}

// discoverProjectPaths returns the paths of all projects in the workspace.
func discoverProjectPaths(wsRoot string) []string {
	ws, _ := workspace.Load(wsRoot)
	if ws == nil {
		return nil
	}
	paths := make([]string, len(ws.Projects))
	for i, p := range ws.Projects {
		paths[i] = p.Path
	}
	return paths
}

// installTemplateExtension installs the extension extName on the create's
// channel when it does not load in the workspace: neither a project or a
// local entry of the workspace nor an installed registry extension, as
// before `putnami extensions install`. Swapped in tests.
var installTemplateExtension = func(ctx context.Context, wsRoot, extName string, env LifecycleEnv) error {
	cfg := wsproto.Load(wsRoot)
	if extensionLoads(ctx, wsRoot, cfg, extName) {
		return nil
	}
	iox.Fprintf(os.Stdout, "  → Adding extension %s, which the template needs…\n", extName)
	return installExtension(ctx, wsRoot, cfg, []string{shared.ChannelArtifact(extName, env.channel)}, "")
}

// extensionLoads reports whether discovery loads the extension extName in
// the workspace, once the lock-pinned extensions are restored.
func extensionLoads(ctx context.Context, wsRoot string, cfg *wsproto.Config, extName string) bool {
	return loadedExtension(ctx, wsRoot, cfg, extName) != nil
}

// loadedExtension is the extension extName as discovery loads it in the
// workspace, once the lock-pinned extensions are restored, or nil.
func loadedExtension(ctx context.Context, wsRoot string, cfg *wsproto.Config, extName string) *extensionmodel.ExtensionDescription {
	// A fresh worktree has not materialized the lock-pinned extensions yet.
	_ = EnsureArtifacts(ctx, wsRoot, cfg)
	discovered, err := extension.DiscoverExtensions(wsRoot, cfg, discoverProjectPaths(wsRoot))
	if err != nil {
		return nil
	}
	for _, ext := range discovered {
		if ext != nil && ext.Name == extName {
			return ext
		}
	}
	return nil
}

// ensureWorkspaceExtension adds an extension to the workspace config's extensions array if not already present,
// by its name or as a local entry whose manifest names it: a workspace that loads the extension from its source
// must not gain the published one beside it.
func ensureWorkspaceExtension(wsRoot, extName string) error {
	for _, declared := range extension.DeclaredExtensionNames(wsRoot, wsproto.Load(wsRoot)) {
		if declared == extName {
			return nil
		}
	}
	cfgPath := wsproto.ResolveFile(wsRoot, wsproto.WorkspaceConfigFilename)
	raw, err := jsonutil.ReadFile(cfgPath)
	if err != nil {
		return err
	}

	// extensions is a list of names, or an object of name to version
	// constraint, as an install that pins writes it: each keeps its form and
	// every entry it holds.
	existing, _ := raw.Get("extensions")
	switch declared := existing.(type) {
	case *jsonutil.OrderedMap:
		if _, ok := declared.Get(extName); !ok {
			declared.Set(extName, "")
		}
	case []any:
		if slices.Contains(declared, any(extName)) {
			return nil
		}
		raw.Set("extensions", append(declared, extName))
	case nil:
		raw.Set("extensions", []any{extName})
	default:
		return fmt.Errorf("extensions is neither a list nor an object")
	}
	return jsonutil.WriteFile(cfgPath, raw)
}

// addProjectToWorkspaceConfig adds a project path to the workspace config.
func addProjectToWorkspaceConfig(wsRoot, projectPath string) error {
	cfgPath := wsproto.ResolveFile(wsRoot, wsproto.WorkspaceConfigFilename)
	raw, err := jsonutil.ReadFile(cfgPath)
	if err != nil {
		return err
	}

	field := "includes"
	var includes []any
	if existing, ok := raw.Get("includes"); ok {
		if arr, ok := existing.([]any); ok {
			for _, p := range arr {
				if s, ok := p.(string); ok && s == projectPath {
					return nil // already listed
				}
			}
			includes = arr
		}
	} else if existing, ok := raw.Get("projects"); ok {
		if arr, ok := existing.([]any); ok {
			field = "projects"
			for _, p := range arr {
				if s, ok := p.(string); ok && s == projectPath {
					return nil // already listed
				}
			}
			includes = arr
		}
	}
	raw.Set(field, append(includes, projectPath))
	return jsonutil.WriteFile(cfgPath, raw)
}
