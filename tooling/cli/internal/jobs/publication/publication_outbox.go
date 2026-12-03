package publication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	"go.putnami.dev/cli/model/workspace"
	distribution "go.putnami.dev/protocol/distribution"
	extproto "go.putnami.dev/protocol/extension"
	ociproto "go.putnami.dev/protocol/oci"
	put "go.putnami.dev/protocol/put"
	registryproto "go.putnami.dev/protocol/registry"
	runtimeproto "go.putnami.dev/protocol/runtime"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/gomodpublish"
	"go.putnami.dev/sdk/extension/pkgmeta"
	"go.putnami.dev/sdk/extension/publicationoutbox"
	"go.putnami.dev/sdk/extension/putpublish"
	"go.putnami.dev/sdk/extension/releaseset"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/jobs/planner"
	"go.putnami.dev/tooling/cli/internal/jobs/scheduler"
)

// publicationOpenKey is the plan key of the node that opens the plan.
const publicationOpenKey = "putnami:publish~open"

// publicationUploadStep is the step id of every upload node.
const publicationUploadStep = "upload"

// PublicationContext gives every selected publication job of a publication-v1
// run a private outbox directory, mode 0700, and returns ctx carrying them
// (WithPublicationOutboxes) with the function that removes them. The job
// finds its directory in PUTNAMI_PUBLICATION_OUTBOX and no credential in its
// environment (scopeProcessCapabilities). A run without a publication
// provider returns ctx unchanged.
func (run *ReleaseSetRun) PublicationContext(ctx context.Context) (context.Context, func(), error) {
	if !run.Publication() || len(run.publishJobKeys) == 0 {
		return ctx, func() {}, nil
	}
	root, err := os.MkdirTemp("", "putnami-publication-")
	if err != nil {
		return ctx, func() {}, fmt.Errorf("create the publication outboxes: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	outboxes := make(map[string]string, len(run.publishJobKeys))
	for index, key := range slices.Sorted(maps.Keys(run.publishJobKeys)) {
		if _, upload := run.uploads[key]; upload {
			continue
		}
		dir := filepath.Join(root, strconv.Itoa(index))
		if err := os.Mkdir(dir, 0o700); err != nil {
			cleanup()
			return ctx, func() {}, fmt.Errorf("create the publication outboxes: %w", err)
		}
		outboxes[key] = dir
	}
	run.outboxes = outboxes
	return scheduler.WithPublicationOutboxes(ctx, outboxes), cleanup, nil
}

// attachPublication adds the publication-v1 nodes to the plan. One open node
// waits for the barrier: the tasks of the bound request's barrier commands,
// or, for a local run, every task that neither publishes nor depends on a
// publication. One upload node per selected publication job waits for that
// job and for open; it uploads what the job packed. A deploy then waits for
// the release, as without publication-v1.
func (run *ReleaseSetRun) attachPublication(planned []*jobmodel.ScheduledJob) ([]*jobmodel.ScheduledJob, map[string]scheduler.InternalJobRunner, error) {
	if run.open == nil {
		return nil, nil, errors.New("attach the publication: the plan was not bound before planning ended")
	}
	for _, member := range run.plan.SelectedMembers() {
		if err := admitPublicationMember(member, run.publicationKind(member)); err != nil {
			return nil, nil, err
		}
	}
	byKey := planner.JobsByPlanKey(planned)
	open := &jobmodel.ScheduledJob{
		Project:   releaseSetInternalProject,
		Extension: releaseSetInternalExtension,
		DependsOn: run.openDependencies(planner.SchedulableJobs(planned)),
		JobDef: &extension.JobDefinition{
			ExtensionName: releaseSetInternalExtension.Name,
			Name:          "publish~open",
			CommandName:   "publish",
			StepID:        "open",
			Kind:          "release-set",
			Traits:        extension.CommandTraits{SideEffects: extension.SideEffectsCloud},
		},
	}
	if open.Key() != publicationOpenKey {
		return nil, nil, fmt.Errorf("publication open identity = %q, want %q", open.Key(), publicationOpenKey)
	}
	if _, collides := byKey[open.Key()]; collides {
		return nil, nil, fmt.Errorf("publication open key %q collides with a planned job", open.Key())
	}
	runners := map[string]scheduler.InternalJobRunner{open.Key(): run.openRunner(open)}
	planned = append(planned, open)
	run.uploads = make(map[string]string, len(run.publishJobKeys))
	for _, publishKey := range slices.Sorted(maps.Keys(run.publishJobKeys)) {
		publish := byKey[publishKey]
		if publish == nil {
			return nil, nil, fmt.Errorf("selected publication job %q is not in the plan", publishKey)
		}
		upload := &jobmodel.ScheduledJob{
			Project:   publish.Project,
			Extension: releaseSetInternalExtension,
			DependsOn: jobmodel.DedupeSorted([]string{open.Key(), publishKey}),
			JobDef: &extension.JobDefinition{
				ExtensionName: releaseSetInternalExtension.Name,
				Name:          publish.PlanName() + "~" + publicationUploadStep,
				CommandName:   "publish",
				StepID:        publicationUploadStep,
				Kind:          "release-set",
				Traits:        extension.CommandTraits{SideEffects: extension.SideEffectsRegistry},
			},
		}
		if _, collides := byKey[upload.Key()]; collides {
			return nil, nil, fmt.Errorf("publication upload key %q collides with a planned job", upload.Key())
		}
		run.uploads[upload.Key()] = publishKey
		runners[upload.Key()] = run.uploadRunner(upload, publish, run.publishJobKeys[publishKey])
		planned = append(planned, upload)
	}
	for uploadKey, publishKey := range run.uploads {
		run.publishJobKeys[uploadKey] = run.publishJobKeys[publishKey]
	}
	planned, barrier, err := run.attachDeployBarrier(planned)
	if err != nil {
		return nil, nil, err
	}
	maps.Copy(runners, barrier)
	if err := planner.ValidatePlanDAG(planner.SchedulableJobs(planned)); err != nil {
		return nil, nil, fmt.Errorf("attach the publication: %w", err)
	}
	return planned, runners, nil
}

// publicationKind is the kind member is uploaded as: the kind its
// declared package and publish steps give it (releaseset.KindFor), which is
// the kind a plan with member attribution records. It does not depend on
// that opt-in.
func (run *ReleaseSetRun) publicationKind(member releaseset.PlannedMember) distribution.MemberKind {
	route := run.routes[releaseset.MemberKey(member.Ecosystem, member.Coordinate)]
	return releaseset.KindFor(member.Ecosystem, route.packageStep, route.publishStep)
}

// admitPublicationMember refuses, before open, a selected member the engine
// has no upload for: an ecosystem outside npm, go, oci, put and archive, or a
// Put registry member of a kind put-write/v1 does not publish. A release
// archive is the archive kind of the archive ecosystem; a config, migration,
// doc or deployment member belongs to the put ecosystem.
func admitPublicationMember(member releaseset.PlannedMember, kind distribution.MemberKind) error {
	key := printableReleaseKey(releaseset.MemberKey(member.Ecosystem, member.Coordinate))
	switch ecosystem := string(member.Ecosystem); ecosystem {
	case extproto.OutboxEcosystemNPM, extproto.OutboxEcosystemGo, extproto.OutboxEcosystemOCI:
		return nil
	case extproto.OutboxEcosystemPut, extproto.OutboxEcosystemArchive:
		_, published := put.ProfileFor(kind)
		if published && (ecosystem == extproto.OutboxEcosystemArchive) == (kind == distribution.KindArchive) {
			return nil
		}
		return fmt.Errorf("selected member %s: publication-v1 uploads no %s member of kind %q", key, ecosystem, kind)
	}
	return fmt.Errorf("selected member %s: publication-v1 uploads %s, %s, %s, %s and %s members only", key,
		extproto.OutboxEcosystemNPM, extproto.OutboxEcosystemGo, extproto.OutboxEcosystemOCI,
		extproto.OutboxEcosystemPut, extproto.OutboxEcosystemArchive)
}

// openDependencies is what open waits for. With a bound barrier, it is every
// task of a barrier command. Without one, it is every task that neither
// publishes nor depends on a task that does, so every check the run makes
// finishes before the provider issues a publish credential.
func (run *ReleaseSetRun) openDependencies(planned []*jobmodel.ScheduledJob) []string {
	var keys []string
	if len(run.barrierCommands) > 0 {
		for _, job := range planned {
			if job != nil && job.JobDef != nil && slices.Contains(run.barrierCommands, job.CommandName()) {
				keys = append(keys, job.Key())
			}
		}
		return jobmodel.DedupeSorted(keys)
	}
	byKey := planner.JobsByPlanKey(planned)
	publishes := make(map[string]bool, len(planned))
	var reaches func(key string, visiting map[string]bool) bool
	reaches = func(key string, visiting map[string]bool) bool {
		if known, ok := publishes[key]; ok {
			return known
		}
		job := byKey[key]
		if job == nil || job.JobDef == nil || visiting[key] {
			return false
		}
		visiting[key] = true
		result := scheduler.HasExternalEffects(job)
		for _, dependency := range job.DependsOn {
			if result {
				break
			}
			result = reaches(dependency, visiting)
		}
		publishes[key] = result
		return result
	}
	for _, job := range planned {
		if job == nil || job.JobDef == nil || job.Project == nil {
			continue
		}
		if !reaches(job.Key(), map[string]bool{}) {
			keys = append(keys, job.Key())
		}
	}
	return jobmodel.DedupeSorted(keys)
}

// openRunner opens the plan once every task open waits for succeeded and
// nothing in the run failed.
func (run *ReleaseSetRun) openRunner(open *jobmodel.ScheduledJob) scheduler.InternalJobRunner {
	return func(ctx context.Context, results map[string]*jobmodel.JobResult) *jobmodel.JobResult {
		if waiting := unsatisfiedDependency(open, results); waiting != "" {
			return &jobmodel.JobResult{Status: "skipped", Error: &jobmodel.JobError{Message: fmt.Sprintf("the plan is not opened: %s did not succeed", waiting)}}
		}
		for key, result := range results {
			if result != nil && (result.Status == "failed" || result.Status == "canceled") {
				return &jobmodel.JobResult{Status: "skipped", Error: &jobmodel.JobError{Message: fmt.Sprintf("the plan is not opened: %s %s", key, result.Status)}}
			}
		}
		if run.dryRun {
			return &jobmodel.JobResult{Status: "success"}
		}
		if err := run.publication.Open(ctx, run.open); err != nil {
			return releaseSetFailure(fmt.Errorf("release-set publish: %w", err))
		}
		return &jobmodel.JobResult{Status: "success"}
	}
}

// uploadRunner uploads what publish packed for memberKeys, once publish and
// open succeeded.
func (run *ReleaseSetRun) uploadRunner(upload, publish *jobmodel.ScheduledJob, memberKeys []string) scheduler.InternalJobRunner {
	return func(ctx context.Context, results map[string]*jobmodel.JobResult) *jobmodel.JobResult {
		if waiting := unsatisfiedDependency(upload, results); waiting != "" {
			return &jobmodel.JobResult{Status: "skipped", Error: &jobmodel.JobError{Message: fmt.Sprintf("nothing is uploaded for %s: %s did not succeed", printableReleaseKeys(memberKeys), waiting)}}
		}
		if run.dryRun {
			return &jobmodel.JobResult{Status: "success"}
		}
		published, err := run.uploadOutbox(ctx, publish, memberKeys)
		if err != nil {
			return releaseSetFailure(fmt.Errorf("upload %s: %w", printableReleaseKeys(memberKeys), err))
		}
		result := &jobmodel.JobResult{Status: "success"}
		for _, member := range published {
			result.Events = append(result.Events, publishedMemberRawEvent(member))
		}
		return result
	}
}

// unsatisfiedDependency is the first dependency of job that did not succeed,
// "" when every one did.
func unsatisfiedDependency(job *jobmodel.ScheduledJob, results map[string]*jobmodel.JobResult) string {
	for _, dependency := range job.DependsOn {
		if !scheduler.CapabilityAncestorSatisfied(results[dependency]) {
			return dependency
		}
	}
	return ""
}

// uploadOutbox reads the outbox publish packed, checks every packed member
// against the plan before any upload, and sends each to the provider's
// upload, which uploads it with a credential the provider holds. A job that
// packed nothing wrote no descriptor: it published, or skipped, on its own
// route. A Config job publishes the member of each environment of its
// project; every other job publishes one member.
func (run *ReleaseSetRun) uploadOutbox(ctx context.Context, publish *jobmodel.ScheduledJob, memberKeys []string) ([]*extproto.PublishedMember, error) {
	root := run.outboxes[publish.Key()]
	if root == "" {
		return nil, errors.New("the publication job had no outbox")
	}
	if _, err := os.Lstat(filepath.Join(root, extproto.PublicationOutboxDescriptor)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	outbox, err := publicationoutbox.Read(root)
	if err != nil {
		return nil, err
	}
	plannedByKey := make(map[string]releaseset.PlannedMember, len(memberKeys))
	for _, memberKey := range memberKeys {
		planned, ok := run.selectedMember(memberKey)
		if !ok {
			return nil, fmt.Errorf("the plan does not select %s", printableReleaseKey(memberKey))
		}
		plannedByKey[memberKey] = planned
	}
	// The descriptor names each member once (publicationoutbox.Read), so a
	// job uploads each of its members at most once.
	packedMembers := make([]releaseset.PlannedMember, 0, len(outbox.Descriptor.Members))
	for _, packed := range outbox.Descriptor.Members {
		key := releaseset.MemberKey(distribution.Ecosystem(packed.Ecosystem), packed.Coordinate)
		planned, mine := plannedByKey[key]
		if !mine {
			// Checked against a member of this job, the packed member names the
			// reason: not selected, or published by another job.
			planned = plannedByKey[memberKeys[0]]
		}
		if err := run.checkPacked(packed, planned); err != nil {
			return nil, err
		}
		packedMembers = append(packedMembers, planned)
	}
	published := make([]*extproto.PublishedMember, 0, len(outbox.Descriptor.Members))
	for index, packed := range outbox.Descriptor.Members {
		digest, platforms, err := run.uploadPacked(ctx, publish, outbox, packed, run.publicationKind(packedMembers[index]))
		if err != nil {
			return nil, err
		}
		published = append(published, &extproto.PublishedMember{
			Ecosystem: packed.Ecosystem, Coordinate: packed.Coordinate, Version: packed.Version, ArtifactDigest: digest,
			Platforms: platforms,
		})
	}
	return published, nil
}

func (run *ReleaseSetRun) selectedMember(key string) (releaseset.PlannedMember, bool) {
	for _, member := range run.plan.SelectedMembers() {
		if releaseset.MemberKey(member.Ecosystem, member.Coordinate) == key {
			return member, true
		}
	}
	return releaseset.PlannedMember{}, false
}

// checkPacked refuses a packed member that is not the member this job
// publishes for the plan: another member, a member the plan does not select,
// another version, or another project.
func (run *ReleaseSetRun) checkPacked(packed extproto.OutboxMember, planned releaseset.PlannedMember) error {
	key := releaseset.MemberKey(distribution.Ecosystem(packed.Ecosystem), packed.Coordinate)
	if packed.Ecosystem != string(planned.Ecosystem) || packed.Coordinate != planned.Coordinate {
		if _, selected := run.selectedMember(key); !selected {
			return fmt.Errorf("the publication job packed %s, which the plan does not select", printableReleaseKey(key))
		}
		return fmt.Errorf("the publication job packed %s, which another publication job publishes", printableReleaseKey(key))
	}
	if packed.Version != planned.Version {
		return fmt.Errorf("the publication job packed %s at version %q; the plan publishes %q", printableReleaseKey(key), packed.Version, planned.Version)
	}
	if packed.Project != planned.ProjectID {
		return fmt.Errorf("the publication job packed %s for project %q; the plan assigns it to %q", printableReleaseKey(key), packed.Project, planned.ProjectID)
	}
	return nil
}

// uploadPacked sends one checked member of the planned kind to the
// provider's upload (PublicationProvider.Upload), for the registry the engine
// resolves for it, and returns its artifact digest: the npm tarball's, the Go
// module zip's, the OCI manifest's, or the stored Put manifest payload's,
// with the platforms of an archive. Every check that needs the project's
// declarations runs before the upload, and the answer must name the packed
// digest unless it adopted the stored version (adoptedPlatforms). An OCI
// member's published image is then recorded beside the publication job's
// output (recordPublishedImage).
func (run *ReleaseSetRun) uploadPacked(ctx context.Context, publish *jobmodel.ScheduledJob, outbox *publicationoutbox.Outbox, packed extproto.OutboxMember, kind distribution.MemberKind) (string, map[string]string, error) {
	params := &registryproto.UploadParams{PlanDigest: run.open.Plan.PlanDigest, Outbox: outbox.Root(), Member: packed}
	var image *packedImage
	var err error
	switch packed.Ecosystem {
	case extproto.OutboxEcosystemNPM:
		params.Registry, err = memberRegistryEndpoint(publish.Project, packed)
	case extproto.OutboxEcosystemGo:
		params.Registry, err = goRegistryEndpoint(publish.Project, packed.Ecosystem)
	case extproto.OutboxEcosystemOCI:
		image, err = run.checkPackedImage(publish, packed)
		if err == nil {
			params.Registry = ociproto.RegistryScheme(image.host) + "://" + image.host
		}
	case extproto.OutboxEcosystemPut, extproto.OutboxEcosystemArchive:
		params.Registry, err = putRegistryEndpoint(publish.Project)
		params.Kind = kind
	}
	if err != nil {
		return "", nil, err
	}
	answer, err := run.publication.Upload(ctx, params)
	if err != nil {
		return "", nil, err
	}
	if answer.Adopted {
		platforms, err := run.adoptedPlatforms(outbox, packed, answer)
		if err != nil {
			return "", nil, err
		}
		return answer.Digest, platforms, nil
	}
	if packedDigest := packedArtifactDigest(packed); answer.Digest != packedDigest {
		return "", nil, fmt.Errorf("the credential provider answered digest %s for %s; the publication job packed %s",
			answer.Digest, printableReleaseKey(releaseset.MemberKey(distribution.Ecosystem(packed.Ecosystem), packed.Coordinate)), packedDigest)
	}
	platforms, err := packedPlatforms(outbox, packed, answer.Platforms)
	if err != nil {
		return "", nil, err
	}
	if image != nil {
		if err := run.recordPublishedImage(publish, packed, image, answer.Digest); err != nil {
			return "", nil, err
		}
	}
	return answer.Digest, platforms, nil
}

// adoptedPlatforms accepts an upload answer that adopted the version the
// registry already holds, and returns the stored platforms it names. Only a
// put or archive member whose version names the plan's source revision
// (registryproto.VersionNamesRevision) may be adopted: an earlier attempt of
// the same commit published it. An archive answer names its stored platforms,
// which must be the platforms the packed manifest names, at other digests; a
// put answer names none.
func (run *ReleaseSetRun) adoptedPlatforms(outbox *publicationoutbox.Outbox, packed extproto.OutboxMember, answer *registryproto.UploadResult) (map[string]string, error) {
	key := printableReleaseKey(releaseset.MemberKey(distribution.Ecosystem(packed.Ecosystem), packed.Coordinate))
	switch {
	case packed.Ecosystem != extproto.OutboxEcosystemPut && packed.Ecosystem != extproto.OutboxEcosystemArchive:
		return nil, fmt.Errorf("the credential provider adopted a stored version of %s; only a put or archive member is adopted", key)
	case !registryproto.VersionNamesRevision(packed.Version, run.open.Plan.SourceRevision):
		return nil, fmt.Errorf("the credential provider adopted %s at version %s, which does not name the plan's commit %s; a retry of this commit cannot publish it",
			key, packed.Version, run.open.Plan.SourceRevision)
	case packed.Ecosystem == extproto.OutboxEcosystemArchive && len(answer.Platforms) == 0:
		return nil, fmt.Errorf("the credential provider adopted the archive member %s without its stored platforms", key)
	case packed.Ecosystem == extproto.OutboxEcosystemPut && len(answer.Platforms) > 0:
		return nil, fmt.Errorf("the credential provider answered platforms for the put member %s, which has none", key)
	case packed.Ecosystem == extproto.OutboxEcosystemPut:
		return nil, nil
	}
	// The stored archive's digests differ from the packed ones, but it covers
	// the platforms this commit's build packed.
	platforms, err := packedArchivePlatforms(outbox, packed)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(slices.Sorted(maps.Keys(platforms)), slices.Sorted(maps.Keys(answer.Platforms))) {
		return nil, fmt.Errorf("the credential provider adopted the archive member %s with platforms other than its packed manifest names", key)
	}
	return answer.Platforms, nil
}

// packedArtifactDigest is the artifact digest of a packed member: its npm
// tarball's, its Go module zip's, its OCI manifest's, or its Put manifest
// payload's. An upload answer must name it.
func packedArtifactDigest(packed extproto.OutboxMember) string {
	switch {
	case packed.NPM != nil:
		return packed.NPM.Tarball.Digest
	case packed.Go != nil:
		return packed.Go.Zip.Digest
	case packed.OCI != nil:
		return packed.OCI.Digest
	case packed.Put != nil:
		return packed.Put.Manifest.Digest
	}
	return ""
}

// packedPlatforms returns the platforms of an archive member, which its packed
// manifest names (put.ArchivePayload.Platforms), and refuses an upload answer
// that names others. The manifest is read from the outbox and must still be
// the packed bytes. Any other member has no platforms, and an answer that
// names some is refused.
func packedPlatforms(outbox *publicationoutbox.Outbox, packed extproto.OutboxMember, answered map[string]string) (map[string]string, error) {
	if packed.Ecosystem != extproto.OutboxEcosystemArchive {
		if len(answered) > 0 {
			return nil, fmt.Errorf("the credential provider answered platforms for the %s member %s, which has none", packed.Ecosystem, packed.Coordinate)
		}
		return nil, nil
	}
	platforms, err := packedArchivePlatforms(outbox, packed)
	if err != nil {
		return nil, err
	}
	if !maps.Equal(platforms, answered) {
		return nil, fmt.Errorf("the credential provider answered platforms for the archive member %s other than its packed manifest names", packed.Coordinate)
	}
	return platforms, nil
}

// packedArchivePlatforms returns the platforms the packed manifest of an
// archive member names, read from the outbox, which must still hold the
// packed bytes.
func packedArchivePlatforms(outbox *publicationoutbox.Outbox, packed extproto.OutboxMember) (map[string]string, error) {
	manifest, err := outbox.ReadFile(packed.Put.Manifest)
	if err != nil {
		return nil, err
	}
	archive, _ := put.ParseArchivePayload(manifest)
	if archive == nil {
		return nil, fmt.Errorf("the archive member %s packed a manifest that is not an archive payload", packed.Coordinate)
	}
	return archive.Platforms(), nil
}

// maxPrintedRegistry bounds a registry URL or host an upload error names.
const maxPrintedRegistry = 256

// printableRegistry is endpoint cut to maxPrintedRegistry bytes.
func printableRegistry(endpoint string) string {
	if len(endpoint) <= maxPrintedRegistry {
		return endpoint
	}
	return endpoint[:maxPrintedRegistry] + "..."
}

// memberRegistryEndpoint is the registry the npm member names, normalized by
// the managed rules (extproto.ManagedNPMRegistry). When the project declares
// registries.npm.publish, the member must name that same registry
// (registryURLIdentity): the engine sends no upload to a registry the
// declaration contradicts. Neither URL carries a credential, a query or a
// fragment, so the refusal names both, cut to maxPrintedRegistry.
func memberRegistryEndpoint(project *workspace.Project, packed extproto.OutboxMember) (string, error) {
	endpoint, err := extproto.ManagedNPMRegistry(packed.NPM.Registry)
	if err != nil {
		return "", err
	}
	declared, err := declaredRegistryEndpoint(project, packed.Ecosystem, "publish")
	if err != nil {
		return "", err
	}
	if declared == "" {
		return endpoint, nil
	}
	want, err := extproto.ManagedNPMRegistry(declared)
	if err != nil {
		return "", fmt.Errorf("registries.%s.publish: %w", packed.Ecosystem, err)
	}
	if registryURLIdentity(endpoint) != registryURLIdentity(want) {
		return "", fmt.Errorf("the publication job packed %s for the registry %q; registries.%s.publish names %q",
			packed.Coordinate, printableRegistry(endpoint), packed.Ecosystem, printableRegistry(want))
	}
	return endpoint, nil
}

// registryURLIdentity is what names the registry at a managed npm registry
// URL: its scheme, its host lowercased, its port unless it is the scheme's
// default, and its escaped path. Two URLs with the same identity name the same
// registry.
func registryURLIdentity(endpoint string) string {
	target, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	port := target.Port()
	if (target.Scheme == "https" && port == "443") || (target.Scheme == "http" && port == "80") {
		port = ""
	}
	return strings.Join([]string{target.Scheme, strings.ToLower(target.Hostname()), port, target.EscapedPath()}, "\x00")
}

// goRegistryEndpoint is the Go module origin the project's
// registries.<ecosystem>.origin entry names, as an upload endpoint
// (gomodpublish.ValidateRegistryURL). A project that declares none uploads no
// Go module.
func goRegistryEndpoint(project *workspace.Project, ecosystem string) (string, error) {
	declared, err := declaredRegistryEndpoint(project, ecosystem, "origin")
	if err != nil {
		return "", err
	}
	if declared == "" {
		return "", fmt.Errorf("no Go module origin is declared: set registries.%s.origin", ecosystem)
	}
	return gomodpublish.ValidateRegistryURL(declared)
}

// putRegistryEndpoint is the Put registry the project's registries.put entry
// names in its registry field, or the default Put registry, as an upload
// endpoint (putpublish.ValidateRegistryURL). A release archive and a config,
// migration or doc member are served from that one registry.
func putRegistryEndpoint(project *workspace.Project) (string, error) {
	declared, err := declaredRegistryEndpoint(project, extension.PutRegistryEcosystem, "registry")
	if err != nil {
		return "", err
	}
	if declared == "" {
		declared = extension.DefaultPutRegistryURL
	}
	return putpublish.ValidateRegistryURL(declared)
}

// packedImage is a checked OCI member: the registry host its repository
// names, and the image its package step built.
type packedImage struct {
	host      string
	candidate *pkgmeta.DockerManifest
}

// checkPackedImage reads the registry host an OCI member's repository names
// (ociproto.RegistryHost), which the upload reaches with that host's scheme
// (ociproto.RegistryScheme). It refuses an image for a registry host the
// project's registries.oci.publish does not name, or other than the image its
// package step built.
func (run *ReleaseSetRun) checkPackedImage(publish *jobmodel.ScheduledJob, packed extproto.OutboxMember) (*packedImage, error) {
	host, err := ociproto.RegistryHost(packed.OCI.Repository)
	if err != nil {
		return nil, fmt.Errorf("OCI repository of %s: %w", packed.Coordinate, err)
	}
	declaredHost, err := declaredOCIRegistryHost(publish.Project, packed.Ecosystem)
	if err != nil {
		return nil, err
	}
	if declaredHost != "" && declaredHost != host {
		return nil, fmt.Errorf("the publication job packed an image for %s; registries.%s.publish names %s", host, packed.Ecosystem, printableRegistry(declaredHost))
	}
	candidate, err := pkgmeta.ReadDockerManifest(run.root, publish.Project.Path)
	if err != nil {
		return nil, fmt.Errorf("read the packaged image: %w", err)
	}
	if candidate.Digest != packed.OCI.Digest {
		return nil, fmt.Errorf("the publication job packed image %s; the package step built %s", packed.OCI.Digest, candidate.Digest)
	}
	return &packedImage{host: host, candidate: candidate}, nil
}

// recordPublishedImage records the image the provider uploaded at digest
// beside the publication job's output, where a same-run consumer reads it
// (pkgmeta.PublishedImageManifestPath).
func (run *ReleaseSetRun) recordPublishedImage(publish *jobmodel.ScheduledJob, packed extproto.OutboxMember, image *packedImage, digest string) error {
	outputDir := wsproto.CommandOutputDir(run.root, publish.Project.Path, publish.CommandName())
	if err := pkgmeta.WritePublishedImageManifest(outputDir, pkgmeta.PublishedImageManifest{
		Image:           packed.OCI.Repository,
		ImmutableRef:    packed.OCI.Repository + "@" + digest,
		Digest:          digest,
		CandidateDigest: image.candidate.Digest,
		ContentHash:     image.candidate.ContentHash,
		Platform:        image.candidate.Platform,
		TargetRegistry:  image.host,
		Verified:        true,
	}); err != nil {
		return fmt.Errorf("record the published image: %w", err)
	}
	return nil
}

// declaredOCIRegistryHost is the registry host the project's
// registries.<ecosystem>.publish entry names, "" when it declares none. The
// entry is a repository prefix such as "ghcr.io/team" or a URL such as
// "https://ghcr.io/team"; both name the host "ghcr.io", normalized as an image
// repository's host is (ociproto.NormalizeRegistryHost): lowercased, with
// "docker.io" read as "index.docker.io". An entry that names no valid host is
// refused without being printed, since it may carry a credential.
func declaredOCIRegistryHost(project *workspace.Project, ecosystem string) (string, error) {
	declared, err := declaredRegistryEndpoint(project, ecosystem, "publish")
	if err != nil || declared == "" {
		return "", err
	}
	host, _, _ := strings.Cut(declared, "/")
	if strings.Contains(declared, "://") {
		target, err := url.Parse(declared)
		if err != nil || target.User != nil {
			return "", fmt.Errorf("registries.%s.publish is not a registry URL without credentials", ecosystem)
		}
		host = target.Host
	}
	registry, err := ociproto.NormalizeRegistryHost(host)
	if err != nil {
		return "", fmt.Errorf("registries.%s.publish names no registry host", ecosystem)
	}
	return registry, nil
}

// declaredRegistryEndpoint reads field of the project's registries entry for
// ecosystem, "" when the project declares no such entry or field. The
// workspace keys its registries by ecosystem id, the id an outbox member
// names.
func declaredRegistryEndpoint(project *workspace.Project, ecosystem, field string) (string, error) {
	if project == nil {
		return "", nil
	}
	raw, ok := project.Registries[ecosystem]
	if !ok || len(raw) == 0 {
		return "", nil
	}
	var entry map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entry); err != nil {
		return "", fmt.Errorf("registries.%s: %w", ecosystem, err)
	}
	value, ok := entry[field]
	if !ok {
		return "", nil
	}
	var endpoint string
	if err := json.Unmarshal(value, &endpoint); err != nil {
		return "", fmt.Errorf("registries.%s.%s is not a string", ecosystem, field)
	}
	return strings.TrimRight(strings.TrimSpace(endpoint), "/"), nil
}

// publishedMemberRawEvent is the published-member event an upload node
// reports, in the shape the reconciliation reads (parsePublishedMemberEvent),
// with the artifact envelope a publication job's own event carries: the
// ecosystem as its id and the coordinate as its name.
func publishedMemberRawEvent(member *extproto.PublishedMember) jobmodel.RawJobEvent {
	data := map[string]any{
		"id":             member.Ecosystem,
		"name":           member.Coordinate,
		"kind":           extproto.PublishedMemberEventKind,
		"ecosystem":      member.Ecosystem,
		"coordinate":     member.Coordinate,
		"version":        member.Version,
		"artifactDigest": member.ArtifactDigest,
	}
	if len(member.Platforms) > 0 {
		platforms := make(map[string]any, len(member.Platforms))
		for platform, digest := range member.Platforms {
			platforms[platform] = digest
		}
		data["platforms"] = platforms
	}
	return jobmodel.RawJobEvent{Version: runtimeproto.MaxKnownProtocolVersion, Type: jobmodel.EventTypeArtifact, Data: data}
}

// ensureEngineUploadedPutMembers refuses a publication-v1 release in which a
// put or archive member was not uploaded by an engine upload node: a
// published-member event from any other node, or a selected member no upload
// node published. A publication job holds no publish credential and packs a
// Put registry member into its outbox; an event it reports for one names
// bytes the engine never uploaded.
func (run *ReleaseSetRun) ensureEngineUploadedPutMembers(results map[string]*jobmodel.JobResult) error {
	if !run.Publication() {
		return nil
	}
	uploaded := map[string]bool{}
	var foreign []string
	for resultKey, result := range results {
		if result == nil {
			continue
		}
		for _, event := range result.Events {
			kind, _ := event.Data["kind"].(string)
			ecosystem, _ := event.Data["ecosystem"].(string)
			if event.Type != jobmodel.EventTypeArtifact || kind != extproto.PublishedMemberEventKind ||
				(ecosystem != extproto.OutboxEcosystemPut && ecosystem != extproto.OutboxEcosystemArchive) {
				continue
			}
			coordinate, _ := event.Data["coordinate"].(string)
			key := releaseset.MemberKey(distribution.Ecosystem(ecosystem), coordinate)
			if publishJob, upload := run.uploads[resultKey]; upload && slices.Contains(run.publishJobKeys[publishJob], key) {
				uploaded[key] = true
				continue
			}
			foreign = append(foreign, fmt.Sprintf("%s by %s", printableReleaseKey(key), resultKey))
		}
	}
	if len(foreign) > 0 {
		sort.Strings(foreign)
		return fmt.Errorf("release-set publication refused: %d put or archive member(s) were reported by a job the engine did not upload for: %s",
			len(foreign), strings.Join(foreign, "; "))
	}
	var missing []string
	for _, member := range run.plan.SelectedMembers() {
		ecosystem := string(member.Ecosystem)
		key := releaseset.MemberKey(member.Ecosystem, member.Coordinate)
		if (ecosystem == extproto.OutboxEcosystemPut || ecosystem == extproto.OutboxEcosystemArchive) && !uploaded[key] {
			missing = append(missing, printableReleaseKey(key))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("release-set publication refused: the engine uploaded no artifact for %d selected put or archive member(s): %s",
			len(missing), strings.Join(missing, "; "))
	}
	return nil
}
