package proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.putnami.dev/sdk/extension/filelock"
)

// RecordVersion is the record format this package writes and reads. A record
// of another version is left alone and holds no port.
const RecordVersion = 1

const (
	serveDirName      = "serve"
	worktreesDirName  = "worktrees"
	allocateLockName  = "allocate.lock"
	recordExtension   = ".json"
	lockExtension     = ".lock"
	worktreeKeyLength = 8
)

// Record is what a worktree's primary run keeps under the Putnami home: the
// worktree root, the front port, the member ports by project id and the kept
// databases. Stale marks a record whose worktree root no longer exists; its
// ports are free and its next collection removes it.
type Record struct {
	Version   int            `json:"version"`
	Root      string         `json:"root"`
	FrontPort int            `json:"frontPort,omitempty"`
	Members   map[string]int `json:"members"`
	Databases []string       `json:"databases"`
	Stale     bool           `json:"stale,omitempty"`
}

func (r Record) clone() Record {
	out := r
	out.Members = make(map[string]int, len(r.Members))
	for id, port := range r.Members {
		out.Members[id] = port
	}
	out.Databases = append([]string{}, r.Databases...)
	return out
}

// ports lists every port the record holds.
func (r Record) ports() []int {
	ports := make([]int, 0, len(r.Members)+1)
	if r.FrontPort != 0 {
		ports = append(ports, r.FrontPort)
	}
	for _, port := range r.Members {
		ports = append(ports, port)
	}
	return ports
}

// WorktreeKey is the name of a worktree's record and lock: the first eight
// hexadecimal digits of the SHA-256 of its canonical root, absolute, cleaned
// and with its symbolic links resolved when it exists, so one worktree reached
// by two paths has one key. The databases putnami serve keeps for the
// worktree carry it too.
func WorktreeKey(root string) string {
	sum := sha256.Sum256([]byte(canonicalRoot(root)))
	return hex.EncodeToString(sum[:])[:worktreeKeyLength]
}

// Layout names the files of the serve state under one Putnami home.
type Layout struct {
	// Dir is serve under the Putnami home.
	Dir string
}

// NewLayout returns the layout of the serve state under the Putnami home.
func NewLayout(home string) Layout {
	return Layout{Dir: filepath.Join(home, serveDirName)}
}

// WorktreesDir holds one record and one lock per worktree.
func (l Layout) WorktreesDir() string { return filepath.Join(l.Dir, worktreesDirName) }

// AllocateLock is the machine allocation lock.
func (l Layout) AllocateLock() string { return filepath.Join(l.Dir, allocateLockName) }

// RecordPath is the record of the worktree whose key is key.
func (l Layout) RecordPath(key string) string {
	return filepath.Join(l.WorktreesDir(), key+recordExtension)
}

// LockPath is the worktree lock of the worktree whose key is key.
func (l Layout) LockPath(key string) string {
	return filepath.Join(l.WorktreesDir(), key+lockExtension)
}

// ReadRecord reads the record at path. A missing record answers
// fs.ErrNotExist; a record of another version answers an error that wraps
// errUnsupportedRecord.
func ReadRecord(path string) (Record, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Record{}, err
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil {
		return Record{}, fmt.Errorf("%w: %s: %w", errUnsupportedRecord, path, err)
	}
	if record.Version != RecordVersion {
		return Record{}, fmt.Errorf("%w: %s: version %d", errUnsupportedRecord, path, record.Version)
	}
	if record.Members == nil {
		record.Members = map[string]int{}
	}
	if record.Databases == nil {
		record.Databases = []string{}
	}
	return record, nil
}

var errUnsupportedRecord = errors.New("unsupported serve record")

// writeRecord replaces the record at path atomically: a reader sees the old
// record or the new one, never a part of either.
func writeRecord(path string, record Record) error {
	record.Version = RecordVersion
	if record.Members == nil {
		record.Members = map[string]int{}
	}
	if record.Databases == nil {
		record.Databases = []string{}
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*"+temporaryRecordSuffix)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return filelock.SyncDir(dir)
}

// temporaryRecordSuffix ends the name of a record being written (writeRecord).
const temporaryRecordSuffix = ".tmp"

// removeTemporaryRecords removes the temporary files of record writes under
// dir. The caller holds the allocation lock, under which every write runs, so
// none of them belongs to a write in progress.
func removeTemporaryRecords(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, ".") &&
			strings.Contains(name, recordExtension+".") && strings.HasSuffix(name, temporaryRecordSuffix) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// recordKeys lists the keys of the records under dir, sorted.
func recordKeys(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, recordExtension) {
			continue
		}
		keys = append(keys, strings.TrimSuffix(name, recordExtension))
	}
	slices.Sort(keys)
	return keys, nil
}

// rootExists reports whether a worktree root is still on disk. An error other
// than its absence counts as present, so a transient failure never frees a
// live worktree's ports.
func rootExists(root string) bool {
	if root == "" {
		return false
	}
	_, err := os.Stat(root)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}
