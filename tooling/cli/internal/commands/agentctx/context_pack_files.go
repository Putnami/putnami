package agentctx

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	workspacemodel "go.putnami.dev/cli/model/workspace"
	archproto "go.putnami.dev/protocol/architecture"
	protocolcli "go.putnami.dev/protocol/cli"
	featureproto "go.putnami.dev/protocol/features"
	"go.putnami.dev/tooling/cli/internal/iox"
)

// The checks that apply to the files a change touches.
//
// `context pack --files <paths>` and `context pack --impacted` print, for the
// files named or the files the change carries, only what a check holds:
//
//   - each decision whose check globs match a file, with its check;
//   - each requirement of a feature that a test of the file, or the file's own
//     test, proves, with its checks, and its budget when it is a threshold;
//   - the architecture domain of a project whose dependency declaration the
//     change edits, with the domains it may import from.
//
// No document is printed: no AI.md, no guide, no ADR, no spec prose. Each
// section is cut to a fixed count and names the command that runs its checks,
// so the output stays short however large the workspace is.

// The most entries of each section a pack prints; the rest is counted.
const (
	fileChecksMaxDecisions    = 8
	fileChecksMaxRequirements = 10
	fileChecksMaxBoundaries   = 4
	fileChecksMaxImports      = 8
	fileChecksMaxCheckNames   = 3
	// fileChecksMaxTestBytes bounds one test file the proof scan reads.
	fileChecksMaxTestBytes = 1 << 20
	// fileChecksMaxTestFiles bounds the test files one pack reads.
	fileChecksMaxTestFiles = 256
	// fileChecksMaxManifests bounds the architecture manifests one pack
	// reads, the bound architecture validation holds.
	fileChecksMaxManifests = 256
)

// The commands that run each section's checks.
const (
	fileChecksWorkspaceCommand = "putnami validate-workspace"
	fileChecksTestCommand      = "putnami test --projects %s"
)

// FileChecks is the result of `context pack --files`: the checks that apply
// to Files, by section.
type FileChecks struct {
	// Files are the workspace-relative files the checks were read for.
	Files []string `json:"files"`
	// Decisions are the decisions whose check reads one of Files.
	Decisions []fileDecision `json:"decisions"`
	// Requirements are the feature requirements a test of one of Files
	// proves, budgets first.
	Requirements []fileRequirement `json:"requirements"`
	// Boundaries are the architecture domains whose dependencies Files declare.
	Boundaries []fileBoundary `json:"boundaries"`
	// Omitted counts, per section, the entries cut by the section's bound.
	Omitted map[string]int `json:"omitted,omitempty"`
}

// Empty reports that no check applies to the files, and none was left out.
func (c FileChecks) Empty() bool {
	return len(c.Decisions) == 0 && len(c.Requirements) == 0 && len(c.Boundaries) == 0 && len(c.Omitted) == 0
}

// fileDecision is one decision whose check reads a touched file.
type fileDecision struct {
	// Key identifies the entry across packs: decision:<registry>#<id>.
	Key string `json:"key"`
	// ID is the decision id.
	ID string `json:"id"`
	// Registry is the workspace-relative file or directory that holds it.
	Registry string `json:"registry"`
	// Files are the touched files its check reads.
	Files []string `json:"files"`
	// Check is the decision's check.
	Check featureproto.DecisionCheck `json:"check"`
	// Command runs the check.
	Command string `json:"command"`
	// Line is the entry in one line, with its command.
	Line string `json:"line"`
}

// fileRequirement is one feature requirement a test of a touched file proves.
type fileRequirement struct {
	// Key identifies the entry across packs: requirement:<feature>#<id>.
	Key string `json:"key"`
	// Feature is the feature id.
	Feature string `json:"feature"`
	// Requirement is the requirement id.
	Requirement string `json:"requirement"`
	// Checks are the checks that prove it.
	Checks []string `json:"checks"`
	// Budget is the measured objective of a threshold requirement.
	Budget *fileBudget `json:"budget,omitempty"`
	// Files are the touched files a proving test belongs to.
	Files []string `json:"files"`
	// Command runs the checks.
	Command string `json:"command"`
	// Line is the entry in one line, with its command.
	Line string `json:"line"`
}

