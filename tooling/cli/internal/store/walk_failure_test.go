package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
)

// A walk a key runs fails on a path it cannot read, naming it; an absent
// root selects nothing, and a path that vanished during the walk, or a
// component of which is no longer a directory, is listed to key as
// unreadable.
func TestWalkError_NamesAnUnreadablePathAndListsAVanishedOne(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "an-unreadable-directory-fails-the-key-naming-it")
	var vanished []string
	if err := walkError("/root", "/root/sub", fs.ErrPermission, &vanished); err == nil || !strings.Contains(err.Error(), "read the key input /root/sub") {
		t.Errorf("an unreadable directory: err = %v, want one naming it", err)
	}
	if err := walkError("/root", "/root", fs.ErrNotExist, &vanished); err != nil || len(vanished) != 0 {
		t.Errorf("an absent root: err = %v, vanished = %v, want nothing", err, vanished)
	}
	for _, cause := range []error{fs.ErrNotExist, syscall.ENOTDIR} {
		vanished = nil
		if err := walkError("/root", "/root/sub", cause, &vanished); err != nil || len(vanished) != 1 {
			t.Errorf("%v: err = %v, vanished = %v, want the path listed", cause, err, vanished)
		}
	}
}

// A directory a pattern walks that the running user cannot list fails the
// digest with its path.
func TestHashFiles_AnUnlistableDirectoryFailsTheDigest(t *testing.T) {
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Skipf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("the running user can still list a 0o000 directory (root?); TestWalkError_NamesAnUnreadablePathAndListsAVanishedOne covers it")
	}
	for _, patterns := range [][]string{{"**/*.txt"}, {"locked/*.txt"}, nil} {
		if _, err := hashFiles(dir, patterns, nil, ProjectConfigScope{}); err == nil || !strings.Contains(err.Error(), locked) || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("patterns %v: err = %v, want one naming %s", patterns, err, locked)
		}
	}
}

// An extra directory entry that vanished before its read keys as
// unreadable: apart from the tree with the file and from the tree without
// it. A link to nothing stands for the vanished file; so does an extra
// directory that vanished between its stat and its walk.
func TestExtraFilesDigest_AVanishedEntryKeysAsUnreadable(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-vanished-extra-file-keys-as-unreadable")
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(assets, "b.txt")
	absent := hashExtraFiles(dir, []string{assets})
	if err := os.WriteFile(entry, []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	present := hashExtraFiles(dir, []string{assets})
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "nowhere"), entry); err != nil {
		t.Fatal(err)
	}
	vanished := hashExtraFiles(dir, []string{assets})
	if vanished == absent || vanished == present || absent == present {
		t.Errorf("absent %s, present %s, vanished %s: want three digests", absent, present, vanished)
	}
	gone := filepath.Join(dir, "gone")
	if tree, err := extraTreeFiles(gone, ""); err != nil || len(tree.files) != 1 || tree.files[0] != gone || tree.unread[gone] != unreadableSentinel {
		t.Errorf("a vanished extra directory: tree = %+v, err = %v, want it listed as vanished", tree, err)
	}
}

// A path through a file, or a loop of links, is absent: a pattern selects
// nothing there and an extra path keys as missing, with no error.
func TestHashFiles_APathThroughAFileOrALinkLoopIsAbsent(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-path-through-a-file-or-a-link-loop-is-absent")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "loop-b"), filepath.Join(dir, "loop-a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "loop-a"), filepath.Join(dir, "loop-b")); err != nil {
		t.Fatal(err)
	}
	for _, patterns := range [][]string{{"file/x.txt"}, {"file/*.txt"}, {"loop-*"}, {"**/loop-*"}} {
		if _, err := hashFiles(dir, patterns, nil, ProjectConfigScope{}); err != nil {
			t.Errorf("patterns %v: %v, want an absent path", patterns, err)
		}
	}
	missing := hashExtraFiles(dir, []string{filepath.Join(dir, "nothing")})
	for _, path := range []string{filepath.Join(dir, "file", "x.txt"), filepath.Join(dir, "loop-a")} {
		digest, _, err := extraFilesDigest(dir, []string{path})
		if err != nil {
			t.Errorf("extra path %s: %v, want it absent", path, err)
			continue
		}
		if digest == missing {
			continue
		}
		// The digest names the path; what follows it must be the missing
		// sentinel, as for any absent path.
		h := sha256.New()
		rel, _ := filepath.Rel(dir, path)
		h.Write([]byte(filepath.ToSlash(rel)))
		h.Write([]byte{0})
		h.Write([]byte("__missing__"))
		h.Write([]byte{0})
		if want := hex.EncodeToString(h.Sum(nil)); digest != want {
			t.Errorf("extra path %s keyed %s, want the missing sentinel %s", path, digest, want)
		}
	}
}

// fakeInfo is a FileInfo of the mode given, for the modes a test cannot
// create on this host.
type fakeInfo struct{ mode os.FileMode }

func (f fakeInfo) Name() string       { return "f" }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() os.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

