# Changelog — go

## 0.7.1 — 2026-12-17

### Features

- feat(telemetry): configurable request log levels and request trace ids (a95ffe9)

### Fixes

- fix(go): key every file a Go test reads in its test task (a372b7a)
- fix: let test, dev and serve servers bind their own port instead of one reserved and released (dd91ff4)
- fix(config): a config block typed from another module lists its fields (808891a)
- fix(application): answer a request that closes its connection before its body is read (7b8452d)
- fix(config): render an opaque config object as an open object (00c4f90)
- fix(cli): refuse a contradicting setting for every task that reads it, naming its projects (36dbe22)
- fix(stacks): --docker-load loads the image on a cache hit too (2118a25)
- fix(cli): stop the run when a shell setting contradicts the workspace configuration (1764d6f)

### Performance

- perf(go): new Go projects pin Go 1.27.5 (47c3113)

## 0.7.0 — 2026-12-15

### Breaking

- refactor!: take the 0.7 prune verdicts that would break again in 0.8 (1972d5f)
- refactor(typescript)!: settle the TypeScript prune verdicts for 0.7 (fc073eb)
- refactor!: remove unread CLI flags and refuse selection flags core commands ignore (1c4623f)
- feat(cli)!: every cached task runs in the closed environment, and putnami doctor --environment (8a83c83)
- feat(go)!: the Go extension declares the environment its tools read (c18d480)
- perf(sdd,stacks)!: evidence tasks are keyed on what they read (5688768)

### Features

- feat(cli): a closed task receives only the environment its key reads (bba853b)
- feat(evidence): a fragment may be a proof, and the spec gate reads proofs beside the reports (34787ef)
- feat(go): declare the go.sum-verified modules and the files tidy rewrites (0185cee)
- feat(keyringstore): enforce the spec gate, every signing-key-rotation requirement proved (430a6e6)
- feat(contributor): only a check carries authority, and every project keeps only checked rules (1c44302)

### Fixes

- fix(web,go): warn when react() drops its options, and skip the tidy check for a provided package (f01ddcb)
- fix(cli): a local serve run warns on generated-output drift and serves (f7de4ab)
- fix(go): a skipped database suite is never replayed, by Go's test cache, a batch member or the run marker (9a91995)
- fix(keyringstore): scope rotation and save to the store's keyring (767f324)
- fix(go): sync writes only the module-local replaces tidy reads (92af3fc)
- fix(cli,go): publish --scope tooling builds on a fresh checkout and leaves the tree clean (93cd78b)

### Performance

- perf(cli): an edit inside a nested project reaches only the enclosing tasks that read it (7a6ff11)
- perf(go,cli): a tidy check records the skips its key explains, and Config validation waits for build (d5bee3e)
- perf(go): list packages without the VCS stamp, and record a cold run's programs (1593490)
- perf(extension): a moved extension pin re-keys only the tasks that read it (5022edc)
- perf(go): hold a cold run's go calls in a ledger, and list no package twice (4bc4736)
- perf(go): the packaged putnami-go links no codegen (3bd56af)

### Other

- docs(cli): give each CLI doc fact one home and drop the unpublished duplicates (debbf57)
- docs(specs): the job planning, toolchain and contract specs read in two minutes (d24ff74)
- docs(specs): the Go and TypeScript framework specs read in two minutes (996340e)
- docs(extensions): the language extension specs read faster (5939257)
- docs: align the site and the docs with the 0.6 release (3c5c494)

## 0.6.2 — 2026-12-07

No conventional commits since the previous release of go.

## 0.6.1 — 2026-12-06

### Features

- feat(telemetry): the Go framework traces every outbound HTTP call, storage operation and event publish (db62672)
- feat(database): record a span per query, batch, copy and transaction (dcd0af8)

### Fixes

- fix(web): serve gzip only to a client whose Accept-Encoding accepts it (df42de5)

## 0.6.0 — 2026-12-04

### Breaking

