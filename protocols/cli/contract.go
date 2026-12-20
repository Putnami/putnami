package cli

// CurrentContract is the base CLI ↔ extension contract version this CLI
// surface implements. An extension manifest declares the contract it was
// validated against in its `cliContract` field — a stamp EARNED at package time
// (the packager validates the staged manifest strictly and stamps it on
// success), never claimed by hand.
//
// Loaders negotiate instead of assuming the same release train. Since contract
// 3 the ladder has exactly two outcomes — the manifest loads under a contract
// this reader implements, or it does not load at all:
//
//   - manifest contract absent (0) or BELOW what its vocabulary requires →
//     fail loud: the manifest was stamped by a putnami that predates the
//     contract it needs, so what it says about itself cannot be trusted. The
//     remedy names the side that has to move (re-package the extension, or
//     `putnami extensions update`).
//   - manifest contract from its REQUIRED contract up to LatestContract →
//     enforce strictly: the author claimed compliance, so a reserved shadow
//     is a hard error.
//   - manifest contract ABOVE LatestContract → fail loud: "extension requires
//     a newer putnami" — a future contract is never half-interpreted.
//
// A manifest that declares NO contract surface at all (no commands, no command
// groups, no providers, no agent-content contribution — a hook-only framework
// package) is outside the ladder, for the same reason the package-time gate
// leaves it unstamped: there is nothing for the contract to govern, so there is
// nothing to be compatible about.
//
// From contract 5 on, an increment may be ADDITIVE: it adds vocabulary a
// manifest opts into, and nothing a manifest without that vocabulary means
// changes. A manifest is then stamped with the LOWEST contract whose vocabulary
// covers it. An older reader still sees a stamp above its own latest contract
// and refuses the manifest instead of silently dropping the part it cannot
// represent, while an extension that uses none of the new vocabulary keeps its
// CurrentContract stamp and keeps loading in every reader that implements
// CurrentContract. CurrentContract is the base every stamp starts from: the
// contract a manifest without additive vocabulary is stamped with, and the
// contract an extension runtime reports in its handshake.
//
// Changelog, newest first — every increment MUST list what changed. Up to
// contract 2 an increment also had to ship adaptation for contract N-1;
// contract 3 retires that rule with the adaptation itself (see below), so from
// here on a non-additive increment ships a MIGRATION instead of a silent
// downgrade. An additive increment needs none: a manifest that does not use
// its vocabulary keeps the stamp it already carries.
//
//	40: ADDITIVE — the environment catalog (`environment`: what an
//	   extension's tools read from the process environment and machine
//	   files, each name classed setting, machine, source, location or
//	   credential) and the `setting` and `registries` input ports. A reader
//	   at 40 hands a cached task only the environment its key reads and keys
//	   the configured settings; a reader below 40 would hand the tools the
//	   whole inherited environment and key without the settings, so a
//	   manifest that declares any of them is stamped 40. A reader at 40
//	   also stores no cache entry for a result that carries a diagnostic
//	   with the code `service-unavailable`: the result depends on whether
//	   a service answered, which no key reads.
//	39: ADDITIVE, NO FLOOR — a task's declared dependencies
//	   (`declares.dependencies`: the packages it reads whose content a
//	   lockfile among its inputs verifies, each naming the input port that
//	   keys the lockfile) and its parameter-gated source mutation
//	   (`declares.mutatesSourcesUnder`), and the files of its project a task
//	   rewrites in place (`declares.rewrites`), the narrow form of
//	   mutatesSources: a reader at 39 reuses only a result that left them as
//	   it found them and serializes the tasks of a project that may rewrite
//	   one file, without ordering the project's readers against them. A
//	   reader below 39 drops the three: it keys the same lockfile through the
//	   same port, treats a task that mutates sources as a rewriter on every
//	   run, as a reader at 39 does, and runs a task that declares rewrites as
//	   before the declaration, so none raises a stamp. The task contract
//	   digest holds them, so a task that declares one is keyed once anew.
//	38: ADDITIVE, NO FLOOR — a project or closure input port that declares
//	   `nestedProjects`. See NestedProjectInputsContract.
//	37: ADDITIVE — a task that declares `cache.recordsSkips`. From 37 on,
//	   the CLI records no skip whose result carries the error code
//	   host-unsupported, which such a task gives a skip its key does not
//	   explain. A reader below 37 would record that skip until the task's
//	   inputs move, so such a manifest is stamped 37 from every origin. A
//	   deterministic task that does not declare it keeps its stamp.
//	36: ADDITIVE — a cached task that declares the `changeHistory` runtime
//	   input. From 36 on, the CLI keys such a task on the history it reads
//	   since the run's impacted baseline, and writes the same history to its
//	   job context. A reader below 36 refuses the input on a cached task
//	   only in strict validation; loading the manifest, it would key the task
//	   without the history, so a manifest with one is stamped 36 from every
//	   origin.
//	35: ADDITIVE — a task that declares `extensionPins: none`. From 35 on,
//	   the CLI keys such a task on the workspace root's
//	   putnami.workspace.json and putnami.lock.json without the extension
//	   pins they hold. A reader below 35 drops the member and keys every byte,
//	   the wider key, so it raises no stamp.
//	34: ADDITIVE — a runtime toolchain that declares `settings`, a command
//	   whose answer keys every task that uses the toolchain. A reader below
//	   34 would key those tasks without it, so a manifest whose toolchain
//	   declares settings is stamped 34 from every origin.
//	33: ADDITIVE — a verb that names its `supervisor`, a command of the same
//	   manifest. From 33 on, the verb typed alone, outside a `--serve-env`
//	   run, runs that command once as an interactive command whose job
//	   context names the projects it supervises; the verb combined with other
//	   commands plans as before. A reader below 33 would plan the verb's
//	   steps itself, so a manifest whose verb names one is stamped 33 from
//	   every origin.
//	32: ADDITIVE — a task input port that declares `fold`, and a task output
//	   port that declares `artifactExcludes`. From 32 on, a `from: "task"`
//	   port with `fold: "artifact"` folds into the consumer's cache key the
//	   digest of the producer output its step binds, instead of the
//	   producer's key, less the subpaths the producer's port excludes, and a
//	   `^step` binding of such a port binds that step in every direct
//	   dependency that runs it. A reader below 32 would fold the producer's
//	   key and plan no edge for the binding, so a manifest that declares one
//	   is stamped 32 from every origin. A `^step` binding of a port that
//	   folds no artifact stays inert, as below 32, and raises no stamp.
//	30: ADDITIVE — a task that declares `selection: none`. From 30 on, the
//	   CLI hands such a task no `selection` and no `selectedProjects` in its
//	   job context and keys it on no selected project, so one cache entry
//	   serves every selection. A reader below 30 refuses the member, so a
//	   manifest that declares one is stamped 30 from every origin.
//	29: ADDITIVE — runtime `entries` and `compiledInputs`, and a task that
//	   names a `runtimeEntry`. From 29 on, a task runs its entry where its
//	   command says {extensionRuntime}, and a workspace-local runtime that
//	   declares compiled inputs keys each task on the executable it runs. A
//	   reader below 29 would run the main executable, so a manifest that
//	   declares one is stamped 29 from every origin.
//	28: ADDITIVE — a step activation that declares `projectTypes` or
//	   `anyOf`. From 28 on, the planner plans the step only where the
//	   project's type is listed, or one alternative holds, and keeps each
//	   answer under the witnesses of what it read. A reader below 28 refuses the members, so a
//	   manifest that declares one is stamped 28 from every origin.
//	27: ADDITIVE — a task's file output that declares `emptied`. From 27 on,
//	   the CLI removes the file before the task executes and on a restore of
//	   an entry that records it absent, so a cached run that wrote no file
//	   restores its absence. A reader below 27 refuses the flag on a file, so
//	   a manifest that declares one is stamped 27 from every origin.
//	26: ADDITIVE, NO FLOOR — how a runtime toolchain's binary names its own
//	   executable (`probe.self`). From 26 on, the CLI runs the declared probe
//	   once, when it records a toolchain outside the Putnami home's
//	   toolchains, and records the version answer only when the executable
//	   the answer names is the candidate's own file. A reader below 26 drops
//	   the member and probes the binary once per run, with the same answer,
//	   so the member raises no manifest's stamp: RequiredCLIContract ignores
//	   it, and the manifest loads in every reader of its other vocabulary's
//	   rung. Rungs 20 to 25 are listed in doc/01-contract.md.
//	19: ADDITIVE — the collaboration providers an extension declares
//	   (`providers`, keyed by contract). From 19 on, the CLI reaches each
//	   declared operation as a subprocess that reads one provider request and
//	   writes one collaboration response. An older reader would load the
//	   extension with no provider, so it must refuse the stamp. A manifest
//	   that declares the section is stamped 19, and the floor binds it from
//	   every origin. A manifest without it keeps its stamp.
//	18: ADDITIVE — a command's dependency on one step of another command
//	   (`dependsOn: ["<command>~<step>"]`). From 18 on, the planner plans the
//	   whole prerequisite command for the project, as for `<command>`, and
//	   makes every root step of the dependent command wait for that step
//	   alone. A step the plan does not hold adds no edge. An older reader
//	   would read the entry as a command name, plan nothing and run the
//	   dependent before the step it reads, so it must refuse the stamp. A
//	   manifest with such an entry is stamped 18, and the floor binds it from
//	   every origin. A manifest without one keeps its stamp.
//	17: ADDITIVE — the host hooks an extension declares (`hostHooks`). From
//	   17 on, an explicit `putnami install`, `init` or `upgrade` writes the
//	   declared hooks into the agent hosts' own hook files, for a workspace
//	   that opts into the extension's agent content and binds the
//	   collaboration contract the hooks require. An older reader would
//	   install the extension without its hooks, so it must refuse the stamp.
//	   A manifest that declares the member is stamped 17, and the floor binds
//	   it from every origin. A manifest without it keeps its stamp.
//	16: ADDITIVE — the run's changed files as a step fact. A pipeline step
//	   may gate on them (`activation.changedFiles`: active only when a file
//	   the change touches in the target project matches one of the globs)
//	   and bind them (`with: {"from": "context", "path":
//	   "selection.changedFiles"}`: the project-relative changed files the
//	   project owns, on a gated step only those its globs select, bound into
//	   the step's parameters and so into its cache key). A run that measured
//	   no diff plans no gated step and binds no value. An older reader
//	   ignores the gate and resolves no context binding, so it would plan the
//	   step on every run and key it without the files it reads; it must
//	   refuse the stamp. Only a manifest with a step that declares either
//	   form is stamped 16, and the floor binds it from every origin.
//	15: ADDITIVE — a command group's default subcommand that declares
//	   positionals. From 15 on, `putnami <group> <word>` runs the group's
//	   default when the word names no subcommand of the group and the default
//	   declares positionals, and the word reaches the default as its first
//	   argument; a declared subcommand still wins. A manifest whose group
//	   default declares positionals is stamped 15, and the floor binds it from
//	   every origin: an older reader refuses the word as an unknown subcommand,
//	   so it must refuse the stamp instead of refusing the spelling the
//	   extension documents. A manifest whose defaults declare none keeps its
//	   stamp.
//	14: the input selectors an extension expands (`runtime.inputSelectors`,
//	   and a task file pattern that names one). From 14 on, the CLI asks the
//	   extension that declares a task for the files each selector reads, through
//	   `<executable> __putnami input-resolve`, and expands no selector itself.
//	   A manifest that lists a selector or names one is stamped 14, and the
//	   floor binds it from every origin: an older reader expands rung 6's two
//	   selectors itself or not at all, so it must refuse the stamp. The rung
//	   retires rung 6's meaning: a manifest stamped below 14 that names a
//	   selector is refused, and its remedy is a build stamped 14 (`putnami
//	   extensions update`). A manifest that names no selector keeps its stamp.
//	13: ADDITIVE — the provisioned toolchain candidate (`"from":
//	   "provisioned"` in a runtime toolchain's candidates). From 13 on, the
//	   CLI downloads, verifies and unpacks the host platform's archive of
//	   each toolchain the workspace lock pins, below the Putnami home, and a
//	   provisioned candidate resolves to the executable the lock's archive
//	   names in that tree. The candidate names no path, so an older reader
//	   would not know where the executable is, and it provisions nothing, so
//	   it must refuse the stamp. Only a manifest whose runtime toolchain
//	   declares the candidate is stamped 13, and the floor binds it from
//	   every origin.
//	12: ADDITIVE — the publish channels a publish task serves
//	   (`declares.publishChannels`). From 12 on, a publishing run counts a
//	   project's declared publish channel as served only by a planned job
//	   whose task declares that channel. An older reader would judge the
//	   channels of a publishing run by another rule, so it must refuse the
//	   stamp. Only a manifest with a task that declares the field is
//	   stamped 12, and the floor binds it from every origin.
//	11: ADDITIVE — command kinds and traits. A command's traits may declare
//	   its kind (`kind`: verification, criteria, diagnostics or files), its
//	   workload (`workload`: serve or once), that it rewrites the source tree
//	   (`rewritesSources`) and that it binds a release set
//	   (`consumesReleaseSet`); a batchable task may declare the kind and
//	   phase of its shared invocation (`batchable.kind`, `batchable.phase`).
//	   An older reader would plan a declared kind or workload as a plain
//	   command, so it must refuse the stamp. Only a manifest whose command
//	   or verb traits, or whose task's batchable policy, declare one of them
//	   is stamped 11, and the floor binds it from every origin.
//	10: ADDITIVE — the source-bound cache policy (`cache.sourceBound`). From
//	   10 on, the CLI stores and looks up the task's entry at a key derived
//	   from its cache key and the source binding of the task's own project,
//	   so an entry serves only at the binding its outputs embed. The binding
//	   is not a key input. An older reader stores the entry at the cache key
//	   alone and would replay outputs that embed a stale binding, so it must
//	   refuse the stamp. Only a manifest with a task that declares
//	   the field is stamped 10, and the floor binds it from every origin.
//	9: ADDITIVE — the verb vocabulary (`verbs`): the verbs an extension
//	   declares, in order, with their description, aliases, default traits
//	   and related commands. From 9 on, help, completion and alias resolution
//	   read it, and a job whose manifest declares no traits takes the default
//	   traits of its verb from it. An older reader would plan those jobs with
//	   other traits, so it must refuse the stamp. Only a manifest that
//	   declares the section is stamped 9, and the floor binds it from every
//	   origin.
//	8: ADDITIVE — extensionDependencies that name a registry extension
//	   (@scope/name). From 8 on, the CLI installs, pins and loads every
//	   extension such a manifest depends on. An older reader loads the
//	   manifest without its dependencies, so it must refuse the stamp. The
//	   floor binds a manifest loaded from the artifact store or from a path
//	   the workspace declares, whose dependencies the CLI follows. For the
//	   stamper of a put archive, such a list is contract surface, so a
//	   hook-only dependent is stamped 8 too.
//	7: ADDITIVE — two task-input meanings that one CLI release added
//	   together, and a manifest that uses either is stamped 7:
//	   - the releaseBaseline runtime task input: the project's version-line
//	     baseline the CLI reads from git and folds into the task's cache
//	     key. An older reader resolves no value for a runtime input it does
//	     not know, so it would key the task without the baseline and serve a
//	     verdict computed against another tag or another breaking marker.
//	   - a `git:` task file pattern. From 7 on, its key holds each regular
//	     candidate's executable bit and the workspace membership the job
//	     context carries, and a selected unmerged candidate produces no key.
//	     An older reader keys a candidate's bytes alone, so a task whose
//	     verdict reads the bit (an evidence source binding) or the membership
//	     would replay a verdict across a chmod or a membership change. The
//	     pattern itself is older than 7, but no manifest declared one on a
//	     task before it; the floor makes a reader that keys the old meaning
//	     refuse the manifest.
//	6: ADDITIVE — go-embed:build and go-embed:test task file selectors,
//	   which the CLI expanded itself. Older readers would silently treat them
//	   as unmatched globs and restore outputs against changed embedded bytes.
//	   Rung 14 retires the meaning: no reader from 14 on loads a manifest
//	   stamped below 14 that names a selector.
//	5: ADDITIVE — the agent-content contribution (`agentContent`): skills,
//	   worker profiles, references and helpers with their host adapters,
//	   bound by digest to the extension version that ships them. Only a
//	   manifest that declares one is stamped 5; every other manifest keeps
//	   contract 4 and loads exactly as before. A contract-4 reader has no
//	   representation for the field and would load the extension while
//	   silently dropping its instructions, so it must refuse the stamp —
//	   which it does, because 5 is above its latest contract.
//	4: dependent commands may declare sessionPrerequisites. The planner must
//	   execute those prerequisite commands in the same DAG, project their
//	   selection and invocation-local parameters, and connect their declared
//	   verification gates before the dependent command. A contract-3 reader
//	   does not know this field and would otherwise deploy without those gates.
//	3: the vNext core. Four contracts move together
//	   and a contract-3 extension must speak all four: the v3 task contract
//	   (tasks declare their outputs, effects and source mutation), job context
//	   v2 (`protocolVersion: 2` with a typed task identity), runtime event
//	   protocol v2 (the negotiated `ready` vocabulary), and lock format v2.
//	   Adaptation of contract ≤2 manifests is DELETED, not deprecated: a
//	   lower-contract manifest is rejected with the command that fixes it.
//	2: extension-contributed MCP tool descriptors and their subprocess call
//	   protocol. Older CLIs must reject tool-bearing manifests rather
//	   than silently ignoring their agent-facing surface.
//	1: the reserved global-flag registry — no extension may redefine
//	   a reserved global flag (flags.go); `--output`/`--json` semantics and
//	   the exit-code taxonomy, as documented in doc/01-contract.md.
//	0: the pre-registry world; manifests without a cliContract field.
const CurrentContract = 4

