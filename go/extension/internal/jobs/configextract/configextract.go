// Package configextract scans Go source files for config.Config[T] calls
// and extracts config schemas to schema/config.json (committed) by default.
//
// Project config can opt into the gitignored .gen/config-schema.json fallback
// with options.generate.schema=false.
//
// Resolution covers nested object/array/map shapes by building a project-wide
// type registry (no go/packages dependency: same-project cross-package refs
// are expanded by indexing struct decls under their module-relative import
// path, and a type of another module is read from the directory `go list`
// locates its package in (see moduleLocator): a workspace module, a replace,
// the module cache or the vendor directory. A package the go command cannot
// locate fails the extraction; a standard library type remains opaque and
// serializes as `{type:"object"}` with no children). Map keys are restricted to primitive types — non-primitive
// keys produce an extraction error so manifests stay portable across the Go
// and TS extractors.
package configextract

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"

	protocfg "go.putnami.dev/protocol/config"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
)

// DefaultOutputPath is the project-relative path the config schema is emitted to.
const DefaultOutputPath = "schema/config.json"

// FallbackOutputPath is the gitignored location used when project config sets
// options.generate.schema=false.
const FallbackOutputPath = ".gen/config-schema.json"

// DeclaredProjectVersion reads the version the project declares for ITSELF in
// its own putnami.json. It returns "" when the file is absent, unreadable,
// malformed, or declares no version: the common case, where the project
// inherits its line's version.
//
// An inherited version comes from the line's tags and commit history, so
// stamping it into a file makes that file churn on every release, in every
// project at once, and a cache hit would restore it stale. A declared version is
// an input of this project alone.
//
// The read is deliberately narrow — one field of one file inside the project —
// so it stays a pure function of the project's own tree.
func DeclaredProjectVersion(projectPath string) string {
	data, err := os.ReadFile(filepath.Join(projectPath, "putnami.json"))
	if err != nil {
		return ""
	}
	var declared struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &declared); err != nil {
		return ""
	}
	return strings.TrimSpace(declared.Version)
}

// SchemaVersion is the version every config schema carries, committed or under
// .gen: the version the project declares for itself, or "0.0.0". The tasks that
// write a schema are cached on the project's tree, and a version from the line's
// history would be restored stale on a hit.
func SchemaVersion(projectPath string) string {
	if version := DeclaredProjectVersion(projectPath); version != "" {
		return version
	}
	return "0.0.0"
}

// ArtifactResult describes the files written by config schema extraction.
type ArtifactResult struct {
	SchemaPath     string
	JSONSchemaPath string
	Blocks         int
}

// resolveOutputPath returns the project-relative path where the schema should
// be written.
func resolveOutputPath(ctx *pctx.Context) string {
	if commit, ok := pctx.GenerateSchemaCommit(ctx); ok {
		if commit {
			return DefaultOutputPath
		}
		return FallbackOutputPath
	}
	return DefaultOutputPath
}

// ProjectWantsCommittedSchemas reads project.options.generate.schema. When
// the user sets it to false we still write under .gen/ but skip the project
// tree copy. Default is to commit, matching TypeScript.
func ProjectWantsCommittedSchemas(ctx *pctx.Context) bool {
	if commit, ok := pctx.GenerateSchemaCommit(ctx); ok {
		return commit
	}
	return true
}

// Run executes the config schema extraction job.
func Run(ctx *pctx.Context, emit *jsonl.Emitter, _ []string) (string, map[string]any, error) {
	emit.PhaseStart("config-extract")

	projectPath := ctx.Project.FullPath
	appName := ctx.Project.Name
	result, ok, err := WriteArtifacts(projectPath, appName, SchemaVersion(projectPath), resolveOutputPath(ctx))
	if err != nil {
		emit.PhaseEnd("config-extract", "failed")
		return "FAILED", nil, err
	}
	if !ok {
		emit.PhaseEnd("config-extract", "skipped")
		return "SKIP", map[string]any{"reason": "no config definitions found"}, nil
	}

	emit.PhaseEnd("config-extract", "success")
	return "OK", map[string]any{
		"schema":     result.SchemaPath,
		"jsonSchema": result.JSONSchemaPath,
		"blocks":     result.Blocks,
	}, nil
}

