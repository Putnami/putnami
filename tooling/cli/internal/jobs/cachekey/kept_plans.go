package cachekey

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	extensionmodel "go.putnami.dev/cli/model/extension"
	jobmodel "go.putnami.dev/cli/model/jobs"
	workspacemodel "go.putnami.dev/cli/model/workspace"
	"go.putnami.dev/tooling/cli/internal/fileindex"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A run without the machine process keeps the keys it computed for the next
// run of the same plan, with the snapshot of the worktree it took before it
// keyed anything (doc/adr/a-run-without-the-machine-process-keys-only-what-changed.md).
// This file keeps them; the scheduler decides which of them a run looks its
// tasks up at.

// KeptKeysDir is the directory under a workspace's .putnami that holds the
// kept keys, one file per plan, named by the plan's digest.
const KeptKeysDir = "kept-keys"

// keptPlans bounds the plans the directory keeps, the most recently written:
// a workspace runs a few commands in turn.
const keptPlans = 8

// KeptKey is a task's key and its context (ComputeJobContextKey), as the run
// that computed them saw them.
type KeptKey struct {
	Context, Key string
}

// KeptStamp is what the keys of a run read of a build stamp: the digest a
// file pattern takes of it and the one a generate asset takes
// (store.VersionStampDigest), as the run wrote it before it keyed anything.
type KeptStamp struct {
	Tree, Asset []byte
}

// keptPlan is what a plan's run kept: the executable that computed it, the
// snapshot the run started from, the build stamps its keys read, by path, and
// its tasks' keys, by job key.
type keptPlan struct {
	Identity string
	Tree     fileindex.Tree
	Stamps   map[string]KeptStamp
	Keys     map[string]KeptKey
}

// KeptRun is what a run takes before it keys anything: the snapshot of the
// worktree now and, when a run before kept the same plan, its keys and the
// paths that may have changed since it took its snapshot.
type KeptRun struct {
	Root, Plan, Identity string
	tree                 *fileindex.Tree
	// Held are the keys the run before kept, nil when none was kept, and
	// HeldStamps the build stamps they read.
	Held       map[string]KeptKey
	HeldStamps map[string]KeptStamp
	// Changed are the paths of the worktree, absolute, that may have changed
	// since the run before took its snapshot, Skipped the directories neither
	// snapshot entered, and Links the symbolic links either holds, which may
	// have changed with everything they lead to.
	Changed, Skipped, Links []string
}

// OpenKeptRun takes the snapshot of the worktree at root and reads what the
// run before kept for planned. It returns nil when the run keeps nothing: a
// CLI executable with no identity, a worktree whose stats answer for nothing,
// or a snapshot that could not be taken.
func OpenKeptRun(root string, planned []*jobmodel.ScheduledJob) *KeptRun {
	identity := fileindex.ExecutableIdentity()
	if root == "" || identity == "" || !fileindex.TrustsStats(root) {
		return nil
	}
	tree, ok := fileindex.TakeTree(root)
	if !ok {
		return nil
	}
	run := &KeptRun{Root: root, Plan: keptPlanDigest(planned), Identity: identity, tree: tree}
	if held, ok := readKeptPlan(root, run.Plan, identity); ok {
		run.Held, run.HeldStamps = held.Keys, held.Stamps
		run.Changed, run.Skipped, run.Links = tree.ChangedSince(&held.Tree, root)
	}
	return run
}

// Keep writes keys, the keys and contexts the run computed or kept, for the
// next run of its plan, with the snapshot the run took when it started and
// the build stamps it wrote before it keyed anything.
func (r *KeptRun) Keep(keys map[string]KeptKey, stamps map[string]KeptStamp) error {
	if r == nil || r.tree == nil || len(keys) == 0 {
		return nil
	}
	return writeKeptPlan(r.Root, r.Plan, keptPlan{Identity: r.Identity, Tree: *r.tree, Stamps: stamps, Keys: keys})
}

// KeyKeptOrComputed returns job's key and its context: the key kept holds for
// it when its context, derived again, equals the kept one, the key computed
// otherwise. The context is "" for a job that has none
// (ComputeJobContextKey), which is always keyed.
func KeyKeptOrComputed(
	kept map[string]KeptKey,
	ws *workspacemodel.Workspace,
	job *jobmodel.ScheduledJob,
	commandParams extensionmodel.ParamMap,
	versions RunVersions,
	cache *store.CacheManager,
	hashes map[string]string,
) (key, context string, err error) {
	context, err = ComputeJobContextKey(ws, job, commandParams, versions, cache, hashes)
	if err != nil {
		context = ""
	}
	if held, ok := kept[job.Key()]; ok && context != "" && held.Context == context {
		return held.Key, context, nil
	}
	key, err = ComputeJobCacheHash(ws, job, commandParams, versions, cache, hashes)
	return key, context, err
}

// keptPlanDigest identifies a plan: its jobs, in order, with their
// dependencies and the change history each reads.
func keptPlanDigest(planned []*jobmodel.ScheduledJob) string {
	h := sha256.New()
	for _, job := range planned {
		if job == nil {
			continue
		}
		h.Write([]byte(job.Key() + "\x00" + strings.Join(job.DependsOn, "\x01") + "\x00" + ChangeHistoryBaseline(job) + "\x02"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// readKeptPlan reads what a run kept for plan in the worktree at root; ok is
// false when nothing was kept, the file is damaged, or another CLI executable
// wrote it.
func readKeptPlan(root, plan, identity string) (keptPlan, bool) {
	data, err := os.ReadFile(filepath.Join(root, ".putnami", KeptKeysDir, plan))
	if err != nil {
		return keptPlan{}, false
	}
	var kept keptPlan
	if gob.NewDecoder(bytes.NewReader(data)).Decode(&kept) != nil || kept.Identity != identity || kept.Tree.Files == nil {
		return keptPlan{}, false
	}
	return kept, true
}

// writeKeptPlan writes what a run kept for plan in the worktree at root,
// replacing what a run before kept for it, and removes the plans written
// before the keptPlans most recent ones. Two runs that keep the same plan at
// once each write a whole file: the last one renamed is kept.
func writeKeptPlan(root, plan string, kept keptPlan) error {
	dir := filepath.Join(root, ".putnami", KeptKeysDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(kept); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(buf.Bytes())
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, plan))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	pruneKeptPlans(dir)
	return nil
}

// pruneKeptPlans removes from dir the plans written before the keptPlans most
// recent ones, and the temporary files of writes that stopped an hour ago or
// more.
func pruneKeptPlans(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type written struct {
		name string
		at   int64
	}
	var plans []written
	stale := time.Now().Add(-time.Hour)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			if info, err := entry.Info(); err == nil && info.ModTime().Before(stale) {
				_ = os.Remove(filepath.Join(dir, entry.Name()))
			}
			continue
		}
		if info, err := entry.Info(); err == nil {
			plans = append(plans, written{entry.Name(), info.ModTime().UnixNano()})
		}
	}
	if len(plans) <= keptPlans {
		return
	}
	slices.SortFunc(plans, func(a, b written) int { return cmp.Compare(b.at, a.at) })
	for _, old := range plans[keptPlans:] {
		_ = os.Remove(filepath.Join(dir, old.name))
	}
}
