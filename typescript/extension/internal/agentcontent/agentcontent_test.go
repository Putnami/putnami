// Package agentcontent_test holds the app skills the extension ships as its
// agent content to what an agent needs from them: a description that names
// the task, so the agent loads only the skill its step needs, and a body small
// enough to read whole: the step's checklist and the section of the learning
// page that holds its code, which the skill does not repeat.
package agentcontent_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/sdk/extension/agentartifact"
)

// bodyBound is the largest skill body: an agent reads the body whole when the
// task needs it, so every byte of it is paid again on each later turn.
const bodyBound = 4096

// appSkills are the common steps of an app, one skill each.
var appSkills = map[string]string{
	"putnami-add-page":             "page",
	"putnami-add-form-action":      "form",
	"putnami-add-table":            "table",
	"putnami-test-with-database":   "test",
	"putnami-build-for-production": "production",
}

var frontmatter = regexp.MustCompile(`(?s)\A---\nname: ([a-z0-9-]+)\ndescription: ([^\n]+)\n---\n(.*)\z`)

func TestAppSkillsNameTheirTaskAndFitTheirBound(t *testing.T) {
	spectest.Proves(t, "typescript/typescript-project-toolchain", "app-skills", "each-app-skill-names-its-task-and-fits-its-bound")
	root := filepath.Join("..", "..")
	result, err := agentartifact.BuildExtensionContent(root, "agent-src", "@putnami/typescript", "0.0.0-test")
	if err != nil {
		t.Fatalf("build the agent content: %v", err)
	}
	if result == nil {
		t.Fatal("the extension builds no agent content")
	}
	entries, err := os.ReadDir(filepath.Join(root, "agent-src", "skills"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(appSkills) {
		t.Errorf("agent-src/skills holds %d skills, want %d", len(entries), len(appSkills))
	}
	descriptions := map[string]string{}
	for name, task := range appSkills {
		data, err := os.ReadFile(filepath.Join(root, "agent-src", "skills", name, "SKILL.md"))
		if err != nil {
			t.Errorf("skill %s: %v", name, err)
			continue
		}
		match := frontmatter.FindStringSubmatch(string(data))
		if match == nil {
			t.Errorf("skill %s opens with no name and description frontmatter", name)
			continue
		}
		if match[1] != name {
			t.Errorf("skill %s names itself %q", name, match[1])
		}
		description, body := match[2], match[3]
		if !strings.Contains(strings.ToLower(description), task) {
			t.Errorf("skill %s description %q does not name its task (%s)", name, description, task)
		}
		if other, ok := descriptions[description]; ok {
			t.Errorf("skills %s and %s share a description", name, other)
		}
		descriptions[description] = name
		if len(body) > bodyBound {
			t.Errorf("skill %s body is %d bytes, over the %d-byte bound", name, len(body), bodyBound)
		}
		if !strings.Contains(body, "node_modules/@putnami/web/doc/build-a-web-app.md#") {
			t.Errorf("skill %s body names no section of the learning page", name)
		}
		if !strings.Contains(body, "## Reference") || !strings.Contains(body, "node_modules/@putnami/") {
			t.Errorf("skill %s body names no reference under node_modules/@putnami/", name)
		}
		// The skills sit at the workspace root, and node_modules under the
		// project: each package page is named from the project.
		if strings.Contains(strings.ReplaceAll(body, "<project-dir>/node_modules/", ""), "node_modules/") {
			t.Errorf("skill %s names a package page not from the project, <project-dir>/node_modules/", name)
		}
	}
}