- feat(telemetry)!: CLI telemetry counts CI and agent runs, and its receiver keeps no database (09a3370)
- feat(dev)!: putnami serve starts the whole system and putnami compose is removed (a176d68)
- perf(http)!: route parameters take no map per request (32051ef)
- perf(http)!: a middleware's next takes the Context, so a request allocates nothing for the chain (9791c9f)
- perf(http)!: a response allocates its header map on first use (f57d74d)
- fix(typescript)!: a client generated from a Go redirect operation answers its 3xx (1781e6a)

### Features

- feat(go,typescript): workloads carry the workload token Config issues (a3f3775)
- feat(go,typescript): workloads export their logs over OTLP (dd26575)
- feat(typescript): init gives an app workspace a skill per common step (02a83a4)
- feat(http): a Go server is secure by default (df038d1)
- feat(putnami.dev): one first-run path, and Labs for what is not stable (60a2d3e)
- feat(cli): one build refreshes a provider's contract and regenerates its clients (8bae7da)
- feat(application): validated file uploads and multipart clients (14a9576)
- feat(http-routes): the committed route inventory derives its digest (4826142)
- feat: a library's build~infra skip is cached as the manifest's absence (8c1e396)
- feat(extension): a toolchain probe declares how its binary names itself (5f24485)

### Fixes

- fix(http,grpc): the listening line names the port the listener bound (f5095c8)
- fix(go): key Go tasks on the Go environment that changes what go produces (0663ece)
- fix(go,python,cli): one change restarts a served Go or Python server once (2723306)
- fix(http): a stalled request body answers 408 and each server bound has a negative opt-out (c7b31bf)
- fix(typescript): the emit manifest reads only the configs its key holds, and the test-key ADRs gain their requirements (90b408b)
- fix(go-templates): key the proof on every Go file the rendered projects compile (f07fd8d)
- fix(api): key the client compile tests on the whole client closure (91bbb1b)
- fix(grpc): key the interop test on the client closure it compiles (bd41852)
- fix(putnami.dev): one page width, one footer, one docs navigation, a first run you can see (94b44e9)
- fix(typescript): lint writes safe fixes only, before the tasks that read sources (98d0923)
- fix(go): make Go modules tidy without new architecture findings, and never write under --fix=false (cacbb34)
- fix(go): a cached Go lint result covers the dependencies its analyzers type-check (0c51451)
- fix(cli): putnami test accepts the documented --infra-down and --infra flags (5bb14fd)
- fix(go): a redirecting route declares only its 3xx in the generated OpenAPI (2468321)
- fix(go): fail on a stale route inventory and regenerate it on rebase (fbbbc7a)
- fix(workspace): a generated client's runtime edges are backed before it is generated (8bc71bc)

### Performance

- perf(application,database): fewer steps on the request path, and 4 options that turn off per-request work (2b0a3f9)
- perf(go): the request deadline keeps its timer, measured against a shared sweeper (16ecc3c)
- perf(go): http.Inject1 to Inject4 call a handler without reflection (a1646c2)
- perf(http): the server allocates a routed request's own state in one object (3ff5961)
- perf(inject): a request scope and its context take one allocation (a870357)
- perf(http): the RequestID and Logging middleware allocate one object each for their context (0891183)
- perf(http): a request reads the clock once for its deadline and its access record (525f9b2)
- perf(http): the router matches a static segment with one lookup and splits paths on the stack (1788129)
- perf(database): a query allocates no pool view and no boxed search_path request (3337e92)
- perf(http): the server reads request headers by their canonical key (91403d4)
- perf(http): the server reaches its router without a ServeMux on a clean path (a43e570)
- perf(database): a query creates no request DI container to look for a unit of work (ea5c248)
- perf(cli): a test run keys on what it runs, through artifact inputs (contract 32) (635ad94)
- perf(cli): a task keys on the runtime entry it runs (ec1ca51)
- perf(cli): a plan holds only the steps a project's context gives work to (b20ea09)
- perf: an unchanged run writes no file in the work tree (4f75212)
- perf(sdd,go): the sdd and go extensions spend less CPU on a cold run (4161509)
- perf(workspace): test inputs of doc-examples and openapi read only what their tests read (0aeac1e)
- perf: verdict-policy-validate and the Go package tests read the tree from their context (fb51ce4)
- perf: every tool a job starts honors its CPU budget (9c3e269)
- perf: sdd, python, clientgen and rust jobs read the tree from their context (cf5cfda)
- perf(go): a Go job reads the tree facts its task declares from its job context (a36f193)
- perf(cli): the engine materializes a registry credential once per run (e1b76ba)
- perf(cli): the scheduler computes a job's batch key once (1475337)
- perf(workspace): test inputs read only what their tests read, and edges declare what they read (4af73f1)

