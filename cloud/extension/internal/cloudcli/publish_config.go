package cloudcli

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	configcli "go.putnami.dev/cloud/extension/internal/configcli"
	distributioncli "go.putnami.dev/cloud/extension/internal/distributioncli"
	distributionproto "go.putnami.dev/protocol/distribution"
	extensionproto "go.putnami.dev/protocol/extension"
	jobproto "go.putnami.dev/protocol/job"
	"go.putnami.dev/sdk/extension/releaseset"
)

func validateConfig(params map[string]any, args []string, workspaceRoot string, ioctx clicore.IO) error {
	// This is an explicit validation command, so an inherited packaging hint
	// must never turn a missing schema or namespace into a successful skip.
	delete(params, "if-present")
	delete(params, "ifPresent")
	prepared, err := configcli.PrepareAuthoredConfigs(params, args, workspaceRoot, ioctx)
	if err != nil {
		return err
	}
	if len(prepared) == 0 {
		return clicore.NewError("native Config validation produced no authored member", clicore.ExitUsage)
	}
	members := make([]map[string]any, 0, len(prepared))
	described := make([]string, 0, len(prepared))
	for _, member := range prepared {
		members = append(members, map[string]any{
			"environment": member.Environment, "coordinate": member.Coordinate, "values": member.ValuesPaths,
		})
		described = append(described, fmt.Sprintf("%s@%s for %s", member.Coordinate, member.Version, member.Environment))
	}
	first := prepared[0]
	configcli.WritePublishResult(map[string]any{
		"status": "validated", "coordinate": first.Coordinate, "version": first.Version,
		"schema": first.SchemaPath, "values": first.ValuesPaths, "members": members,
	}, params, ioctx, "Validated authored Config "+strings.Join(described, ", ")+".", nil)
	return nil
}

func validateConfigProject(params map[string]any, args []string, workspaceRoot string, ioctx clicore.IO) error {
	clicore.AdoptPositionalApp(params, args)
	project, err := clicore.ResolveApp(params, workspaceRoot)
	if err != nil {
		return err
	}
	if err := refuseConfigCheckOverrides(params, project); err != nil {
		return err
	}
	namespace, declared, err := configcli.DeclaredConfigNamespace(workspaceRoot, project)
	if err != nil {
		return err
	}
	if !declared {
		configcli.WritePublishResult(map[string]any{"status": "skipped", "reason": "no declared Config namespace"}, params, ioctx, "No declared Config namespace — skipping authored Config validation.", nil)
		return nil
	}
	// The cached check validates the prod member, which reads no
	// putnami.ci.json: its key names that member's exact files and leaves out
	// the local overrides, which a glob over every environment's files would
	// select. The package step builds, and so checks, every environment's
	// member; `putnami cloud config validate --env <env>` checks one. A
	// declared member must have a schema; missing artifacts are never a skip.
	params["env"] = configcli.AuthoredConfigEnvironment
	params["namespace"] = namespace
	return validateConfig(params, nil, workspaceRoot, ioctx)
}