// fileBudget is the objective of a threshold requirement.
type fileBudget struct {
	Metric      string  `json:"metric"`
	Aggregation string  `json:"aggregation,omitempty"`
	Operator    string  `json:"operator"`
	Target      float64 `json:"target"`
	Unit        string  `json:"unit,omitempty"`
}

// fileBoundary is one architecture domain whose project dependencies a
// touched file declares.
type fileBoundary struct {
	// Key identifies the entry across packs: boundary:<domain>.
	Key string `json:"key"`
	// Domain is the domain id.
	Domain string `json:"domain"`
	// Manifest is the workspace-relative architecture manifest.
	Manifest string `json:"manifest"`
	// Files are the touched dependency declarations.
	Files []string `json:"files"`
	// Imports are the domains the domain may depend on, sorted.
	Imports []string `json:"imports"`
	// Command runs the check.
	Command string `json:"command"`
	// Line is the entry in one line, with its command.
	Line string `json:"line"`
}

// dependencyDeclarations are the files whose edit can add or remove a
// project dependency, the edges architecture validation compares with each
// domain's imports.
var dependencyDeclarations = map[string]bool{
	"putnami.json":              true,
	"putnami.architecture.json": true,
	"go.mod":                    true,
	"package.json":              true,
	"Cargo.toml":                true,
	"pyproject.toml":            true,
	"pom.xml":                   true,
	"build.gradle":              true,
	"build.gradle.kts":          true,
	"composer.json":             true,
	"Gemfile":                   true,
	"pubspec.yaml":              true,
	"Package.swift":             true,
}

// contextFileChecks reads the checks that apply to files, workspace-relative
// slash paths. A registry, manifest or test that cannot be read adds nothing.
func contextFileChecks(ws *workspacemodel.Workspace, files []string) FileChecks {
	files = normalizeCheckFiles(ws.Root, files)
	result := FileChecks{Files: files, Decisions: []fileDecision{}, Requirements: []fileRequirement{}, Boundaries: []fileBoundary{}}
	if len(files) == 0 {
		return result
	}
	owners := make(map[string]*workspacemodel.Project, len(files))
	for _, file := range files {
		if project := nearestProject(ws, file); project != nil {
			owners[file] = project
		}
	}
	omitted := map[string]int{}
	result.Decisions = fileDecisions(ws, files)
	if n := len(result.Decisions) - fileChecksMaxDecisions; n > 0 {
		omitted["decisions"] = n
		result.Decisions = result.Decisions[:fileChecksMaxDecisions]
	}
	unread := 0
	result.Requirements = fileRequirements(ws, files, owners, &unread)
	if unread > 0 {
		// A test past the read bound was not searched: its requirements may
		// be missing, and the pack says so.
		omitted["unreadTests"] = unread
	}
	if n := len(result.Requirements) - fileChecksMaxRequirements; n > 0 {
		omitted["requirements"] = n
		result.Requirements = result.Requirements[:fileChecksMaxRequirements]
	}
	result.Boundaries = fileBoundaries(ws, files, owners)
	if n := len(result.Boundaries) - fileChecksMaxBoundaries; n > 0 {
		omitted["boundaries"] = n
		result.Boundaries = result.Boundaries[:fileChecksMaxBoundaries]
	}
	if len(omitted) > 0 {
		result.Omitted = omitted
	}
	for i := range result.Decisions {
		d := &result.Decisions[i]
		d.Line = fmt.Sprintf("decision %s (%s): %s; %s", d.ID, d.Registry, decisionCheckLine(d.Check), d.Command)
	}
	for i := range result.Requirements {
		r := &result.Requirements[i]
		r.Line = requirementLine(*r)
	}
	for i := range result.Boundaries {
		x := &result.Boundaries[i]
		x.Line = fmt.Sprintf("architecture domain %s (%s) may depend on %s; %s", x.Domain, x.Manifest, importsLine(x.Imports), x.Command)
	}
	return result
}

// requirementLine is a requirement, its budget, its checks and its command.
func requirementLine(r fileRequirement) string {
	line := fmt.Sprintf("%s#%s", r.Feature, r.Requirement)
	if r.Budget != nil {
		line += " budget " + budgetLine(*r.Budget) + ";"
	}
	return fmt.Sprintf("%s checks %s; %s", line, checksLine(r.Checks), r.Command)
}

func importsLine(imports []string) string {
	if len(imports) == 0 {
		return "no other domain"
	}
	return strings.Join(imports, ", ")
}

