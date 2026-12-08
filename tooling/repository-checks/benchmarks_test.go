package repositorychecks

import (
	"errors"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A benchmark lives in `<project>/bench/<name>/` or `<domain>/bench/<name>/`,
// beside what it measures, with a README.md whose fenced command runs it. It
// runs on demand: no workflow runs it. It commits only a summary of its result
// in that README, and a baseline only as `baselines/*.json` or
// `*.baseline.json`: no raw result, transcript, per-run JSON or report. Its
// other JSON files are its project's manifests and declarations.

// benchmarkFile splits a repository path into the `<...>/bench/<name>`
// directory it lies in and its path inside it. ok is false for a path in no
// benchmark, or under a fixture.
func benchmarkFile(repoPath string) (dir, inside string, ok bool) {
	if isFixturePath(repoPath) {
		return "", "", false
	}
	parts := strings.Split(repoPath, "/")
	for index := 0; index+2 < len(parts); index++ {
		if parts[index] == "bench" {
			return strings.Join(parts[:index+2], "/"), strings.Join(parts[index+2:], "/"), true
		}
	}
	return "", "", false
}

// benchmarkProjectFiles are the manifests a benchmark keeps as a project.
var benchmarkProjectFiles = map[string]bool{
	"package.json": true, "putnami.json": true, "tsconfig.json": true,
	"putnami.features.json": true, "specs.baseline.json": true,
}

// benchmarkRecordDirs are the directories of a benchmark whose JSON files are
// its baselines and its project's declarations.
var benchmarkRecordDirs = map[string]bool{"baselines/": true, "decisions/": true, "features/": true, "specs/": true}

// rawBenchmarkResults returns the files of a benchmark that hold a raw result
// rather than its summary or its baseline.
func rawBenchmarkResults(paths []string) []string {
	var findings []string
	for _, repoPath := range paths {
		_, inside, ok := benchmarkFile(repoPath)
		if !ok {
			continue
		}
		dir, name := path.Split(inside)
		switch {
		case strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".log"):
			findings = append(findings, repoPath+": a raw result")
		case underResultDirectory(dir):
			findings = append(findings, repoPath+": a file under a directory of results, runs, reports or transcripts")
		case strings.HasSuffix(name, ".json") && !benchmarkProjectFiles[name] &&
			!strings.HasSuffix(name, ".baseline.json") && !benchmarkRecordDirs[dir]:
			findings = append(findings, repoPath+": a JSON result that is no baseline")
		}
	}
	return findings
}

func underResultDirectory(dir string) bool {
	for _, part := range strings.Split(strings.TrimSuffix(dir, "/"), "/") {
		switch {
		case part == "results", part == "runs", part == "reports", strings.HasSuffix(part, ".transcripts"):
			return true
		}
	}
	return false
}

// fencedBlocks returns the text of the fenced code blocks of a Markdown
// document.
func fencedBlocks(markdown string) []string {
	var blocks []string
	var block []string
	fenced := false
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			if fenced {
				blocks = append(blocks, strings.Join(block, "\n"))
				block = nil
			}
			fenced = !fenced
			continue
		}
		if fenced {
			block = append(block, line)
		}
	}
	return blocks
}

// benchmarksWithoutCommand returns the benchmarks among paths whose README.md
// is missing or names none of their files in a fenced block, as
// `bench/<name>/<file>` or by its full path. read returns a file's content, or
// fs.ErrNotExist for a path the work tree deleted.
func benchmarksWithoutCommand(paths []string, read func(string) (string, error)) (benchmarks int, findings []string, err error) {
	files := make(map[string][]string)
	for _, repoPath := range paths {
		if dir, inside, ok := benchmarkFile(repoPath); ok {
			files[dir] = append(files[dir], inside)
		}
	}
	dirs := make([]string, 0, len(files))
	for dir := range files {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		benchmarks++
		readme, readErr := read(dir + "/README.md")
		if errors.Is(readErr, fs.ErrNotExist) {
			findings = append(findings, dir+": no README.md")
			continue
		}
		if readErr != nil {
			return benchmarks, findings, readErr
		}
		if !namesABenchmarkFile(fencedBlocks(readme), path.Base(dir), files[dir]) {
			findings = append(findings, dir+"/README.md: no fenced command names a file of "+dir+"/")
		}
	}
	return benchmarks, findings, nil
}

func namesABenchmarkFile(blocks []string, name string, inside []string) bool {
	for _, file := range inside {
		if file == "README.md" {
			continue
		}
		for _, block := range blocks {
			if strings.Contains(block, "bench/"+name+"/"+file) {
				return true
			}
		}
	}
	return false
}