// refuseConfigCheckOverrides keeps the cached ordinary check on its own
// project. The task runs from {projectRoot} and its cache key hashes that
// directory's files, so a schema override or another project's name would
// store a verdict on files the key never hashed. The own project comes from
// the working directory's putnami.json, never from a workspace walk, and
// clicore.FindAppDir resolves that name to the working directory, so a
// same-name copy elsewhere in the tree cannot change the result.
// `putnami cloud config validate` is uncached and keeps both overrides.
func refuseConfigCheckOverrides(params map[string]any, project string) error {
	if schema := clicore.StringParam(params, "schema-from", "schemaFrom"); schema != "" {
		return clicore.NewError(fmt.Sprintf("validate~cloud-config-member does not accept --schema-from (%s); run `putnami cloud config validate --schema-from %s` instead", schema, schema), clicore.ExitUsage)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	own, _ := clicore.ProjectNameAt(cwd)
	if own == "" || project != own {
		return clicore.NewError(fmt.Sprintf("validate~cloud-config-member checks only the project in its working directory %s, not %s; run `putnami cloud config validate %s` instead", cwd, project, project), clicore.ExitUsage)
	}
	return nil
}

func packageConfigMember(params map[string]any, args []string, workspaceRoot string, ioctx clicore.IO) error {
	// The step packages the member of each environment that selects the
	// project; the command's --env, which defaults to prod, does not narrow it.
	withoutEnvironment(params)
	prepared, err := configcli.PackageAuthoredConfig(params, args, workspaceRoot, ioctx)
	if err != nil {
		return err
	}
	if len(prepared) == 0 {
		configcli.WritePublishResult(map[string]any{"status": "skipped", "reason": "no config schema or declared namespace"}, params, ioctx, "No config schema or declared Config namespace — skipping Config member package.", nil)
		return nil
	}
	members := make([]map[string]any, 0, len(prepared))
	described := make([]string, 0, len(prepared))
	for _, member := range prepared {
		members = append(members, map[string]any{
			"environment": member.Environment, "coordinate": member.Coordinate,
			"artifact_digest": member.Member.Descriptor.ContentDigest,
		})
		described = append(described, member.Coordinate+"@"+member.Version)
	}
	first := prepared[0]
	configcli.WritePublishResult(map[string]any{
		"status": "packaged", "coordinate": first.Coordinate, "version": first.Version,
		"artifact_digest": first.Member.Descriptor.ContentDigest, "members": members,
	}, params, ioctx, "Packaged Config member "+strings.Join(described, ", ")+".", nil)
	return nil
}

func publishConfig(params map[string]any, args []string, workspaceRoot string, env map[string]string, ioctx clicore.IO) error {
	outbox := distributioncli.PublicationOutbox(env)
	if _, managed := params[releaseset.ContextParamName]; !managed {
		if outbox != "" {
			return distributioncli.OutboxWithoutPlanError("Config publication")
		}
		return configcli.PublishConfig(params, args, workspaceRoot, env, ioctx)
	}
	// Like the package step, the managed publish step publishes the member of
	// each environment; the command's --env defaults to prod.
	withoutEnvironment(params)
	prepared, err := configcli.PrepareAuthoredConfigs(params, args, workspaceRoot, ioctx)
	if err != nil {
		return err
	}
	if len(prepared) == 0 {
		configcli.WritePublishResult(map[string]any{"status": "skipped", "reason": "no config schema or declared namespace"}, params, ioctx, "No config schema or declared Config namespace — skipping Config member publish.", nil)
		return nil
	}
	// The project's one Config step publishes the member of each environment
	// that selects it, when the plan selects that member; a member the plan
	// keeps unchanged or reuses is not published again.
	plan, err := parseConfigMemberPlan(params)
	if err != nil {
		return clicore.NewError(err.Error(), clicore.ExitUsage)
	}
	var members []*configcli.PreparedAuthoredConfig
	var selections []releaseset.PlannedMember
	for _, member := range prepared {
		selected, publishes, err := selectedConfigMember(plan, member)
		if err != nil {
			return clicore.NewError(err.Error(), clicore.ExitUsage)
		}
		if !publishes {
			continue
		}
		if err := configcli.VerifyPackagedAuthoredConfig(ioctx.Context, member); err != nil {
			return err
		}
		members = append(members, member)
		selections = append(selections, selected)
	}
	if len(members) == 0 {
		configcli.WritePublishResult(map[string]any{"status": "skipped", "reason": "the release-set plan selects no Config member"}, params, ioctx, "The release-set plan selects no Config member of this project — nothing to publish.", nil)
		return nil
	}
	if clicore.Truthy(clicore.Param(params, "dry-run", "dryRun")) {
		report := make([]map[string]any, 0, len(members))
		for index, member := range members {
			report = append(report, map[string]any{
				"environment": member.Environment, "coordinate": member.Coordinate, "version": member.Version,
				"artifact_digest": member.Member.Descriptor.ContentDigest,
				"source_revision": selections[index].SourceRevision, "selection_fingerprint": selections[index].SelectionFingerprint,
			})
		}
		first := report[0]
		message := fmt.Sprintf("Dry run: Config member %s@%s is ready for publication.", members[0].Coordinate, members[0].Version)
		if len(members) > 1 {
			described := make([]string, 0, len(members))
			for _, member := range members {
				described = append(described, member.Coordinate+"@"+member.Version)
			}
			message = "Dry run: Config members " + strings.Join(described, ", ") + " are ready for publication."
		}
		configcli.WritePublishResult(map[string]any{
			"status": "dry-run", "coordinate": first["coordinate"], "version": first["version"],
			"artifact_digest": first["artifact_digest"], "source_revision": first["source_revision"],
			"selection_fingerprint": first["selection_fingerprint"], "members": report,
		}, params, ioctx, message, nil)
		return nil
	}
	publications := make([]distributioncli.ConfigMemberPublication, 0, len(members))
	for _, member := range members {
		publications = append(publications, distributioncli.ConfigMemberPublication{
			Namespace: member.Namespace, Package: member.Package, Version: member.Version, Payload: member.Member.Bytes,
		})
	}
	if outbox != "" {
		// publication-v1: pack every member and emit no published member; the
		// credential provider uploads them, and the engine reports them.
		packed, err := distributioncli.PackConfigMembers(outbox, selections[0].ProjectID, publications)
		if err != nil {
			return err
		}
		described := make([]string, 0, len(packed))
		for index, result := range packed {
			if !sameConfigMember(result, members[index]) {
				return clicore.NewError("Distribution packed a different Config member identity", clicore.ExitAPI)
			}
			described = append(described, result.Coordinate+"@"+result.Version)
		}
		configcli.WritePublishResult(map[string]any{
			"status": "packed", "coordinate": packed[0].Coordinate, "version": packed[0].Version, "artifact_digest": packed[0].ArtifactDigest,
			"count": len(packed),
		}, params, ioctx, "Packed Config member "+strings.Join(described, ", ")+" into the publication outbox.", nil)
		return nil
	}
	for index, publication := range publications {
		published, err := distributioncli.PublishConfigMember(params, workspaceRoot, env, ioctx, publication)
		if err != nil {
			return err
		}
		if !sameConfigMember(published, members[index]) {
			return clicore.NewError("Distribution confirmed a different Config member identity", clicore.ExitAPI)
		}
		if err := emitConfigPublishedMember(ioctx, published); err != nil {
			return err
		}
	}
	return nil
}

// withoutEnvironment drops an --env parameter, so the Config steps prepare
// the member of each environment that selects the project.
func withoutEnvironment(params map[string]any) {
	delete(params, "env")
	delete(params, "environment")
}

// sameConfigMember reports that Distribution published, or packed, exactly
// the prepared member: its coordinate, version and content digest.
func sameConfigMember(result *distributioncli.ConfigMemberPublicationResult, prepared *configcli.PreparedAuthoredConfig) bool {
	return result != nil && result.Coordinate == prepared.Coordinate && result.Version == prepared.Version &&
		result.ArtifactDigest == prepared.Member.Descriptor.ContentDigest
}

func configMemberSelection(params map[string]any, prepared *configcli.PreparedAuthoredConfig) (releaseset.PlannedMember, error) {
	plan, err := parseConfigMemberPlan(params)
	if err != nil {
		return releaseset.PlannedMember{}, err
	}
	selected, publishes, err := selectedConfigMember(plan, prepared)
	if err != nil {
		return releaseset.PlannedMember{}, err
	}
	if !publishes {
		return releaseset.PlannedMember{}, fmt.Errorf("release-set plan does not select Config member %s for project %s", prepared.Coordinate, prepared.ProjectID)
	}
	return selected, nil
}

// parseConfigMemberPlan reads the strict release-set plan of the job, and refuses a
// --channel the plan does not advance.
func parseConfigMemberPlan(params map[string]any) (*releaseset.Plan, error) {
	raw, err := json.Marshal(params[releaseset.ContextParamName])
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", releaseset.ContextParamName, err)
	}
	plan, err := releaseset.ParseParams(jobproto.Params{releaseset.ContextParamName: raw})
	if err != nil {
		return nil, err
	}
	if channel, present := params["channel"]; present {
		requested, ok := channel.(string)
		if !ok {
			return nil, fmt.Errorf("config --channel must match the strict release-set plan")
		}
		matched := false
		for _, part := range strings.Split(requested, ",") {
			name := strings.TrimSpace(part)
			if name == "" {
				continue
			}
			if !slices.Contains(plan.Channels, name) {
				return nil, fmt.Errorf("config --channel must match the strict release-set plan")
			}
			matched = true
		}
		if !matched {
			return nil, fmt.Errorf("config --channel must match the strict release-set plan")
		}
	}
	return plan, nil
}

