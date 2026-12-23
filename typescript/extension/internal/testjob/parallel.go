package testjob

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"go.putnami.dev/sdk/extension/cpubudget"
)

// maxDefaultWorkers bounds the processes a suite takes when it names no number.
const maxDefaultWorkers = 8

// defaultWorkers is the process count of a suite that names none: the job's
// CPU budget, at least one, up to maxDefaultWorkers. One is passed to Bun too:
// under --parallel, each file has its own globals and modules at any count.
func defaultWorkers() int { return min(cpubudget.Threads(), maxDefaultWorkers) }

// ParallelFor is the parallel parameter of one project's Bun suite, and the
// test file that keeps it sequential, or "". An explicit parameter stands.
// Without one, the test files run in parallel, except in a suite that shares
// a database (SharedDatabaseFile).
func ParallelFor(command Command, projectPath, param string) (parallel, sharedBy string) {
	if param != "" || command.Runner != RunnerBun {
		return param, ""
	}
	if shared := SharedDatabaseFile(projectPath); shared != "" {
		return "false", shared
	}
	return "true", ""
}

// databasePackages are the packages a project opens a database with.
var databasePackages = map[string]bool{"@putnami/database": true, "@putnami/analytics": true, "pg": true, "postgres": true}

// nodeBuiltins are the Node modules commonly imported without node:.
var nodeBuiltins = map[string]bool{
	"assert": true, "buffer": true, "child_process": true, "crypto": true, "events": true, "fs": true, "http": true,
	"https": true, "net": true, "os": true, "path": true, "stream": true, "timers": true, "url": true, "util": true, "zlib": true,
}

const testAppModule = "@putnami/application/testing"

var (
	// bunTestFileRe matches the names Bun runs as tests.
	bunTestFileRe = regexp.MustCompile(`[._](test|spec)\.[cm]?[jt]sx?$`)
	// moduleRe matches the module of a static import or export, a side-effect
	// import, a dynamic import or a require.
	moduleRe = regexp.MustCompile("(?m)(?:^\\s*(import|export)\\s+(type\\s)?[^;'\"`]*?\\bfrom|^\\s*import|\\bimport\\s*\\(|\\brequire\\s*\\()\\s*['\"`]([^'\"`]+)['\"`]")
	// provisionRe matches an import of provision.
	provisionRe = regexp.MustCompile(`(?m)^\s*import\s+[^;'"]*?\bprovision\b[^;'"]*?\bfrom\s*['"]@putnami/database['"]`)
	// bunSQLRe matches an import or a use of Bun's own SQL client.
	bunSQLRe = regexp.MustCompile(`(?m)\bBun\.(?:SQL|sql)\b|^\s*import\s+[^;'"]*?\b(SQL|sql)\b[^;'"]*?\bfrom\s*['"]bun['"]`)
	// preloadRe matches the preload setting of a bunfig.toml.
	preloadRe = regexp.MustCompile(`(?m)^\s*preload\s*=\s*(\[[^\]]*\]|"[^"]*"|'[^']*')`)
	quotedRe  = regexp.MustCompile(`["']([^"']+)["']`)
)

// SharedDatabaseFile returns the first test file of the project that can reach
// a database without a provision() of its own, relative to the project, or ""
// when there is none. It reads the project's manifests to know whether it uses
// a database, then each test file with the local modules it imports and those
// Bun preloads. A module it cannot follow, such as an alias or another
// workspace package, counts as reaching the database.
func SharedDatabaseFile(projectPath string) string {
	manifest := readManifest(projectPath)
	if !manifest.usesDatabase(projectPath) {
		return ""
	}
	scan := moduleScan{manifest: manifest, modules: map[string]moduleReach{}}
	preloads := preloadFiles(projectPath)
	shared := ""
	_ = filepath.WalkDir(projectPath, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if file != projectPath && (skippedTestDirectory(d.Name()) || isFile(filepath.Join(file, "putnami.json"))) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(projectPath, file)
		if err != nil || !matchTestFile(rel) && !bunTestFileRe.MatchString(rel) {
			return nil
		}
		if reach := scan.reach(append([]string{file}, preloads...)); reach.database && !reach.provision {
			shared = filepath.ToSlash(rel)
			return filepath.SkipAll
		}
		return nil
	})
	return shared
}

func skippedTestDirectory(name string) bool {
	switch name {
	case "node_modules", "dist", "out", "vendor":
		return true
	}
	return strings.HasPrefix(name, ".")
}

// packageManifest holds the dependencies a package.json declares, by name.
type packageManifest map[string]string