// benchmarkPathPattern matches a path through a bench/ directory.
var benchmarkPathPattern = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])bench/`)

func TestABenchmarkCommitsOnlyASummary(t *testing.T) {
	t.Parallel()
	_, paths := repositoryPaths(t)
	benchmarks := 0
	for _, repoPath := range paths {
		if _, _, ok := benchmarkFile(repoPath); ok {
			benchmarks++
		}
	}
	if benchmarks == 0 {
		t.Fatal("no file under any <...>/bench/<name>/: refusing a vacuous check")
	}
	for _, finding := range rawBenchmarkResults(paths) {
		t.Errorf("%s; keep a summary in the benchmark's README.md", finding)
	}
}

func TestARawBenchmarkResultIsRefused(t *testing.T) {
	t.Parallel()
	assertFindings(t, rawBenchmarkResults([]string{
		"a/bench/load/README.md",
		"a/bench/load/package.json",
		"a/bench/load/putnami.json",
		"a/bench/load/tsconfig.json",
		"a/bench/load/load.baseline.json",
		"a/bench/load/baselines/main.json",
		"a/bench/load/decisions/a-settled-choice.json",
		"a/bench/load/src/baselines/run-1.json",
		"a/bench/load/run.jsonl",
		"a/bench/load/server.log",
		"a/bench/load/results/summary.md",
		"a/bench/load/agent.transcripts/one.txt",
		"a/bench/load/2026-12-01.json",
		"a/bench/load/fixtures/transcripts/run.jsonl",
		"a/testdata/bench/load/run.jsonl",
		"a/src/run.jsonl",
	}),
		"a/bench/load/run.jsonl: a raw result",
		"a/bench/load/server.log: a raw result",
		"a/bench/load/results/summary.md: a file under a directory of results, runs, reports or transcripts",
		"a/bench/load/agent.transcripts/one.txt: a file under a directory of results, runs, reports or transcripts",
		"a/bench/load/2026-12-01.json: a JSON result that is no baseline",
		"a/bench/load/src/baselines/run-1.json: a JSON result that is no baseline",
	)
}

func TestEveryBenchmarkHasAReadmeWithItsCommand(t *testing.T) {
	t.Parallel()
	root, paths := repositoryPaths(t)
	benchmarks, findings, err := benchmarksWithoutCommand(paths, repositoryFileReader(root))
	if err != nil {
		t.Fatal(err)
	}
	if benchmarks == 0 {
		t.Fatal("no <...>/bench/<name>/ directory: refusing a vacuous check")
	}
	for _, finding := range findings {
		t.Errorf("%s; give the benchmark a README.md whose fenced command runs it", finding)
	}
}

func TestABenchmarkWithoutItsCommandIsRefused(t *testing.T) {
	t.Parallel()
	contents := map[string]string{
		"a/bench/full/README.md":  "```bash\nbun a/bench/full/full.ts\n```\n",
		"a/bench/full/full.ts":    "",
		"b/bench/short/README.md": "```bash\ncd b && bun run bench/short/short.ts\n```\n",
		"b/bench/short/short.ts":  "",
		"c/bench/prose/README.md": "Run `bench/prose/prose.ts` with Bun.\n\n```bash\nbun run it\n```\n",
		"c/bench/prose/prose.ts":  "",
		"d/bench/bare/bare.ts":    "",
		"e/fixtures/bench/x/x.ts": "",
		"f/bench/self/README.md":  "```bash\ncat bench/self/README.md\n```\n",
		"f/bench/self/self.ts":    "",
	}
	paths := make([]string, 0, len(contents))
	for repoPath := range contents {
		paths = append(paths, repoPath)
	}
	benchmarks, findings, err := benchmarksWithoutCommand(paths, func(repoPath string) (string, error) {
		content, ok := contents[repoPath]
		if !ok {
			return "", fs.ErrNotExist
		}
		return content, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if benchmarks != 5 {
		t.Errorf("counted %d benchmarks, want 5", benchmarks)
	}
	assertFindings(t, findings,
		"c/bench/prose/README.md: no fenced command names a file of c/bench/prose/",
		"d/bench/bare: no README.md",
		"f/bench/self/README.md: no fenced command names a file of f/bench/self/",
	)
}

func TestNoWorkflowRunsABenchmark(t *testing.T) {
	t.Parallel()
	root, paths := repositoryPaths(t)
	workflows, findings, err := workflowLinesMatching(paths, repositoryFileReader(root), benchmarkPathPattern)
	if err != nil {
		t.Fatal(err)
	}
	if workflows == 0 {
		t.Fatal("no file under .github/workflows/: refusing a vacuous check")
	}
	for _, finding := range findings {
		t.Errorf("%s: a workflow names a benchmark; benchmarks run on demand", finding)
	}
}

func TestAWorkflowNamingABenchmarkIsRefused(t *testing.T) {
	t.Parallel()
	contents := map[string]string{
		".github/workflows/full.yml":   "steps:\n  - run: bun run typescript/bench/dx/bin/dev.ts\n",
		".github/workflows/short.yml":  "steps:\n  - run: cd typescript/framework/web && bun run bench/ssr-render/bench.ts\n",
		".github/workflows/other.yml":  "steps:\n  - run: open workbench/notes.md and .bench/cache\n",
		".github/actions/x/action.yml": "runs: bun run typescript/bench/dx/bin/dev.ts\n",
	}
	paths := make([]string, 0, len(contents))
	for repoPath := range contents {
		paths = append(paths, repoPath)
	}
	workflows, findings, err := workflowLinesMatching(paths, func(repoPath string) (string, error) {
		return contents[repoPath], nil
	}, benchmarkPathPattern)
	if err != nil {
		t.Fatal(err)
	}
	if workflows != 3 {
		t.Errorf("counted %d workflows, want 3", workflows)
	}
	assertFindings(t, findings,
		".github/workflows/full.yml:2: - run: bun run typescript/bench/dx/bin/dev.ts",
		".github/workflows/short.yml:2: - run: cd typescript/framework/web && bun run bench/ssr-render/bench.ts",
	)
}