// WriteArtifacts extracts config blocks, refreshes the per-project infra
// requirements sidecar, and writes the schema manifest plus JSON Schema
// companion. outputPath is project-relative and should be either
// schema/config.json or .gen/config-schema.json for the built-in flows.
//
// The boolean return value is false when the project has no framework config
// definitions. In that case stale generated fallback artifacts are removed;
// the committed schema/config.json is left alone because it may be
// developer-owned until a cleanup migration can make ownership explicit.
func WriteArtifacts(projectPath, appName, version, outputPath string) (*ArtifactResult, bool, error) {
	configs, err := extractFromProject(projectPath)
	if err != nil {
		_ = removeInfraRequirements(projectPath)
		return nil, false, err
	}
	return writeSchemaFromBlocks(projectPath, appName, version, outputPath, configs)
}

// MergeDependencyBlocks re-extracts the workload's own config blocks, unions
// them with depBlocks — the library-owned blocks aggregated during the describe
// phase (see app.ConfigContributor) — and rewrites the schema manifest, JSON
// Schema companion, and infra secrets sidecar so a workload publishes its
// dependencies' config (and secrets) transitively. A path declared by both the
// workload and a dependency is a build error: the dependency-owned block must
// use a path the workload does not define.
//
// It is the describe-time counterpart to WriteArtifacts. WriteArtifacts emits
// the workload's own blocks during build-generate (from source); this folds the
// contributed dependency blocks in once the describe binary has surfaced them in
// the .gen config-deps fragment.
func MergeDependencyBlocks(projectPath, appName, version, outputPath string, depBlocks []protocfg.Block) (*ArtifactResult, bool, error) {
	own, err := extractFromProject(projectPath)
	if err != nil {
		_ = removeInfraRequirements(projectPath)
		return nil, false, err
	}
	merged, err := unionBlocks(own, depBlocks)
	if err != nil {
		return nil, false, err
	}
	return writeSchemaFromBlocks(projectPath, appName, version, outputPath, merged)
}

// writeSchemaFromBlocks refreshes the infra secrets sidecar from blocks and
// writes the schema manifest plus its JSON Schema companion. outputPath is
// project-relative and should be either schema/config.json or
// .gen/config-schema.json for the built-in flows.
//
// The boolean return value is false when blocks is empty. In that case stale
// generated fallback artifacts are removed; the committed schema/config.json is
// left alone because it may be developer-owned until a cleanup migration can
// make ownership explicit.
func writeSchemaFromBlocks(projectPath, appName, version, outputPath string, blocks []protocfg.Block) (*ArtifactResult, bool, error) {
	// Emit the per-project infra requirements scratch fragment from the schema's
	// sensitive fields. Runs even when no config blocks are found so a stale
	// fragment from a prior build is cleared.
	if err := writeInfraRequirements(projectPath, blocks); err != nil {
		return nil, false, err
	}

	if len(blocks) == 0 {
		_ = removeGeneratedSchemaArtifacts(projectPath)
		return nil, false, nil
	}

	schema := protocfg.SchemaManifest{
		AppName:    appName,
		Version:    version,
		SchemaHash: protocfg.ComputeSchemaHash(blocks),
		Configs:    blocks,
	}

	outPath := filepath.Join(projectPath, outputPath)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return nil, false, err
	}

	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, false, err
	}

	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return nil, false, err
	}

	// Emit a companion JSON Schema document so editor validation (VS Code
	// YAML extension, ajv-based publish-time checks, …) can consume the
	// schema without putnami-specific knowledge. The companion sits next
	// to the manifest under the same output directory.
	jsonSchemaPath := jsonSchemaCompanionPath(outPath)
	jsonSchemaData, err := json.MarshalIndent(protocfg.RenderJSONSchema(&schema), "", "  ")
	if err != nil {
		return nil, false, err
	}
	if err := os.WriteFile(jsonSchemaPath, jsonSchemaData, 0o644); err != nil {
		return nil, false, err
	}

	return &ArtifactResult{
		SchemaPath:     outPath,
		JSONSchemaPath: jsonSchemaPath,
		Blocks:         len(blocks),
	}, true, nil
}