// AgentContentContract is the additive contract a manifest reaches by
// declaring an agent-content contribution. The package-time gate stamps it on
// exactly those manifests (extension.RequiredCLIContract), so a reader that
// predates it refuses the package instead of loading the extension without its
// instructions.
const AgentContentContract = 5

// ReleaseBaselineInputContract is required only by manifests whose tasks
// declare the releaseBaseline runtime input. Older readers refuse its stamp
// instead of keying those tasks without the baseline.
const ReleaseBaselineInputContract = 7

// GitInputModeContract is required only by manifests whose tasks declare a
// `git:` file pattern, whose key holds each regular candidate's executable bit
// and refuses an unmerged candidate. It is rung 7, the rung of
// ReleaseBaselineInputContract: one CLI release added both. Older readers
// refuse its stamp instead of keying those tasks on bytes alone.
const GitInputModeContract = ReleaseBaselineInputContract

// ExtensionDependenciesContract is required by a manifest whose
// extensionDependencies names a registry extension, when the CLI loads it from
// the artifact store or from a path the workspace declares. Older readers
// refuse its stamp instead of loading the extension without its dependencies.
const ExtensionDependenciesContract = 8

// VerbVocabularyContract is required by a manifest that declares a verb
// vocabulary. Its default traits change the plan of every job of that verb
// whose manifest declares none, so an older reader refuses the stamp instead of
// planning those jobs with other traits.
const VerbVocabularyContract = 9

