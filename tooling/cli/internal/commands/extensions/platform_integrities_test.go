package extensions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/commands/sharedtest"
	"go.putnami.dev/tooling/cli/internal/extension"
	"go.putnami.dev/tooling/cli/internal/lockfile"
)

// The distribution matrix as extensionOps names it, for a host on linux/arm64.
var matrixPlatforms = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64"}

const matrixHost = "linux/arm64"

// matrixAdvertised is what the registry advertises at 2.0.0 for every platform
// of the matrix but the host's.
func matrixAdvertised() map[string]string {
	return map[string]string{
		"linux/amd64":  "linux-amd64-hash",
		"darwin/amd64": "darwin-amd64-hash",
		"darwin/arm64": "darwin-arm64-hash",
	}
}

func publishingOps(rec *updateRecorder, name string, result *artifactInstallOutcome) artifactOps {
	ops := rec.ops(name, matrixHost, result)
	ops.publishedPlatforms = matrixPlatforms
	ops.lockNames = func(lf *lockfile.LockFile) []string { return slices.Sorted(maps.Keys(lf.Extensions)) }
	if rec.memo != "" {
		ops.unpublished = newUnpublishedPlatforms(filepath.Join(rec.memo, "unpublished-platforms.json"), "https://registry.test")
	}
	return ops
}

func hostResult(version string) *artifactInstallOutcome {
	return &artifactInstallOutcome{
		Version:      version,
		Integrity:    "linux-arm64-hash",
		Integrities:  map[string]string{matrixHost: "linux-arm64-hash"},
		ManifestHash: "manifesthash",
		Source:       "https://registry/@fake/ext/download?channel=" + version,
	}
}

func wantMatrixDigests(t *testing.T, entry lockfile.LockEntry) {
	t.Helper()
	want := matrixAdvertised()
	want[matrixHost] = "linux-arm64-hash"
	if fmt.Sprint(entry.Integrities) != fmt.Sprint(want) {
		t.Errorf("integrities = %v, want every published platform %v", entry.Integrities, want)
	}
}

func wantMatrixCalls(t *testing.T, rec *updateRecorder, version string) {
	t.Helper()
	want := []string{
		"@fake/ext@" + version + " darwin/amd64",
		"@fake/ext@" + version + " darwin/arm64",
		"@fake/ext@" + version + " linux/amd64",
	}
	if fmt.Sprint(rec.calls) != fmt.Sprint(want) {
		t.Errorf("resolutions = %v, want exactly %v (never the host)", rec.calls, want)
	}
}

// A first install, with no lock, records the archive digest of every platform
// the registry publishes, not the installing host's alone.
func TestInstallArtifacts_ALockWriteRecordsEveryPublishedPlatform(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "a-lock-write-records-every-published-platform")

	for _, tc := range []struct {
		name string
		lock string
		args []string
	}{
		{"first install", "", nil},
		{"version bump on a host-only lock", hostOnlyLock("1.0.0"), []string{"@fake/ext@2.0.0"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			if tc.lock != "" {
				sharedtest.WriteLock(t, ws, "putnami.lock.json", tc.lock)
			}
			rec := &updateRecorder{advertise: matrixAdvertised()}
			ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))

			if stderr := runInstallArtifacts(t, context.Background(), ws, ops, tc.args); strings.Contains(stderr, "!") {
				t.Errorf("unexpected warning: %q", stderr)
			}

			wantMatrixDigests(t, lockedExtension(t, ws, "@fake/ext"))
			wantMatrixCalls(t, rec, "2.0.0")
		})
	}
}

func hostOnlyLock(version string) string {
	return `{
  "version": 4,
  "extensions": {
    "@fake/ext": {
      "version": "` + version + `",
      "integrities": {
        "linux/arm64": "linux-arm64-hash"
      },
      "manifestHash": "manifesthash",
      "source": "https://registry/@fake/ext/download?channel=` + version + `"
    }
  },
  "templates": {}
}
`
}

