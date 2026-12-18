package rootshare

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"

	extensionmodel "go.putnami.dev/cli/model/extension"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/artifactstore"
	"go.putnami.dev/tooling/cli/internal/jobs/inputresolve"
	"go.putnami.dev/tooling/cli/internal/store"
)

// The shares the resolver learns are also recorded between runs, in the
// artifact store's store.RootShareDir. A record holds every share learned for
// one root file's bytes as one extension implementation shares them out: it
// is named, and states, the record schema, the root-share protocol version,
// the extension's name and implementation identity
// (inputresolve.ImplementationIdentity), the file's path and the SHA-256 of
// its bytes. An answer depends on nothing else, so a record serves every
// workspace root, checkout and plan that reads the same bytes. A record that
// does not parse whole, states another key or holds a value no answer could
// give is not read. A later answer for more projects replaces the record with
// every share known. An extension with no implementation identity is never
// recorded, and neither is a failed call.

// recordSchema versions a share record; a record of another schema is not
// read.
const recordSchema = 1

// maxRecord bounds the bytes read from one record.
const maxRecord = 4 << 20

// shareRecord is one recorded set of shares: the full key it answers, so a
// hash collision is never read as another key's answer, and each project's
// share digest, "" for a project that keys the whole file.
type shareRecord struct {
	Schema int               `json:"schema"`
	Key    string            `json:"key"`
	Shares map[string]string `json:"shares"`
}

// records reads and writes the share records of one store. A nil records
// reads and writes none.
type records struct {
	dir string
	// identity returns the implementation identity of an extension by name,
	// or "" when it has none.
	identity func(name string) string
}

// newRecords returns the records kept under storeRoot, the artifact store
// root, for the extensions of the workspace at root.
func newRecords(storeRoot, root string, byName map[string]*extensionmodel.ExtensionDescription) *records {
	if storeRoot == "" {
		return nil
	}
	artifacts := artifactstore.New(storeRoot)
	var mu sync.Mutex
	identities := map[string]string{}
	return &records{
		dir: filepath.Join(storeRoot, store.RootShareDir),
		// An identity is computed once per extension: the implementation does
		// not change during a run, and computing one may hash its sources.
		identity: func(name string) string {
			mu.Lock()
			defer mu.Unlock()
			identity, ok := identities[name]
			if !ok {
				identity = inputresolve.ImplementationIdentity(root, artifacts, byName[name])
				identities[name] = identity
			}
			return identity
		},
	}
}

// file returns the record path of key and the full key a record there must
// state. It reports false when the extension has no implementation identity.
func (r *records) file(key fileKey) (path, recordKey string, ok bool) {
	if r == nil {
		return "", "", false
	}
	identity := r.identity(key.extension)
	if identity == "" {
		return "", "", false
	}
	full, err := json.Marshal([]any{recordSchema, wsproto.RootShareProtocolVersion, key.extension, identity, key.path, key.digest})
	if err != nil {
		return "", "", false
	}
	sum := sha256.Sum256(full)
	name := hex.EncodeToString(sum[:])
	return filepath.Join(r.dir, name[:2], name), string(full), true
}

// read returns the shares recorded for key, when the record parses whole
// under the current schema, answers exactly this key and holds only values an
// answer could give.
func (r *records) read(key fileKey) (map[string]string, bool) {
	path, recordKey, ok := r.file(key)
	if !ok {
		return nil, false
	}
	file, err := os.Open(path) //nolint:gosec // a record path under the artifact store
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxRecord+1))
	if err != nil || len(data) > maxRecord {
		return nil, false
	}
	var record shareRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, false
	}
	if record.Schema != recordSchema || record.Key != recordKey || len(record.Shares) == 0 {
		return nil, false
	}
	for project, share := range record.Shares {
		if !askable(project) || share != "" && !shareDigest(share) {
			return nil, false
		}
	}
	store.KeepRecord(file)
	return record.Shares, true
}

// write records shares for key by an atomic rename. A failed write is
// ignored: the next run asks again.
func (r *records) write(key fileKey, shares map[string]string) {
	path, recordKey, ok := r.file(key)
	if !ok || len(shares) == 0 {
		return
	}
	data, err := json.Marshal(shareRecord{Schema: recordSchema, Key: recordKey, Shares: shares})
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

// shareDigest reports whether s is a lowercase hex SHA-256, the form of every
// share digest an answer gives.
func shareDigest(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