// SourceBoundCacheContract is required by a manifest with a task that declares
// `cache.sourceBound`. A reader at this contract stores and looks up the
// task's entry at a key that also binds the project's source binding, so an
// older reader refuses the stamp instead of replaying outputs that embed a
// stale binding.
const SourceBoundCacheContract = 10

// CommandKindContract is required by a manifest whose command or verb traits
// declare a kind, a workload, rewritesSources or consumesReleaseSet, or whose
// task's batchable policy declares a kind or a phase. Each one tells the host
// what a command's results are or how it runs, so an older reader refuses the
// stamp instead of planning such a command as a plain one.
const CommandKindContract = 11

// PublishChannelsContract is required by a manifest with a task whose v3
// declaration lists the publish channels it serves. A publishing run counts a
// project's declared channel as served only by a planned job whose task
// declares it, so an older reader refuses the stamp instead of judging those
// channels by another rule.
const PublishChannelsContract = 12

// ProvisionedToolchainContract is required by a manifest whose runtime
// toolchain declares a provisioned candidate. A reader at this contract
// unpacks the host platform's archive of each pinned toolchain below the
// Putnami home and resolves the candidate to the executable the lock names in
// it, so an older reader, which knows neither the archive nor the executable,
// refuses the stamp instead of resolving the toolchain without them.
const ProvisionedToolchainContract = 13

