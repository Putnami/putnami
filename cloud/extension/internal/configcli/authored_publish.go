package configcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	clicore "go.putnami.dev/cloud/extension/internal/clicore"
	protocfg "go.putnami.dev/protocol/config"
	"go.putnami.dev/protocol/config/authoredmember"
	wsproto "go.putnami.dev/protocol/workspace"
)

const (
	// AuthoredConfigEnvironment is the environment every project with a Config
	// namespace publishes a native Config member for. Each other environment
	// of putnami.ci.json that selects the project publishes its own
	// (ConfigEnvironments).
	AuthoredConfigEnvironment = protocfg.ProdEnvironment
	configMemberDirectory     = "config-member"
	configMemberFilename      = "member.json"
	maxVersionArtifactBytes   = 64 << 10
)

var (
	nativeConfigPart  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,254}$`)
	fullGitRevision   = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	authoredGitOutput = func(ctx context.Context, root string, args ...string) ([]byte, error) {
		command := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
		return command.Output()
	}
)

// ConfigNamespaceOptionLayers lists the project manifest option layers, in
// ascending precedence, that may declare the native Put namespace of the
// project's authored Config member. The workspace probe (which announces the
// member) and the package/publish steps (which build it) must agree on them:
// a project that declares no namespace has no Config member, so those steps
// skip instead of failing the workspace gate.
var ConfigNamespaceOptionLayers = []string{"publish", "@putnami/cloud", "@putnami/cloud:publish", "@putnami/cloud:publish-config"}

// ConfigNamespaceFromOptions resolves the declared Config namespace from parsed
// manifest options. It reports declared=false when no layer names one and
// fails closed on a value that is not one canonical native path segment.
func ConfigNamespaceFromOptions(options map[string]map[string]any) (string, bool, error) {
	namespace, declared := "", false
	for _, layer := range ConfigNamespaceOptionLayers {
		values, found := options[layer]
		if !found {
			continue
		}
		value, found := values["namespace"]
		if !found {
			continue
		}
		candidate, ok := value.(string)
		if !ok || candidate != strings.TrimSpace(candidate) || !nativeConfigPart.MatchString(candidate) {
			return "", false, fmt.Errorf("options.%s.namespace must be one canonical native path segment", layer)
		}
		namespace, declared = candidate, true
	}
	return namespace, declared, nil
}

// DeclaredConfigNamespace reads the project's manifest and resolves the Config
// namespace it declares through ConfigNamespaceFromOptions.
func DeclaredConfigNamespace(workspaceRoot, project string) (string, bool, error) {
	dir, err := clicore.FindAppDir(workspaceRoot, project)
	if err != nil {
		return "", false, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "putnami.json"))
	if err != nil {
		return "", false, fmt.Errorf("read %s manifest: %w", project, err)
	}
	var manifest struct {
		Options map[string]map[string]any `json:"options"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", false, fmt.Errorf("parse %s manifest: %w", project, err)
	}
	return ConfigNamespaceFromOptions(manifest.Options)
}

// PreparedAuthoredConfig is the exact local Config member identity used by
// both the package and publish steps. Member bytes are immutable and contain
// no secret values.
//
// ProjectID is the workspace project id the release-set plan carries for the
// member: "/" + the project's workspace-relative path, never its manifest
// name. The two differ for every nested project (name "putnami.dev", path
// "sites/putnami.dev"), and the managed publish step matches the selected
// member on this id. ProjectPath holds the same value.
type PreparedAuthoredConfig struct {
	ProjectPath        string
	ProjectID          string
	Namespace          string
	Package            string
	Coordinate         string
	Version            string
	SchemaPath         string
	ValuesPaths        []string
	Member             authoredmember.AuthoredMember
	PackagedMemberPath string
	// Environment is the environment the member configures.
	Environment string
}