// normalizeCheckFiles turns each path into a clean workspace-relative slash
// path, sorted and unique, and drops one outside the workspace.
func normalizeCheckFiles(root string, files []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, file := range files {
		file = strings.TrimSpace(file)
		if file == "" {
			continue
		}
		if filepath.IsAbs(file) {
			rel, err := filepath.Rel(root, file)
			if err != nil {
				continue
			}
			file = rel
		}
		file = path.Clean(filepath.ToSlash(file))
		if file == "." || file == ".." || strings.HasPrefix(file, "../") || seen[file] {
			continue
		}
		seen[file] = true
		out = append(out, file)
	}
	sort.Strings(out)
	return out
}

// nearestProject is the project whose directory is the nearest one holding
// file, or nil.
func nearestProject(ws *workspacemodel.Workspace, file string) *workspacemodel.Project {
	var best *workspacemodel.Project
	bestLen := -1
	for _, project := range ws.Projects {
		if project == nil {
			continue
		}
		dir := path.Clean(filepath.ToSlash(project.Path))
		if dir == "." {
			dir = ""
		}
		if dir != "" && file != dir && !strings.HasPrefix(file, dir+"/") {
			continue
		}
		if len(dir) > bestLen {
			best, bestLen = project, len(dir)
		}
	}
	return best
}

// fileDecisions lists the decisions of the root registry and of each project
// registry whose check globs match a file under the registry's directory,
// sorted by registry and id.
func fileDecisions(ws *workspacemodel.Workspace, files []string) []fileDecision {
	scopes := []string{""}
	for _, project := range ws.Projects {
		if project == nil {
			continue
		}
		scope := path.Clean(filepath.ToSlash(project.Path))
		if scope != "." && scope != "" {
			scopes = append(scopes, scope)
		}
	}
	sort.Strings(scopes)
	seen := map[string]bool{}
	out := []fileDecision{}
	for _, scope := range scopes {
		if seen[scope] {
			continue
		}
		seen[scope] = true
		scoped := readScopeDecisions(ws.Root, scope)
		if scoped == nil {
			continue
		}
		for _, sourced := range scoped.Decisions {
			decision := sourced.Decision
			if decision.Check == nil {
				continue
			}
			var matched []string
			for _, file := range files {
				relative, ok := featureproto.DecisionScopeRelative(scope, file)
				if !ok {
					continue
				}
				for _, glob := range decision.Check.Files {
					if featureproto.MatchDecisionFileGlob(relative, glob) {
						matched = append(matched, file)
						break
					}
				}
			}
			if len(matched) == 0 {
				continue
			}
			out = append(out, fileDecision{
				Key:      "decision:" + scoped.Location + "#" + decision.ID,
				ID:       decision.ID,
				Registry: scoped.Location,
				Files:    matched,
				Check:    *decision.Check,
				Command:  fileChecksWorkspaceCommand,
			})
		}
	}
	return out
}

// requirementRef is one requirement a check id proves.
type requirementRef struct {
	feature     string
	requirement featureproto.Requirement
}

