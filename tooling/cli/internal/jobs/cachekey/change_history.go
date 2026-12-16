package cachekey

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	extproto "go.putnami.dev/protocol/extension"
	protocoljob "go.putnami.dev/protocol/job"
	"go.putnami.dev/tooling/cli/internal/store"
)

// ChangeHistoryBaseline is the impacted baseline whose change history job
// reads: the baseline its selection resolved, trimmed, when the run selected
// its projects by impact and the task declares changeHistory; "" otherwise,
// and the job then reads no history.
func ChangeHistoryBaseline(job *jobmodel.ScheduledJob) string {
	// A task that reads no selection is handed none, so no baseline either.
	if !DeclaresRuntimeInput(job, extproto.RuntimeInputChangeHistory) || jobmodel.ReadsNoSelection(job) ||
		job.Selection == nil || job.Selection.Mode != protocoljob.SelectionModeImpacted {
		return ""
	}
	return strings.TrimSpace(job.Selection.Baseline)
}

// changeHistoryIdentity resolves the changeHistory runtime input of a cached
// task into its `name=value` cache-key pair, and answers "" for a task that
// does not declare it, or is not cached: an uncached task reads the history
// its context carries and keys none, as before contract 36.
//
// The value is the digest of the history the job context carries
// (TreeFacts.ChangeHistory): the baseline, whether the clone is shallow, the
// merge base, every commit since the baseline with its message, and the
// workspace config at the merge base. A commit, a moved or fetched baseline
// and a fetched history move it. A run that reads no history, because it did
// not select by impact, keys "none", and the job then reads none either.
//
// A Git failure is the key's error, so the task fails before it runs instead
// of keying a verdict to a range nobody read; where Git manages no root, the
// task runs without the cache (unmanagedGitRead). One run reads each baseline's
// history once, for the key and the context alike.
func changeHistoryIdentity(ws *workspacemodel.Workspace, job *jobmodel.ScheduledJob, cache *store.CacheManager) (string, error) {
	if !keysChangeHistory(job) {
		return "", nil
	}
	baseline := ChangeHistoryBaseline(job)
	if baseline == "" {
		return extproto.RuntimeInputChangeHistory + "=none", nil
	}
	history, err := RunTreeFacts(cache, ws.Root).ChangeHistory(baseline)
	if err != nil {
		return "", unmanagedGitRead(ws, cache, fmt.Errorf("read the change history since %s: %w", baseline, err))
	}
	return extproto.RuntimeInputChangeHistory + "=" + changeHistoryDigest(history), nil
}

// keysChangeHistory reports whether job's key holds the change history: a
// cached task that declares changeHistory.
func keysChangeHistory(job *jobmodel.ScheduledJob) bool {
	return DeclaresRuntimeInput(job, extproto.RuntimeInputChangeHistory) && job.JobDef != nil && job.JobDef.Cache
}

// changeHistoryDigest is the SHA-256 of history's wire form, the bytes the
// job context carries.
func changeHistoryDigest(history *protocoljob.ChangeHistory) string {
	data, err := json.Marshal(history)
	if err != nil {
		// A ChangeHistory holds strings, a bool and a slice of strings:
		// encoding it cannot fail.
		panic(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