// AuthoredConfigCoordinate derives the one native Put coordinate owned by a
// Config project. It has no dependency on language bundle naming.
func AuthoredConfigCoordinate(namespace, project string) (string, error) {
	namespace = strings.TrimSpace(namespace)
	if !nativeConfigPart.MatchString(namespace) || project == "" || project != strings.TrimSpace(project) ||
		strings.HasPrefix(project, "/") || strings.HasSuffix(project, "/") || strings.Contains(project, "//") || strings.Contains(project, "..") {
		return "", fmt.Errorf("Config publication requires a canonical namespace and project")
	}
	packageName := strings.ReplaceAll(project, "/", "-") + "-config"
	if !nativeConfigPart.MatchString(packageName) {
		return "", fmt.Errorf("Config project does not map to a native Put package")
	}
	return namespace + "/" + packageName, nil
}

// PrepareAuthoredConfig builds the canonical, secret-free member from local
// schema and production values. It performs no network request and returns nil
// only for an absent schema combined with --if-present.
func PrepareAuthoredConfig(params map[string]any, args []string, workspaceRoot string, ioctx clicore.IO) (*PreparedAuthoredConfig, error) {
	clicore.AdoptPositionalApp(params, args)
	project, err := clicore.ResolveApp(params, workspaceRoot)
	if err != nil {
		return nil, err
	}
	schemaPath, found, err := resolveSchemaPath(params, workspaceRoot, project)
	if err != nil {
		return nil, err
	}
	if !found {
		if clicore.Truthy(clicore.Param(params, "if-present", "ifPresent")) {
			return nil, nil
		}
		return nil, clicore.NewError(fmt.Sprintf("no schema artifact for app %q", project), clicore.ExitUsage)
	}
	link, err := clicore.ReadCloudLink(workspaceRoot)
	if err != nil {
		return nil, err
	}
	environment := configEnvironment(clicore.FirstString(
		clicore.StringParam(params, "env", "environment"),
		clicore.StringValue(link["environment"]),
		PublishDefaultEnvironment,
	))
	// The prod member never reads putnami.ci.json: every project with a
	// Config namespace has one. Another environment's member exists only when
	// that environment selects the project (ConfigEnvironments).
	if environment != AuthoredConfigEnvironment {
		configProject, err := configProjectAt(workspaceRoot, project)
		if err != nil {
			return nil, err
		}
		environments, _ := ConfigEnvironments(workspaceRoot, configProject)
		if !slices.Contains(environments, environment) {
			return nil, clicore.NewError(fmt.Sprintf("native Config member publication supports the environments that select %s: %s, not %s", project, strings.Join(environments, ", "), environment), clicore.ExitUsage)
		}
	}
	workspaceID := clicore.StringValue(link["workspace_id"])
	// An explicit --namespace wins; otherwise the project's own manifest
	// declaration decides, exactly as the workspace probe decides whether the
	// project has a Config member at all. Undeclared means "no member": the
	// package step's --if-present skips, and only an explicit request fails.
	namespace := clicore.StringParam(params, "namespace")
	if namespace == "" {
		declared, found, err := DeclaredConfigNamespace(workspaceRoot, project)
		if err != nil {
			return nil, clicore.NewError(err.Error(), clicore.ExitUsage)
		}
		if !found {
			if clicore.Truthy(clicore.Param(params, "if-present", "ifPresent")) {
				return nil, nil
			}
			return nil, clicore.NewError(fmt.Sprintf("app %q declares no native Config namespace: set options[\"@putnami/cloud:publish-config\"].namespace or pass --namespace", project), clicore.ExitUsage)
		}
		namespace = declared
	}
	coordinate, err := AuthoredConfigEnvironmentCoordinate(namespace, project, environment)
	if err != nil {
		return nil, clicore.NewError(err.Error(), clicore.ExitUsage)
	}
	packageName := strings.TrimPrefix(coordinate, namespace+"/")

	schemaDoc, _, err := loadSchemaManifest(schemaPath)
	if err != nil {
		return nil, err
	}
	valuesPaths := resolveValuesPaths(workspaceRoot, project, environment)
	merged, err := loadAndMergeYAML(valuesPaths)
	if err != nil {
		return nil, err
	}
	normalizeSchemaManifestForPublish(schemaDoc, merged)
	blocks, err := parseSchemaBlocks(schemaDoc, schemaPath)
	if err != nil {
		return nil, err
	}
	if err := validateAuthoredArraySafety(blocks); err != nil {
		return nil, clicore.NewError(err.Error(), clicore.ExitUsage)
	}
	writes, _ := planBlockWrites(blocks, merged)
	validation, err := validateBlockWrites(schemaDoc, project, environment, writes)
	if err != nil {
		return nil, err
	}
	if err := configValidationError(validation); err != nil {
		return nil, err
	}
	placeholders, missing := publishReadinessProblems(blocks, merged)
	if len(placeholders) != 0 || len(missing) != 0 {
		problems := append([]string(nil), placeholders...)
		problems = append(problems, missing...)
		return nil, clicore.NewError(fmt.Sprintf("native Config member for %s is missing committed values: %s", environment, strings.Join(problems, ", ")), clicore.ExitUsage)
	}

	schema, references, err := normalizeAuthoredSchema(blocks, writes)
	if err != nil {
		return nil, clicore.NewError(err.Error(), clicore.ExitUsage)
	}
	projectDir, err := clicore.FindAppDir(workspaceRoot, project)
	if err != nil {
		return nil, err
	}
	schema, err = extendAuthoredSchema(projectDir, schema)
	if err != nil {
		return nil, clicore.NewError(err.Error(), clicore.ExitUsage)
	}
	authoredValues, err := authoredValues(blocks, writes)
	if err != nil {
		return nil, clicore.NewError(err.Error(), clicore.ExitUsage)
	}
	repository, revision, err := authoredSourceProvenance(ioctx.Context, workspaceRoot)
	if err != nil {
		return nil, clicore.NewError(err.Error(), clicore.ExitUsage)
	}
	version, err := authoredConfigVersion(ioctx.Version, workspaceRoot, project)
	if err != nil {
		return nil, err
	}
	projectPath, err := workspaceProjectPath(workspaceRoot, projectDir)
	if err != nil {
		return nil, err
	}
	member, err := (authoredmember.Publisher{}).Build(contextOrBackground(ioctx.Context), authoredmember.BuildAuthoredMemberRequest{
		WorkspaceID: workspaceID,
		Project:     memberProject(projectPath, project),
		Environment: environment,
		Schema:      schema,
		AuthoredLayers: []authoredmember.AuthoredLayer{{
			Name: "application", Pin: revision, Values: authoredValues,
		}},
		SecretReferences: references,
		SourceProvenance: authoredmember.SourceProvenance{Repository: repository, Revision: revision},
	})
	if err != nil {
		return nil, clicore.NewError("build native Config member: "+err.Error(), clicore.ExitUsage)
	}
	return &PreparedAuthoredConfig{
		ProjectPath: projectPath, ProjectID: projectPath,
		Namespace: namespace, Package: packageName, Coordinate: coordinate,
		Version: version, SchemaPath: schemaPath, ValuesPaths: append([]string(nil), valuesPaths...),
		Member: member, PackagedMemberPath: AuthoredConfigEnvironmentMemberPath(workspaceRoot, project, environment),
		Environment: environment,
	}, nil
}