// unionBlocks concatenates the workload's own blocks with dependency-contributed
// blocks, rejecting any path declared on both sides (or duplicated within
// depBlocks). Own blocks come first in extraction order, then dependency blocks
// in contribution order; the canonicalizer sorts by path for hashing, so the
// order does not affect the schema hash but keeps the emitted manifest
// diff-friendly.
func unionBlocks(own, dep []protocfg.Block) ([]protocfg.Block, error) {
	ownPaths := make(map[string]bool, len(own))
	for _, b := range own {
		ownPaths[b.Path] = true
	}
	conflicts := map[string]bool{}
	depSeen := map[string]bool{}
	for _, b := range dep {
		if ownPaths[b.Path] || depSeen[b.Path] {
			conflicts[b.Path] = true
		}
		depSeen[b.Path] = true
	}
	if len(conflicts) > 0 {
		quoted := make([]string, 0, len(conflicts))
		for p := range conflicts {
			quoted = append(quoted, fmt.Sprintf("%q", p))
		}
		sort.Strings(quoted)
		return nil, fmt.Errorf("config path(s) %s declared by both the workload and a dependency; a dependency-owned config block must use a path the workload does not define", strings.Join(quoted, ", "))
	}
	merged := make([]protocfg.Block, 0, len(own)+len(dep))
	merged = append(merged, own...)
	merged = append(merged, dep...)
	return merged, nil
}