// fileRequirements lists the requirements of the touched files' projects
// that a test of a touched file proves: a test file is the touched file
// itself, a test file of the same directory, or a test file of the project
// whose name starts with the touched file's stem. Budgets come first, then
// the requirements a test named after the file proves, each group sorted by
// feature and id.
func fileRequirements(ws *workspacemodel.Workspace, files []string, owners map[string]*workspacemodel.Project, unread *int) []fileRequirement {
	byProject := map[string][]string{}
	projects := map[string]*workspacemodel.Project{}
	for _, file := range files {
		if project := owners[file]; project != nil {
			byProject[project.ID] = append(byProject[project.ID], file)
			projects[project.ID] = project
		}
	}
	ids := make([]string, 0, len(byProject))
	for id := range byProject {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	type found struct {
		entry fileRequirement
		named bool
	}
	entries := map[string]*found{}
	scan := newTestScan(ws.Root)
	for _, id := range ids {
		project := projects[id]
		checks := projectRequirementChecks(ws.Root, project.Path)
		if len(checks) == 0 {
			continue
		}
		tests := projectTestFiles(ws.Root, project.Path)
		candidates := map[string][]testCandidate{}
		for _, file := range byProject[id] {
			candidates[file] = fileTestCandidates(file, tests)
		}
		// The tests named after a file are read first, for every file, then
		// the other tests of their directories.
		for _, named := range []bool{true, false} {
			for _, file := range byProject[id] {
				for _, candidate := range candidates[file] {
					if candidate.named != named {
						continue
					}
					for _, check := range scan.proved(candidate.path, checks) {
						for _, ref := range checks[check] {
							if candidate.budgetsOnly && ref.requirement.Verification.Kind != featureproto.VerificationKindThreshold {
								continue
							}
							key := "requirement:" + ref.feature + "#" + ref.requirement.ID
							current := entries[key]
							if current == nil {
								current = &found{entry: requirementEntry(key, ref, id)}
								entries[key] = current
							}
							current.named = current.named || candidate.named
							if !containsString(current.entry.Files, file) {
								current.entry.Files = append(current.entry.Files, file)
							}
						}
					}
				}
			}
		}
	}
	*unread = scan.unread
	list := make([]*found, 0, len(entries))
	for _, entry := range entries {
		list = append(list, entry)
	}
	rank := func(f *found) int {
		switch {
		case f.entry.Budget != nil:
			return 0
		case f.named:
			return 1
		default:
			return 2
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if ri, rj := rank(list[i]), rank(list[j]); ri != rj {
			return ri < rj
		}
		return list[i].entry.Key < list[j].entry.Key
	})
	out := make([]fileRequirement, 0, len(list))
	for _, entry := range list {
		sort.Strings(entry.entry.Files)
		out = append(out, entry.entry)
	}
	return out
}

func requirementEntry(key string, ref requirementRef, projectID string) fileRequirement {
	entry := fileRequirement{
		Key:         key,
		Feature:     ref.feature,
		Requirement: ref.requirement.ID,
		Checks:      append([]string(nil), ref.requirement.Verification.Checks...),
		Command:     fmt.Sprintf(fileChecksTestCommand, projectID),
	}
	sort.Strings(entry.Checks)
	if v := ref.requirement.Verification; v.Kind == featureproto.VerificationKindThreshold && v.Target != nil {
		entry.Budget = &fileBudget{Metric: v.Metric, Aggregation: string(v.Aggregation), Operator: string(v.Operator), Target: *v.Target, Unit: v.Unit}
	}
	return entry
}

// projectRequirementChecks maps each check id of the project's executable
// requirements to the requirements it proves. It reads putnami.features.json
// and the documents of features/.
func projectRequirementChecks(root, projectPath string) map[string][]requirementRef {
	dir := filepath.Join(root, filepath.FromSlash(projectPath))
	var features []featureproto.Feature
	if data, err := os.ReadFile(filepath.Join(dir, "putnami.features.json")); err == nil {
		if manifest, _ := featureproto.ParseManifest(data); manifest != nil {
			features = append(features, manifest.Features...)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, featureproto.FeatureDirectory))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, featureproto.FeatureDirectory, entry.Name()))
		if err != nil {
			continue
		}
		if document, _ := featureproto.ParseFeatureDocument(data); document != nil {
			features = append(features, document.Feature)
		}
	}
	checks := map[string][]requirementRef{}
	for _, feature := range features {
		for _, requirement := range feature.Requirements {
			if requirement.Verification == nil {
				continue
			}
			for _, check := range requirement.Verification.Checks {
				checks[check] = append(checks[check], requirementRef{feature: feature.ID, requirement: requirement})
			}
		}
	}
	return checks
}