// PrepareAuthoredConfigs prepares the member of each environment the project
// publishes one for (ConfigEnvironments), prod first. An explicit --env
// prepares that environment's member alone. It returns nil only when the
// project has no member and --if-present is set.
func PrepareAuthoredConfigs(params map[string]any, args []string, workspaceRoot string, ioctx clicore.IO) ([]*PreparedAuthoredConfig, error) {
	if clicore.StringParam(params, "env", "environment") != "" {
		prepared, err := PrepareAuthoredConfig(params, args, workspaceRoot, ioctx)
		if err != nil || prepared == nil {
			return nil, err
		}
		return []*PreparedAuthoredConfig{prepared}, nil
	}
	first := clonedParams(params)
	first["env"] = AuthoredConfigEnvironment
	prod, err := PrepareAuthoredConfig(first, args, workspaceRoot, ioctx)
	if err != nil || prod == nil {
		return nil, err
	}
	project, err := clicore.ResolveApp(first, workspaceRoot)
	if err != nil {
		return nil, err
	}
	configProject, err := configProjectAt(workspaceRoot, project)
	if err != nil {
		// Without a readable putnami.json the workspace probe announces no
		// project, so it declares no other environment's member either.
		return []*PreparedAuthoredConfig{prod}, nil
	}
	// The same set the workspace probe declares, with the same leniency.
	environments, _ := ConfigEnvironments(workspaceRoot, configProject)
	prepared := []*PreparedAuthoredConfig{prod}
	for _, environment := range environments[1:] {
		each := clonedParams(params)
		each["env"] = environment
		member, err := PrepareAuthoredConfig(each, args, workspaceRoot, ioctx)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, member)
	}
	return prepared, nil
}