// InputSelectorsContract is required by a manifest that lists input selectors
// in runtime.inputSelectors or whose task file pattern names one. A reader at
// this contract asks the extension that declares a task for the files each
// selector reads (the workspace protocol's input-resolve call) and expands no
// selector itself, so an older reader refuses the stamp instead of keying the
// task on files it lists by another rule.
const InputSelectorsContract = 14

// DefaultPositionalsContract is required by a manifest whose command group
// names a default subcommand that declares positionals. A reader at this
// contract runs that default for `putnami <group> <word>` when the word names
// no subcommand of the group, with the word as the default's first argument,
// so an older reader, which refuses the word as an unknown subcommand, refuses
// the stamp instead.
const DefaultPositionalsContract = 15

// ChangedFilesContract is required by a manifest with a step that gates on
// the run's changed files (`activation.changedFiles`) or binds them (a `from:
// context` input binding). A reader at this contract plans such a step only
// for a project that owns a changed file and binds the files into the step's
// cache key, so an older reader, which would plan the step on every run and
// key it without them, refuses the stamp instead.
const ChangedFilesContract = 16

// HostHooksContract is required by a manifest that declares host hooks. A
// reader at this contract writes the declared hooks into the agent hosts'
// hook files on an explicit install, init or upgrade, so an older reader,
// which would install the extension without them, refuses the stamp instead.
const HostHooksContract = 17