// projectTestFiles lists the project's test files, workspace-relative,
// skipping dependency and output directories and nested projects' trees
// only by name.
func projectTestFiles(root, projectPath string) []string {
	dir := filepath.Join(root, filepath.FromSlash(projectPath))
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "dist", "build", "target", "vendor", ".putnami", "testdata", "__pycache__", ".venv":
				if p != dir {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() || !isTestFile(d.Name()) {
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// isTestFile reports a test file name of the languages Putnami builds.
func isTestFile(name string) bool {
	switch {
	case strings.HasSuffix(name, "_test.go"),
		strings.Contains(name, ".test."), strings.Contains(name, ".spec."),
		strings.HasPrefix(name, "test_") && strings.HasSuffix(name, ".py"),
		strings.HasSuffix(name, "_test.py"), strings.HasSuffix(name, "_test.rs"), strings.HasSuffix(name, "_spec.rb"),
		strings.HasSuffix(name, "Test.java"), strings.HasSuffix(name, "Test.kt"), strings.HasSuffix(name, "Tests.cs"),
		strings.HasSuffix(name, "Tests.swift"), strings.HasSuffix(name, "Test.php"), strings.HasSuffix(name, "_test.dart"):
		return true
	}
	return false
}

// testCandidate is one test file that may prove a touched file's behavior;
// named marks a test named after the file, or the file itself.
type testCandidate struct {
	path  string
	named bool
	// budgetsOnly keeps only the threshold requirements the test proves.
	budgetsOnly bool
}

// fileTestCandidates selects, among the project's tests, the ones of file:
// the file itself when it is a test, and the tests whose name starts with its
// stem. A source file also takes the tests of its directory: all their
// requirements when no test is named after it, else only their budgets. Any
// other file, a document or a manifest, takes no test of its directory.
func fileTestCandidates(file string, tests []string) []testCandidate {
	dir, base := path.Split(file)
	stem := fileStem(base)
	var named, siblings []testCandidate
	for _, test := range tests {
		testDir, testBase := path.Split(test)
		switch {
		case test == file:
			named = append(named, testCandidate{path: test, named: true})
		case stem != "" && strings.HasPrefix(fileStem(testBase), stem) && isStemBoundary(fileStem(testBase), stem):
			named = append(named, testCandidate{path: test, named: true})
		case testDir == dir:
			siblings = append(siblings, testCandidate{path: test})
		}
	}
	if isTestFile(base) || !isSourceFile(base) {
		return named
	}
	if len(named) > 0 {
		// A budget measures its package as a whole: the tests of the
		// directory still give their budgets.
		for i := range siblings {
			siblings[i].budgetsOnly = true
		}
	}
	return append(named, siblings...)
}

// sourceExtensions are the source file extensions of the languages Putnami
// builds.
var sourceExtensions = map[string]bool{
	".go": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".py": true, ".rs": true,
	".java": true, ".kt": true, ".cs": true, ".swift": true, ".php": true, ".rb": true, ".dart": true,
}

// isSourceFile reports a source file name.
func isSourceFile(name string) bool {
	return sourceExtensions[path.Ext(name)]
}

// fileStem is a file name without its extensions and test suffix.
func fileStem(name string) string {
	if i := strings.IndexByte(name, '.'); i > 0 {
		name = name[:i]
	}
	for _, suffix := range []string{"_test", "_spec", "Tests", "Test"} {
		name = strings.TrimSuffix(name, suffix)
	}
	name = strings.TrimPrefix(name, "test_")
	return name
}

// isStemBoundary reports that candidate continues stem at a word boundary:
// parallel matches parallel and parallel_kpi, not parallelism.
func isStemBoundary(candidate, stem string) bool {
	if len(candidate) == len(stem) {
		return true
	}
	switch candidate[len(stem)] {
	case '_', '-', '.':
		return true
	}
	return false
}

// testScan reads each test file once per pack, within fileChecksMaxTestFiles
// reads, and counts the tests it had to leave unread.
type testScan struct {
	root   string
	cache  map[string][]string
	unread int
}

func newTestScan(root string) *testScan {
	return &testScan{root: root, cache: map[string][]string{}}
}

// proved lists the checks of checks a test names, reading it at most once.
func (s *testScan) proved(test string, checks map[string][]requirementRef) []string {
	literals, ok := s.cache[test]
	if !ok {
		if len(s.cache) >= fileChecksMaxTestFiles {
			s.unread++
			s.cache[test] = nil
			return nil
		}
		literals = testLiterals(filepath.Join(s.root, filepath.FromSlash(test)))
		s.cache[test] = literals
	}
	found := map[string]bool{}
	for _, literal := range literals {
		if _, ok := checks[literal]; ok {
			found[literal] = true
		}
	}
	out := make([]string, 0, len(found))
	for check := range found {
		out = append(out, check)
	}
	sort.Strings(out)
	return out
}

// testLiterals reads the string literals of a test file, at most
// fileChecksMaxTestBytes of it.
func testLiterals(file string) []string {
	handle, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer handle.Close()
	data, err := io.ReadAll(io.LimitReader(handle, fileChecksMaxTestBytes))
	if err != nil {
		return nil
	}
	var out []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64<<10), fileChecksMaxTestBytes)
	for scanner.Scan() {
		out = append(out, stringLiterals(scanner.Text())...)
	}
	return out
}

// stringLiterals returns the contents of the "...", '...' and `...` literals
// of one line.
func stringLiterals(line string) []string {
	var out []string
	for i := 0; i < len(line); i++ {
		quote := line[i]
		if quote != '"' && quote != '\'' && quote != '`' {
			continue
		}
		end := strings.IndexByte(line[i+1:], quote)
		if end < 0 {
			break
		}
		out = append(out, line[i+1:i+1+end])
		i += end + 1
	}
	return out
}

// fileBoundaries lists the domain of each touched dependency declaration's
// project, with the domains its imports name.
func fileBoundaries(ws *workspacemodel.Workspace, files []string, owners map[string]*workspacemodel.Project) []fileBoundary {
	var manifests map[string]architectureSource
	byDomain := map[string]*fileBoundary{}
	for _, file := range files {
		if !dependencyDeclarations[path.Base(file)] {
			continue
		}
		if manifests == nil {
			manifests = architectureManifests(ws)
		}
		project := owners[file]
		if project == nil {
			continue
		}
		source, ok := manifests[project.ID]
		if !ok {
			continue
		}
		entry := byDomain[source.manifest.Domain]
		if entry == nil {
			entry = &fileBoundary{
				Key:      "boundary:" + source.manifest.Domain,
				Domain:   source.manifest.Domain,
				Manifest: source.path,
				Imports:  importedDomains(source.manifest),
				Command:  fileChecksWorkspaceCommand,
			}
			byDomain[source.manifest.Domain] = entry
		}
		entry.Files = append(entry.Files, file)
	}
	out := make([]fileBoundary, 0, len(byDomain))
	for _, entry := range byDomain {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Domain < out[j].Domain })
	return out
}

