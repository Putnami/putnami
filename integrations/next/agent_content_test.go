package next

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// skillDir is the authored skill the extension's agent content ships.
const skillDir = "agent-src/skills/migrate-from-next"

// fixedWorkarounds are what an earlier release needed and the current one
// does not: the agent content names none of them.
var fixedWorkarounds = []string{
	"freeze-deps", "overrides", "toHttpResponse", "fetchHandler", // the package manager is kept; a Response is sent as is
	"shells", "settle delay", // route group layouts nest; pages hydrate before load
	"64 hex", "session-secret", // any secret of 32 characters is derived
	"/api/files/:key",                // storage url() answers the storage route
	"CONFIG_DATA", ".env.local.yaml", // cookieSecret reads ${AUTH_SECRET}
	"allowBuilds",            // install skips the bun install script under pnpm
	"TS2742", "declaration`", // an application's type-check reports no declaration error
}

func TestTheExtensionShipsTheMigrationSkill(t *testing.T) {
	spectest.Proves(t, feature, "agent-content-ships-the-skill", "the-extension-ships-the-migrate-from-next-skill")
	data, err := os.ReadFile("putnami.extension.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		AgentContent struct{ Path, Source string } `json:"agentContent"`
	}
	if err := json.Unmarshal(data, &m); err != nil || m.AgentContent.Source != "agent-src" {
		t.Fatalf("agentContent = %+v, %v", m.AgentContent, err)
	}
	skill, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(skill), "---\nname: migrate-from-next\n") {
		t.Errorf("SKILL.md does not name the migrate-from-next skill")
	}
	// Every relative link of the skill and its references reaches a file.
	link := regexp.MustCompile(`\]\(([^)#:]+\.md)(#[^)]*)?\)`)
	files, _ := filepath.Glob(filepath.Join(skillDir, "references", "*.md"))
	files = append(files, filepath.Join(skillDir, "SKILL.md"))
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range link.FindAllStringSubmatch(string(text), -1) {
			if _, err := os.Stat(filepath.Join(filepath.Dir(file), match[1])); err != nil {
				t.Errorf("%s links %s, which does not exist", file, match[1])
			}
		}
	}
}

func TestTheAgentContentNamesNoFixedWorkaround(t *testing.T) {
	spectest.Proves(t, feature, "agent-content-describes-the-current-release", "the-agent-content-names-no-fixed-workaround")
	err := filepath.WalkDir("agent-src", func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		for _, w := range fixedWorkarounds {
			if strings.Contains(string(data), w) {
				t.Errorf("%s names %q, which the current release no longer needs", path, w)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