### Other

- docs(go,typescript): close the declaration cutoff, the idle generate and the identity cost on measurements (03e2cee)
- docs: putnami serve is the one command that starts the system (8438af4)
- docs(protocol/ci): a verdict's revision counts per change, and a canceled rollback logs below error (1ac6d71)
- refactor(storage): prove the upload and custody deadlines without wall-clock margins (29082f0)
- test(storage): the GCS metadata timeout test proves its bound without a wall-clock margin (9263961)
- chore(decisions): retire, move and rewrite decisions after the decision review (fc7350a)
- chore: Windows support is suspended until users ask for it (dd910a1)

## 0.5.0 — 2026-11-24

### Breaking

- feat(logging)!: a service reads its log level live, always emits errors and counts its records (8be87df)
- feat(telemetry)!: services keep a trace budget with a per-minute floor and count each decision (e1fc98d)
- feat(telemetry)!: metrics leave every 60 s and spans in 30 s batches (53f125d)
- fix(typescript)!: HTTP telemetry records http.server.* metrics like the Go runtime (d40cedd)
- feat(clientgen)!: a generated client is built, not committed (3ad93a2)
- refactor(tooling)!: prune multi-version paths, guards and lint escapes (wave 2) (3cd6ecb)
- refactor(tooling)!: prune dead code, dual paths, duplicates, comments and config knobs (fa16476)

### Features

- feat(cli): init links the recipe that builds a Postgres API in Go or TypeScript (37b3460)
- feat(docs): type-check the code examples of the documentation (2ed6002)
- feat(database): read DATABASE_URL and migrate provisioned test databases (2bd11da)
- feat(telemetry): trace settings set from Cloud win, a service decides behind an outside parent, and putnami cloud telemetry (e63b24e)
- feat(cloud): @putnami/cloud hosts the agency commands and the hosted memory and missions providers (a75432f)
- feat(cloud): Cloud remote config sources refresh on an opt-in period (afc56da)
- feat(telemetry): a published event carries its trace, and its consumer continues it (c44d9e0)
- feat(telemetry): services apply the export directives and 429 delays their OTLP endpoint returns (cacad72)
- feat(telemetry): a server span parents to its client span through a proxy that rewrites traceparent (df1ecf9)
- feat(test): a Postgres suite fails instead of skipping, and runs on a native Postgres without Docker (87b4940)
- feat(cloud): a site-content section may be a declared generated output (db5189b)
- feat(features): a root may hold one file per feature, and a requirement text may be an array of sentences (0ee3222)
- feat(features): record each settled decision in its own file (e4e3854)
- feat(ci): verdict policy files state what each gap and each declaration change costs, by directory and by feature maturity (638311d)
- feat(telemetry): Go services record request metrics and traces when the environment names a collector (3d93329)
- feat(protocols): the collaboration and architecture contracts get a compatibility promise (e3c5026)
- feat(protocols): one protocol module owns the code-host slugs and their vocabulary (83922ec)
- feat(tooling): @putnami/gitlab-collaboration serves the tasks contract on GitLab issues (4d08749)

### Fixes