func removeGeneratedSchemaArtifacts(projectPath string) error {
	for _, rel := range []string{FallbackOutputPath, jsonSchemaCompanionPath(FallbackOutputPath)} {
		if err := os.Remove(filepath.Join(projectPath, rel)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// jsonSchemaCompanionPath turns "schema/config.json" into
// "schema/config.jsonschema.json" (and the legacy ".gen" path into the
// matching companion). Keeping both files in lockstep means consumers
// can derive one path from the other without inspecting both env vars.
func jsonSchemaCompanionPath(manifestPath string) string {
	ext := filepath.Ext(manifestPath)
	base := manifestPath[:len(manifestPath)-len(ext)]
	return base + ".jsonschema" + ext
}

// extractFromProject walks the project, builds a type registry, and extracts
// every config.Config[T]("path") block found across all Go files. Returns an
// aggregated error when any resolver invariant has been violated (e.g.
// non-primitive map keys), so the manifest is never partially emitted.
func extractFromProject(projectPath string) ([]protocfg.Block, error) {
	files, err := collectGoFiles(projectPath)
	if err != nil {
		return nil, err
	}
	modulePath := readModulePath(projectPath)

	reg := newTypeRegistry(projectPath, modulePath)
	reg.modules = newModuleLocator(projectPath, modulePath)
	var parsed []*parsedFile
	for _, file := range files {
		pf := parseFile(file)
		if pf == nil {
			continue
		}
		reg.indexFile(pf)
		parsed = append(parsed, pf)
	}

	var blocks []protocfg.Block
	var allErrs []error
	// pathSources records every Config[T]("path") call site so the
	// duplicate-path error message can point at the offending file:line
	// pairs. Without these positions, a user who accidentally registers
	// the same path twice gets only the bare path back — actionable
	// telemetry is a lot more useful when it tells you where to look.
	pathSources := make(map[string][]blockSource)
	for _, pf := range parsed {
		b, sources, errs := extractBlocks(pf, reg)
		blocks = append(blocks, b...)
		allErrs = append(allErrs, errs...)
		for i, blk := range b {
			pathSources[blk.Path] = append(pathSources[blk.Path], sources[i])
		}
	}
	// Iterate sorted by path for deterministic error messages.
	dupPaths := make([]string, 0, len(pathSources))
	for path, sources := range pathSources {
		if len(sources) > 1 {
			dupPaths = append(dupPaths, path)
		}
	}
	sort.Strings(dupPaths)
	for _, path := range dupPaths {
		seen := map[string]bool{}
		uniq := make([]string, 0, len(pathSources[path]))
		for _, src := range pathSources[path] {
			key := src.String()
			if !seen[key] {
				seen[key] = true
				uniq = append(uniq, key)
			}
		}
		sort.Strings(uniq)
		allErrs = append(allErrs, fmt.Errorf("duplicate config path %q registered in %s",
			path, strings.Join(uniq, ", ")))
	}
	allErrs = append(allErrs, reg.errs...)
	if len(allErrs) > 0 {
		msgs := make([]string, len(allErrs))
		for i, e := range allErrs {
			msgs[i] = e.Error()
		}
		return nil, fmt.Errorf("config schema extraction failed:\n  - %s", strings.Join(msgs, "\n  - "))
	}
	return blocks, nil
}

// skippedDirs are project-relative directory basenames that never contain
// extractable Go source. Dotfile-prefixed directories are skipped
// generically so we don't waste I/O walking into .git, .idea, .cache,
// etc.
var skippedDirs = map[string]bool{
	"vendor":   true,
	".gen":     true,
	"testdata": true,
	".putnami": true,
	// `node_modules` doesn't normally host Go sources, but multi-language
	// monorepos pull it in next to Go packages — skip it preemptively.
	"node_modules": true,
}

func collectGoFiles(projectPath string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(projectPath, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			base := filepath.Base(path)
			// Skip dotfile directories generically, plus known no-source
			// dirs. The project root itself can be `.putnami/foo` — only
			// skip dotdirs we encounter *below* projectPath.
			if path != projectPath && (skippedDirs[base] || strings.HasPrefix(base, ".")) {
				return filepath.SkipDir
			}
			// A directory that holds its own go.mod is another module, such
			// as a generated client nested in the workload: its config blocks
			// are not this project's, and the task's key stops at its root.
			if path != projectPath {
				if info, statErr := os.Stat(filepath.Join(path, "go.mod")); statErr == nil && !info.IsDir() {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

var modulePathRe = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// readModulePath returns the module path declared in <projectPath>/go.mod, or
// "" when no go.mod is present. The module path is used to compute the
// import path of each file's containing directory.
func readModulePath(projectPath string) string {
	data, err := os.ReadFile(filepath.Join(projectPath, "go.mod"))
	if err != nil {
		return ""
	}
	m := modulePathRe.FindSubmatch(data)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// parsedFile bundles a file's AST with the metadata the resolver needs.
type parsedFile struct {
	path        string
	pkgPath     string            // import path for the file's directory
	configAlias string            // local name of the go.putnami.dev/config import (empty if not imported)
	imports     map[string]string // local alias → import path
	unaliased   []string          // import paths imported without an alias, in source order
	file        *ast.File
	fset        *token.FileSet // retained so resolver errors can include positions
}

func parseFile(filename string) *parsedFile {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	imports := make(map[string]string, len(f.Imports))
	configAlias := ""
	var unaliased []string
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		alias := ""
		if imp.Name != nil {
			alias = imp.Name.Name
		} else {
			alias = aliasFromImportPath(path)
			unaliased = append(unaliased, path)
		}
		imports[alias] = path
		if path == "go.putnami.dev/config" {
			configAlias = alias
		}
	}
	return &parsedFile{
		path:        filename,
		configAlias: configAlias,
		imports:     imports,
		unaliased:   unaliased,
		file:        f,
		fset:        fset,
	}
}

// gopkgVersionRe matches the gopkg.in SIV suffix on a basename, e.g.
// "yaml.v3" → strips ".v3" so the alias becomes "yaml".
var gopkgVersionRe = regexp.MustCompile(`\.v\d+$`)

// majorVersionRe matches the go-modules SIV suffix used in Go module
// import paths, e.g. "github.com/foo/bar/v2" where the basename is "v2"
// but the package name is "bar".
var majorVersionRe = regexp.MustCompile(`^v\d+$`)

// aliasFromImportPath approximates the package name Go assigns to an
// import when no explicit alias is given. The exact value comes from the
// `package` clause of the imported file, which we can't read for
// cross-module imports. We handle the two conventional Semantic Import
// Versioning shapes:
//
//   - gopkg.in style: "gopkg.in/yaml.v3" → "yaml"
//   - go-modules style: "github.com/foo/bar/v2" → "bar"
//
// Falls back to the plain basename otherwise, matching `go list`'s
// default for unversioned modules.
func aliasFromImportPath(path string) string {
	base := filepath.Base(path)
	if loc := gopkgVersionRe.FindStringIndex(base); loc != nil {
		return base[:loc[0]]
	}
	if majorVersionRe.MatchString(base) {
		parent := filepath.Base(filepath.Dir(path))
		if parent != "" && parent != "." && parent != "/" {
			return parent
		}
	}
	return base
}

// typeRegistry indexes every named type declaration in the project by
// (pkgPath, typeName). The package path is the module-relative import path
// of the file's directory; when no go.mod is found we fall back to the
// file's package name, which still works for single-module projects.
//
// Indexing every TypeSpec (not just struct types) lets the resolver
// follow named-type indirections like `type Database = shared.Database`
// (alias, Assign != 0) and `type DB shared.Database` (named type) until
// it lands on a concrete shape.
type typeRegistry struct {
	projectPath string
	modulePath  string
	types       map[typeRef]typeDecl
	// modules locates the sources of another module's package; nil reads
	// the project's own module only.
	modules *moduleLocator
	// loaded records the packages of other modules already read, found or
	// not, so each is read once.
	loaded map[string]bool
	// pkgNames maps an import path to the name its package clause declares,
	// for every package read.
	pkgNames map[string]string
	// errs are the packages of other modules that could not be read; the
	// extraction fails with them rather than emit an opaque type.
	errs []error
}

// typeDecl is a named type's underlying expression and the file that declares
// it: the file's package and imports resolve the names the expression uses.
type typeDecl struct {
	expr ast.Expr
	file *parsedFile
}

type typeRef struct {
	pkgPath string
	name    string
}

func newTypeRegistry(projectPath, modulePath string) *typeRegistry {
	return &typeRegistry{
		projectPath: projectPath,
		modulePath:  modulePath,
		types:       make(map[typeRef]typeDecl),
		loaded:      make(map[string]bool),
		pkgNames:    make(map[string]string),
	}
}

func (r *typeRegistry) indexFile(pf *parsedFile) {
	pf.pkgPath = r.filePkgPath(pf)
	r.pkgNames[pf.pkgPath] = pf.file.Name.Name
	for _, spec := range typeSpecs(pf.file) {
		r.types[typeRef{pkgPath: pf.pkgPath, name: spec.Name.Name}] = typeDecl{expr: spec.Type, file: pf}
	}
}

func typeSpecs(f *ast.File) []*ast.TypeSpec {
	var specs []*ast.TypeSpec
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, spec := range gd.Specs {
			if ts, ok := spec.(*ast.TypeSpec); ok {
				specs = append(specs, ts)
			}
		}
	}
	return specs
}

// filePkgPath computes the import path for a file's directory. When a
// module path is known, it is "<module>/<rel>"; otherwise the AST package
// name is used as a synthetic key.
func (r *typeRegistry) filePkgPath(pf *parsedFile) string {
	if r.modulePath == "" {
		return pf.file.Name.Name
	}
	rel, err := filepath.Rel(r.projectPath, filepath.Dir(pf.path))
	if err != nil || rel == "." {
		return r.modulePath
	}
	return r.modulePath + "/" + filepath.ToSlash(rel)
}

func (r *typeRegistry) lookup(ref typeRef) (typeDecl, bool) {
	if decl, ok := r.types[ref]; ok {
		return decl, true
	}
	r.loadPackage(ref.pkgPath)
	decl, ok := r.types[ref]
	return decl, ok
}

// importByPackageName resolves a package name a file uses without an import
// alias, whose import path does not end with that name (such as
// "example.com/tls" declaring package tlsconf): it reads the file's unaliased
// imports and matches their package clauses.
func (r *typeRegistry) importByPackageName(pf *parsedFile, name string) (string, bool) {
	for _, path := range pf.unaliased {
		if path == "C" || path == "unsafe" {
			continue // pseudo-packages: no directory, and no config type
		}
		if _, ok := r.pkgNames[path]; !ok {
			r.loadPackage(path)
		}
		if r.pkgNames[path] == name {
			return path, true
		}
	}
	return "", false
}

// loadPackage reads the type declarations of a package of another module the
// first time a config type names it. The package's non-test Go files that
// buildContext selects are read in name order, so the same declarations are
// indexed on every machine. A standard library package stays unread and its
// types opaque; a package the go command cannot locate, such as one of a
// module it cannot download, fails the extraction.
func (r *typeRegistry) loadPackage(importPath string) {
	if r.modules == nil || r.loaded[importPath] {
		return
	}
	r.loaded[importPath] = true
	dir, ok, err := r.modules.packageDir(importPath)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("read the config types of package %s: %w", importPath, err))
		return
	}
	if !ok {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		r.errs = append(r.errs, fmt.Errorf("read the config types of package %s: %w", importPath, err))
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if match, err := buildContext.MatchFile(dir, name); err != nil || !match {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		pf := parseFile(filepath.Join(dir, name))
		if pf == nil {
			continue
		}
		pf.pkgPath = importPath
		r.pkgNames[importPath] = pf.file.Name.Name
		for _, spec := range typeSpecs(pf.file) {
			ref := typeRef{pkgPath: importPath, name: spec.Name.Name}
			if _, ok := r.types[ref]; !ok {
				r.types[ref] = typeDecl{expr: spec.Type, file: pf}
			}
		}
	}
}

// blockSource pairs a path with the source position of its registration
// call, so duplicate-path errors can point at the offending line(s)
// instead of just the file name.
type blockSource struct {
	file string
	pos  token.Position
}

func (s blockSource) String() string {
	if s.pos.Line > 0 {
		return fmt.Sprintf("%s:%d", s.file, s.pos.Line)
	}
	return s.file
}

// extractBlocks finds every config.Config[T]("path") call in a parsed file
// and emits a Block for each. Returns parallel source positions so the
// caller can aggregate duplicate-path errors with line numbers, plus any
// resolver errors so the build fails atomically.
func extractBlocks(pf *parsedFile, reg *typeRegistry) ([]protocfg.Block, []blockSource, []error) {
	if pf.configAlias == "" {
		return nil, nil, nil
	}

	var blocks []protocfg.Block
	var sources []blockSource
	var errs []error
	ast.Inspect(pf.file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		idx, ok := call.Fun.(*ast.IndexExpr)
		if !ok {
			return true
		}
		sel, ok := idx.X.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != pf.configAlias || sel.Sel.Name != "Config" {
			return true
		}
		if len(call.Args) < 1 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		configPath := strings.Trim(lit.Value, `"`)

		resolver := newFieldResolver(pf, reg)
		resolver.block = configPath
		field := resolver.resolve(idx.Index)
		errs = append(errs, resolver.errs...)
		// The block's fields are taken directly from the resolved struct
		// (Type=="object" with Fields). When resolution fails the block is
		// emitted with no fields, matching pre-existing behavior.
		var fields []protocfg.FieldSchema
		if field.Type == protocfg.FieldTypeObject {
			fields = field.Fields
		}
		blocks = append(blocks, protocfg.Block{Path: configPath, Fields: fields})
		var pos token.Position
		if pf.fset != nil {
			pos = pf.fset.Position(call.Pos())
		}
		sources = append(sources, blockSource{file: pf.path, pos: pos})
		return true
	})

	return blocks, sources, errs
}

// fieldResolver walks AST type expressions and produces FieldSchemas. It
// owns the cycle-guard stack and the import alias map needed to translate
// SelectorExpr references into registry lookups. Resolution errors (e.g.
// non-primitive map keys) accumulate on the resolver and are surfaced by
// the caller — extraction never partially succeeds when a protocol
// invariant has been violated.
type fieldResolver struct {
	pf  *parsedFile
	reg *typeRegistry
	// origin is the file that registers the block, and block its path; pf
	// moves to the file that declares each type the resolver follows.
	origin *parsedFile
	block  string
	// stack contains the struct types currently being expanded. When a type
	// reappears on the stack, the resolver emits an opaque object so the
	// recursion terminates deterministically (both languages apply the same
	// rule).
	stack map[*ast.StructType]bool
	// nameStack guards against alias cycles like `type A = B; type B = A`,
	// where the indirection runs through named types instead of struct
	// pointers. Same shape as stack: a revisited name yields an opaque
	// object.
	nameStack map[typeRef]bool
	errs      []error
}

func newFieldResolver(pf *parsedFile, reg *typeRegistry) *fieldResolver {
	return &fieldResolver{
		pf:        pf,
		reg:       reg,
		origin:    pf,
		stack:     map[*ast.StructType]bool{},
		nameStack: map[typeRef]bool{},
	}
}

// recordError names the file of the type at fault and, when that file is not
// the one that registers the block, the block too: a type of another module
// can sit in the module cache, where the author of the block does not edit it.
func (r *fieldResolver) recordError(format string, args ...any) {
	prefix := r.pf.path
	if r.block != "" && r.pf != r.origin {
		prefix = fmt.Sprintf("%s (config block %q registered in %s)", r.pf.path, r.block, r.origin.path)
	}
	r.errs = append(r.errs, fmt.Errorf("%s: "+format, append([]any{prefix}, args...)...))
}

// resolve produces a FieldSchema describing the shape of a Go type
// expression. Name is left empty: callers (e.g. struct field walkers) fill
// it in.
func (r *fieldResolver) resolve(expr ast.Expr) protocfg.FieldSchema {
	switch t := expr.(type) {
	case *ast.Ident:
		if prim, ok := primitiveType(t.Name); ok {
			return protocfg.FieldSchema{Type: prim}
		}
		// Same-package named type — could be a struct, alias, or named type
		// pointing at another type. resolveNamed follows the indirection.
		ref := typeRef{pkgPath: r.pf.pkgPath, name: t.Name}
		if decl, ok := r.reg.lookup(ref); ok {
			return r.resolveNamed(ref, decl)
		}
		return protocfg.FieldSchema{Type: protocfg.FieldTypeObject}
	case *ast.StarExpr:
		return r.resolve(t.X)
	case *ast.StructType:
		return r.resolveStruct(t)
	case *ast.SelectorExpr:
		// Qualified type: pkg.TypeName.
		if ident, ok := t.X.(*ast.Ident); ok {
			importPath, imported := r.pf.imports[ident.Name]
			if t.Sel.Name == "Duration" && (importPath == "time" || (!imported && ident.Name == "time")) {
				return protocfg.FieldSchema{Type: protocfg.FieldTypeDuration}
			}
			if !imported {
				importPath, imported = r.reg.importByPackageName(r.pf, ident.Name)
			}
			if imported {
				ref := typeRef{pkgPath: importPath, name: t.Sel.Name}
				if decl, ok := r.reg.lookup(ref); ok {
					return r.resolveNamed(ref, decl)
				}
			}
		}
		return protocfg.FieldSchema{Type: protocfg.FieldTypeObject}
	case *ast.ArrayType:
		items := r.resolve(t.Elt)
		return protocfg.FieldSchema{Type: protocfg.FieldTypeArray, Items: &items}
	case *ast.MapType:
		key := r.resolve(t.Key)
		val := r.resolve(t.Value)
		if !protocfg.ValidMapKeyTypes[key.Type] {
			r.recordError("map key type %q is not a primitive; map keys must be string, int, or bool", key.Type)
			return protocfg.FieldSchema{Type: protocfg.FieldTypeMap, Keys: protocfg.FieldTypeString, Values: &val}
		}
		return protocfg.FieldSchema{Type: protocfg.FieldTypeMap, Keys: key.Type, Values: &val}
	case *ast.InterfaceType:
		return protocfg.FieldSchema{Type: protocfg.FieldTypeObject}
	default:
		return protocfg.FieldSchema{Type: protocfg.FieldTypeObject}
	}
}

// resolveNamed follows a named-type indirection. The ref identifies the
// declaration site (so alias cycles can be detected); decl holds the
// underlying type expression the registry returned and the file that declares
// it, whose package and imports resolve the names the expression uses.
func (r *fieldResolver) resolveNamed(ref typeRef, decl typeDecl) protocfg.FieldSchema {
	if r.nameStack[ref] {
		return protocfg.FieldSchema{Type: protocfg.FieldTypeObject}
	}
	r.nameStack[ref] = true
	defer delete(r.nameStack, ref)
	if decl.file != nil && decl.file != r.pf {
		outer := r.pf
		r.pf = decl.file
		defer func() { r.pf = outer }()
	}
	return r.resolve(decl.expr)
}

func (r *fieldResolver) resolveStruct(st *ast.StructType) protocfg.FieldSchema {
	if r.stack[st] {
		// Cycle: emit an opaque object so the recursion terminates with the
		// same shape that an unresolvable cross-module type would produce.
		return protocfg.FieldSchema{Type: protocfg.FieldTypeObject}
	}
	r.stack[st] = true
	defer delete(r.stack, st)

	fields := r.extractStructFields(st)
	return protocfg.FieldSchema{Type: protocfg.FieldTypeObject, Fields: fields}
}

// extractStructFields walks a struct's fields. Outer named fields are
// emitted first; embedded fields are then inlined unless a name collides
// (Go's JSON marshaling resolves shadowing by preferring the outer field).
func (r *fieldResolver) extractStructFields(st *ast.StructType) []protocfg.FieldSchema {
	var fields []protocfg.FieldSchema
	seen := map[string]bool{}

	for _, field := range st.Fields.List {
		if len(field.Names) == 0 {
			continue // embedded field — handled in the second pass
		}
		for _, name := range field.Names {
			if !name.IsExported() {
				continue
			}
			f := r.buildField(name.Name, field.Type, field.Tag)
			if f == nil {
				continue
			}
			if seen[f.Name] {
				continue
			}
			seen[f.Name] = true
			fields = append(fields, *f)
		}
	}

	for _, field := range st.Fields.List {
		if len(field.Names) != 0 {
			continue
		}
		inlined := r.resolve(field.Type)
		if inlined.Type != protocfg.FieldTypeObject {
			continue
		}
		for _, nested := range inlined.Fields {
			if seen[nested.Name] {
				continue
			}
			seen[nested.Name] = true
			fields = append(fields, nested)
		}
	}

	return fields
}

// buildField resolves a single named field's type and overlays struct tags.
// Returns nil when the field should be skipped (json:"-").
func (r *fieldResolver) buildField(goName string, typeExpr ast.Expr, tag *ast.BasicLit) *protocfg.FieldSchema {
	resolved := r.resolve(typeExpr)
	resolved.Name = goName

	if tag != nil {
		st := reflect.StructTag(strings.Trim(tag.Value, "`"))
		if jsonTag := st.Get("json"); jsonTag != "" {
			name, _, _ := strings.Cut(jsonTag, ",")
			if name == "-" {
				return nil
			}
			if name != "" {
				resolved.Name = name
			}
		}
		if def := st.Get("default"); def != "" {
			resolved.Default = def
		}
		if env := st.Get("env"); env != "" {
			resolved.Env = env
		}
		if validate := st.Get("validate"); validate != "" {
			resolved.Constraints = strings.Split(validate, ",")
			for _, c := range resolved.Constraints {
				if c == "required" {
					resolved.Required = true
				}
			}
		}
		if st.Get("sensitive") == "true" {
			resolved.Sensitive = true
		}
		if st.Get("productionUnsafeDefault") == "true" {
			resolved.ProductionUnsafeDefault = true
		}
		if desc := st.Get("desc"); desc != "" {
			resolved.Description = desc
		}
	}

	return &resolved
}

// primitiveType maps Go identifier types to the canonical protocol vocabulary.
func primitiveType(name string) (string, bool) {
	switch name {
	case "string":
		return protocfg.FieldTypeString, true
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "byte", "rune":
		return protocfg.FieldTypeInt, true
	case "float32", "float64":
		return protocfg.FieldTypeFloat, true
	case "bool":
		return protocfg.FieldTypeBool, true
	}
	return "", false
}