type architectureSource struct {
	path     string
	manifest *archproto.Manifest
}

// architectureManifests maps each project id to the domain manifest that
// lists it. It finds the manifests as architecture validation does: every
// putnami.architecture.json of the workspace, outside the directories
// archproto.SkipDiscoveryDirectory names, symlinks excluded.
func architectureManifests(ws *workspacemodel.Workspace) map[string]architectureSource {
	var paths []string
	_ = filepath.WalkDir(ws.Root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if current != ws.Root && archproto.SkipDiscoveryDirectory(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != archproto.ManifestFilename || !entry.Type().IsRegular() {
			return nil
		}
		if rel, err := filepath.Rel(ws.Root, current); err == nil {
			paths = append(paths, filepath.ToSlash(rel))
		}
		if len(paths) >= fileChecksMaxManifests {
			return filepath.SkipAll
		}
		return nil
	})
	sort.Strings(paths)
	out := map[string]architectureSource{}
	for _, rel := range paths {
		data, err := os.ReadFile(filepath.Join(ws.Root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		manifest, _ := archproto.ParseManifest(data)
		if manifest == nil || manifest.Domain == "" {
			continue
		}
		for _, id := range manifest.Projects {
			if _, taken := out[id]; !taken {
				out[id] = architectureSource{path: rel, manifest: manifest}
			}
		}
	}
	return out
}

// importedDomains is the sorted set of producer domains a manifest imports
// from, cut to fileChecksMaxImports with a count of the rest.
func importedDomains(manifest *archproto.Manifest) []string {
	set := map[string]bool{}
	for _, imported := range manifest.Imports {
		if imported.From.Domain != "" {
			set[imported.From.Domain] = true
		}
	}
	out := make([]string, 0, len(set))
	for domain := range set {
		out = append(out, domain)
	}
	sort.Strings(out)
	if len(out) > fileChecksMaxImports {
		rest := len(out) - fileChecksMaxImports
		out = append(out[:fileChecksMaxImports], "+"+strconv.Itoa(rest)+" more")
	}
	return out
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// renderFileChecks writes the checks as short text: one line per entry,
// under a header per section that names its command.
func renderFileChecks(w io.Writer, checks FileChecks) error {
	var b strings.Builder
	if checks.Empty() {
		fmt.Fprintf(&b, "No decision, requirement, budget or architecture boundary applies to %s.\n", countFiles(len(checks.Files)))
		_, err := io.WriteString(w, b.String())
		return err
	}
	fmt.Fprintf(&b, "Checks that apply to %s:\n", countFiles(len(checks.Files)))
	if len(checks.Decisions) > 0 {
		fmt.Fprintf(&b, "\nDecisions (%s):\n", fileChecksWorkspaceCommand)
		for _, d := range checks.Decisions {
			fmt.Fprintf(&b, "- %s (%s): %s\n", d.ID, d.Registry, decisionCheckLine(d.Check))
		}
		writeOmitted(&b, checks.Omitted["decisions"])
	}
	if len(checks.Requirements) > 0 {
		b.WriteString("\nRequirements and budgets (the project's tests):\n")
		for _, r := range checks.Requirements {
			fmt.Fprintf(&b, "- %s\n", requirementLine(r))
		}
		writeOmitted(&b, checks.Omitted["requirements"])
	}
	if len(checks.Boundaries) > 0 {
		fmt.Fprintf(&b, "\nArchitecture boundaries (%s):\n", fileChecksWorkspaceCommand)
		for _, x := range checks.Boundaries {
			fmt.Fprintf(&b, "- domain %s (%s) may depend on %s\n", x.Domain, x.Manifest, importsLine(x.Imports))
		}
		writeOmitted(&b, checks.Omitted["boundaries"])
	}
	if n := checks.Omitted["unreadTests"]; n > 0 {
		fmt.Fprintf(&b, "\n%d tests past the read bound were not searched: pass fewer files.\n", n)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// checksLine names the first fileChecksMaxCheckNames checks and counts the
// rest; --output=json carries them all.
func checksLine(checks []string) string {
	if len(checks) <= fileChecksMaxCheckNames {
		return strings.Join(checks, ", ")
	}
	return strings.Join(checks[:fileChecksMaxCheckNames], ", ") + fmt.Sprintf(" and %d more", len(checks)-fileChecksMaxCheckNames)
}

func writeOmitted(b *strings.Builder, n int) {
	if n > 0 {
		fmt.Fprintf(b, "- and %d more\n", n)
	}
}

func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return strconv.Itoa(n) + " files"
}

// decisionCheckLine renders a json-value check in one line.
func decisionCheckLine(check featureproto.DecisionCheck) string {
	value := strings.TrimSpace(string(check.Value))
	missing := string(check.WhenMissing)
	if missing == "" {
		missing = string(featureproto.DecisionMissingSatisfied)
	}
	return fmt.Sprintf("%s %s %s %s, missing %s", strings.Join(check.Files, ","), check.Pointer, check.Rule, value, missing)
}

func budgetLine(budget fileBudget) string {
	metric := budget.Metric
	if budget.Aggregation != "" && budget.Aggregation != string(featureproto.AggregationValue) {
		metric = budget.Aggregation + "(" + metric + ")"
	}
	line := fmt.Sprintf("%s %s %s", metric, budget.Operator, strconv.FormatFloat(budget.Target, 'f', -1, 64))
	if budget.Unit != "" {
		line += " " + budget.Unit
	}
	return line
}

// parseFilesFlag reads every --files value, comma-separated. set reports the
// flag was passed; a flag with no value is a usage error.
func parseFilesFlag(args []string) (files []string, set bool, err error) {
	add := func(value string) error {
		set = true
		if strings.TrimSpace(value) == "" {
			return protocolcli.Classify(errors.New("--files requires a value: pass --files <path>[,<path>...]"), protocolcli.ErrUsage)
		}
		for _, part := range strings.Split(value, ",") {
			if part = strings.TrimSpace(part); part != "" {
				files = append(files, part)
			}
		}
		return nil
	}
	for i, arg := range args {
		if arg == "--files" {
			value := ""
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				value = args[i+1]
			}
			if err := add(value); err != nil {
				return nil, true, err
			}
			continue
		}
		if value, ok := strings.CutPrefix(arg, "--files="); ok {
			if err := add(value); err != nil {
				return nil, true, err
			}
		}
	}
	return files, set, nil
}

// renderContextFileChecks prints the checks: a success v2 envelope in
// structured mode, the short text otherwise.
func renderContextFileChecks(outputFormat string, checks FileChecks) error {
	if protocolcli.OutputMode(outputFormat).IsStructured() {
		_, err := protocolcli.WriteResultV2(iox.Stdout(), protocolcli.OutputMode(outputFormat),
			protocolcli.NewResultV2("context pack", checks, nil))
		return err
	}
	return renderFileChecks(iox.Stdout(), checks)
}
