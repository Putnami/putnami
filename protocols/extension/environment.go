// Environment catalog: what an extension's tools read from the process
// environment and from machine files, and how each name reaches a task.
//
// A manifest declares, in its top-level `environment` member, every variable
// name or pattern its tools read, with one class:
//
//   - setting: a project setting that changes what the tool produces and has
//     the same value on every machine. Its value is written in the workspace
//     configuration: in the tool's committed native file (File, Entry), or in
//     `options["<extension>"].environment`. A task reads it through a
//     `from: "setting"` input port, and its key folds the configured value.
//   - machine: a value that changes what the tool produces but depends on the
//     machine (a library search path, an SDK root). It reaches the task, and
//     the key of every cached task of the extension folds its digest.
//   - source: where bytes come from that a lockfile verifies, with Evidence.
//   - location: a cache, a directory or a budget, with Evidence that it does
//     not change what the tool produces.
//   - credential: a secret. Never in configuration, never in a key.
//
// Beside the variables, the catalog names the machine files the tools read
// that no switch neutralizes (their projected content is in the key), the
// fixed values the CLI sets on the extension's cached tasks, the programs its
// tools find on PATH (their resolved paths are in the key), the credential
// locations the CLI empties for a cached task that reaches no network, and
// the lockfiles of each ecosystem it resolves.
//
// Declaring the catalog, or a `setting` or `registries` input port,
// requires CLI contract EnvironmentContract: a reader below it would hand the
// tools the whole inherited environment and key the tasks without the
// settings, so the contract raises the manifest's floor.

package extension

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	diag "go.putnami.dev/protocol/diagnostic"
)

// The environment classes of a cataloged variable.
const (
	EnvironmentClassSetting    = "setting"
	EnvironmentClassMachine    = "machine"
	EnvironmentClassSource     = "source"
	EnvironmentClassLocation   = "location"
	EnvironmentClassCredential = "credential"
)

// ValidEnvironmentClasses is the closed class vocabulary in canonical order.
var ValidEnvironmentClasses = []string{
	EnvironmentClassSetting,
	EnvironmentClassMachine,
	EnvironmentClassSource,
	EnvironmentClassLocation,
	EnvironmentClassCredential,
}

// The projection kinds a machine file's exclusion names.
const (
	MachineFileExcludeXML        = "xml"
	MachineFileExcludeProperties = "properties"
	MachineFileExcludeINI        = "ini"
	MachineFileExcludeJSON       = "json"
	MachineFileExcludeTOML       = "toml"
)

// ValidMachineFileExcludeKinds is the closed projection vocabulary.
var ValidMachineFileExcludeKinds = []string{
	MachineFileExcludeINI,
	MachineFileExcludeJSON,
	MachineFileExcludeProperties,
	MachineFileExcludeTOML,
	MachineFileExcludeXML,
}

// The verification a source's lockfiles give the bytes they pin.
const (
	SourceVerifiesBytes = "bytes"
	SourceVerifiesNone  = "none"
)

// EnvironmentCatalog is a manifest's `environment` member.
type EnvironmentCatalog struct {
	// Variables maps an exact variable name, or a pattern whose only
	// metacharacter is `*`, to its class. An exact name classes a variable
	// before any pattern does, and of two patterns that match it, the one
	// with more literal characters classes it.
	Variables map[string]EnvironmentVariable `json:"variables,omitempty"`
	// MachineFiles are the files outside the workspace the tools read that no
	// fixed value neutralizes.
	MachineFiles []MachineFile `json:"machineFiles,omitempty"`
	// Fixed are the values the CLI sets on every cached task of the
	// extension, such as a switch that turns off a tool's user configuration.
	// An empty value sets the variable to the empty string. A value may name
	// {workspaceRoot} or {projectRoot}, which the CLI expands for the task.
	Fixed map[string]string `json:"fixed,omitempty"`
	// PathTools are the programs the tools find on PATH outside a locked
	// toolchain.
	PathTools []string `json:"pathTools,omitempty"`
	// CredentialLocations are the values the CLI sets on a cached task that
	// does not declare the network effect, so the credential files they
	// locate are out of its reach.
	CredentialLocations map[string]string `json:"credentialLocations,omitempty"`
	// Sources maps an ecosystem id to the lockfiles that pin its packages.
	Sources map[string]EnvironmentSource `json:"sources,omitempty"`
}