// StepDependencyContract is required by a manifest whose command depends on
// one step of another command (`<command>~<step>` in a command's dependsOn).
// A reader at this contract plans the whole prerequisite command, makes the
// dependent's root steps depend on that step and orders them after the
// command's other leaves, so an older reader, which would read the entry as a
// command name and plan nothing, refuses the stamp instead.
const StepDependencyContract = 18

// ProviderContract is required by a manifest that declares a providers
// section. A reader at this contract calls the declared operations through the
// provider wire, so an older reader, which would load the extension with no
// provider, refuses the stamp instead.
const ProviderContract = 19

// UserScopeSkillsContract is required by a manifest whose agent-content
// contribution names user-scope skills (`agentContent.userScope`). A reader at
// this contract writes those skills under the user's home on
// `extensions install --user`, so an older reader, which would install the
// extension in the user scope without them, refuses the stamp instead.
const UserScopeSkillsContract = 20

// BuildGraphEdgesContract is required by a manifest whose workspace adapter
// declares `buildGraphEdges`: its probe attributes edges to build-graph, the
// source of a delegated build tool's own graph. A reader at this contract
// accepts that source in a probe answer, so an older reader, which would reject
// every answer that names it, refuses the stamp instead.
const BuildGraphEdgesContract = 21

// DependencyClosureContract is required by a manifest whose command depends on
// a command across its project's dependency closure (`^<command>` in a
// command's dependsOn). A reader at this contract plans the prerequisite
// command in every project the dependent's project depends on, directly or
// transitively, and makes the dependent's root steps depend on each one's
// leaf steps, so an older reader, which would read the entry as a pipeline
// step reference and plan nothing, refuses the stamp instead.
const DependencyClosureContract = 22