// A plain install of unchanged versions over a lock an older CLI wrote, which
// lists the installing host alone, is a machine-local refresh: it asks the
// registry nothing and leaves the committed lock byte for byte as it is.
func TestInstallArtifacts_PlainInstallLeavesAnIncompleteLockAlone(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "a-plain-install-leaves-an-incomplete-lock-alone")

	ws := t.TempDir()
	lockPath := sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))
	before, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}

	rec := &updateRecorder{advertise: matrixAdvertised()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))
	runInstallArtifacts(t, context.Background(), ws, ops, nil)

	after, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("a plain install completed the lock on its own:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
	if len(rec.calls) != 0 {
		t.Errorf("a plain install made %d registry round-trips, want 0: %v", len(rec.calls), rec.calls)
	}
}

// When an install writes the lock for a requested change, an unchanged entry
// that lists the installing host alone gains every other published platform.
func TestInstallArtifacts_ALockWriteCompletesAnUnchangedEntry(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "a-lock-write-completes-every-entry")

	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))

	rec := &updateRecorder{advertise: matrixAdvertised()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))
	// A second, newly configured extension is the requested change.
	install := ops.install
	ops.configMap = func(*wsproto.Config) map[string]string {
		return map[string]string{"@fake/ext": "2.0.0", "@fake/new": "1.0.0"}
	}
	ops.install = func(ctx context.Context, name, constraint string, entry *lockfile.LockEntry) (*artifactInstallOutcome, error) {
		if name == "@fake/new" {
			return &artifactInstallOutcome{Version: "1.0.0", Integrities: map[string]string{matrixHost: "new-hash"}}, nil
		}
		return install(ctx, name, constraint, entry)
	}

	runInstallArtifacts(t, context.Background(), ws, ops, nil)

	wantMatrixDigests(t, lockedExtension(t, ws, "@fake/ext"))
	if got := lockedExtension(t, ws, "@fake/new").Integrities; len(got) != len(matrixPlatforms) {
		t.Errorf("new entry integrities = %v, want one per published platform", got)
	}
}

// `extensions update` completes a lock missing platforms even when no version
// moves, and a second run, now complete, asks the registry nothing and
// rewrites the same bytes.
func TestUpdateArtifacts_CompletesALockMissingPlatforms(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-update-completes-a-lock-missing-platforms")

	ws := t.TempDir()
	lockPath := sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))

	rec := &updateRecorder{advertise: matrixAdvertised()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))

	if stderr := runUpdateArtifacts(t, ws, ops, ""); strings.Contains(stderr, "!") {
		t.Errorf("unexpected warning: %q", stderr)
	}
	wantMatrixDigests(t, lockedExtension(t, ws, "@fake/ext"))
	wantMatrixCalls(t, rec, "2.0.0")

	first, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	rec.calls = nil
	runUpdateArtifacts(t, ws, ops, "")
	second, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Errorf("a complete lock changed on a second update:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
	if len(rec.calls) != 0 {
		t.Errorf("a complete lock cost %d registry round-trips, want 0: %v", len(rec.calls), rec.calls)
	}
}

