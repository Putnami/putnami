package next

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// The end-to-end suite of a root app is the oracle a migration is checked
// against: when the app moves under apps/<name>, the suite and its config
// stay at the root, so they survive the app's removal at the end of the
// migration, and the scripts that run them move to the root package.json.
// What the move cannot tell apart stops it with the step to take.

// e2eConfig matches a Playwright or Cypress config at the root, the default
// one or another a script names with -c, such as playwright.api.config.ts.
var e2eConfig = regexp.MustCompile(`^(playwright|cypress)(?:\.[A-Za-z0-9_-]+)*\.config\.[cm]?[jt]s$`)

// playwrightTestDir reads the testDir of a Playwright config written as a
// string literal, such as "./tests".
var playwrightTestDir = regexp.MustCompile("testDir\\s*:\\s*['\"`]([^'\"`]*)['\"`]")

// e2eRun matches a script that names a suite run.
var e2eRun = regexp.MustCompile(`\b(playwright\s+(test|show-report|merge-reports)|cypress\s+(run|open))\b`)

// e2eStep matches a step of a script that only runs the suite: the runner,
// through the package manager or not, after environment assignments.
var e2eStep = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z0-9_]*=\S*\s+)*(?:(?:pnpm|npm|yarn|bun)\s+(?:exec|x|dlx)\s+|(?:pnpm|yarn)\s+|npx\s+|bunx\s+)?(?:playwright\s+(?:test|show-report|merge-reports)|cypress\s+(?:run|open))(?:\s|$)`)

// envStep matches a step that only sets the environment.
var envStep = regexp.MustCompile(`^(?:export\s+)?[A-Za-z_][A-Za-z0-9_]*=\S*$`)

// splitSteps splits a script into its steps at &&, ||, ;, | and a lone &,
// outside quotes, and never at the & of a redirect such as 2>&1 or &>.
func splitSteps(command string) []string {
	var steps []string
	var step strings.Builder
	var quote byte
	flush := func() {
		if text := strings.TrimSpace(step.String()); text != "" {
			steps = append(steps, text)
		}
		step.Reset()
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' && i+1 < len(command) {
				step.WriteByte(c)
				i++
				c = command[i]
			}
		case c == '\'' || c == '"':
			quote = c
		case c == ';':
			flush()
			continue
		case c == '|' || c == '&':
			redirect := c == '&' && (i > 0 && (command[i-1] == '>' || command[i-1] == '<') || i+1 < len(command) && command[i+1] == '>')
			if !redirect {
				if i+1 < len(command) && command[i+1] == c {
					i++
				}
				flush()
				continue
			}
		}
		step.WriteByte(c)
	}
	flush()
	return steps
}

// importedPackage matches the package an import, a require or a dynamic
// import names, relative imports aside.
var importedPackage = regexp.MustCompile(`(?:from\s+|require\(\s*|import\(\s*|import\s+)['"]([^'"./][^'"]*)['"]`)

// lifecycleScripts are the scripts a package manager runs on its own, which
// stay in the app and are not forwarded.
var lifecycleScripts = []string{"preinstall", "install", "postinstall", "prepare", "prepublish", "prepublishOnly", "prepack", "postpack", "publish", "postpublish"}

// planE2E reads the end-to-end suite of the root app, when the root holds a
// Playwright or Cypress config: the entries that stay, the scripts that move,
// the scripts the root forwards to the app and the packages the suite needs.
// It refuses what it cannot tell apart: a suite whose directory holds other
// files, or a script that runs the suite beside other commands.
func (m *RootMove) planE2E(root string, entries []os.DirEntry) error {
	suite, moves, err := e2eSuite(root, entries)
	if err != nil || len(suite) == 0 {
		return err
	}
	m.E2EMoves = moves
	pkg, err := readRaw(filepath.Join(root, "package.json"))
	if err != nil {
		return err
	}
	scripts, _ := pkg["scripts"].(map[string]any)
	var moved []string
	for name, command := range scripts {
		text, _ := command.(string)
		if !e2eRun.MatchString(text) || slices.Contains(lifecycleScripts, name) {
			continue
		}
		if step := otherStep(text); step != "" {
			return fmt.Errorf("the script %s of the Next.js app at the workspace root runs the end-to-end suite beside another command (%s), so it neither moves to the root with the suite nor stays in the app: give the suite a script of its own, then run the adoption again", name, step)
		}
		for _, hook := range []string{"pre" + name, "post" + name} {
			// A hook that only runs the suite's tools moves with it.
			if command, ok := scripts[hook].(string); ok && !onlyRunsTheSuite(command) {
				return fmt.Errorf("the script %s of the Next.js app at the workspace root runs the end-to-end suite and has a %s hook, which would stay in the app: fold the hook into the script or remove it, then run the adoption again", name, hook)
			}
		}
		moved = append(moved, name)
	}
	sort.Strings(moved)
	var forwarded []string
	for name := range scripts {
		if slices.Contains(moved, name) || slices.Contains(lifecycleScripts, name) || isHook(name, scripts) {
			continue
		}
		forwarded = append(forwarded, name)
	}
	sort.Strings(forwarded)
	m.E2ESuite, m.E2EScripts, m.E2EForwarded = suite, moved, forwarded
	m.E2EDependencies = suiteDependencies(root, m.suiteSources(), pkg)
	return nil
}

// suiteSources are the paths of the suite's entries as the root holds them
// before the move: a suite that leaves a shared folder is still in it.
func (m RootMove) suiteSources() []string {
	var sources []string
	for _, entry := range m.E2ESuite {
		source := entry
		for _, mv := range m.E2EMoves {
			if mv.To == entry {
				source = mv.From
			}
		}
		sources = append(sources, source)
	}
	return sources
}

// isHook reports whether name is the pre or post hook of another script.
func isHook(name string, scripts map[string]any) bool {
	for _, prefix := range []string{"pre", "post"} {
		if base, ok := strings.CutPrefix(name, prefix); ok && base != "" {
			if _, exists := scripts[base]; exists {
				return true
			}
		}
	}
	return false
}

// onlyRunsTheSuite reports whether every step of a script sets the
// environment or runs the suite.
func onlyRunsTheSuite(command string) bool {
	return otherStep(command) == ""
}

// otherStep answers the first step of a script that neither sets the
// environment nor runs the suite, or "".
func otherStep(command string) string {
	for _, step := range splitSteps(command) {
		if !envStep.MatchString(step) && !e2eStep.MatchString(step) {
			return step
		}
	}
	return ""
}

// e2eSuite answers the root entries of the end-to-end suite: the Playwright
// and Cypress configs, the directory each Playwright config names as its
// testDir, and cypress/ beside a Cypress config. A testDir in a root folder
// that holds only suites keeps that folder whole; one in a folder that holds
// other files of the app leaves it for a root folder of its own, named by
// moves. A testDir the move cannot read stops it.
func e2eSuite(root string, entries []os.DirEntry) ([]string, []Move, error) {
	exists := map[string]bool{}
	for _, e := range entries {
		exists[e.Name()] = true
	}
	var suite []string
	add := func(name string) {
		if !slices.Contains(suite, name) {
			suite = append(suite, name)
		}
	}
	// nested are the testDirs below a root folder, by that folder.
	nested := map[string][]string{}
	for _, e := range entries {
		match := e2eConfig.FindStringSubmatch(e.Name())
		if match == nil || e.IsDir() {
			continue
		}
		add(e.Name())
		if match[1] == "cypress" {
			if exists["cypress"] {
				add("cypress")
			}
			continue
		}
		data, _ := os.ReadFile(filepath.Join(root, e.Name())) //nolint:gosec // the app's own Playwright config
		dir := playwrightDir(string(data))
		first, rest, _ := strings.Cut(dir, "/")
		if dir == "" || dir == "." || strings.HasPrefix(dir, "..") || !exists[first] {
			return nil, nil, fmt.Errorf("the Playwright config %s of the Next.js app at the workspace root names no testDir the move can read, so the suite cannot stay at the root apart from the app: set testDir to a directory of its own, such as \"./e2e\", then run the adoption again", e.Name())
		}
		if rest == "" {
			add(first)
			continue
		}
		if !slices.Contains(nested[first], rest) {
			nested[first] = append(nested[first], rest)
		}
	}
	var moves []Move
	for _, first := range slices.Sorted(maps.Keys(nested)) {
		rests := nested[first]
		if slices.Contains(suite, first) || holdsOnly(filepath.Join(root, first), rests) {
			add(first)
			continue
		}
		// A folder that stays at the root, such as a package of the
		// workspace, keeps its suite: moving it out would break the package.
		if info, err := os.Stat(filepath.Join(root, first)); keepsAtRoot(first) || err == nil && holdsOwnPackage(root, fs.FileInfoToDirEntry(info)) {
			return nil, nil, fmt.Errorf("the testDir %s of a Playwright config lies in %s, which stays at the root and holds other files: move the suite to a directory of its own at the root, such as e2e, then run the adoption again", path.Join(first, rests[0]), first)
		}
		// The folder holds other files of the app, which move with it: each
		// suite in it leaves for a root folder of its own.
		for _, rest := range rests {
			from := path.Join(first, rest)
			to, ok := suiteFolder(first, rest, exists, suite)
			if !ok {
				return nil, nil, fmt.Errorf("the testDir %s of a Playwright config lies in %s, which holds other files the app needs, and neither %s nor %s is free at the root for it: move the suite to a directory of its own at the root, then run the adoption again", from, first, path.Base(rest), first+"-"+path.Base(rest))
			}
			add(to)
			moves = append(moves, Move{From: from, To: to})
		}
	}
	sort.Strings(suite)
	return suite, moves, nil
}

// playwrightDir answers the testDir a Playwright config names, cleaned and
// relative to the root, or "" when it names none the move can read.
func playwrightDir(config string) string {
	found := playwrightTestDir.FindStringSubmatch(config)
	if found == nil || strings.Contains(found[1], "${") || strings.HasPrefix(found[1], "/") {
		return ""
	}
	return path.Clean(strings.TrimPrefix(found[1], "./"))
}

// suiteFolder names the root folder a suite at first/rest leaves for: the
// last segment of its path, else first-<that segment>, when the root holds
// no entry of that name and no other suite took it.
func suiteFolder(first, rest string, exists map[string]bool, taken []string) (string, bool) {
	for _, name := range []string{path.Base(rest), first + "-" + path.Base(rest)} {
		if !exists[name] && !slices.Contains(taken, name) {
			return name, true
		}
	}
	return "", false
}

// holdsOnly reports whether every file under dir lies under one of its
// relative paths rels.
func holdsOnly(dir string, rels []string) bool {
	only := true
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		relative, _ := filepath.Rel(dir, p)
		relative = filepath.ToSlash(relative)
		if !slices.ContainsFunc(rels, func(rel string) bool { return relative == rel || strings.HasPrefix(relative, rel+"/") }) {
			only = false
			return filepath.SkipAll
		}
		return nil
	})
	return only
}

