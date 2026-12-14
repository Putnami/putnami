package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/cmderr"
	"go.putnami.dev/tooling/cli/internal/workspace_state"
)

// sessionIdentity is what a listing needs beyond the v1 metadata view: the
// commit the session's tree sat on and where it executed, both absent for a
// session that recorded neither (older CLIs, a tree outside git).
type sessionIdentity struct {
	headSHA   string
	placement *protocolcli.SessionPlacement
}

func readSessionIdentity(store *workspace_state.SessionStore, id string) sessionIdentity {
	data, err := os.ReadFile(filepath.Join(store.Root(), id, "session.json"))
	if err != nil || recordedProtocolVersion(data) < 2 {
		return sessionIdentity{}
	}
	var doc protocolcli.SessionFile
	if err := json.Unmarshal(data, &doc); err != nil {
		return sessionIdentity{}
	}
	identity := sessionIdentity{placement: doc.Placement}
	if doc.Tree != nil {
		identity.headSHA = doc.Tree.HeadSHA
	}
	return identity
}

// validateRevision checks a --revision selector: at least seven and at most
// sixty-four lowercase hex characters, matched as a prefix of the recorded
// tree's head commit. A branch name or a symbolic ref is refused: the listing
// answers "which sessions judged THIS commit", and a name that moves names
// nothing.
func validateRevision(revision string) error {
	if len(revision) < 7 || len(revision) > 64 {
		return cmderr.Usagef("--revision takes 7 to 64 hex characters of a commit id, got %q", revision)
	}
	for i := 0; i < len(revision); i++ {
		b := revision[i]
		if (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return cmderr.Usagef("--revision takes lowercase hex characters of a commit id, not %q; resolve a ref with git rev-parse first", revision)
		}
	}
	return nil
}

func matchesRevision(identity sessionIdentity, revision string) bool {
	return revision == "" || (identity.headSHA != "" && strings.HasPrefix(identity.headSHA, revision))
}
