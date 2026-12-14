package shared

// HostHookGap is one way an agent host would run none of the extension hooks
// a workspace's explicit install writes: the user's hook file
// of a host lacks them, or putnami, which they run, is not on the PATH. The
// agent-content vertical finds the gaps, and doctor reports them.
type HostHookGap struct {
	// Kind says which gap it is.
	Kind hostHookGapKind
	// Host is the agent host, or empty for a gap every host shares.
	Host string
	// File is the absolute path of the user's hook file, or empty.
	File string
	// Events lists the events the file holds no Putnami handler for.
	Events []string
	// Reason says why, in one line.
	Reason string
}

// hostHookGapKind says which way the hooks would not run.
type hostHookGapKind string

const (
	// HostHookGapFile is a user hook file that lacks hooks, or that cannot be
	// located.
	HostHookGapFile hostHookGapKind = "file"
	// HostHookGapRepository is a repository no explicit install recorded, so
	// the relay does not serve it.
	HostHookGapRepository hostHookGapKind = "repository"
	// HostHookGapPath is putnami missing from the PATH.
	HostHookGapPath hostHookGapKind = "path"
)
