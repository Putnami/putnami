package git

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// stagedListingAt is what `git ls-files --stage -z` prints in the directory
// prefix names under the root of the work tree whose git directory is gitDir,
// read in-process from that directory's index: for each entry under prefix,
// in the index's order, its mode, object, stage and path relative to that
// directory. prefix is what `git rev-parse --show-prefix` prints there, ""
// at the work tree's root; linked says gitDir is a linked worktree's.
//
// The machine process witnesses the index's entries with it on each
// decision, where it took a git process before. What the reader does not
// read is unsupported, as readIndex says, and so is a variable that points
// Git at another index or repository: the caller then asks Git.
//
// The index does not name its hash: the reader reads it with the hash the
// last read of gitDir's index found, then with the other one, and the
// checksum each read verifies says which one the index is.
func stagedListingAt(gitDir, prefix string, linked bool) ([]byte, error) {
	index, err := stagedIndex(gitDir, prefix, linked)
	if err != nil {
		return nil, err
	}
	return stagedListing(index, prefix), nil
}

// StagedListingDigest is the hex SHA-256 of stagedListingAt. It is computed
// once per index Git wrote: a later call that finds an index of the same
// size ending with the same checksum, which Git writes anew whenever the
// index changes, takes the digest it kept. It is not kept under the index
// file's stat: a status rewrites the index with new cached stats and the
// same entries, and the checksum is what indexAt keys its reads on.
func StagedListingDigest(gitDir, prefix string, linked bool) (string, error) {
	index, err := stagedIndex(gitDir, prefix, linked)
	if err != nil {
		return "", err
	}
	memo := filepath.Join(gitDir, "index") + "\x00" + prefix
	if value, ok := stagedDigests.Load(memo); ok {
		if kept, ok := value.(keptDigest); ok && index.key != "" && kept.key == index.key {
			return kept.digest, nil
		}
	}
	sum := sha256.Sum256(stagedListing(index, prefix))
	digest := hex.EncodeToString(sum[:])
	if index.key != "" {
		stagedDigests.Store(memo, keptDigest{key: index.key, digest: digest})
	}
	return digest, nil
}

// indexHashSizes holds, by git directory, the hash size its index was last
// read with.
var indexHashSizes sync.Map

// stagedDigests holds, by index path and prefix, the digest of the last
// index StagedListingDigest read there.
var stagedDigests sync.Map

type keptDigest struct{ key, digest string }

// stagedIndex reads the index stagedListingAt lists.
func stagedIndex(gitDir, prefix string, linked bool) (*localIndex, error) {
	for _, name := range repositorySelectors {
		if _, set := os.LookupEnv(name); set {
			return nil, unsupported("%s is set", name)
		}
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		return nil, unsupported("a prefix %q without its trailing slash", prefix)
	}
	path := filepath.Join(gitDir, "index")
	sizes := []int{20, sha256.Size}
	if value, ok := indexHashSizes.Load(gitDir); ok && value == sha256.Size {
		sizes = []int{sha256.Size, 20}
	}
	var err error
	for _, size := range sizes {
		var index *localIndex
		if index, err = indexAt(path, size, gitDir, linked); err == nil {
			indexHashSizes.Store(gitDir, size)
			return index, nil
		}
	}
	return nil, err
}

// stagedListing is the listing of index's entries under prefix.
func stagedListing(index *localIndex, prefix string) []byte {
	var out bytes.Buffer
	for _, entry := range index.Entries {
		rel, ok := strings.CutPrefix(entry.Path, prefix)
		if !ok {
			continue
		}
		out.WriteString(entry.ModeString())
		out.WriteByte(' ')
		out.WriteString(entry.Object)
		out.WriteByte(' ')
		out.WriteString(entry.StageString())
		out.WriteByte('\t')
		out.WriteString(rel)
		out.WriteByte(0)
	}
	return out.Bytes()
}
