package build

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.putnami.dev/sdk/extension/exec"
	"go.putnami.dev/typescript/extension/internal/project"
	"go.putnami.dev/typescript/extension/internal/toolchain"
)

// browserConditions are the package.json export conditions whose targets are
// resolved by a browser-like loader. Entrypoints reached only through one of
// them are transpiled in their own bun build invocation so code splitting can
// never place server-only modules in a chunk the browser entry imports.
// Bun has no react-native target, so react-native entries share the browser
// graph — it is the only isolated non-server graph the bundler offers.
var browserConditions = map[string]bool{
	"browser":      true,
	"react-native": true,
}

// buildTranspileArgs builds the bun build args for transpilation.
func buildTranspileArgs(projectPath, outputPath string, params TranspileParams, entrypoints, externals []string) []string {
	args := []string{"build"}
	for _, ext := range externals {
		args = append(args, "--external", ext)
	}
	args = append(args, "--outdir", outputPath)
	target := params.Target
	if target == "" {
		target = "bun"
	}
	args = append(args, "--target", target)
	args = append(args, "--root", projectPath)
	// Library output never depends on the builder's environment. An explicit
	// --env=disable keeps every process.env read, NODE_ENV included, a runtime
	// read for the consumer, and compiles JSX to the production automatic
	// runtime (react/jsx-runtime jsx/jsxs). Without it, Bun inlines the
	// builder's NODE_ENV and emits jsxDEV from react/jsx-dev-runtime whenever
	// NODE_ENV is not "production" or the project has a bunfig.toml; a
	// production consumer bundle then resolves jsxDEV to undefined.
	args = append(args, "--env=disable")
	if params.Sourcemap != "" && params.Sourcemap != "none" {
		args = append(args, "--sourcemap="+params.Sourcemap)
	}
	if params.Minify {
		// --minify-identifiers is safe again on Bun 1.4: re-bundling the
		// pre-minified ESM output (bun build / bun build --compile downstream)
		// no longer mis-binds identifiers. Validated by re-bundling and
		// compiling the minified utils/runtime dists and comparing every
		// export against the source modules.
		args = append(args, "--minify-syntax", "--minify-whitespace", "--minify-identifiers")
	}
	if params.Splitting {
		args = append(args, "--splitting", "--format=esm")
	}
	// No tsconfig argument: bun reads the tsconfig.json nearest each module it
	// builds, so a nested project or a linked dependency builds under its own.
	// bun build has no --tsconfig flag (it takes the path as an entry point and
	// emits a tsconfig.js module), and --tsconfig-override replaces the
	// tsconfig of every directory, a dependency's paths included.
	if params.MetafilePath != "" {
		args = append(args, "--metafile-md="+params.MetafilePath)
	}
	if params.stylesheetMetafile != "" {
		args = append(args, "--metafile="+params.stylesheetMetafile)
	}
	for _, ep := range entrypoints {
		args = append(args, filepath.Join(projectPath, ep))
	}
	return args
}

