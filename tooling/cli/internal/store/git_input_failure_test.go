package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// A git: input whose repository Git cannot read fails the digest with the
// error, and is not mistaken for a root Git does not manage, the one git:
// failure a key tolerates.
func TestHashFiles_AGitReadErrorFailsTheDigest(t *testing.T) {
	spectest.Proves(t, "cli/task-key-failures", "a-key-that-cannot-be-computed-fails-the-task", "a-git-read-error-fails-the-key")
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "init", "-q", "-b", "master")
	runGit(t, root, "add", "-A")
	runGit(t, root, "commit", "-q", "-m", "init")
	if _, err := hashFiles(root, []string{"git:**"}, nil, ProjectConfigScope{}); err != nil {
		t.Fatalf("the readable repository failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "index"), []byte("not an index"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := hashFiles(root, []string{"git:**"}, nil, ProjectConfigScope{})
	if err == nil || errors.Is(err, ErrUnmanagedGitInput) {
		t.Fatalf("a corrupt index: err = %v, want a read error", err)
	}
	if !strings.Contains(err.Error(), "index") {
		t.Errorf("the error %q does not say what Git could not read", err)
	}
}

// A git: input in a directory Git does not manage is ErrUnmanagedGitInput,
// which the scheduler runs without the cache.
func TestHashFiles_AGitInputOutsideAWorkTreeIsUnmanaged(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := hashFiles(root, []string{"git:**"}, nil, ProjectConfigScope{}); !errors.Is(err, ErrUnmanagedGitInput) {
		t.Fatalf("err = %v, want ErrUnmanagedGitInput", err)
	}
}