// CommandLayerInputsContract is required by a manifest whose pipeline step
// declares commandLayerInputs. A reader at this contract keeps the project's
// command option layers out of a step that declares it false, in its cache key
// and in impact selection. An older reader drops the field it does not know
// and would read every layer, so it refuses the stamp instead.
const CommandLayerInputsContract = 23

// ProviderMembersContract is required by a manifest whose provider operation
// declares members: the optional result members the provider fills and the
// optional request members it reads. A reader at this contract checks each
// member against the collaboration catalog, reports it in the operation's
// capabilities and accepts it in the operation's answers, so an older
// reader, which would refuse every answer that carries one, refuses the
// stamp instead.
const ProviderMembersContract = 24

// PromptHostHooksContract is required by a manifest with a host hook at
// Claude Code's UserPromptSubmit event or a host hook that declares async. A
// reader at this contract accepts the event and writes an async hook to run
// in the background, so an older reader, which would refuse the event or the
// member, or write the hook in the foreground, refuses the stamp instead.
const PromptHostHooksContract = 25

// ToolchainProbeSelfContract is the contract from which the CLI reads a
// runtime toolchain probe's self: how the binary names its own executable. It
// raises no floor: a reader below it drops the member and probes the binary
// once per run, which keys on the same answer, so RequiredCLIContract never
// returns it and a manifest that declares the member keeps the stamp its other
// vocabulary requires.
const ToolchainProbeSelfContract = 26