func clonedParams(params map[string]any) map[string]any {
	cloned := make(map[string]any, len(params)+1)
	for key, value := range params {
		cloned[key] = value
	}
	return cloned
}

// PackageAuthoredConfig writes the exact canonical bytes of each
// environment's member, consumed later by the managed publish step. The
// atomic rename prevents a partial package artifact.
func PackageAuthoredConfig(params map[string]any, args []string, workspaceRoot string, ioctx clicore.IO) ([]*PreparedAuthoredConfig, error) {
	prepared, err := PrepareAuthoredConfigs(params, args, workspaceRoot, ioctx)
	if err != nil || prepared == nil {
		return prepared, err
	}
	for _, member := range prepared {
		if err := clicore.WriteFileAtomic(member.PackagedMemberPath, member.Member.Bytes, 0o644); err != nil {
			return nil, clicore.NewError("write native Config member: "+err.Error(), clicore.ExitAPI)
		}
	}
	return prepared, nil
}

// VerifyPackagedAuthoredConfig proves that publish consumes the package step's
// complete artifact and that rebuilding the current local inputs is byte exact.
func VerifyPackagedAuthoredConfig(ctx context.Context, prepared *PreparedAuthoredConfig) error {
	if prepared == nil {
		return clicore.NewError("native Config member is unavailable", clicore.ExitUsage)
	}
	file, err := os.Open(prepared.PackagedMemberPath)
	if err != nil {
		return clicore.NewError("read packaged Config member: "+err.Error(), clicore.ExitUsage)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, authoredmember.MaxMemberSize+1))
	if err != nil {
		return clicore.NewError("read packaged Config member: "+err.Error(), clicore.ExitUsage)
	}
	if len(data) > authoredmember.MaxMemberSize {
		return clicore.NewError("packaged Config member exceeds the size limit", clicore.ExitUsage)
	}
	if _, err := (authoredmember.Publisher{}).Validate(contextOrBackground(ctx), authoredmember.AuthoredMember{Bytes: data}); err != nil {
		return clicore.NewError("validate packaged Config member: "+err.Error(), clicore.ExitUsage)
	}
	if !bytes.Equal(data, prepared.Member.Bytes) {
		return clicore.NewError("packaged Config member differs from current canonical inputs", clicore.ExitUsage)
	}
	return nil
}

// AuthoredConfigMemberPath is the deterministic package artifact location of
// the prod member.
func AuthoredConfigMemberPath(workspaceRoot, project string) string {
	return filepath.Join(workspaceRoot, ".putnami", "out", filepath.FromSlash(strings.TrimPrefix(project, "/")), configMemberDirectory, configMemberFilename)
}

// AuthoredConfigEnvironmentMemberPath is the package artifact location of one
// environment's member: the prod member keeps AuthoredConfigMemberPath, and
// another environment's lives under config-member/<env>/.
func AuthoredConfigEnvironmentMemberPath(workspaceRoot, project, environment string) string {
	environment = configEnvironment(environment)
	if environment == AuthoredConfigEnvironment {
		return AuthoredConfigMemberPath(workspaceRoot, project)
	}
	return filepath.Join(workspaceRoot, ".putnami", "out", filepath.FromSlash(strings.TrimPrefix(project, "/")), configMemberDirectory, environment, configMemberFilename)
}