// RunTranspile invokes bun build for transpilation.
//
// Entrypoints are partitioned into independent build graphs (see
// entrypointPlan): the server graph — default/node/bun export conditions plus
// bin executables — and, when the package declares a browser-family export
// condition, a browser graph built with the browser target. Each graph is a
// separate bun build invocation, so `--splitting` can only emit shared chunks
// *within* a graph and server-only modules can never end up in a chunk the
// published browser entry imports. Both invocations write into the same
// --outdir with the same --root, so emitted entry paths land exactly where the
// published `exports` expect them; chunk filenames are content-hashed, so the
// two graphs can only ever agree on a name when the bytes are identical.
//
// When an entry's module graph imports CSS, bun writes the class names into
// the JavaScript and the CSS into a stylesheet, but the entry does not load
// it; after each graph, importEntryStylesheets gives each such entry the
// import of the stylesheet bun's metafile names for it.
func RunTranspile(bunBin, projectPath, outputPath string, params TranspileParams) ([]string, []string, error) {
	plan := resolveEntrypointPlan(projectPath)
	if plan.isEmpty() {
		return nil, nil, nil
	}

	var externals []string
	if params.Bundle != "bundled" {
		externals = resolveExternals(projectPath)
	}

	// The output dir must hold exactly this build's files. Bun emits
	// content-hashed shared chunks (index-<hash>.js); when a chunk's content
	// changes the hash changes and the previous file is never overwritten, so
	// lib/ accumulates stale chunks across rebuilds. npm packaging copies lib/
	// wholesale, which made the staged tarball depend on the machine's rebuild
	// history — two publishers packed different bytes for the same version and
	// the managed release-set byte verification failed. Both graphs share this
	// outdir, so clean once before the loop, never inside it.
	if err := os.RemoveAll(outputPath); err != nil {
		return nil, nil, fmt.Errorf("cleaning transpile output %s: %w", outputPath, err)
	}
	if err := os.MkdirAll(outputPath, 0o755); err != nil {
		return nil, nil, fmt.Errorf("creating transpile output %s: %w", outputPath, err)
	}

	// bun's JSON metafile names the stylesheet of each entry. It is written
	// outside the output, which holds only the files the package ships.
	metaDir, err := os.MkdirTemp("", "putnami-ts-transpile-")
	if err != nil {
		return nil, nil, fmt.Errorf("creating the transpile metafile directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(metaDir) }()

	for _, graph := range plan.graphs() {
		graphParams := params
		if graph.browser {
			graphParams.Target = "browser"
		}
		graphParams.stylesheetMetafile = filepath.Join(metaDir, graph.name+".json")
		if params.Metafile {
			// One report per graph: both invocations share --outdir, so a
			// single filename would silently overwrite the server report.
			graphParams.MetafilePath = filepath.Join(outputPath, "metafile."+graph.name+".md")
		}
		args := buildTranspileArgs(projectPath, outputPath, graphParams, graph.entrypoints, externals)

		result, err := execRunFunc(bunBin, args, exec.Dir(projectPath), exec.Env(toolchain.BunEnv(nil)), exec.Timeout(5*time.Minute))
		if err != nil {
			return nil, []string{fmt.Sprintf("Transpile failed [%s graph]: %v", graph.name, err)}, nil
		}
		if !result.Success {
			return nil, []string{fmt.Sprintf("Transpile failed [%s graph]: %s", graph.name, result.Stderr)}, nil
		}
		if err := importEntryStylesheets(outputPath, graphParams.stylesheetMetafile); err != nil {
			return nil, []string{fmt.Sprintf("Transpile failed [%s graph]: %v", graph.name, err)}, nil
		}
	}

	// Discover output files
	var files []string
	filepath.WalkDir(outputPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		files = append(files, path)
		return nil
	})

	if errors := findLocalChunkRequires(outputPath, files, chunkSources(metaDir)); len(errors) > 0 {
		return nil, errors, nil
	}

	return files, nil, nil
}

// localChunkRequire matches an import.meta.require call whose argument is a
// relative path: the load of a chunk of the library's own output. Library
// output holds no such call, since `bun build --compile` does not embed its
// target.
var localChunkRequire = regexp.MustCompile(`import\.meta\.require\(\s*["'](\.{1,2}/[^"']+)["']\s*\)`)

// chunkHashSuffix is the content hash Bun appends to a chunk file name.
var chunkHashSuffix = regexp.MustCompile(`-[0-9a-z]+\.m?js$`)

// chunkSources returns, by output file name, the source modules bun's JSON
// metafiles under metaDir list for each output, as the metafile names them.
// A missing or unreadable metafile adds nothing.
func chunkSources(metaDir string) map[string][]string {
	sources := map[string][]string{}
	metafiles, _ := filepath.Glob(filepath.Join(metaDir, "*.json"))
	for _, metafile := range metafiles {
		data, err := os.ReadFile(metafile)
		if err != nil {
			continue
		}
		var meta struct {
			Outputs map[string]struct {
				Inputs map[string]json.RawMessage `json:"inputs"`
			} `json:"outputs"`
		}
		if json.Unmarshal(data, &meta) != nil {
			continue
		}
		for output, entry := range meta.Outputs {
			name := filepath.Base(filepath.FromSlash(output))
			for input := range entry.Inputs {
				sources[name] = append(sources[name], filepath.ToSlash(input))
			}
			sort.Strings(sources[name])
		}
	}
	return sources
}

// dependencyPackages returns, sorted, the installed packages that hold the
// source modules of a chunk when every one of them lies under node_modules,
// or nil when one is the project's own, or when no source is known.
func dependencyPackages(inputs []string) []string {
	seen := map[string]bool{}
	for _, input := range inputs {
		i := strings.LastIndex(input, "node_modules/")
		if i < 0 {
			return nil
		}
		parts := strings.SplitN(input[i+len("node_modules/"):], "/", 3)
		name := parts[0]
		if strings.HasPrefix(name, "@") && len(parts) > 1 {
			name += "/" + parts[1]
		}
		seen[name] = true
	}
	packages := make([]string, 0, len(seen))
	for name := range seen {
		packages = append(packages, name)
	}
	sort.Strings(packages)
	if len(packages) == 0 {
		return nil
	}
	return packages
}

// findLocalChunkRequires returns one error per import.meta.require of a local
// chunk in the transpiled output. Each names the output file, the chunk it
// loads, and the source module whose require() produced that chunk; sources,
// by chunk file name, tells a chunk of a dependency's package apart, whose
// source the project cannot change.
func findLocalChunkRequires(outputPath string, files []string, sources map[string][]string) []string {
	var errors []string
	for _, path := range files {
		if ext := filepath.Ext(path); ext != ".js" && ext != ".mjs" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			errors = append(errors, fmt.Sprintf("Transpile output check: reading %s: %v", path, err))
			continue
		}
		rel, relErr := filepath.Rel(outputPath, path)
		if relErr != nil {
			rel = path
		}
		seen := map[string]bool{}
		for _, match := range localChunkRequire.FindAllStringSubmatch(string(data), -1) {
			target := match[1]
			if seen[target] {
				continue
			}
			seen[target] = true
			module := strings.TrimSuffix(filepath.Base(target), filepath.Ext(target))
			if loc := chunkHashSuffix.FindStringIndex(filepath.Base(target)); loc != nil {
				module = filepath.Base(target)[:loc[0]]
			}
			if packages := dependencyPackages(sources[filepath.Base(target)]); packages != nil {
				quoted := make([]string, len(packages))
				for i, name := range packages {
					quoted[i] = strconv.Quote(name)
				}
				errors = append(errors, fmt.Sprintf(
					"Transpile emitted a lazy chunk load: %s calls import.meta.require(%q), the chunk of the installed package %s, which a require() loads lazily, such as a `try { require(...) } catch {}` probe of a dependency. "+
						"bun build --compile never embeds an import.meta.require target, so an executable built with this library fails at startup. "+
						"Add the package that require() names to the dependencies in package.json, which keeps it external and the require() as written; a build with --bundle bundled keeps no dependency external, so replace the require() or drop that build mode.",
					filepath.ToSlash(rel), target, strings.Join(quoted, ", ")))
				continue
			}
			errors = append(errors, fmt.Sprintf(
				"Transpile emitted a lazy chunk load: %s calls import.meta.require(%q), the chunk of a require() of %q in the source. "+
					"bun build --compile never embeds an import.meta.require target, so an executable built with this library fails at startup. "+
					"Replace that require() with a static import, and break any import cycle it avoided.",
				filepath.ToSlash(rel), target, module))
		}
	}
	return errors
}

