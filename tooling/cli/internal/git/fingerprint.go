package git

import "go.putnami.dev/sdk/extension/treefingerprint"

// FingerprintTree computes the fingerprint of the worktree containing dir with
// the one implementation, treefingerprint.Compute, which extensions link too.
func FingerprintTree(dir string) (treefingerprint.Tree, error) {
	return treefingerprint.Compute(dir)
}