func normalizeAuthoredSchema(blocks []schemaBlock, writes []blockWrite) (authoredmember.NormalizedSchema, []authoredmember.SecretReference, error) {
	byBlock := blockWriteValues(writes)
	fields := make([]authoredmember.SchemaField, 0)
	references := make([]authoredmember.SecretReference, 0)
	for _, block := range blocks {
		for _, field := range block.Fields {
			if err := appendAuthoredSchemaField(block.Path+"."+field.Name, field, byBlock[block.Path][field.Name], &fields, &references, false, block.Optional); err != nil {
				return authoredmember.NormalizedSchema{}, nil, err
			}
		}
	}
	return authoredmember.NormalizedSchema{Fields: fields}, references, nil
}

func blockWriteValues(writes []blockWrite) map[string]map[string]any {
	byBlock := make(map[string]map[string]any, len(writes))
	for _, write := range writes {
		byBlock[write.Path] = write.Values
	}
	return byBlock
}

// appendAuthoredSchemaField normalizes one schema field. value is the
// committed value at path, which names the entries of a map that
// expandsMapEntries normalizes. optionalBlock reports that the schema marks
// the field's block optional.
func appendAuthoredSchemaField(path string, field schemaField, value any, fields *[]authoredmember.SchemaField, references *[]authoredmember.SecretReference, inArray, optionalBlock bool) error {
	kind, err := authoredFieldType(field.Type)
	if err != nil {
		return fmt.Errorf("Config field %s: %w", path, err)
	}
	// Neither runtime needs a value for a field with a default: both apply the
	// default, after a code option (confInit). Publish stores no default, so
	// such a field is not required in the member.
	required := field.Required && field.Default == nil
	if field.Sensitive {
		// Every secret is a reference, so a prepared boot binding delivers it
		// when it is set. The schema field says whether the boot needs its
		// value: Config refuses to prepare a member whose required reference
		// is not set, and skips an optional one that is not set. Neither
		// runtime needs a block the schema marks optional.
		needed := required && !optionalBlock
		*fields = append(*fields, authoredmember.SchemaField{Path: path, Type: kind, Required: needed, Sensitive: true})
		*references = append(*references, authoredmember.SecretReference{Path: path, Reference: "config-secret://" + strings.ReplaceAll(path, ".", "/")})
		return nil
	}
	if len(field.Fields) != 0 {
		if inArray {
			*fields = append(*fields, authoredmember.SchemaField{Path: path, Type: kind, Required: required})
		}
		nested, _ := value.(map[string]any)
		for _, child := range field.Fields {
			if err := appendAuthoredSchemaField(path+"."+child.Name, child, nested[child.Name], fields, references, inArray, optionalBlock); err != nil {
				return err
			}
		}
		return nil
	}
	if !inArray && expandsMapEntries(field, value) {
		return eachMapEntry(path, value, func(entryPath string, entry map[string]any) error {
			if err := validateArraySafeFields(entryPath, field.MapValues); err != nil {
				return err
			}
			for _, child := range field.MapValues {
				if err := appendAuthoredSchemaField(entryPath+"."+child.Name, child, entry[child.Name], fields, references, false, optionalBlock); err != nil {
					return err
				}
			}
			return nil
		})
	}
	*fields = append(*fields, authoredmember.SchemaField{Path: path, Type: kind, Required: required})
	if len(field.Items) != 0 {
		for _, child := range field.Items {
			if err := appendAuthoredSchemaField(path+"."+child.Name, child, nil, fields, references, true, optionalBlock); err != nil {
				return err
			}
		}
	}
	return nil
}

// expandsMapEntries reports whether the member normalizes a map entry by
// entry: its values are objects that declare a sensitive field, and the
// committed file holds at least one entry. Each entry then normalizes like a
// nested object at <map>.<key>, so its non-sensitive fields are authored
// values and each sensitive field is a secret reference at the entry's path,
// exactly as a sensitive field of a fixed object. A map whose values declare
// no sensitive field stays one opaque value, whose entries the project
// declares in schema/config-authored-fields.json.
func expandsMapEntries(field schemaField, value any) bool {
	entries, ok := value.(map[string]any)
	return field.Type == "map" && ok && len(entries) != 0 && declaresSensitiveObjectField(field.MapValues)
}