- fix(app): lower GOMAXPROCS to a cgroup CPU limit below it (f486711)
- fix(go): extension archives ship the docs they link, and only their own (804fb25)
- fix(cli): init reports only real errors and creates an API project on request (eb21e2e)
- fix(go): deps add keeps a module nothing imports yet (66db0d6)
- fix(go): package takes a full image reference and the project's port (20f0642)
- fix(cli): fail a named package run with no channel on and warn otherwise (4d46516)
- fix(http): describe never builds an injected dependency (7eb9d0a)
- fix(go): skip VCS stamping when the checkout's .git is a file (a3404d5)
- fix(inject): a closed scope leaves its parent's children (b6d48d7)
- fix(telemetry): each exporting process names its own service.instance.id (d3844b5)
- fix(clientgen): a consumer selected alone generates the clients of its closure and keys on them (d0e7297)
- fix(go): install pins the Go the machine runs when go.work declares none (e2fd955)
- fix: specs, ADRs and docs say what the code does, and the projects set aside are declared (b3178a1)
- fix(cli): a command option layer reaches only the steps that read it (c9c6ded)
- fix(clientgen): the runtime gate and the producer attribution are proven where the spec gate reads (862cafa)
- fix(cli): a command output directory never holds another project's outputs (27565d9)
- fix(toolchain): the Nx probe reads Nx's version, and a Go on PATH that meets the pin qualifies (9ee51d0)
- fix(go): build~tidy reports and does not cache a tidy the committed go.mod does not pin (b3798c8)
- fix(extensions): package --port declares no default, so the extensions' flags stay compatible (86fb618)
- fix(database): serialize a request's concurrent queries on its unit of work (c3b0b95)
- fix(go): serve --kill-port kills only the process listening on the port (d757ba9)
- fix(sdd): the specs ratchet refuses a stale baseline (449a2fc)
- fix(storage): a remote Put's request timeout bounds storage, not the caller's body (45c6dd2)

### Performance

- perf(go): cut per-request allocations in the HTTP layer (84db894)

### Other

- test(go): the extension tests hold under CPU load (ed10d2e)
- docs: document packaging, the image port and database setup for Go and TypeScript services (3b0b74b)
- test(client): the provider-wire heartbeat subtest tolerates a loaded host (6f65adf)
- docs(observe): putnami.dev publishes the observe reference and every tool it reads (4f8ad96)
- test(go): stage the snapshot restore failure so it holds for root (dc4c07f)
- test(tooling): every test fixture runs git without the caller's git environment (f2075f8)

## 0.4.0 — 2026-11-04

### Breaking

- feat(extension)!: providers replace the extension tool contract (74741e9)
- feat(go)!: the race detector runs on the packages a change touches (51620dc)
- feat!: the core asks extensions to expand their input selectors (bc2ff17)
- feat!: an extension manifest names its extension (fe4e1d3)
- feat!: extensions answer toolchain pins and the core installs them (6d40476)
- feat(protocols)!: templates declare no workspaceDevDependencies (a60d990)
- feat!: commit page and gRPC service inventories (050c162)
- fix(cache)!: a clientgen key reads no file a build of the run writes (bb6dece)

### Features

- feat(tooling): @putnami/linear-collaboration, a tasks provider over Linear (a87969f)
- feat(hostrpc): workspace.probe runs the workspace probes outside a workspace (029253e)
- feat(tooling): @putnami/jira-collaboration, a tasks provider over Jira Cloud (cdb0ab2)
- feat(web): agent translation and human validation of catalogs (0a9fed9)
- feat(observe): user-scope observe extension with CI detection, diff base and evidence document (e9559ea)
- feat(sdd): libraries and generated clients answer feature coverage without a copied reason (6caa78b)
- feat(protocols): past the per-task bound, keep the test cases that prove a check and the slowest ones, and report the dropped time (93b9187)
- feat(go): a check run in CI writes no source (462e141)
- feat(protocols): the last protocols own the features of their contracts (95ef1b4)
- feat(protocols): nine protocol slices own the features of their contracts (b1bfb06)
- feat(samples): the two client-matrix samples enforce a spec of their own (3a400e1)
- feat(protocols): the features protocol owns the feature of its contract (8f3edc5)
- feat(protocols): the operational protocols own the features of their contracts (d6954bf)
- feat(client): the TypeScript client generator writes a putnami.json when the client has none (a24c05e)
- feat(sdd): every project carries a feature, a spec or a featureAuthority (64d15b8)
- feat(go): the Go extension answers input-resolve for its go-embed selectors (e96daa6)
- feat(go): the Go extension answers toolchain pins for go (c74889f)
- feat(protocols): the workspace adapter declares its install inputs and its language (fed2589)
- feat(extension): a publish task declares the publish channels it serves (5f41e90)
- feat(go): the Go extension sets up a created project and edits a module's requirements (f3e0075)
- feat(extension): contract 11 declares command kinds, workloads and effects (d41461e)
- feat(dev): @putnami/dev declares the development verbs (b2b22a5)
- feat(http): a route can declare its own write timeout (dee8416)
- feat(cli): an extension declares a verb vocabulary (2739e9f)
- feat(infra): a secret requirement is named by its config key (1a9071f)
- feat(cli): an extension installs and loads its extension dependencies (d465c1b)
- feat(cli): a recorded session names the failed check's code, the declarations and the launching agent (d1baec7)
- feat(typescript): validate holds the breaking marker for stable TypeScript packages (8d66fd7)
- feat(cli): validate holds the breaking marker for the CLI's commands and flags (07f318d)
- feat(storage): read one object's metadata without listing its prefix (6d7f9f5)
- feat(events): publish to Google Cloud Pub/Sub with the framework alone (732c69c)
- feat(intelligence): add public agent-readiness extension (7b407e5)
- feat(database): the test provider provisions only the datasources a suite asks for (4da6833)
- feat(protocol): a workload's deployment declaration as a release-set member (6cdaf53)
- feat(cli): publication-v1 uploads put members in-process (2e1c87d)
- feat: a feature is a patch before 1.0, the bump follows the support catalog, and validate holds the breaking marker for Go (702137a)
- feat(cli): publish through provider operations, with every upload in-process (00650c0)