// importEntryStylesheets gives each entry of one build graph the import of
// the stylesheet bun emitted for it. Bun bundles the CSS that an entry's
// module graph imports, CSS Modules and plain CSS alike, into one stylesheet,
// and its metafile names it as the entry output's cssBundle: by default
// [dir]/[name].css beside the entry, but entries whose CSS is identical share
// the stylesheet of the first one, in its directory. The entry itself does not
// import it, so a consumer's bundler would never load it. The import is
// relative to the entry, so it holds no path of the build machine, and the
// output stays a function of the input.
//
// A stylesheet the metafile lists that is neither the cssBundle of an output
// nor an entry of its own, a stylesheet the package exports, fails rather than
// ship CSS nothing loads. Without a metafile the stylesheet of an entry is
// unknown, so an output that holds a stylesheet fails too.
func importEntryStylesheets(outputPath, metafile string) error {
	data, err := os.ReadFile(metafile)
	if errors.Is(err, fs.ErrNotExist) {
		if stylesheet := firstStylesheet(outputPath); stylesheet != "" {
			return fmt.Errorf("bun wrote no metafile, so no entry is known to load the stylesheet %s", stylesheet)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading bun's metafile: %w", err)
	}
	var meta struct {
		Outputs map[string]struct {
			EntryPoint string `json:"entryPoint"`
			CSSBundle  string `json:"cssBundle"`
		} `json:"outputs"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return fmt.Errorf("reading bun's metafile %s: %w", metafile, err)
	}
	claimed := map[string]bool{}
	for _, output := range meta.Outputs {
		if output.CSSBundle != "" {
			claimed[path.Clean(output.CSSBundle)] = true
		}
	}
	for _, output := range sortedKeys(meta.Outputs) {
		if path.Ext(output) != ".css" || claimed[path.Clean(output)] || path.Ext(meta.Outputs[output].EntryPoint) == ".css" {
			continue
		}
		return fmt.Errorf("bun wrote the stylesheet %s, which no entry imports and which is no entry of its own", output)
	}
	for _, output := range sortedKeys(meta.Outputs) {
		bundle := meta.Outputs[output].CSSBundle
		if bundle == "" {
			continue
		}
		script, err := outputFile(outputPath, output)
		if err != nil {
			return err
		}
		stylesheet, err := outputFile(outputPath, bundle)
		if err != nil {
			return err
		}
		if !project.FileExists(stylesheet) {
			return fmt.Errorf("bun's metafile names the stylesheet %s of %s, which bun did not write", bundle, output)
		}
		rel, err := filepath.Rel(filepath.Dir(script), stylesheet)
		if err != nil {
			return err
		}
		specifier := filepath.ToSlash(rel)
		if !strings.HasPrefix(specifier, "../") {
			specifier = "./" + specifier
		}
		code, err := os.ReadFile(script)
		if err != nil {
			return fmt.Errorf("importing the stylesheet %s: %w", bundle, err)
		}
		if err := os.WriteFile(script, withStylesheetImport(code, specifier), 0o644); err != nil {
			return fmt.Errorf("importing the stylesheet %s: %w", bundle, err)
		}
	}
	return nil
}

// outputFile resolves a path of bun's metafile, relative to the output
// directory, and refuses one outside it.
func outputFile(outputPath, rel string) (string, error) {
	path := filepath.Join(outputPath, filepath.FromSlash(rel))
	if inside, err := filepath.Rel(outputPath, path); err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("bun's metafile names %s, outside the output %s", rel, outputPath)
	}
	return path, nil
}

// firstStylesheet returns the first stylesheet under dir, or "".
func firstStylesheet(dir string) string {
	found := ""
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && filepath.Ext(path) == ".css" {
			found = path
			return fs.SkipAll
		}
		return nil
	})
	return found
}

// stylesheetImport matches the line withStylesheetImport writes.
var stylesheetImport = regexp.MustCompile(`(?m)^import "\.{1,2}/[^"\n]*\.css";$`)

// ImportsAStylesheet reports whether transpiled code holds the import of a
// stylesheet that RunTranspile gives an entry whose build emitted one.
func ImportsAStylesheet(code []byte) bool {
	return stylesheetImport.Match(code)
}

// withStylesheetImport returns code with a side-effect import of specifier on
// a line of its own after the last line of code, before the trailing blank and
// `//#` comment lines (debugId, sourceMappingURL). No mapped line moves, so
// every source map stays valid unchanged, and the `// @bun` pragma and a "#!"
// line stay first. An import declaration is hoisted, so the stylesheet still
// loads before the module body runs, and after the modules the entry imports
// first, as the CSS of the source modules follows the CSS they import.
func withStylesheetImport(code []byte, specifier string) []byte {
	lines := strings.Split(string(code), "\n")
	at := len(lines)
	for at > 0 {
		line := strings.TrimSpace(lines[at-1])
		if line != "" && !strings.HasPrefix(line, "//# ") && !strings.HasPrefix(line, "//@ ") {
			break
		}
		at--
	}
	statement := "import " + strconv.Quote(specifier) + ";"
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:at]...)
	out = append(out, statement)
	out = append(out, lines[at:]...)
	result := strings.Join(out, "\n")
	if at == len(lines) {
		result += "\n"
	}
	return []byte(result)
}

