package lockfile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hostLock is a version 5 lock pinning bun at version, with one archive and
// integrity for linux/amd64 and one for windows/arm64 made of foreign.
func hostLock(t *testing.T, version, foreign string, edit func(*LockFile)) []byte {
	t.Helper()
	archive := func(platform string) LockArchive {
		return LockArchive{URL: "https://example.test/bun-" + version + "-" + platform + ".zip", Format: "zip", Executable: "bun"}
	}
	lf := &LockFile{
		Version: 5,
		Toolchains: map[string]LockEntry{
			"bun": {
				Version:     version,
				Archives:    map[string]LockArchive{"linux/amd64": archive("linux"), "windows/arm64": archive(foreign)},
				Integrities: map[string]string{"linux/amd64": strings.Repeat("a", 64), "windows/arm64": strings.Repeat(foreign, 64)},
			},
			"go": {
				Version:     "1.26.9",
				Archives:    map[string]LockArchive{"linux/amd64": {URL: "https://example.test/go.tar.gz", Format: "tar.gz", Executable: "go/bin/go"}},
				Integrities: map[string]string{"linux/amd64": strings.Repeat("b", 64)},
			},
		},
		Extensions: map[string]LockEntry{"@putnami/go": {Version: "0.7.0", Integrities: map[string]string{"linux/amd64": strings.Repeat("c", 64)}}},
		Templates:  map[string]LockEntry{},
	}
	if edit != nil {
		edit(lf)
	}
	data, err := MarshalLockFile(lf)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCompareForHostWeighsWhatTheHostReads(t *testing.T) {
	base := hostLock(t, "1.4.5", "d", nil)
	for _, tc := range []struct {
		name       string
		head       []byte
		replan     string
		toolchains []string
	}{
		{"the same lock", base, "", nil},
		{"another platform's archive and integrity", hostLock(t, "1.4.5", "e", nil), "", nil},
		{"this host's toolchain pin", hostLock(t, "1.4.6", "d", nil), "", []string{"bun"}},
		{"an added toolchain", hostLock(t, "1.4.5", "d", func(lf *LockFile) {
			lf.Toolchains["uv"] = LockEntry{
				Version:     "0.9.0",
				Archives:    map[string]LockArchive{"linux/amd64": {URL: "https://example.test/uv.tar.gz", Format: "tar.gz", Executable: "uv"}},
				Integrities: map[string]string{"linux/amd64": strings.Repeat("7", 64)},
			}
		}), "", []string{"uv"}},
		{"a removed toolchain", hostLock(t, "1.4.5", "d", func(lf *LockFile) { delete(lf.Toolchains, "go") }), "", []string{"go"}},
		{"another platform's extension integrity", hostLock(t, "1.4.5", "d", func(lf *LockFile) {
			lf.Extensions["@putnami/go"].Integrities["darwin/arm64"] = strings.Repeat("f", 64)
		}), "", nil},
		{"an extension pin", hostLock(t, "1.4.5", "d", func(lf *LockFile) {
			lf.Extensions["@putnami/go"] = LockEntry{Version: "0.7.1"}
		}), "an extension pin moved", nil},
		{"a template pin", hostLock(t, "1.4.5", "d", func(lf *LockFile) {
			lf.Templates["app"] = LockEntry{Version: "1.0.0"}
		}), "a template pin moved", nil},
		{"the CLI pin", hostLock(t, "1.4.5", "d", func(lf *LockFile) {
			lf.CLI = &LockEntry{Version: "0.7.1", Integrities: map[string]string{"linux/amd64": strings.Repeat("9", 64)}}
		}), "the CLI pin moved", nil},
		{"a source-built CLI", hostLock(t, "1.4.6", "d", func(lf *LockFile) {
			lf.CLI = &LockEntry{Source: SourceWorkspace}
		}), "the workspace builds its CLI from source", nil},
		{"an agent artifact", hostLock(t, "1.4.5", "d", func(lf *LockFile) {
			lf.AgentArtifacts = map[string]AgentArtifactLockEntry{"skill": {Version: "1.0.0", Integrity: strings.Repeat("e", 64), ManifestHash: strings.Repeat("f", 64)}}
		}), "the lock moved more than toolchain pins", nil},
		{"an unreadable lock", []byte("{"), "the lock cannot be read", nil},
		{"no lock", nil, "the lock is absent on one side", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			move := CompareForHost(base, tc.head, "linux", "amd64")
			if move.Replan != tc.replan || !slices.Equal(move.Toolchains, tc.toolchains) {
				t.Errorf("CompareForHost = %+v, want replan %q and toolchains %v", move, tc.replan, tc.toolchains)
			}
		})
	}
	if move := CompareForHost([]byte("{"), base, "linux", "amd64"); move.Replan != "the earlier lock cannot be read" {
		t.Errorf("an unreadable earlier lock: %+v", move)
	}
	if move := CompareForHost(base, []byte(strings.Replace(string(base), `"version": 5`, `"version": 6`, 1)), "linux", "amd64"); move.Replan == "" {
		t.Errorf("a moved format version: %+v, want a replan", move)
	}
}

func TestWithoutHostMoveDropsALockThatMovesToolchainPinsAtMost(t *testing.T) {
	root := t.TempDir()
	lock := filepath.Join(root, LockFilename)
	other := filepath.Join(root, "apps", "a", "src.txt")
	base := hostLock(t, "1.4.5", "d", nil)
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(lock, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if rest, move := WithoutHostMove(root, []string{other}, base, true); !slices.Equal(rest, []string{other}) || move.Replan != "" || move.Toolchains != nil {
		t.Errorf("no lock among the changed paths: %v %+v", rest, move)
	}
	write(hostLock(t, "1.4.6", "d", nil))
	changed := []string{other, lock}
	rest, move := WithoutHostMove(root, changed, base, true)
	if !slices.Equal(rest, []string{other}) || move.Replan != "" || !slices.Equal(move.Toolchains, []string{"bun"}) {
		t.Errorf("a toolchain pin move: %v %+v, want the lock dropped and bun moved", rest, move)
	}
	if !slices.Equal(changed, []string{other, lock}) {
		t.Errorf("the changed paths were modified: %v", changed)
	}
	if rest, move := WithoutHostMove(root, changed, nil, false); !slices.Equal(rest, changed) || move.Replan == "" {
		t.Errorf("no earlier lock known: %v %+v, want the lock kept and a replan", rest, move)
	}
	write(hostLock(t, "1.4.5", "d", func(lf *LockFile) { lf.Extensions["@putnami/go"] = LockEntry{Version: "0.7.1"} }))
	if rest, move := WithoutHostMove(root, changed, base, true); !slices.Equal(rest, changed) || move.Replan != "an extension pin moved" {
		t.Errorf("an extension pin move: %v %+v, want the lock kept and a replan", rest, move)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if rest, move := WithoutHostMove(root, changed, base, true); !slices.Equal(rest, changed) || move.Replan != "the lock cannot be read" {
		t.Errorf("a removed lock: %v %+v, want the lock kept and a replan", rest, move)
	}
}
