package store

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// procMemLink links name in dir to /proc/self/mem, a regular file every user,
// root included, can open and whose read at offset 0 fails: no mapping holds
// address 0. It is the read error a permission cannot produce for root.
func procMemLink(t *testing.T, dir, name string) string {
	t.Helper()
	if _, err := os.Stat("/proc/self/mem"); err != nil {
		t.Skipf("no /proc/self/mem: %v", err)
	}
	link := filepath.Join(dir, name)
	if err := os.Symlink("/proc/self/mem", link); err != nil {
		t.Fatal(err)
	}
	return link
}

// A selected file whose read fails fails the digest, naming the file and the
// error, whoever runs it.
func TestHashFiles_AFileWhoseReadFailsFailsTheDigest(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "an-unreadable-input-fails-the-key-naming-the-path")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := procMemLink(t, dir, "b.txt")
	_, err := hashFiles(dir, []string{"*.txt"}, nil, ProjectConfigScope{})
	if err == nil || !strings.Contains(err.Error(), "read the key input "+link) || !strings.Contains(err.Error(), "input/output error") {
		t.Fatalf("err = %v, want one naming %s and the read error", err, link)
	}
}

// An extra file whose read fails fails the digest, naming it, whether it is
// named itself or found under a directory.
func TestExtraFilesDigest_AFileWhoseReadFailsFailsTheDigest(t *testing.T) {
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	link := procMemLink(t, assets, "mem")
	for _, path := range []string{link, assets} {
		if _, _, err := extraFilesDigest(dir, []string{path}); err == nil || !strings.Contains(err.Error(), link) {
			t.Errorf("extra files %s: err = %v, want one naming %s", path, err, link)
		}
	}
}

// A Unix socket a pattern or the default walk selects holds no content: it
// is left out, never opened, and the digest equals the one of the tree
// without it.
func TestHashFiles_ASocketHoldsNoContent(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-socket-holds-no-content")
	dir, err := os.MkdirTemp("", "sk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	digests := func() []string {
		var out []string
		for _, patterns := range [][]string{{"*"}, {"**/*"}, nil} {
			digest, err := hashFiles(dir, patterns, nil, ProjectConfigScope{})
			if err != nil {
				t.Fatalf("patterns %v: %v", patterns, err)
			}
			out = append(out, digest)
		}
		extra, _, err := extraFilesDigest(dir, []string{dir})
		if err != nil {
			t.Fatalf("extra files: %v", err)
		}
		return append(out, extra)
	}
	without := digests()
	listener, err := net.Listen("unix", filepath.Join(dir, "dev.sock"))
	if err != nil {
		t.Skipf("no unix socket here: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if with := digests(); !slices.Equal(with, without) {
		t.Errorf("a socket moved the digests: %v -> %v", without, with)
	}
	socket := filepath.Join(dir, "dev.sock")
	if _, _, err := extraFilesDigest(dir, []string{socket}); err != nil {
		t.Errorf("a socket named as an extra path: %v, want it keyed as holding nothing", err)
	}
	if files := ExtraKeyFiles("", []string{socket}); len(files) != 0 {
		t.Errorf("ExtraKeyFiles lists the socket: %v", files)
	}
}

// A link to a socket, and a pipe or a link to one, hold no content: the
// default walk and an extra directory leave them out, unopened, which for a
// pipe would block.
func TestHashFiles_ALinkToASocketOrAPipeHoldsNoContent(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "the-tolerated-reads", "a-socket-holds-no-content")
	dir, err := os.MkdirTemp("", "sk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := hashFiles(dir, nil, nil, ProjectConfigScope{})
	if err != nil {
		t.Fatal(err)
	}
	extraBefore := hashExtraFiles(dir, []string{dir})
	listener, err := net.Listen("unix", filepath.Join(os.TempDir(), filepath.Base(dir)+".sock"))
	if err != nil {
		t.Skipf("no unix socket here: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Symlink(listener.Addr().String(), filepath.Join(dir, "sock-link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o644); err != nil {
		t.Skipf("no fifo here: %v", err)
	}
	if err := os.Symlink(filepath.Join(dir, "pipe"), filepath.Join(dir, "pipe-link")); err != nil {
		t.Fatal(err)
	}
	after, err := hashFiles(dir, nil, nil, ProjectConfigScope{})
	if err != nil || after != before {
		t.Errorf("the default walk: %s, %v, want %s", after, err, before)
	}
	if extraAfter := hashExtraFiles(dir, []string{dir}); extraAfter != extraBefore {
		t.Errorf("the extra directory: %s, want %s", extraAfter, extraBefore)
	}
}