// TranspileParams holds transpile-specific options.
type TranspileParams struct {
	Target    string
	Bundle    string
	Sourcemap string
	Minify    bool
	Splitting bool
	// Metafile writes bun's markdown module-graph report (--metafile-md,
	// Bun 1.4) next to the transpiled output, one file per build graph.
	Metafile bool
	// MetafilePath is the resolved per-graph report path; RunTranspile derives
	// it from Metafile, callers leave it empty.
	MetafilePath string
	// stylesheetMetafile is the per-graph path of bun's JSON metafile, which
	// RunTranspile reads to import each entry's stylesheet.
	stylesheetMetafile string
}

// transpileGraph is one bun build invocation: a set of entrypoints that may
// share chunks with each other and with nothing else.
type transpileGraph struct {
	name        string
	browser     bool
	entrypoints []string
}

// entrypointPlan is the publication-shaped partition of a package's
// entrypoints. Server holds everything reachable through a non-browser export
// condition (default/node/bun/...), the `main`/`src` fallbacks, and every bin
// executable. Browser holds the entrypoints reachable *only* through a
// browser-family condition. An entrypoint reachable from both stays in Server:
// a module the server graph legitimately owns is never silently relocated.
type entrypointPlan struct {
	Server  []string
	Browser []string
}

func (p entrypointPlan) isEmpty() bool {
	return len(p.Server) == 0 && len(p.Browser) == 0
}