### Fixes

- fix(go): deps-edit keeps each requirement a go.work pin would raise (d653494)
- fix(app): Go describe derives capability secrets from config contributors (9a38f12)
- fix(go): a pinned tool that fails to build names its error (12bfad1)
- fix(events): Stop drains queued deliveries and reports each one it abandons as dropped (04d744c)
- fix(go): a go command that fails without output names its error (a9fcfa7)
- fix: the unanswered-upload test holds under load, and a signal during go work edit leaves no staged go.work (38140ca)
- fix(events): a publish that races Stop is delivered and drained, or refused with events.stopped (518c403)
- fix(go): a coverage profile lists each block once (97b8e56)
- fix(go): task-api go.mod lists the requirements the build adds (d615331)
- fix(deps): deps add and deps remove --dry-run write no file (ce48f61)
- fix(api): the streamed-binary check takes the spelling its test keeps (9462e0b)
- fix(go): a workload whose image another extension packages keeps its deployment step (fc162b9)
- fix(go): lint tasks drop a config-path input that no flag sets (4b87317)
- fix(go): prepare completes go.mod replaces; the CLI writes no go.mod (6218f1b)
- fix(cli): a source-bound task is stored at the binding of the tree it leaves (1d5a255)
- fix: a read-only machine token runs without refusal warnings (1a28e26)
- fix: the source-bound describe cache restamps atomically and stores only evidence it wrote (c5dccc6)
- fix(cache): a describe whose project source binding moved executes instead of replaying its evidence (378f83f)
- fix(go): framework refusals carry the error code of their status (365d0a5)
- fix(cli): the declared-edge check judges a project whose provider found no edge (6783063)
- fix(database): a caller's context bounds the wait for a datasource's first pool open (e43e924)
- fix(events): a handler asks for redelivery without an error, and a failed push logs one error with its cause (ba20213)
- fix(go): framework-written 401, 403, 404 and 500 answers carry the canonical error envelope (eceb9f4)
- fix(go): a HEAD request answers the status and headers with no body, and logs no failed write (c47839b)
- fix(go): the request log records the status a handler wrote to the wire (86c71c7)
- fix(go): a response write to a caller that left logs at INFO, not ERROR (fdcf153)
- fix(go): a caller that leaves answers 499 below ERROR, and a stalled request ends on a deadline under the write timeout (1108647)
- fix(extension-sdk): a registry upload retries a transient failure (69cb6ad)
- fix(go): files under testdata/ key the Go test cache (19ed6a6)
- fix(cli): a go test timeout is not recorded in the failure-replay cache (6c9d4d5)
- fix(go): Go and SDD validator keys ignore the generated .gen tree (caac72a)
- fix(cloud): secrets set refuses a requirement name and names the config field (f043b2b)
- fix(cli): serve ignores Git-ignored changes, and --watch=false stops its restarts (3b1b0a9)
- fix(api): a string enum parameter compiles in the generated Go client (6cbbbe9)
- fix(cli): a task that executes starts from an empty declared output directory (5863886)
- fix(http): RawBody reads up to the server's body limit (2d2b6cc)
- fix(cloud): cache the two pure-read Cloud checks and delete the two dead help tasks (1cfe71d)
- fix(cli): the baseline of a version line is its highest reachable release (cf2de85)
- fix(go): the API check reads the tags the CLI resolves (0282048)
- fix(cache): a task with no effect to replay is keyed and shared whatever its duration (ecc4d5a)
- fix(test): a test process does not see the job variables of a hosted run (232c85c)
- fix(go): the import scan skips the directories a go.mod ignore directive names (9fc26d1)
- fix(go): describe replaces a generated Go client file without leaving it absent (e9ded75)
- fix(go): an import of a workspace module that go.mod does not require is an edge and a warning (f3eb134)
- fix(cli): a local workload without platform routes qualifies once its application has started (3785578)
- fix(cache): two lanes on one tree share their keys whatever base version they resolve (c0f32da)
- fix(cli): run --args keeps a value that begins with a hyphen (5b4a32a)
- fix(app): plugins that share an address are no longer merged (68fecea)
- fix(go): include embedded files in lifecycle cache inputs (7a7868c)
- fix(events): the Pub/Sub transport retries a transient publish failure (33cec60)
- fix(http): the server keeps an idle connection open longer than the proxy in front of it, and Stop no longer races Start (f0c9195)
- fix(go): credit an import of a nested module to that module, not its required parent (f25dff6)
- fix(security): retry a failed JWKS discovery instead of keeping it for the process (284bfb3)
- fix(cli): publish --dry-run reports a version that already exists on a registry (0b3b7bf)

