package extensions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/agentartifacts"
	"go.putnami.dev/tooling/cli/internal/lockfile"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

const removalFeature = "cli/extension-removal"

// chatbotAfterMigration lays out the workspace the chatbot migration ends
// with: the Next.js app apps/chatbot deleted, the Putnami app apps/web kept,
// @putnami/next still declared with its agent content materialized, and the
// workspace index recording its answer beside the TypeScript one.
func chatbotAfterMigration(t *testing.T, r *graphRegistry) *wsproto.Config {
	t.Helper()
	r.publish("@putnami/next", "1.0.0", "")
	r.publish("@putnami/typescript", "1.0.0", "")
	cfg, _ := r.declare(map[string]string{"@putnami/next": "", "@putnami/typescript": ""})
	r.mustRun(cfg)
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(r.ws, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(wsproto.WorkspaceConfigFilename, `{"extensions":["@putnami/next","@putnami/typescript"],"agentArtifacts":["extension:@putnami/next"],"includes":["apps/chatbot","apps/web","./apps/old/"]}`)
	write("apps/web/putnami.json", `{"name":"web"}`)
	skills := map[string]string{
		".agents/skills/migrate-from-next/SKILL.md": "# Migrate from Next.js\n",
		".claude/skills/migrate-from-next/SKILL.md": "# Migrate from Next.js\n",
	}
	state := &agentartifacts.State{Version: agentartifacts.StateVersion, Name: "@putnami/next", ArtifactVersion: "1.0.0",
		ArchiveDigest: lockfile.HashBytes([]byte("archive")), ManifestHash: lockfile.HashBytes([]byte("manifest"))}
	for _, rel := range []string{".agents/skills/migrate-from-next/SKILL.md", ".claude/skills/migrate-from-next/SKILL.md"} {
		write(rel, skills[rel])
		state.Files = append(state.Files, agentartifacts.File{Path: rel, SHA256: lockfile.HashBytes([]byte(skills[rel]))})
	}
	if err := agentartifacts.WriteState(r.ws, state); err != nil {
		t.Fatal(err)
	}
	snapshot := workspace.Snapshot{Version: 1, Providers: []workspace.SnapshotProvider{
		{Extension: "@putnami/next", Result: wsproto.ProbeResult{Version: 1, Extension: "@putnami/next", Projects: []wsproto.ProbeProject{{Path: "apps/chatbot"}, {Path: "apps/web"}, {Path: "apps/old"}}}},
		{Extension: "@putnami/typescript", Result: wsproto.ProbeResult{Version: 1, Extension: "@putnami/typescript", Projects: []wsproto.ProbeProject{{Path: "apps/web"}}}},
	}}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	write(".putnami/"+workspace.WorkspaceIndexFilename, string(data))
	return cfg
}

func TestRemoveDeletesTheAgentContentOfTheExtension(t *testing.T) {
	spectest.Proves(t, removalFeature, "remove-retires-the-agent-content", "remove-deletes-the-agent-content-of-the-extension")
	r := newGraphRegistry(t)
	cfg := chatbotAfterMigration(t, r)
	// An edited file is the user's now: it is kept.
	edited := filepath.Join(r.ws, ".claude/skills/migrate-from-next/SKILL.md")
	if err := os.WriteFile(edited, []byte("# My notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runRemove(t, r, cfg, "@putnami/next")
	if err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(r.ws, ".agents/skills/migrate-from-next/SKILL.md")); !os.IsNotExist(err) {
		t.Errorf("the skill under .agents remains: %v", err)
	}
	if _, err := os.Stat(edited); err != nil {
		t.Errorf("the edited skill was removed: %v", err)
	}
	if state, err := agentartifacts.LoadState(r.ws, "@putnami/next"); err != nil || state != nil {
		t.Errorf("the ownership record remains: %+v, %v", state, err)
	}
	for _, line := range []string{"✓ Removed the agent content of @putnami/next: 1 files", "kept your edited files, no longer managed: .claude/skills/migrate-from-next/SKILL.md"} {
		if !strings.Contains(out, line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
}

func TestRemoveDropsTheRecordedProviderAnswer(t *testing.T) {
	spectest.Proves(t, removalFeature, "remove-drops-the-provider-answer", "remove-drops-the-recorded-provider-answer")
	r := newGraphRegistry(t)
	cfg := chatbotAfterMigration(t, r)
	out, err := runRemove(t, r, cfg, "@putnami/next")
	if err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if snapshot, err := workspace.LoadSnapshot(r.ws); err != nil || snapshot != nil {
		t.Errorf("the workspace index still records %+v (%v)", snapshot, err)
	}
	if !strings.Contains(out, "✓ Dropped the answer of @putnami/next from workspace-index.json") {
		t.Errorf("output lacks the dropped answer:\n%s", out)
	}
}

func TestRemoveDropsTheIncludesOnlyTheExtensionDescribed(t *testing.T) {
	spectest.Proves(t, removalFeature, "remove-drops-the-includes-it-added", "remove-drops-the-includes-only-the-extension-described")
	r := newGraphRegistry(t)
	cfg := chatbotAfterMigration(t, r)
	out, err := runRemove(t, r, cfg, "@putnami/next")
	if err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(filepath.Join(r.ws, wsproto.WorkspaceConfigFilename))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Includes []string `json:"includes"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	// apps/web holds a putnami.json and another provider describes it.
	if len(file.Includes) != 1 || file.Includes[0] != "apps/web" {
		t.Errorf("includes = %v, want [apps/web]", file.Includes)
	}
	if !strings.Contains(out, "✓ Removed from includes in putnami.workspace.json, as only @putnami/next described them: apps/chatbot, apps/old") {
		t.Errorf("output lacks the dropped includes:\n%s", out)
	}
}

// TestRemoveDropsTheIncludeOfADeletedFolder is the end of the Umami
// migration: a command ran after the app was deleted, so the index names it no
// more, and its include stayed.
func TestRemoveDropsTheIncludeOfADeletedFolder(t *testing.T) {
	spectest.Proves(t, removalFeature, "remove-drops-the-includes-it-added", "remove-drops-the-include-of-a-deleted-folder")
	r := newGraphRegistry(t)
	cfg := chatbotAfterMigration(t, r)
	config := filepath.Join(r.ws, wsproto.WorkspaceConfigFilename)
	if err := os.WriteFile(config, []byte(`{"extensions":["@putnami/next","@putnami/typescript"],"includes":["apps/umami","apps/web","packages/*"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(workspace.SnapshotPath(r.ws)); err != nil {
		t.Fatal(err)
	}
	out, err := runRemove(t, r, cfg, "@putnami/next")
	if err != nil {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Includes []string `json:"includes"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(file.Includes, []string{"apps/web", "packages/*"}) {
		t.Errorf("includes = %v, want [apps/web packages/*]", file.Includes)
	}
	if !strings.Contains(out, "✓ Removed from includes in putnami.workspace.json, as their folders no longer exist: apps/umami") {
		t.Errorf("output lacks the dropped include:\n%s", out)
	}
}