// EnvironmentVariable is the class of one cataloged name.
type EnvironmentVariable struct {
	Class string `json:"class"`
	// Evidence states why a source or location value does not change what the
	// tool produces. Required for those two classes.
	Evidence string `json:"evidence,omitempty"`
	// File is the tool's committed native file, relative to the project or
	// the workspace root, that holds a setting; valid only on a setting.
	File string `json:"file,omitempty"`
	// Entry names the setting inside File, as the tool's documentation
	// spells it; required with File.
	Entry string `json:"entry,omitempty"`
	// Default is the value a setting without File has when the workspace
	// configures none: the value its tasks run with, and the one an
	// inherited value is compared with. Valid only on an exact name of a
	// setting without File.
	Default string `json:"default,omitempty"`
}

// MachineFile is one file outside the workspace that the tools read.
type MachineFile struct {
	// Path locates the file: an absolute path, or one that starts with
	// `{home}`, `{xdgConfig}`, `{env:NAME}` or `{ancestors}/`. A `*` in a
	// segment matches every file of that name, each folded in path order.
	Path string `json:"path"`
	// Default replaces Path when Path starts with `{env:NAME}` and NAME is
	// unset or empty.
	Default string `json:"default,omitempty"`
	// Exclude lists the parts of the file left out of its digest: the
	// credentials it may hold.
	Exclude []MachineFileExclude `json:"exclude,omitempty"`
}

// MachineFileExclude is one projection of a machine file.
type MachineFileExclude struct {
	Kind string `json:"kind"`
	// Match lists element paths (xml, json, toml: slash-separated) or key
	// globs (properties, ini).
	Match []string `json:"match"`
	// Keep lists key globs of a properties projection whose keys stay in the
	// digest: a key that a keep glob names stays when that glob has more
	// literal characters than every match glob that names the key.
	Keep []string `json:"keep,omitempty"`
}

// EnvironmentSource names the lockfiles of one ecosystem.
type EnvironmentSource struct {
	// Lockfiles are project-relative globs; a project with none of them has
	// no lockfile for the ecosystem.
	Lockfiles []string `json:"lockfiles,omitempty"`
	// Verifies is `bytes` when a lockfile verifies the content of every
	// package it pins, `none` when it pins versions only.
	Verifies string `json:"verifies"`
}

// EnvironmentOptionMember is the member of an extension's option layer that
// holds the configured values of its cataloged settings.
const EnvironmentOptionMember = "environment"

// TaskInputFromSetting reads the configured value of a cataloged setting.
const TaskInputFromSetting = "setting"

// TaskInputFromRegistries reads the project's effective registry entry of
// one ecosystem.
const TaskInputFromRegistries = "registries"

// environmentNamePattern is the syntax of a cataloged name or pattern.
var environmentNamePattern = regexp.MustCompile(`^[A-Za-z_*][A-Za-z0-9_*]*$`)

// machineFilePlaceholder matches the leading placeholder of a machine file
// path.
var machineFilePlaceholder = regexp.MustCompile(`^\{(home|xdgConfig|ancestors|env:[A-Za-z_][A-Za-z0-9_]*)\}`)

// DeclaresEnvironment reports whether the manifest uses the vocabulary of
// EnvironmentContract: the catalog, or a setting or registries input port.
func DeclaresEnvironment(m *Manifest) bool {
	if m == nil {
		return false
	}
	if m.Environment != nil {
		return true
	}
	for _, task := range m.Tasks {
		for _, port := range task.Inputs {
			if port.From == TaskInputFromSetting || port.From == TaskInputFromRegistries {
				return true
			}
		}
	}
	return false
}

// MatchEnvironmentName reports whether a cataloged name or pattern matches a
// variable name. A pattern's only metacharacter is `*`.
func MatchEnvironmentName(pattern, name string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == name
	}
	matched, err := path.Match(pattern, name)
	return err == nil && matched
}