func readManifest(projectPath string) packageManifest {
	var sections struct {
		Dependencies         map[string]string `json:"dependencies"`
		DevDependencies      map[string]string `json:"devDependencies"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
		PeerDependencies     map[string]string `json:"peerDependencies"`
	}
	data, err := os.ReadFile(filepath.Join(projectPath, "package.json"))
	if err != nil || json.Unmarshal(data, &sections) != nil {
		return nil
	}
	all := packageManifest{}
	for _, section := range []map[string]string{sections.PeerDependencies, sections.OptionalDependencies, sections.DevDependencies, sections.Dependencies} {
		for name, version := range section {
			all[name] = version
		}
	}
	return all
}

// usesDatabase reports whether the project depends on a database package, or
// declares a database in infra/requirements.json.
func (m packageManifest) usesDatabase(projectPath string) bool {
	for name := range databasePackages {
		if _, ok := m[name]; ok {
			return true
		}
	}
	var requirements struct {
		Databases []json.RawMessage `json:"databases"`
	}
	data, err := os.ReadFile(filepath.Join(projectPath, "infra", "requirements.json"))
	return err == nil && json.Unmarshal(data, &requirements) == nil && len(requirements.Databases) > 0
}

// opaque reports whether module names code the scan cannot read: another
// package of the workspace, or a name the project declares no dependency for,
// such as an alias.
func (m packageManifest) opaque(module, pkg string) bool {
	if strings.HasPrefix(module, "bun:") || strings.HasPrefix(module, "node:") || module == "bun" ||
		nodeBuiltins[pkg] || strings.HasPrefix(pkg, "@putnami/") {
		return false
	}
	version, declared := m[pkg]
	return !declared || strings.HasPrefix(version, "workspace:")
}

// moduleReach is what one module reaches by itself, and the files it imports.
type moduleReach struct {
	database, provision bool
	imports             []string
}

type moduleScan struct {
	manifest packageManifest
	modules  map[string]moduleReach
}

// reach is what files and the local modules they import reach together.
func (s moduleScan) reach(files []string) moduleReach {
	var all moduleReach
	seen := map[string]bool{}
	for len(files) > 0 {
		file := files[0]
		files = files[1:]
		if seen[file] {
			continue
		}
		seen[file] = true
		module, ok := s.modules[file]
		if !ok {
			module = s.read(file)
			s.modules[file] = module
		}
		all.database = all.database || module.database
		all.provision = all.provision || module.provision
		files = append(files, module.imports...)
	}
	return all
}

func (s moduleScan) read(file string) moduleReach {
	data, err := os.ReadFile(file)
	if err != nil {
		return moduleReach{database: true}
	}
	source := string(data)
	reach := moduleReach{provision: provisionRe.MatchString(source), database: bunSQLRe.MatchString(source)}
	for _, match := range moduleRe.FindAllStringSubmatch(source, -1) {
		if match[2] != "" {
			continue
		}
		module := match[3]
		if strings.HasPrefix(module, ".") {
			if target, ok := resolveModule(filepath.Join(filepath.Dir(file), filepath.FromSlash(module))); !ok {
				reach.database = true
			} else if target != "" {
				reach.imports = append(reach.imports, target)
			}
			continue
		}
		pkg := packageName(module)
		if databasePackages[pkg] || module == testAppModule || s.manifest.opaque(module, pkg) {
			reach.database = true
		}
	}
	return reach
}

// packageName is the package a bare module belongs to.
func packageName(module string) string {
	parts := strings.SplitN(module, "/", 3)
	if strings.HasPrefix(module, "@") && len(parts) > 1 {
		return path.Join(parts[0], parts[1])
	}
	return parts[0]
}

var sourceExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

// resolveModule finds the file a relative import names, as Bun does: the path
// itself, with a source extension, or its index. The file is "" for one that
// holds no code, such as a JSON document, and ok is false when none exists.
func resolveModule(target string) (file string, ok bool) {
	candidates := []string{target}
	if ext := filepath.Ext(target); ext == ".js" || ext == ".jsx" {
		base := strings.TrimSuffix(target, ext)
		candidates = append(candidates, base+".ts", base+".tsx")
	}
	for _, ext := range sourceExtensions {
		candidates = append(candidates, target+ext)
	}
	for _, ext := range sourceExtensions {
		candidates = append(candidates, filepath.Join(target, "index"+ext))
	}
	for _, candidate := range candidates {
		if !isFile(candidate) {
			continue
		}
		for _, ext := range sourceExtensions {
			if filepath.Ext(candidate) == ext {
				return candidate, true
			}
		}
		return "", true
	}
	return "", false
}

func isFile(name string) bool {
	info, err := os.Stat(name)
	return err == nil && !info.IsDir()
}

// preloadFiles are the modules the project's bunfig.toml loads before each
// test file.
func preloadFiles(projectPath string) []string {
	data, err := os.ReadFile(filepath.Join(projectPath, "bunfig.toml"))
	if err != nil {
		return nil
	}
	var files []string
	for _, setting := range preloadRe.FindAllStringSubmatch(string(data), -1) {
		for _, quoted := range quotedRe.FindAllStringSubmatch(setting[1], -1) {
			if file, ok := resolveModule(filepath.Join(projectPath, filepath.FromSlash(quoted[1]))); ok && file != "" {
				files = append(files, file)
			}
		}
	}
	return files
}