// EmptiedFileOutputContract is required by a manifest whose task declares a
// file output emptied. A reader at this contract removes the file before the
// task executes and on a restore of an entry that records it absent, so a
// cached run that wrote no file restores the file's absence. An older reader
// refuses emptied on a file, or would leave a file an earlier run wrote where
// the run that produced the entry left none, so it refuses the stamp instead.
const EmptiedFileOutputContract = 27

// ContextActivationContract is required by a manifest whose step activation
// declares projectTypes or anyOf. A reader at this contract plans the step
// only where the project's type or one of the alternatives gives it work. An older reader refuses the members, so the
// manifest is stamped 28 from every origin.
const ContextActivationContract = 28

// RuntimeEntriesContract is required by a manifest whose runtime declares
// entries or compiled inputs, or whose task names a runtime entry. A reader at
// this contract runs a task's runtime entry where its command says
// {extensionRuntime}, and keys the task on the executable it runs. An older
// reader would run the runtime's main executable for that task, which need not
// serve it, so it refuses the stamp instead.
const RuntimeEntriesContract = 29

// SelectionFreeTaskContract is required by a manifest whose task declares
// `selection: none`. A reader at this contract hands the task no run
// selection and keys it on no selected project. An older reader refuses the
// member, so it refuses the stamp instead.
const SelectionFreeTaskContract = 30

// ModuleGraphEdgesContract is required by a manifest whose workspace adapter
// declares `moduleGraphEdges`: its probe attributes edges to module-graph, the
// source of an edge a module graph needs and no source of the project imports.
// A reader at this contract accepts that source in a probe answer and keeps
// those edges out of the architecture contract's project dependencies, so an
// older reader, which would reject every answer that names it, refuses the
// stamp instead.
const ModuleGraphEdgesContract = 31

// ArtifactInputsContract is required by a manifest whose task input port
// declares fold, or whose task output port declares artifactExcludes. A
// reader at this contract keys the consumer on the digest of the artifact it
// binds, ^step bindings of such a port included, and plans the binding's
// edges. An older reader would fold the producer's key and plan no edge for
// the binding, so it refuses the stamp instead.
const ArtifactInputsContract = 32

// VerbSupervisorContract is required by a manifest whose verb vocabulary names
// a supervisor: a command of the same manifest that runs the verb's
// invocation. A reader at this contract hands the verb typed alone to that
// command, with the projects it supervises in its job context. An older reader
// would plan the verb's steps itself, so it refuses the stamp instead.
const VerbSupervisorContract = 33

// RuntimeToolchainSettingsContract is required by a manifest whose runtime
// toolchain declares settings: a command whose answer describes the settings
// that change what the toolchain produces. A reader at this contract runs it
// once per run and keys every task that uses the toolchain on its answer. An
// older reader would drop the member and key those tasks without it, serving
// a result built under other settings, so it refuses the stamp instead.
const RuntimeToolchainSettingsContract = 34

// ExtensionPinsContract is the contract from which the CLI reads a task's
// `extensionPins: none`: it keys such a task on the workspace root's
// putnami.workspace.json and putnami.lock.json without the extension pins they
// hold. It raises no floor: a reader below it decodes the manifest without the
// member and keys every byte of both files, the wider key, so
// RequiredCLIContract never returns it and a manifest that declares the member
// keeps the stamp its other vocabulary requires.
const ExtensionPinsContract = 35

// KeyedChangeHistoryContract is required by a manifest whose cached task
// declares the changeHistory runtime input. A reader at this contract keys
// the task on the history since the run's impacted baseline that it writes to
// the job context, so a commit, a moved baseline or a fetched history moves
// the key. An older reader would key the task without it and replay a verdict
// on a range it never read, so it refuses the stamp instead.
const KeyedChangeHistoryContract = 36

// RecordedSkipContract is required by a manifest whose task declares
// cache.recordsSkips. A reader at this contract records a deterministic task's
// skip only when its result carries no host-unsupported error code: such a
// task marks a skip the network or the host caused, which its key does not
// explain. An older reader would record it until the task's
// inputs move, so it refuses the stamp instead.
const RecordedSkipContract = 37