// selectedConfigMember finds the prepared member in the plan. It reports false
// for a member the plan carries without selecting it, unchanged or reused from
// a channel head, which is not published again, and refuses a member the plan
// does not carry.
func selectedConfigMember(plan *releaseset.Plan, prepared *configcli.PreparedAuthoredConfig) (releaseset.PlannedMember, bool, error) {
	var selected *releaseset.PlannedMember
	for _, member := range plan.SelectedMembers() {
		if member.Ecosystem != distributionproto.Ecosystem("put") || member.Coordinate != prepared.Coordinate {
			continue
		}
		if member.ProjectID != prepared.ProjectID {
			return releaseset.PlannedMember{}, false, fmt.Errorf("selected Config member belongs to a different project")
		}
		if selected != nil {
			return releaseset.PlannedMember{}, false, fmt.Errorf("release-set plan selects the Config member more than once")
		}
		copy := member
		selected = &copy
	}
	if selected == nil {
		if member, known := plan.Member(distributionproto.Ecosystem("put"), prepared.Coordinate); known && member.ProjectID == prepared.ProjectID {
			return releaseset.PlannedMember{}, false, nil
		}
		return releaseset.PlannedMember{}, false, fmt.Errorf("release-set plan does not select Config member %s for project %s", prepared.Coordinate, prepared.ProjectID)
	}
	if err := selectedSourceMismatch(*selected, prepared); err != nil {
		return releaseset.PlannedMember{}, false, err
	}
	return *selected, true, nil
}