### Performance

- perf(cli): a hosted run serves a hit whose files no job reads (4bf426b)
- perf(cli): build and test share one generate and one describe per Go project (9aecda0)
- perf(cli): a planned write moves only the keys whose inputs it can reach (11905d3)
- perf(cli): key installed-extension tasks on the extension's implementation digest (745907a)

### Other

- test(go): the HEAD and failed-write tests wait for their handlers to return before reading the records (4a0dd7c)
- test(client): wait for the idle cancellation before checking the session context (a02c557)
- chore: each expected check lives with the project whose tests prove it (1e49e0b)
- docs: protocol docs match how extensions load and templates test runs (9539e0b)
- docs(go): the install fingerprint follows installInputs, not inputs (57b1bb4)
- docs: describe the publication uploaders (c20f816)
- build: extension projects declare the archives publish channel (cf5b5f7)
- docs: name the dev extension's version commands (d50bc14)
- test(go): the tool version probe test reports why a match failed (a3d30e9)
- refactor(extensions): the Go, TypeScript and Python batchable tasks declare their kind and phase (cb0b943)
- docs: comments name the scheduler, planner, cachekey and publication packages (aeed0ff)
- docs: name extensions validate and templates validate|test|package outside the core (8ef89c5)
- docs: name cloud infra plan outside the core (3467723)
- refactor(cli): the planner leaves internal/jobs (37316ff)
- docs: name the canonical Cloud commands outside the Cloud extension (fddabbb)
- refactor(cli): task cache keys and the remote cache client leave internal/jobs (d687bd5)
- refactor: first-party extensions declare the traits of their serve, run, package and publish commands (25c7eb9)
- refactor(cli): one conventional-commit parser for the version bump and the API check (3ab337a)
- test(events): the Pub/Sub budget test leaves a loaded runner time for a second attempt (e3e8a03)
- docs(go): the Go framework docs match the code and the module proxies (26cfebf)

## 0.3.0 — 2026-10-02

### Features

- feat(workspace): the first-use path runs on a machine with no prerequisite installed (b3db2dd)

### Fixes

- fix(cli): tasks run in a workspace that is not a git repository (755ae6d)
- fix(go): a route plugin added to an application mounts itself on the server (e3fcb4e)
- fix(contributor): the whole-workspace gate passes on hosted runners (2ef1251)

## 0.2.0 — 2026-10-01

First public release. See the root [CHANGELOG.md](../CHANGELOG.md).