// A Windows reparse point Go reports as irregular, a cloud or compressed
// file, holds its bytes; a socket, a pipe and a device hold none.
func TestHoldsContent_AnIrregularFileHoldsItsBytes(t *testing.T) {
	for mode, want := range map[os.FileMode]bool{
		0: true, os.ModeIrregular: true,
		os.ModeSocket: false, os.ModeNamedPipe: false, os.ModeDevice: false, os.ModeDevice | os.ModeCharDevice: false,
	} {
		if got := holdsContent("unused", fakeInfo{mode: mode}); got != want {
			t.Errorf("holdsContent(%v) = %v, want %v", mode, got, want)
		}
	}
}

// A path a walk found gone keys as unreadable without a read, even when a
// readable file stands there again: it is neither read nor collected again.
// A match through a file is absent.
func TestUnreadFiles_AVanishedPathIsNeverRead(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-vanished-file-keys-as-unreadable")
	dir := t.TempDir()
	back := filepath.Join(dir, "back.txt")
	if err := os.WriteFile(back, []byte("back"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []fileEntry{{path: back, vanished: true}}
	digests := hashFileContents(files, ProjectConfigScope{}, dir, nil)
	if digests[0] != nil {
		t.Error("a vanished path was read")
	}
	if again, err := unreadFiles(files, digests, false); again || err != nil {
		t.Errorf("a vanished path that is readable again: again = %v, err = %v, want it keyed unread", again, err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("f"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ordinaryFileEntry(dir, filepath.Join(file, "x.txt"), nil, false); ok || err != nil {
		t.Errorf("a match through a file: selected = %v, err = %v, want it absent", ok, err)
	}
}

// Two listings of one path keep it vanished only when both found it gone:
// one that stated it keeps the read, whatever the order of the patterns.
func TestSortedUniqueFileEntries_KeepsAStatedListing(t *testing.T) {
	for _, order := range [][]fileEntry{
		{{path: "/a", vanished: true}, {path: "/a", exact: true}},
		{{path: "/a", exact: true}, {path: "/a", vanished: true}},
		{{path: "/a", vanished: true}, {path: "/a", gitCandidate: true}},
	} {
		if got := sortedUniqueFileEntries(order); len(got) != 1 || got[0].vanished {
			t.Errorf("%+v -> %+v, want one stated entry", order, got)
		}
	}
	if got := sortedUniqueFileEntries([]fileEntry{{path: "/a", vanished: true}, {path: "/a", vanished: true}}); len(got) != 1 || !got[0].vanished {
		t.Errorf("two vanished listings -> %+v, want it vanished", got)
	}
}

// The default walk judges no error under a name it leaves out: a directory
// it cannot list there leaves the digest as it is.
func TestHashFiles_TheDefaultWalkReadsNothingUnderASkippedName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := hashFiles(dir, nil, nil, ProjectConfigScope{})
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root lists a 0o000 directory, so the walk would meet no error to skip")
	}
	for _, name := range []string{".pgdata", "node_modules"} {
		locked := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Join(locked, "base"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	}
	if after, err := hashFiles(dir, nil, nil, ProjectConfigScope{}); err != nil || after != before {
		t.Errorf("the default walk under skipped names: %s, %v, want %s", after, err, before)
	}
}

// A link to a directory in an extra directory holds what the directory
// holds: an edit there moves the digest, and a loop of directory links ends.
func TestExtraFilesDigest_ALinkToADirectoryHoldsItsFiles(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "x.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	assets := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(assets, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(assets, filepath.Join(assets, "back")); err != nil {
		t.Fatal(err)
	}
	before := hashExtraFiles(dir, []string{assets})
	if files := ExtraKeyFiles(dir, []string{assets}); !slices.Contains(files, filepath.Join(assets, "linked", "x.txt")) {
		t.Errorf("ExtraKeyFiles = %v, want the linked directory's file", files)
	}
	if err := os.WriteFile(filepath.Join(target, "x.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if after := hashExtraFiles(dir, []string{assets}); after == before {
		t.Error("an edit in a linked directory left the digest as it was")
	}
}

// A file a pattern's walk listed that is a directory when read, here a link
// to one, keys as unreadable; an extra directory follows such a link.
func TestHashFiles_AListedPathThatReadsAsADirectoryKeysAsUnreadable(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-vanished-file-keys-as-unreadable")
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	assets := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "target"), filepath.Join(assets, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := extraFilesDigest(dir, []string{assets}); err != nil {
		t.Errorf("a link to a directory in an extra directory: %v", err)
	}
	files := []fileEntry{{path: filepath.Join(assets, "linked")}}
	if again, err := unreadFiles(files, [][]byte{nil}, true); again || err != nil {
		t.Errorf("a listed link to a directory: again = %v, err = %v, want it unreadable", again, err)
	}
}

// linkedTree is a workspace with a shared directory and an extra directory
// that links to it twice, links back to itself, and links outside the
// workspace.
func linkedTree(t *testing.T) (root, assets, shared string) {
	t.Helper()
	root = t.TempDir()
	shared = filepath.Join(root, "shared")
	assets = filepath.Join(root, "assets")
	for _, d := range []string{shared, assets} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(shared, "x.txt"), []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"a": shared, "b": shared, "back": assets, "outside": t.TempDir()} {
		if err := os.Symlink(target, filepath.Join(assets, name)); err != nil {
			t.Fatal(err)
		}
	}
	return root, assets, shared
}

// Each link to a directory keys its files on its own, a link back into the
// walk and a link out of the workspace key by where they lead, and an extra
// path that is itself a link to a directory keys the files it holds.
func TestExtraFilesDigest_EachLinkToADirectoryKeysItsFiles(t *testing.T) {
	root, assets, shared := linkedTree(t)
	tree, err := extraTreeFiles(assets, root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{filepath.Join(assets, "a", "x.txt"), filepath.Join(assets, "b", "x.txt")} {
		if !slices.Contains(tree.files, want) {
			t.Errorf("files = %v, want %s", tree.files, want)
		}
	}
	for _, link := range []string{"back", "outside"} {
		if marker := tree.unread[filepath.Join(assets, link)]; !strings.HasPrefix(marker, linkMarker) {
			t.Errorf("the link %s keys %q, want its link marker", link, marker)
		}
	}
	before := hashExtraFiles(root, []string{assets})
	if err := os.Remove(filepath.Join(assets, "b")); err != nil {
		t.Fatal(err)
	}
	if after := hashExtraFiles(root, []string{assets}); after == before {
		t.Error("removing the second link to a shared directory left the digest as it was")
	}
	viaLink := filepath.Join(root, "via")
	if err := os.Symlink(shared, viaLink); err != nil {
		t.Fatal(err)
	}
	first := hashExtraFiles(root, []string{viaLink})
	if err := os.WriteFile(filepath.Join(shared, "x.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if second := hashExtraFiles(root, []string{viaLink}); second == first {
		t.Error("an edit under an extra path that is a link to a directory left the digest as it was")
	}
}

// The memo of an extra-file digest watches the directories its links reach:
// a write there, invalidated, is read again.
func TestLookupExtraFilesHash_AWriteWhereALinkLeadsInvalidatesTheMemo(t *testing.T) {
	root, assets, shared := linkedTree(t)
	cm := NewCacheManager(nil)
	before := mustLookupExtraFiles(cm, root, []string{assets})
	if err := os.WriteFile(filepath.Join(shared, "x.txt"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	cm.InvalidateFileHashesUnder([]string{shared})
	if after := mustLookupExtraFiles(cm, root, []string{assets}); after == before {
		t.Error("a write where a link leads, invalidated, left the memoized digest")
	}
}

// A link to a directory that holds it, here the workspace root, is not
// followed: it keys by where it leads, relative to the workspace, so two
// checkouts of one tree key alike, and ExtraKeyFiles lists no such link.
func TestExtraFilesDigest_ALinkToAnAncestorKeysByWhereItLeads(t *testing.T) {
	digests := make([]string, 0, 2)
	for range 2 {
		root, assets, _ := linkedTree(t)
		if err := os.Remove(filepath.Join(assets, "outside")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(root, filepath.Join(assets, "up")); err != nil {
			t.Fatal(err)
		}
		tree, err := extraTreeFiles(assets, root)
		if err != nil {
			t.Fatal(err)
		}
		if marker := tree.unread[filepath.Join(assets, "up")]; marker != linkMarker+"." {
			t.Errorf("the link to the workspace root keys %q, want %q", marker, linkMarker+".")
		}
		if marker := tree.unread[filepath.Join(assets, "back")]; marker != linkMarker+"assets" {
			t.Errorf("the link back to its directory keys %q, want %q", marker, linkMarker+"assets")
		}
		for _, f := range ExtraKeyFiles(root, []string{assets}) {
			if base := filepath.Base(f); base == "up" || base == "back" {
				t.Errorf("ExtraKeyFiles lists the link %s", f)
			}
		}
		digests = append(digests, hashExtraFiles(root, []string{assets}))
	}
	if digests[0] != digests[1] {
		t.Errorf("two checkouts of one tree keyed %s and %s", digests[0], digests[1])
	}
}

// The default walk leaves out a file only a pattern names, even when the
// walk meets an error on it, as a file a concurrent writer removed.
func TestHashFiles_TheDefaultWalkSkipsANamedOnlyFileWhateverItsError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := hashFiles(dir, nil, nil, ProjectConfigScope{})
	if err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(dir, wsproto.VerdictPolicyFile)
	walkKeyTree = func(root string, fn filepath.WalkFunc) error {
		if err := filepath.Walk(root, fn); err != nil {
			return err
		}
		return fn(policy, nil, fs.ErrPermission)
	}
	t.Cleanup(func() { walkKeyTree = filepath.Walk })
	if after, err := hashFiles(dir, nil, nil, ProjectConfigScope{}); err != nil || after != before {
		t.Errorf("a named-only file the walk met an error on: %s, %v, want %s", after, err, before)
	}
}