// declaresSensitiveObjectField reports a sensitive field among fields or the
// fields of their nested objects. A nested map does not count: it stays one
// opaque value unless it expands itself.
func declaresSensitiveObjectField(fields []schemaField) bool {
	for _, field := range fields {
		if field.Sensitive || declaresSensitiveObjectField(field.Fields) {
			return true
		}
	}
	return false
}

// eachMapEntry calls visit for each committed entry of a map, in key order.
// An entry key is one canonical path segment, and an entry is an object or
// empty.
func eachMapEntry(path string, value any, visit func(string, map[string]any) error) error {
	entries, _ := value.(map[string]any)
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !canonicalMapEntryKey(key) {
			return fmt.Errorf("Config map %s has entry key %q, which is not one canonical path segment", path, key)
		}
		entry, ok := entries[key].(map[string]any)
		if !ok && entries[key] != nil {
			return fmt.Errorf("Config map entry %s.%s is not a canonical object", path, key)
		}
		if err := visit(path+"."+key, entry); err != nil {
			return err
		}
	}
	return nil
}

func canonicalMapEntryKey(key string) bool {
	if key == "" || len(key) > 256 {
		return false
	}
	for _, r := range key {
		if !(r == '-' || r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func authoredFieldType(kind string) (string, error) {
	switch kind {
	case "string", "duration":
		return "string", nil
	case "int":
		return "integer", nil
	case "float":
		return "number", nil
	case "bool":
		return "boolean", nil
	case "object", "map":
		return "object", nil
	case "array":
		return "array", nil
	default:
		return "", fmt.Errorf("unsupported normalized type %q", kind)
	}
}

func authoredValues(blocks []schemaBlock, writes []blockWrite) (map[string]any, error) {
	byBlock := blockWriteValues(writes)
	values := map[string]any{}
	for _, block := range blocks {
		for _, field := range block.Fields {
			if err := appendAuthoredValue(block.Path+"."+field.Name, field, byBlock[block.Path][field.Name], values); err != nil {
				return nil, err
			}
		}
	}
	return values, nil
}

func validateAuthoredArraySafety(blocks []schemaBlock) error {
	for _, block := range blocks {
		if err := validateArraySafeFields(block.Path, block.Fields); err != nil {
			return err
		}
	}
	return nil
}

// validateArraySafeFields refuses an array among fields, or the fields of
// their nested objects, whose items declare a sensitive descendant: an array
// is one authored value, so it cannot hold a secret reference.
func validateArraySafeFields(prefix string, fields []schemaField) error {
	for _, field := range fields {
		path := prefix + "." + field.Name
		if len(field.Items) != 0 && hasSensitiveSchemaField(field.Items) {
			return fmt.Errorf("Config field %s mixes array values with sensitive descendants and cannot be published safely", path)
		}
		if err := validateArraySafeFields(path, field.Fields); err != nil {
			return err
		}
	}
	return nil
}

func appendAuthoredValue(path string, field schemaField, value any, values map[string]any) error {
	if field.Sensitive || value == nil {
		return nil
	}
	if len(field.Fields) != 0 {
		nested, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("Config field %s is not a canonical object", path)
		}
		for _, child := range field.Fields {
			if err := appendAuthoredValue(path+"."+child.Name, child, nested[child.Name], values); err != nil {
				return err
			}
		}
		return nil
	}
	if expandsMapEntries(field, value) {
		return eachMapEntry(path, value, func(entryPath string, entry map[string]any) error {
			for _, child := range field.MapValues {
				if err := appendAuthoredValue(entryPath+"."+child.Name, child, entry[child.Name], values); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if len(field.Items) != 0 && hasSensitiveSchemaField(field.Items) {
		return fmt.Errorf("Config field %s mixes array values with sensitive descendants and cannot be published safely", path)
	}
	values[path] = value
	return nil
}

func hasSensitiveSchemaField(fields []schemaField) bool {
	for _, field := range fields {
		if field.Sensitive || hasSensitiveSchemaField(field.Fields) || hasSensitiveSchemaField(field.Items) {
			return true
		}
	}
	return false
}

func authoredSourceProvenance(parent context.Context, workspaceRoot string) (string, string, error) {
	ctx, cancel := context.WithTimeout(contextOrBackground(parent), 10*time.Second)
	defer cancel()
	revisionBytes, err := authoredGitOutput(ctx, workspaceRoot, "rev-parse", "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("resolve Config source revision: %w", err)
	}
	revision := strings.TrimSpace(string(revisionBytes))
	if !fullGitRevision.MatchString(revision) {
		return "", "", fmt.Errorf("Config source revision is not a full Git object id")
	}
	remoteBytes, err := authoredGitOutput(ctx, workspaceRoot, "remote", "get-url", "origin")
	if err != nil {
		return "", "", fmt.Errorf("resolve Config source repository: %w", err)
	}
	provider, repositoryKey, err := clicore.RepositoryKeyFromRemote(strings.TrimSpace(string(remoteBytes)))
	if err != nil || provider != "github" {
		return "", "", fmt.Errorf("resolve Config source repository: canonical GitHub origin required")
	}
	return "github.com/" + repositoryKey, revision, nil
}

// authoredConfigVersion is the version the member is published at: the full
// version the job context carries for the project, the one the release-set
// plan selects members at, when it carries one; otherwise the version the
// project's build stamp, .gen/version.json, records.
func authoredConfigVersion(sessionVersion, workspaceRoot, project string) (string, error) {
	if sessionVersion != "" {
		return canonicalAuthoredConfigVersion(sessionVersion)
	}
	projectDir, err := clicore.FindAppDir(workspaceRoot, project)
	if err != nil {
		return "", err
	}
	path := filepath.Join(projectDir, ".gen", "version.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", clicore.NewError("read native Config version: "+err.Error(), clicore.ExitUsage)
	}
	if len(data) == 0 || len(data) > maxVersionArtifactBytes {
		return "", clicore.NewError("native Config version artifact is empty or oversized", clicore.ExitUsage)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return "", clicore.NewError("parse native Config version: "+err.Error(), clicore.ExitUsage)
	}
	return canonicalAuthoredConfigVersion(clicore.StringValue(document["version"]))
}

func canonicalAuthoredConfigVersion(version string) (string, error) {
	if version == "" || len(version) > 256 || version != strings.TrimSpace(version) || strings.ContainsAny(version, "/\x00\r\n") {
		return "", clicore.NewError("native Config version is not canonical", clicore.ExitUsage)
	}
	return version, nil
}

func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// memberProject is the project the member descriptor names. Control prepares
// the member for the release-set project, its workspace-relative path
// ("sites/putnami.dev"), and Config refuses a descriptor that names anything
// else, so the manifest name ("putnami.dev") would fail every nested project.
// The root project keeps its manifest name.
func memberProject(projectPath, name string) string {
	if path := strings.TrimPrefix(projectPath, "/"); path != "" {
		return path
	}
	return name
}

// workspaceProjectPath returns the project id the framework's release-set
// plan records for a project directory: "/" + its path relative to the
// workspace root without grouping folders such as "(web)", "/" for the root
// project (wsproto.ProjectIDFromPath). Symlinked roots resolve first so a
// checkout reached through an alias yields the same id as the real path.
func workspaceProjectPath(workspaceRoot, projectDir string) (string, error) {
	resolvedRoot := workspaceRoot
	if evaluated, err := filepath.EvalSymlinks(workspaceRoot); err == nil {
		resolvedRoot = evaluated
	}
	rel, err := filepath.Rel(resolvedRoot, projectDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", clicore.NewError("Config project is outside the workspace", clicore.ExitUsage)
	}
	return wsproto.ProjectIDFromPath(filepath.ToSlash(rel)), nil
}