// graphs returns the bun build invocations this plan requires, in a stable
// order. A package with no browser-family condition yields exactly one graph.
func (p entrypointPlan) graphs() []transpileGraph {
	var out []transpileGraph
	if len(p.Server) > 0 {
		out = append(out, transpileGraph{name: "server", entrypoints: p.Server})
	}
	if len(p.Browser) > 0 {
		out = append(out, transpileGraph{name: "browser", browser: true, entrypoints: p.Browser})
	}
	return out
}

// resolveEntrypointPlan reads package.json and partitions every transpilable
// entrypoint into the build graphs that must not share chunks.
func resolveEntrypointPlan(projectPath string) entrypointPlan {
	pkg := project.ReadPackageJSONSafe(filepath.Join(projectPath, "package.json"))
	if pkg == nil {
		return entrypointPlan{Server: defaultEntrypoints(projectPath)}
	}

	// Track, per entrypoint file, whether any non-browser condition reaches it.
	seen := map[string]bool{}
	serverReached := map[string]bool{}
	var order []string
	record := func(path string, browser bool) {
		if !seen[path] {
			seen[path] = true
			order = append(order, path)
		}
		if !browser {
			serverReached[path] = true
		}
	}

	// Check exports
	if pkg.Exports != nil {
		exports := pkg.GetExportsMap()
		for _, key := range sortedKeys(exports) {
			raw := exports[key]
			var s string
			if json.Unmarshal(raw, &s) == nil && s != "" && project.FileExists(filepath.Join(projectPath, s)) {
				record(s, false)
				continue
			}
			var conditions map[string]string
			if json.Unmarshal(raw, &conditions) == nil {
				for _, cond := range sortedKeys(conditions) {
					v := conditions[cond]
					if v != "" && project.FileExists(filepath.Join(projectPath, v)) {
						record(v, browserConditions[cond])
					}
				}
			}
		}
	}

	var plan entrypointPlan
	for _, ep := range order {
		if serverReached[ep] {
			plan.Server = append(plan.Server, ep)
			continue
		}
		plan.Browser = append(plan.Browser, ep)
	}

	if plan.isEmpty() {
		plan.Server = defaultEntrypoints(projectPath)
	}

	// Include bin/*.ts files as additional entrypoints so they are transpiled
	// alongside the main exports. Without this, published packages ship raw .ts
	// bin scripts whose relative imports into ../src/ break because only .d.ts
	// declarations (not source files) are included in the package. Executables
	// always belong to the server graph.
	plan.Server = append(plan.Server, resolveBinEntrypoints(projectPath, pkg)...)

	return plan
}

// sortedKeys returns a map's keys in byte order so entrypoint ordering — and
// therefore the emitted chunk layout — does not depend on Go map iteration.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// resolveBinEntrypoints returns bin/*.ts files that should be transpiled.
func resolveBinEntrypoints(projectPath string, pkg *project.PackageJSON) []string {
	if pkg == nil {
		return nil
	}
	binMap := pkg.GetBinMap()
	if len(binMap) == 0 {
		return nil
	}
	var bins []string
	for _, name := range sortedKeys(binMap) {
		p := binMap[name]
		if p != "" && project.FileExists(filepath.Join(projectPath, p)) {
			bins = append(bins, p)
		}
	}
	return bins
}

func defaultEntrypoints(projectPath string) []string {
	for _, f := range []string{"src/main.ts", "src/index.ts", "src/lib.ts"} {
		if project.FileExists(filepath.Join(projectPath, f)) {
			return []string{f}
		}
	}
	return nil
}

func resolveExternals(projectPath string) []string {
	pkg := project.ReadPackageJSONSafe(filepath.Join(projectPath, "package.json"))
	if pkg == nil {
		return nil
	}

	externals := make(map[string]bool)
	for dep := range pkg.Dependencies {
		externals[dep] = true
	}
	for dep := range pkg.PeerDependencies {
		externals[dep] = true
	}

	result := make([]string, 0, len(externals))
	for dep := range externals {
		result = append(result, dep)
	}
	return result
}