// suiteDependencies answers the packages of the app's package.json the
// suite needs at the root: the runner, and each package its config and test
// files import.
func suiteDependencies(root string, suite []string, pkg map[string]any) map[string]any {
	declared := map[string]any{}
	for _, field := range []string{"dependencies", "devDependencies"} {
		deps, _ := pkg[field].(map[string]any)
		for name, version := range deps {
			declared[name] = version
		}
	}
	needed := map[string]any{}
	for _, runner := range []string{"@playwright/test", "playwright", "cypress"} {
		if version, ok := declared[runner]; ok {
			needed[runner] = version
		}
	}
	for _, entry := range suite {
		_ = filepath.WalkDir(filepath.Join(root, entry), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !regexp.MustCompile(`\.[cm]?[jt]sx?$`).MatchString(d.Name()) {
				return nil
			}
			data, err := os.ReadFile(p) //nolint:gosec // a file of the app's own suite
			if err != nil {
				return nil
			}
			for _, found := range importedPackage.FindAllStringSubmatch(string(data), -1) {
				name := packageName(found[1])
				if version, ok := declared[name]; ok {
					needed[name] = version
				}
			}
			return nil
		})
	}
	return needed
}

// packageName is the package an import specifier names: its scope and name,
// or its first segment.
func packageName(specifier string) string {
	parts := strings.Split(specifier, "/")
	if strings.HasPrefix(specifier, "@") && len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// envFile matches a dotenv file at the root.
var envFile = regexp.MustCompile(`^\.env(\..+)?$`)

// movedReferences answers the .env files that leave with the app, which a
// suite may load. The relative paths the suite's files name into the app are
// rewritten instead (suiteEdits).
func (m RootMove) movedReferences(_ string) []string {
	var refs []string
	for _, mv := range m.Moves {
		if envFile.MatchString(mv.From) && !slices.Contains(refs, mv.From) {
			refs = append(refs, mv.From)
		}
	}
	sort.Strings(refs)
	return refs
}

// addE2EToRoot gives the root package.json pkg the end-to-end scripts of the
// app, a script that runs each other script of the app in the app, and the
// suite's dependencies as devDependencies.
func (m RootMove) addE2EToRoot(pkg, app map[string]any) {
	appScripts, _ := app["scripts"].(map[string]any)
	scripts := map[string]any{}
	for _, name := range m.E2EScripts {
		scripts[name] = appScripts[name]
	}
	for _, name := range m.E2EForwarded {
		scripts[name] = forwardCommand(m.Manager, m.Dir, name)
	}
	if len(scripts) > 0 {
		pkg["scripts"] = scripts
	}
	devDependencies := map[string]any{}
	if held, ok := pkg["devDependencies"].(map[string]any); ok {
		for name, version := range held {
			devDependencies[name] = version
		}
	}
	for name, version := range m.E2EDependencies {
		devDependencies[name] = version
	}
	if len(devDependencies) > 0 {
		pkg["devDependencies"] = devDependencies
	}
}

// forwardCommand is the root script that runs the app's script name with
// the package manager.
func forwardCommand(manager, dir, name string) string {
	switch manager {
	case ManagerPNPM:
		return fmt.Sprintf("pnpm --dir %s run %s", dir, name)
	case ManagerYarn:
		return fmt.Sprintf("yarn --cwd %s run %s", dir, name)
	case ManagerBun:
		return fmt.Sprintf("bun --cwd %s run %s", dir, name)
	default:
		return fmt.Sprintf("npm run %s --workspace %s", name, dir)
	}
}

// scriptsKey matches the start of the scripts object of a package.json.
var scriptsKey = regexp.MustCompile(`"scripts"\s*:\s*\{`)

// removeScripts answers the text of a package.json without the scripts
// names, keeping every other byte, and checks that it reads as the same
// package.json without them.
func removeScripts(text string, names []string) (string, error) {
	if len(names) == 0 {
		return text, nil
	}
	loc := scriptsKey.FindStringIndex(text)
	if loc == nil {
		return "", fmt.Errorf("the app's package.json holds no scripts object")
	}
	open := loc[1] - 1
	end := closingBrace(text, open)
	if end < 0 {
		return "", fmt.Errorf("the scripts object of the app's package.json does not close")
	}
	body := text[open+1 : end]
	for _, name := range names {
		member := regexp.MustCompile(`"` + regexp.QuoteMeta(name) + `"\s*:\s*"(?:[^"\\]|\\.)*"`)
		at := member.FindStringIndex(body)
		if at == nil {
			return "", fmt.Errorf("the script %s of the app's package.json is not where the move can remove it", name)
		}
		from, to := at[0], at[1]
		if comma := regexp.MustCompile(`^\s*,\s*`).FindStringIndex(body[to:]); comma != nil {
			to += comma[1]
		} else if before := strings.TrimRight(body[:from], " \t\r\n"); strings.HasSuffix(before, ",") {
			from = len(before) - 1
		}
		body = body[:from] + body[to:]
	}
	out := text[:open+1] + body + text[end:]
	var check struct {
		Scripts map[string]any `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(out), &check); err != nil {
		return "", fmt.Errorf("removing the end-to-end scripts would break the app's package.json: %w", err)
	}
	for _, name := range names {
		if _, ok := check.Scripts[name]; ok {
			return "", fmt.Errorf("the script %s is still in the app's package.json", name)
		}
	}
	return out, nil
}

// closingBrace answers the offset of the brace that closes the object opened
// at open, skipping strings, or -1.
func closingBrace(text string, open int) int {
	depth := 0
	inString := false
	for i := open; i < len(text); i++ {
		c := text[i]
		switch {
		case inString && c == '\\':
			i++
		case c == '"':
			inString = !inString
		case inString:
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// e2eReport is the clause of the move's report about the suite.
func (m RootMove) e2eReport(verb string) string {
	if len(m.E2ESuite) == 0 {
		return ""
	}
	line := "; the end-to-end suite stays at the root, out of the app: " + strings.Join(m.E2ESuite, ", ")
	for _, mv := range m.E2EMoves {
		line += fmt.Sprintf(", %s from %s, which the app takes", mv.To, mv.From)
	}
	if len(m.E2EScripts) > 0 {
		line += fmt.Sprintf(", and the scripts that run it %s to the root package.json (%s)", verb, strings.Join(m.E2EScripts, ", "))
	}
	if len(m.E2EForwarded) > 0 {
		line += fmt.Sprintf("; the root package.json runs the app's other scripts in %s: %s", m.Dir, strings.Join(m.E2EForwarded, ", "))
	}
	if len(m.E2EEdits) > 0 {
		files := make([]string, len(m.E2EEdits))
		for i, edit := range m.E2EEdits {
			files[i] = edit.Path
		}
		line += fmt.Sprintf("; the paths these suite files name into what moves %s: %s", rewrittenVerb(verb), strings.Join(files, ", "))
	}
	if len(m.E2EEnv) > 0 {
		line += fmt.Sprintf("; the .env files the suite reads stay at the root, and the app %s a copy: %s", map[string]string{"moved": "got", "would move": "would get"}[verb], strings.Join(m.E2EEnv, ", "))
	}
	if len(m.E2EReferences) > 0 {
		line += fmt.Sprintf("; files the suite may read leave with the app, so keep at the root what the suite needs or point it at their place in %s: %s", m.Dir, strings.Join(m.E2EReferences, ", "))
	}
	return line
}

// rewrittenVerb is what the report says of a rewrite, for its verb of the
// move.
func rewrittenVerb(verb string) string {
	if verb == "moved" {
		return "were rewritten"
	}
	return "would be rewritten"
}