// selectedSourceMismatch refuses a prepared member whose version or source
// revision differs from the selected one. The error names the sides that
// differ, then both values of each side.
func selectedSourceMismatch(selected releaseset.PlannedMember, prepared *configcli.PreparedAuthoredConfig) error {
	preparedRevision := prepared.Member.Descriptor.SourceProvenance.Revision
	var differs []string
	if selected.Version != prepared.Version {
		differs = append(differs, "version")
	}
	if selected.SourceRevision != preparedRevision {
		differs = append(differs, "source revision")
	}
	verb := "differs"
	switch len(differs) {
	case 0:
		return nil
	case 2:
		verb = "differ"
	}
	return fmt.Errorf(
		"authored Config member %s does not match the selected immutable source: %s %s (selected version %q, source revision %q; prepared version %q, source revision %q)",
		prepared.Coordinate, strings.Join(differs, " and "), verb,
		selected.Version, selected.SourceRevision, prepared.Version, preparedRevision,
	)
}

func emitConfigPublishedMember(ioctx clicore.IO, published *distributioncli.ConfigMemberPublicationResult) error {
	if published == nil || ioctx.Artifact == nil {
		return nil
	}
	member := &extensionproto.PublishedMember{
		Ecosystem: string(cloudConfigEcosystem), Coordinate: published.Coordinate,
		Version: published.Version, ArtifactDigest: published.ArtifactDigest,
	}
	if diagnostics := extensionproto.ValidatePublishedMember(member); len(diagnostics) != 0 {
		return fmt.Errorf("refuse invalid Config publication result: %s", diagnostics[0].String())
	}
	encoded, err := json.Marshal(member)
	if err != nil {
		return fmt.Errorf("encode Config publication result: %w", err)
	}
	var data map[string]any
	if err := json.Unmarshal(encoded, &data); err != nil {
		return fmt.Errorf("encode Config publication event data: %w", err)
	}
	return ioctx.Artifact(
		"config-"+strings.NewReplacer("/", "-", "@", "").Replace(member.Coordinate),
		member.Coordinate, extensionproto.PublishedMemberEventKind, "", data,
	)
}