// Class returns the class the catalog gives a variable name, and whether
// any entry matches it.
func (c *EnvironmentCatalog) Class(name string) (EnvironmentVariable, bool) {
	if c == nil {
		return EnvironmentVariable{}, false
	}
	if variable, ok := c.Variables[name]; ok {
		return variable, true
	}
	best, bestSpecificity := "", -1
	for _, pattern := range c.sortedPatterns() {
		if MatchEnvironmentName(pattern, name) && patternSpecificity(pattern) > bestSpecificity {
			best, bestSpecificity = pattern, patternSpecificity(pattern)
		}
	}
	if bestSpecificity < 0 {
		return EnvironmentVariable{}, false
	}
	return c.Variables[best], true
}

// patternSpecificity is the number of literal characters of a pattern: of
// two patterns that match one name, the one with more literal characters
// classes it.
func patternSpecificity(pattern string) int {
	return len(pattern) - strings.Count(pattern, "*")
}

// NamesOfClass returns the sorted cataloged names and patterns of a class.
func (c *EnvironmentCatalog) NamesOfClass(class string) []string {
	if c == nil {
		return nil
	}
	var names []string
	for name, variable := range c.Variables {
		if variable.Class == class {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// ConfigurableSetting reports whether name is a setting the catalog lets
// `options["<extension>"].environment` hold: a setting with no native file.
func (c *EnvironmentCatalog) ConfigurableSetting(name string) bool {
	variable, ok := c.Class(name)
	return ok && variable.Class == EnvironmentClassSetting && variable.File == ""
}

func (c *EnvironmentCatalog) sortedPatterns() []string {
	var patterns []string
	for name := range c.Variables {
		if strings.Contains(name, "*") {
			patterns = append(patterns, name)
		}
	}
	sort.Strings(patterns)
	return patterns
}

// EnvironmentCatalogDigest returns the canonical digest of a catalog, or
// "" when there is none. Every cached task of an extension that declares a
// catalog folds it, so a catalog edit re-keys that extension's tasks only.
func EnvironmentCatalogDigest(c *EnvironmentCatalog) string {
	if c == nil {
		return ""
	}
	payload, err := json.Marshal(struct {
		Format  string              `json:"format"`
		Catalog *EnvironmentCatalog `json:"catalog"`
	}{"env1", c})
	if err != nil {
		panic(fmt.Sprintf("extension: environment catalog is not serializable: %v", err))
	}
	sum := sha256.Sum256(payload)
	return "env1:" + hex.EncodeToString(sum[:])
}

// ValidateEnvironment checks the catalog and the setting, registries and
// env input ports that read it.
func ValidateEnvironment(m *Manifest) []diag.Diagnostic {
	if m == nil {
		return nil
	}
	var diags []diag.Diagnostic
	if c := m.Environment; c != nil {
		diags = append(diags, validateCatalog(c)...)
		diags = append(diags, validateEnvironmentOptionName(m)...)
	}
	for _, taskName := range sortedKeys(m.Tasks) {
		task := m.Tasks[taskName]
		for _, portName := range sortedKeys(task.Inputs) {
			port := task.Inputs[portName]
			field := fmt.Sprintf("tasks.%s.inputs.%s", taskName, portName)
			if port.Ecosystem != "" && port.From != TaskInputFromRegistries {
				diags = append(diags, diag.Errorf("invalid-value", field+".ecosystem",
					"ecosystem is valid only on a %q input, not on a %q input", TaskInputFromRegistries, port.From))
			}
			switch port.From {
			case TaskInputFromSetting:
				if !m.Environment.ConfigurableSetting(portName) {
					diags = append(diags, diag.Errorf("undeclared-setting", field,
						"a %q input names a setting the environment catalog declares without a native file; %q is not one",
						TaskInputFromSetting, portName))
				}
			case TaskInputFromRegistries:
				if !ecosystemID.MatchString(port.Ecosystem) {
					diags = append(diags, diag.Errorf("required-field", field+".ecosystem",
						"a %q input names its ecosystem, matching %s", TaskInputFromRegistries, EcosystemIDPattern))
				}
			case TaskInputFromEnv:
				if variable, ok := m.Environment.Class(portName); ok && variable.Class != EnvironmentClassMachine {
					diags = append(diags, diag.Errorf("invalid-value", field,
						"an %q input reads a caller-supplied or machine value; the catalog classes %q %s",
						TaskInputFromEnv, portName, variable.Class))
				}
				if m.Environment != nil {
					if _, fixed := m.Environment.Fixed[portName]; fixed {
						diags = append(diags, diag.Errorf("invalid-value", field,
							"an %q input reads a caller-supplied or machine value; the catalog fixes %q, and its fixed value is in the catalog digest",
							TaskInputFromEnv, portName))
					}
				}
			}
		}
	}
	return diags
}

// validateEnvironmentOptionName refuses a command flag named like the option
// member that holds the catalog's settings: options["<extension>"] feeds
// the extension's command flags, so a flag `environment` would read the
// settings table as its value.
func validateEnvironmentOptionName(m *Manifest) []diag.Diagnostic {
	if len(m.Environment.NamesOfClass(EnvironmentClassSetting)) == 0 {
		return nil
	}
	var diags []diag.Diagnostic
	for _, name := range sortedKeys(m.Commands) {
		if _, ok := m.Commands[name].Flags[EnvironmentOptionMember]; ok {
			diags = append(diags, diag.Errorf("invalid-value", fmt.Sprintf("commands.%s.flags.%s", name, EnvironmentOptionMember),
				"a manifest that catalogs settings reads their values from options[\"<extension>\"].%s; no command flag may share that name",
				EnvironmentOptionMember))
		}
	}
	return diags
}

func validateCatalog(c *EnvironmentCatalog) []diag.Diagnostic {
	var diags []diag.Diagnostic
	names := sortedKeys(c.Variables)
	for _, name := range names {
		variable := c.Variables[name]
		field := "environment.variables." + name
		if !environmentNamePattern.MatchString(name) {
			diags = append(diags, diag.Errorf("invalid-value", field,
				"a cataloged name is a variable name, or a pattern whose only metacharacter is *"))
		}
		if !slices.Contains(ValidEnvironmentClasses, variable.Class) {
			diags = append(diags, diag.Errorf("invalid-enum", field+".class",
				"invalid class %q; must be one of: %s", variable.Class, strings.Join(ValidEnvironmentClasses, ", ")))
		}
		if (variable.Class == EnvironmentClassSource || variable.Class == EnvironmentClassLocation) &&
			strings.TrimSpace(variable.Evidence) == "" {
			diags = append(diags, diag.Errorf("required-field", field+".evidence",
				"a %s variable states the evidence that it does not change what the tool produces", variable.Class))
		}
		if variable.File != "" || variable.Entry != "" {
			switch {
			case variable.Class != EnvironmentClassSetting:
				diags = append(diags, diag.Errorf("invalid-value", field+".file",
					"file and entry name the native file of a setting; %q is a %s", name, variable.Class))
			case variable.File == "" || variable.Entry == "":
				diags = append(diags, diag.Errorf("required-field", field,
					"a setting held in a native file names both the file and the entry"))
			case strings.HasPrefix(variable.File, "/") || strings.Contains(variable.File, ".."):
				diags = append(diags, diag.Errorf("invalid-value", field+".file",
					"a native file is relative to the project or the workspace root"))
			}
		}
		if variable.Default != "" && (variable.Class != EnvironmentClassSetting || variable.File != "" || strings.Contains(name, "*")) {
			diags = append(diags, diag.Errorf("invalid-value", field+".default",
				"a default is the value of an exactly named setting without a native file; %q is not one", name))
		}
		for _, other := range names {
			if other <= name || !strings.Contains(name, "*") || !strings.Contains(other, "*") {
				continue
			}
			if patternSpecificity(name) == patternSpecificity(other) && patternsOverlap(name, other) {
				diags = append(diags, diag.Errorf("overlapping-environment-names", field,
					"%q and %q can match one variable and neither is more specific; give each variable one class", name, other))
			}
		}
	}
	for i, file := range c.MachineFiles {
		field := fmt.Sprintf("environment.machineFiles[%d]", i)
		diags = append(diags, validateMachineFilePath(field+".path", file.Path)...)
		if file.Default != "" {
			if !strings.HasPrefix(file.Path, "{env:") {
				diags = append(diags, diag.Errorf("invalid-value", field+".default",
					"default replaces a path that starts with {env:NAME}"))
			}
			diags = append(diags, validateMachineFilePath(field+".default", file.Default)...)
		}
		for j, exclude := range file.Exclude {
			excludeField := fmt.Sprintf("%s.exclude[%d]", field, j)
			if !slices.Contains(ValidMachineFileExcludeKinds, exclude.Kind) {
				diags = append(diags, diag.Errorf("invalid-enum", excludeField+".kind",
					"invalid kind %q; must be one of: %s", exclude.Kind, strings.Join(ValidMachineFileExcludeKinds, ", ")))
			}
			if len(exclude.Keep) > 0 && exclude.Kind != MachineFileExcludeProperties {
				diags = append(diags, diag.Errorf("invalid-value", excludeField+".keep",
					"keep names key globs of a %s projection, not of a %s one", MachineFileExcludeProperties, exclude.Kind))
			}
			if len(exclude.Match) == 0 {
				diags = append(diags, diag.Errorf("required-field", excludeField+".match",
					"an exclusion names at least one element path or key glob"))
			}
		}
	}
	for _, name := range sortedKeys(c.Fixed) {
		if !environmentNamePattern.MatchString(name) || strings.Contains(name, "*") {
			diags = append(diags, diag.Errorf("invalid-value", "environment.fixed."+name, "a fixed value names one variable"))
		}
		if _, cataloged := c.Class(name); cataloged {
			diags = append(diags, diag.Errorf("invalid-value", "environment.fixed."+name,
				"%q is both fixed and cataloged; a fixed variable has one value on every machine", name))
		}
	}
	for _, name := range sortedKeys(c.CredentialLocations) {
		if !environmentNamePattern.MatchString(name) || strings.Contains(name, "*") {
			diags = append(diags, diag.Errorf("invalid-value", "environment.credentialLocations."+name,
				"a credential location names one variable"))
		}
	}
	for i, tool := range c.PathTools {
		if tool == "" || strings.ContainsAny(tool, `/\`) {
			diags = append(diags, diag.Errorf("invalid-value", fmt.Sprintf("environment.pathTools[%d]", i),
				"a path tool is a program name, without a directory"))
		}
	}
	for _, id := range sortedKeys(c.Sources) {
		source := c.Sources[id]
		field := "environment.sources." + id
		if !ecosystemID.MatchString(id) {
			diags = append(diags, diag.Errorf("invalid-value", field, "ecosystem id %q must match %s", id, EcosystemIDPattern))
		}
		if source.Verifies != SourceVerifiesBytes && source.Verifies != SourceVerifiesNone {
			diags = append(diags, diag.Errorf("invalid-enum", field+".verifies",
				"invalid verification %q; must be one of: %s, %s", source.Verifies, SourceVerifiesBytes, SourceVerifiesNone))
		}
	}
	return diags
}

func validateMachineFilePath(field, value string) []diag.Diagnostic {
	switch {
	case value == "":
		return []diag.Diagnostic{diag.Errorf("required-field", field, "a machine file names its path")}
	case strings.HasPrefix(value, "/"):
		return nil
	case machineFilePlaceholder.MatchString(value):
		if strings.HasPrefix(value, "{ancestors}") && !strings.HasPrefix(value, "{ancestors}/") {
			return []diag.Diagnostic{diag.Errorf("invalid-value", field, "{ancestors} is followed by a relative path")}
		}
		return nil
	default:
		return []diag.Diagnostic{diag.Errorf("invalid-value", field,
			"a machine file path is absolute or starts with {home}, {xdgConfig}, {env:NAME} or {ancestors}/")}
	}
}

// patternsOverlap reports whether two cataloged names, at least one a
// pattern, can match one variable name. Each pattern's literal segments are
// compared: two patterns overlap unless a literal prefix or suffix of one
// excludes the other.
func patternsOverlap(a, b string) bool {
	if !strings.Contains(a, "*") {
		return MatchEnvironmentName(b, a)
	}
	if !strings.Contains(b, "*") {
		return MatchEnvironmentName(a, b)
	}
	prefixA, suffixA := literalEnds(a)
	prefixB, suffixB := literalEnds(b)
	if !strings.HasPrefix(prefixA, prefixB) && !strings.HasPrefix(prefixB, prefixA) {
		return false
	}
	if !strings.HasSuffix(suffixA, suffixB) && !strings.HasSuffix(suffixB, suffixA) {
		return false
	}
	return true
}

func literalEnds(pattern string) (string, string) {
	first := strings.Index(pattern, "*")
	last := strings.LastIndex(pattern, "*")
	return pattern[:first], pattern[last+1:]
}