// NestedProjectInputsContract is the contract from which the CLI stops a
// task's project and closure file patterns at the root of every workspace
// project nested in the project they read, unless a pattern names that root,
// and reads a task input port's `nestedProjects`: a port that declares it reads
// below those roots. It raises no floor: a reader below it decodes the
// manifest without the member and stops at no nested root, the wider key, so
// RequiredCLIContract never returns it and a manifest that declares the member
// keeps the stamp its other vocabulary requires.
const NestedProjectInputsContract = 38

// DeclaredDependenciesContract names three members of a task's declaration,
// with SourceMutationParamContract and DeclaredRewritesContract:
// `declares.dependencies`, the packages a task reads whose content a lockfile
// among its inputs verifies; `declares.mutatesSourcesUnder`, the boolean
// parameter under which a task that mutates sources rewrites them; and
// `declares.rewrites`, the files of its project a task rewrites in place. It
// raises no floor: a dependency names the input port that already keys its
// lockfile, so a reader below it keys the same bytes; that reader treats a
// task that mutates sources as a rewriter on every run, which the CLI at this
// contract does too; and it runs a task that declares rewrites as it did
// before the declaration. RequiredCLIContract never returns it, and a manifest
// that declares any of the members keeps the stamp its other vocabulary
// requires.
const DeclaredDependenciesContract = 39

// SourceMutationParamContract is the rung of `declares.mutatesSourcesUnder`:
// DeclaredDependenciesContract, since one CLI release added the three
// members of that rung.
const SourceMutationParamContract = DeclaredDependenciesContract

// DeclaredRewritesContract is the rung of `declares.rewrites`, the files of
// its project a task rewrites in place: DeclaredDependenciesContract, since
// one CLI release added it with the other two. A reader at it reuses only a
// result that left those files as it found them and serializes the tasks of a
// project that may rewrite one file. It raises no floor: a reader below it drops
// the member and runs the task as it did before the task declared it.
const DeclaredRewritesContract = DeclaredDependenciesContract

// EnvironmentContract names the environment catalog of an extension
// manifest and the `setting` and `registries` task input ports. It raises the
// floor: a reader below it would run the extension's cached tasks with the
// whole inherited environment and key them without the configured settings,
// so RequiredCLIContract returns it for a manifest that declares any of them.
const EnvironmentContract = 40

// Contract 41 named a workspace adapter's `rootImpact`, which the share
// digests of RootSharesContract replaced: a manifest that declares it is
// refused at load, whatever its stamp, so no constant names it.

// RootSharesContract names a workspace adapter's `rootShares`: the
// workspace-root files an extension's runtime shares out, which the CLI asks
// it about through the reserved root-share call to key a task on its
// project's share of one, and to select a project under --impacted when its
// share moved. It raises no floor: a reader below it drops the member, asks
// nothing, keys every task on the whole file and selects every project that
// watches it, so RequiredCLIContract never returns it and a manifest that
// declares the member keeps the stamp its other vocabulary requires.
const RootSharesContract = 42

// ToolchainSettingsWitnessContract names a runtime toolchain's
// `settings.witness`: the extension answers the reserved
// toolchain-settings-witness call with what the settings answer read, and a
// reader at this contract records the answer under that witness, so a later
// run whose witness holds starts no settings command. It raises no floor: a
// reader below it drops the member and runs the command on every run, as
// before, so RequiredCLIContract never returns it and a manifest that declares
// the member keeps the stamp its other vocabulary requires.
const ToolchainSettingsWitnessContract = 43

// BatchPeersContract names a task batch policy's `waitsForPeers`: a cached
// task's batch waits for its first-wave peers. It raises no floor: a reader
// below it drops the member and groups the members that are ready at one
// moment, with the same keys and results, so RequiredCLIContract never returns
// it.
const BatchPeersContract = 44

// LatestContract is the highest contract this CLI reads. A manifest stamped
// above it is refused as written for a newer putnami; a manifest stamped at or
// below it loads when the stamp covers the vocabulary the manifest uses.
const LatestContract = BatchPeersContract