// A platform the registry does not answer for is left out of the lock with a
// warning that names it, and the command succeeds with every other platform.
// A platform outside the matrix that the lock records stays while the
// registry answers for it.
func TestUpdateArtifacts_AnUnpublishedPlatformWarnsAndSucceeds(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-unpublished-platform-warns-and-succeeds")

	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", `{
  "version": 4,
  "extensions": {
    "@fake/ext": {
      "version": "1.0.0",
      "integrities": {
        "linux/arm64": "old-hash",
        "windows/amd64": "old-windows-hash"
      }
    }
  },
  "templates": {}
}
`)
	advertised := matrixAdvertised()
	delete(advertised, "darwin/amd64")
	advertised["windows/amd64"] = "windows-hash"
	rec := &updateRecorder{advertise: advertised}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))

	stderr := runUpdateArtifacts(t, ws, ops, "")

	entry := lockedExtension(t, ws, "@fake/ext")
	want := map[string]string{
		"darwin/arm64":  "darwin-arm64-hash",
		"linux/amd64":   "linux-amd64-hash",
		"linux/arm64":   "linux-arm64-hash",
		"windows/amd64": "windows-hash",
	}
	if fmt.Sprint(entry.Integrities) != fmt.Sprint(want) {
		t.Errorf("integrities = %v, want %v", entry.Integrities, want)
	}
	if want := "  ! @fake/ext: the lock records no darwin/amd64 digest — no integrity at 2.0.0: HTTP 404"; strings.Count(stderr, want) != 1 {
		t.Errorf("stderr = %q, want %q exactly once", stderr, want)
	}
	asked := 0
	for _, call := range rec.calls {
		if strings.HasSuffix(call, " darwin/amd64") {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("asked the registry %d times for darwin/amd64, want once: %v", asked, rec.calls)
	}
}

// An install of one named extension writes the lock, and completes the entries
// it did not install too: an older entry of the lock gains every published
// platform except the host's, which only an install of it verifies.
func TestInstallArtifacts_ANamedInstallCompletesEveryEntry(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "a-lock-write-completes-every-entry")

	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", `{
  "version": 4,
  "extensions": {
    "@fake/ext": {
      "version": "1.0.0",
      "integrities": { "linux/arm64": "old-hash" }
    },
    "@fake/other": {
      "version": "2.0.0",
      "integrities": { "darwin/arm64": "other-darwin-arm64-hash" }
    }
  },
  "templates": {}
}
`)
	rec := &updateRecorder{advertise: matrixAdvertised()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))
	runInstallArtifacts(t, context.Background(), ws, ops, []string{"@fake/ext@2.0.0"})

	wantMatrixDigests(t, lockedExtension(t, ws, "@fake/ext"))
	for _, want := range []string{"@fake/other@2.0.0 darwin/amd64", "@fake/other@2.0.0 linux/amd64"} {
		if !slices.Contains(rec.calls, want) {
			t.Errorf("resolutions = %v, want %q: the entry resolves under its own name and version", rec.calls, want)
		}
	}
	if slices.Contains(rec.calls, "@fake/other@2.0.0 "+matrixHost) {
		t.Errorf("resolutions = %v asked the registry for the host's digest", rec.calls)
	}
	other := lockedExtension(t, ws, "@fake/other")
	want := map[string]string{
		"darwin/amd64": "darwin-amd64-hash",
		"darwin/arm64": "other-darwin-arm64-hash",
		"linux/amd64":  "linux-amd64-hash",
	}
	if fmt.Sprint(other.Integrities) != fmt.Sprint(want) {
		t.Errorf("entry the install did not name = %v, want %v (never the host's from the registry)", other.Integrities, want)
	}
}

// An update whose channel answer does not replace a pin keeps the entry at
// its version, and still completes it.
func TestUpdateArtifacts_CompletesAHeldPin(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-update-completes-a-lock-missing-platforms")

	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))
	rec := &updateRecorder{advertise: matrixAdvertised()}
	// The channel serves an older build: the pin holds.
	ops := publishingOps(rec, "@fake/ext", hostResult("1.0.0"))
	runUpdateArtifacts(t, ws, ops, "")

	entry := lockedExtension(t, ws, "@fake/ext")
	if entry.Version != "2.0.0" {
		t.Fatalf("version = %q, want the held 2.0.0", entry.Version)
	}
	wantMatrixDigests(t, entry)
}

// An entry that holds only the legacy scalar digest is not completed by a
// write that did not install it: a map would make the writer drop the scalar,
// the sole digest of the platform that wrote it.
func TestInstallArtifacts_ALockWriteKeepsALegacyScalarEntry(t *testing.T) {
	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", `{
  "version": 4,
  "extensions": {
    "@fake/ext": {
      "version": "1.0.0",
      "integrities": { "linux/arm64": "old-hash" }
    },
    "@fake/legacy": {
      "version": "3.0.0",
      "integrity": "legacy-scalar-hash"
    }
  },
  "templates": {}
}
`)
	rec := &updateRecorder{advertise: matrixAdvertised()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))
	runInstallArtifacts(t, context.Background(), ws, ops, []string{"@fake/ext@2.0.0"})

	wantMatrixDigests(t, lockedExtension(t, ws, "@fake/ext"))
	legacy := lockedExtension(t, ws, "@fake/legacy")
	if legacy.Integrity != "legacy-scalar-hash" || len(legacy.Integrities) != 0 {
		t.Errorf("legacy entry = %+v, want its scalar kept and no map", legacy)
	}
	for _, call := range rec.calls {
		if strings.HasPrefix(call, "@fake/legacy@") {
			t.Errorf("asked the registry for the legacy entry: %v", rec.calls)
		}
	}
}

// A platform the registry serves no archive for is asked for and reported
// once: a second lock write at the same version asks nothing and warns
// nothing. A later version is asked for again.
func TestUpdateArtifacts_AnUnpublishedPlatformIsReportedOnce(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-unpublished-platform-is-reported-once")

	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))
	advertised := matrixAdvertised()
	delete(advertised, "darwin/amd64")
	rec := &updateRecorder{advertise: advertised, memo: t.TempDir()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))

	first := runUpdateArtifacts(t, ws, ops, "")
	if !strings.Contains(first, "darwin/amd64") || !strings.Contains(first, "not asked for again at this version in this workspace") {
		t.Errorf("first write stderr = %q, want the unpublished platform named once", first)
	}
	rec.calls = nil
	ops = publishingOps(rec, "@fake/ext", hostResult("2.0.0"))
	if second := runUpdateArtifacts(t, ws, ops, ""); strings.Contains(second, "!") {
		t.Errorf("second write warned again: %q", second)
	}
	if len(rec.calls) != 0 {
		t.Errorf("second write asked the registry %v, want nothing", rec.calls)
	}

	// A version move asks again.
	rec.calls = nil
	ops = publishingOps(rec, "@fake/ext", hostResult("3.0.0"))
	runUpdateArtifacts(t, ws, ops, "")
	if !slices.Contains(rec.calls, "@fake/ext@3.0.0 darwin/amd64") {
		t.Errorf("a new version did not ask for darwin/amd64 again: %v", rec.calls)
	}
}

// Under --output=json the warning reaches the result's workspaceWarnings, and
// nothing reaches stderr.
func TestUpdateArtifacts_AnUnpublishedPlatformIsAStructuredWarning(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-unpublished-platform-is-reported-once")

	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))
	advertised := matrixAdvertised()
	delete(advertised, "darwin/amd64")
	rec := &updateRecorder{advertise: advertised, memo: t.TempDir()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))

	var stdout string
	stderr := sharedtest.CaptureStderr(t, func() {
		stdout, _ = sharedtest.CaptureStdout(t, func() error {
			return updateArtifacts(context.Background(), ws, &wsproto.Config{}, nil, ops, ArtifactUpdateOptions{}, "json")
		})
	})
	if stderr != "" {
		t.Errorf("structured run wrote to stderr: %q", stderr)
	}
	if !strings.Contains(stdout, `"code":"extensions.platform_unpublished"`) && !strings.Contains(stdout, `"code": "extensions.platform_unpublished"`) {
		t.Errorf("result = %s, want a workspaceWarnings entry for the unpublished platform", stdout)
	}
}

// The round-trips of one lock write run together, bounded, and within a
// deadline: a registry that never answers leaves those platforms out with a
// warning and the write goes on.
func TestInstallArtifacts_AnUnreachableRegistryCannotStallALockWrite(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-unreachable-registry-cannot-stall-a-lock-write")

	ws := t.TempDir()
	var lock strings.Builder
	lock.WriteString(`{"version": 4, "extensions": {`)
	for i := range 10 {
		if i > 0 {
			lock.WriteString(",")
		}
		fmt.Fprintf(&lock, `"@fake/e%d": {"version": "1.0.0", "integrities": {"linux/arm64": "h"}}`, i)
	}
	lock.WriteString(`}, "templates": {}}` + "\n")
	sharedtest.WriteLock(t, ws, "putnami.lock.json", lock.String())

	rec := &updateRecorder{memo: t.TempDir()}
	ops := publishingOps(rec, "@fake/new", hostResult("1.0.0"))
	var active, peak atomic.Int32
	ops.resolveTimeout = 300 * time.Millisecond
	ops.resolvePlatformIntegrity = func(ctx context.Context, name, version, goos, goarch string) (string, error) {
		now := active.Add(1)
		defer active.Add(-1)
		for seen := peak.Load(); now > seen && !peak.CompareAndSwap(seen, now); seen = peak.Load() {
		}
		if name == "@fake/e0" && goos == "darwin" && goarch == "amd64" {
			<-ctx.Done() // never answers
			return "", ctx.Err()
		}
		time.Sleep(20 * time.Millisecond)
		return name + "-" + goos + "-" + goarch, nil
	}

	started := time.Now()
	stderr := runInstallArtifacts(t, context.Background(), ws, ops, nil)
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("lock write took %s with an unanswering platform, want it bounded by the deadline", elapsed)
	}
	if got := peak.Load(); got < 2 || got > maxParallelPlatformResolutions {
		t.Errorf("peak concurrent round-trips = %d, want between 2 and %d", got, maxParallelPlatformResolutions)
	}
	if !strings.Contains(stderr, "@fake/e0: the lock records no darwin/amd64 digest") {
		t.Errorf("stderr = %q, want the unanswered platform named", stderr)
	}
	if _, ok := lockedExtension(t, ws, "@fake/e0").Integrities["darwin/amd64"]; ok {
		t.Error("recorded the platform the registry never answered for")
	}
	entry := lockedExtension(t, ws, "@fake/e3")
	if entry.Integrities["linux/amd64"] != "@fake/e3-linux-amd64" || entry.Integrities["darwin/amd64"] != "@fake/e3-darwin-amd64" {
		t.Errorf("entry = %v, want the answered platforms recorded", entry.Integrities)
	}
}

// A 404 for every platform of an entry says nothing about publication: the
// request may have lacked a credential. Neither it nor a transport failure is
// remembered, so the next write asks again.
func TestUpdateArtifacts_AnAmbiguousFailureIsAskedAgain(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-unpublished-platform-is-reported-once")

	for _, tc := range []struct {
		name string
		fail func(platform string) error
	}{
		{"every platform 404", func(string) error { return fmt.Errorf("HTTP 404: %w", extension.ErrArchiveNotServed) }},
		{"transport failure", func(platform string) error {
			if platform == "darwin/amd64" {
				return errors.New("connection refused")
			}
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))
			rec := &updateRecorder{memo: t.TempDir()}
			ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))
			ops.resolvePlatformIntegrity = func(_ context.Context, name, version, goos, goarch string) (string, error) {
				platform := lockfile.PlatformKey(goos, goarch)
				rec.mu.Lock()
				rec.calls = append(rec.calls, platform)
				rec.mu.Unlock()
				if err := tc.fail(platform); err != nil {
					return "", err
				}
				return "digest-" + platform, nil
			}
			runUpdateArtifacts(t, ws, ops, "")
			rec.calls = nil
			stderr := runUpdateArtifacts(t, ws, ops, "")
			if !slices.Contains(rec.calls, "darwin/amd64") || !strings.Contains(stderr, "darwin/amd64") {
				t.Errorf("second write asked %v and warned %q, want darwin/amd64 asked for and reported again", rec.calls, stderr)
			}
		})
	}
}

// A command that fails reports none of its warnings under a structured
// output, so it records no platform not to ask for again.
func TestInstallArtifacts_AFailedCommandRecordsNoUnpublishedPlatform(t *testing.T) {
	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))
	advertised := matrixAdvertised()
	delete(advertised, "darwin/amd64")
	memo := t.TempDir()
	rec := &updateRecorder{advertise: advertised, memo: memo}
	ops := publishingOps(rec, "@fake/ext", hostResult("3.0.0"))
	install := ops.install
	ops.configMap = func(*wsproto.Config) map[string]string {
		return map[string]string{"@fake/ext": "3.0.0", "@fake/broken": "1.0.0"}
	}
	ops.install = func(ctx context.Context, name, constraint string, entry *lockfile.LockEntry) (*artifactInstallOutcome, error) {
		if name == "@fake/broken" {
			return nil, errors.New("download failed")
		}
		return install(ctx, name, constraint, entry)
	}
	var err error
	_ = sharedtest.CaptureStderr(t, func() {
		err = installArtifacts(context.Background(), ws, &wsproto.Config{}, nil, ops, "json", io.Discard)
	})
	if err == nil {
		t.Fatal("an install with a failing artifact succeeded")
	}
	if !slices.Contains(rec.calls, "@fake/ext@3.0.0 darwin/amd64") {
		t.Fatalf("the lock write did not ask for darwin/amd64: %v", rec.calls)
	}
	if _, statErr := os.Stat(filepath.Join(memo, "unpublished-platforms.json")); statErr == nil {
		t.Error("a failed command recorded a platform not to ask for again")
	}
}

// A lock that records every platform but an unpublished one asks for it once:
// its only answer is a 404, so the write probes a platform the entry records,
// and the registry's answer there makes the 404 unambiguous.
func TestUpdateArtifacts_ALoneUnpublishedPlatformIsAskedOnce(t *testing.T) {
	spectest.Proves(t, "cli/workspace-initialization", "lock-records-every-published-platform", "an-unpublished-platform-is-reported-once")

	ws := t.TempDir()
	sharedtest.WriteLock(t, ws, "putnami.lock.json", `{
  "version": 4,
  "extensions": {
    "@fake/ext": {
      "version": "2.0.0",
      "integrities": {
        "darwin/arm64": "darwin-arm64-hash",
        "linux/amd64": "linux-amd64-hash",
        "linux/arm64": "linux-arm64-hash"
      },
      "manifestHash": "manifesthash"
    }
  },
  "templates": {}
}
`)
	advertised := matrixAdvertised()
	delete(advertised, "darwin/amd64")
	rec := &updateRecorder{advertise: advertised, memo: t.TempDir()}
	ops := publishingOps(rec, "@fake/ext", hostResult("2.0.0"))

	first := runUpdateArtifacts(t, ws, ops, "")
	if !strings.Contains(first, "not asked for again") {
		t.Errorf("first write stderr = %q, want darwin/amd64 remembered", first)
	}
	if !slices.Contains(rec.calls, "@fake/ext@2.0.0 darwin/arm64") {
		t.Errorf("resolutions = %v, want a probe of a platform the entry records", rec.calls)
	}
	rec.calls = nil
	if second := runUpdateArtifacts(t, ws, ops, ""); strings.Contains(second, "!") {
		t.Errorf("second write warned again: %q", second)
	}
	if len(rec.calls) != 0 {
		t.Errorf("second write asked %v, want nothing", rec.calls)
	}
}

// Under a structured output, the install and the update record an
// unpublished platform only once the result that reports it is written: a
// step after them that fails leaves nothing recorded, and a run that succeeds
// records it.
func TestStructuredCommands_RecordAnUnpublishedPlatformAfterTheirResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		update bool
		fail   bool
	}{
		{"install, later step fails", false, true},
		{"install succeeds", false, false},
		{"update, later step fails", true, true},
		{"update succeeds", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			sharedtest.WriteLock(t, ws, "putnami.lock.json", hostOnlyLock("2.0.0"))
			advertised := matrixAdvertised()
			delete(advertised, "darwin/amd64")
			memo := t.TempDir()
			rec := &updateRecorder{advertise: advertised, memo: memo}
			ops := publishingOps(rec, "@fake/ext", hostResult("3.0.0"))

			_ = sharedtest.CaptureStderr(t, func() {
				_, _ = sharedtest.CaptureStdout(t, func() error {
					return WithActionRecords("json", "extensions install", func(records *ActionRecords) error {
						var err error
						if tc.update {
							ops.records, ops.notices = records, records
							err = runArtifactUpdate(context.Background(), ws, &wsproto.Config{}, nil, ops, ArtifactUpdateOptions{}, "json")
						} else {
							err = installArtifactsWithOptions(context.Background(), ws, &wsproto.Config{}, []string{"@fake/ext@3.0.0"}, ops,
								InstallOptions{OutputFormat: "json", Records: records})
						}
						if err != nil {
							t.Fatalf("command: %v", err)
						}
						if tc.fail {
							return errors.New("a later step failed")
						}
						return nil
					})
				})
			})
			_, statErr := os.Stat(filepath.Join(memo, "unpublished-platforms.json"))
			if recorded := statErr == nil; recorded == tc.fail {
				t.Errorf("record written = %v, want %v", recorded, !tc.fail)
			}
		})
	}
}
