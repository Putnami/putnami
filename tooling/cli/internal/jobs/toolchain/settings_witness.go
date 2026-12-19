package toolchain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	model "go.putnami.dev/cli/model/extension"
	extensionproto "go.putnami.dev/protocol/extension"
	"go.putnami.dev/sdk/extension/envkeys"
	"go.putnami.dev/tooling/cli/internal/store"
)

// A settings answer whose toolchain declares settings.witness is recorded
// between runs under the witness its extension names (extension protocol
// ADR the-extension-names-what-a-settings-answer-read), in the artifact
// store's store.ToolchainSettingsDir.
//
// A record answers one settings command: the resolved executable's path and
// file identity, the settings arguments, the whole environment of the
// command, and the extension's name and version (settingsRecordKey). It holds
// the trimmed answer, so the digest is computed as from a live answer, and
// the witness: each file the answer read with its identity, or its absence,
// and each program looked up on PATH with the file it resolves to and that
// file's identities. A run reads the record only while every part of the
// witness is unchanged (heldAnswer); any other run runs the command.
//
// The witness is asked after the run (RecordRuntimeToolchainSettings), since
// the extension's runtime is prepared after its toolchains resolve. An answer
// is recorded only when the extension marks it holdable, answers the same,
// and every part the record states is older than the command's start by the
// margin the caller names, the file index's, so no part moved while the
// command ran or since.
//
// A script executable is never recorded: its interpreter is no part of the
// key. Neither is a command whose executable has no file identity on this
// platform.

// settingsRecordSchema versions a settings record; a record of another schema
// is not read.
const settingsRecordSchema = 1

// maxSettingsRecord bounds the bytes read from a record: an answer of
// toolchainSettingsOutputLimit and the parts the witness protocol allows.
const maxSettingsRecord = 1 << 20

// maxSettingsCalls bounds the settings calls one run keeps for their witness.
const maxSettingsCalls = 64

// settingsRecord is the file a settings answer is recorded in.
type settingsRecord struct {
	Schema  int                 `json:"schema"`
	Key     string              `json:"key"`
	Answer  string              `json:"answer"`
	Files   []settingsWitnessed `json:"files,omitempty"`
	Lookups []settingsLookedUp  `json:"lookups,omitempty"`
}

// settingsWitnessed is one file the answer read: its symbolic link's own
// identity and that of the file it names, both nil when the path is absent.
type settingsWitnessed struct {
	Path   string               `json:"path"`
	Link   *store.EntryIdentity `json:"link,omitempty"`
	Target *store.EntryIdentity `json:"target,omitempty"`
}

// settingsLookedUp is one program the toolchain looks up: the name, and the
// file it resolves to with its link and target identities, or no file.
type settingsLookedUp struct {
	Name     string               `json:"name"`
	Resolved string               `json:"resolved,omitempty"`
	Link     *store.EntryIdentity `json:"link,omitempty"`
	Target   *store.EntryIdentity `json:"target,omitempty"`
}

// witnessedSettings is one settings command whose toolchain declares a
// witness and whose answer a record may hold. A nil witnessedSettings holds
// nothing and keeps nothing.
type witnessedSettings struct {
	storeRoot  string
	key        string
	ext        *model.ExtensionDescription
	executable string
	identity   store.FileIdentity
	args       []string
	env        []string
}

// witnessedSettingsCommand returns the witnessed command of requirement run on
// executable under env for ext, or nil when the settings declare no witness,
// storeRoot is empty, or the command has no record key.
func witnessedSettingsCommand(storeRoot string, ext *model.ExtensionDescription, requirement extensionproto.RuntimeToolchain, executable string, env []string) *witnessedSettings {
	if storeRoot == "" || ext == nil || requirement.Settings == nil || !requirement.Settings.Witness {
		return nil
	}
	key, identity, ok := settingsRecordKey(ext, executable, requirement.Settings.Args, env)
	if !ok {
		return nil
	}
	return &witnessedSettings{
		storeRoot:  storeRoot,
		key:        key,
		ext:        ext,
		executable: executable,
		identity:   identity,
		args:       slices.Clone(requirement.Settings.Args),
		env:        slices.Clone(env),
	}
}

// LocalRuntimeDigest returns the digest of a local extension's runtime
// sources. The engine sets it; while it is nil, a local extension's settings
// answer is never recorded.
var LocalRuntimeDigest func(*model.ExtensionDescription) (string, error)

// settingsRecordKey names the record of one settings command: the executable
// path and its file identity, the arguments, the environment as the command
// receives it (the last value of each name, sorted) and the extension's name
// and version, and for a local extension the digest of its runtime sources.
// It returns the executable's identity too, and reports false
// for an executable that is a script or has no file identity on this
// platform.
func settingsRecordKey(ext *model.ExtensionDescription, executable string, args, env []string) (string, store.FileIdentity, bool) {
	identity, ok := store.StatFileIdentity(executable)
	if !ok {
		return "", store.FileIdentity{}, false
	}
	script, ok := startsWithShebang(executable)
	if !ok || script {
		return "", store.FileIdentity{}, false
	}
	// A local extension's version does not follow its code: the digest of
	// its runtime sources does, so a changed witness never reads a record
	// an older witness wrote. Without that digest nothing is recorded.
	runtimeDigest := ""
	if ext.LocalSource {
		if LocalRuntimeDigest == nil {
			return "", store.FileIdentity{}, false
		}
		digest, err := LocalRuntimeDigest(ext)
		if err != nil || digest == "" {
			return "", store.FileIdentity{}, false
		}
		runtimeDigest = digest
	}
	parts := struct {
		Schema     int                `json:"schema"`
		Executable string             `json:"executable"`
		File       store.FileIdentity `json:"file"`
		Args       []string           `json:"args"`
		Env        []string           `json:"env"`
		Extension  string             `json:"extension"`
		Version    string             `json:"version"`
		Runtime    string             `json:"runtime,omitempty"`
	}{settingsRecordSchema, executable, identity, args, effectiveEnvironment(env), ext.Name, ext.Version, runtimeDigest}
	data, err := json.Marshal(parts)
	if err != nil {
		return "", store.FileIdentity{}, false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), identity, true
}

// effectiveEnvironment is env as a process receives it, sorted: the last
// entry of each name wins, as os/exec keeps it.
func effectiveEnvironment(env []string) []string {
	last := make(map[string]string, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		last[name] = entry
	}
	out := make([]string, 0, len(last))
	for _, entry := range last {
		out = append(out, entry)
	}
	slices.Sort(out)
	return out
}

// path is the record file of w.
func (w *witnessedSettings) path() string {
	return filepath.Join(w.storeRoot, store.ToolchainSettingsDir, w.key)
}

// pathValue is the PATH the command looks programs up on.
func (w *witnessedSettings) pathValue() string {
	return envkeys.Host.Last(w.env, "PATH")
}

// heldAnswer returns the answer recorded for w when its witness holds: each
// file has the identities it had, and each program resolves to the same file
// with the same identities.
func (w *witnessedSettings) heldAnswer() (string, bool) {
	if w == nil {
		return "", false
	}
	file, err := os.Open(w.path())
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxSettingsRecord+1))
	if err != nil || len(data) > maxSettingsRecord {
		return "", false
	}
	var record settingsRecord
	if err := json.Unmarshal(data, &record); err != nil || record.Schema != settingsRecordSchema || record.Key != w.key {
		return "", false
	}
	for _, recorded := range record.Files {
		now, ok := witnessFile(recorded.Path)
		if !ok || !sameWitnessed(now.Link, recorded.Link) || !sameWitnessed(now.Target, recorded.Target) {
			return "", false
		}
	}
	pathValue := w.pathValue()
	for _, recorded := range record.Lookups {
		now, ok := lookUpWitnessed(recorded.Name, pathValue)
		if !ok || now.Resolved != recorded.Resolved || !sameWitnessed(now.Link, recorded.Link) || !sameWitnessed(now.Target, recorded.Target) {
			return "", false
		}
	}
	store.KeepRecord(file)
	return record.Answer, true
}

// sameWitnessed reports whether two identities, each nil for an absent path,
// are the same.
func sameWitnessed(a, b *store.EntryIdentity) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// witnessFile stats path: its own identity and that of the file it names,
// both nil when nothing is at path. It reports false when path cannot be
// stated, or names a link whose target cannot be.
func witnessFile(path string) (settingsWitnessed, bool) {
	witnessed := settingsWitnessed{Path: path}
	link, present, ok := entryIdentity(os.Lstat, path)
	if !ok {
		return witnessed, false
	}
	if !present {
		return witnessed, true
	}
	target, present, ok := entryIdentity(os.Stat, path)
	if !ok {
		return witnessed, false
	}
	witnessed.Link = &link
	if present {
		witnessed.Target = &target
	}
	return witnessed, true
}

// entryIdentity stats path with stat and returns its identity. present is
// false when nothing is at path; ok is false when the stat fails otherwise or
// the platform exposes no identity.
func entryIdentity(stat func(string) (os.FileInfo, error), path string) (identity store.EntryIdentity, present, ok bool) {
	info, err := stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return store.EntryIdentity{}, false, true
	}
	if err != nil {
		return store.EntryIdentity{}, false, false
	}
	identity, ok = store.EntryIdentityOf(info)
	return identity, ok, ok
}

// lookUpWitnessed resolves name as exec.LookPath does on pathValue: a name
// that holds a slash is checked as that path, any other is joined to each
// absolute directory of pathValue in turn. A relative directory is skipped,
// since the command runs in an empty directory of its own where it resolves
// nothing, unless it climbs out of that directory with "..": such a lookup
// cannot be witnessed, and it reports false. It also reports false when the
// resolved file cannot be stated.
func lookUpWitnessed(name, pathValue string) (settingsLookedUp, bool) {
	lookedUp := settingsLookedUp{Name: name}
	if strings.ContainsRune(name, '/') {
		if _, err := exec.LookPath(name); err == nil {
			lookedUp.Resolved = name
		}
	} else {
		for _, dir := range filepath.SplitList(pathValue) {
			if !filepath.IsAbs(dir) {
				if climbsOut(dir) {
					return lookedUp, false
				}
				continue
			}
			candidate := filepath.Join(dir, name)
			if _, err := exec.LookPath(candidate); err == nil {
				lookedUp.Resolved = candidate
				break
			}
		}
	}
	if lookedUp.Resolved == "" {
		return lookedUp, true
	}
	file, ok := witnessFile(lookedUp.Resolved)
	if !ok || file.Link == nil || file.Target == nil {
		return lookedUp, false
	}
	lookedUp.Link, lookedUp.Target = file.Link, file.Target
	return lookedUp, true
}

// lookupCandidates is each path lookUpWitnessed tries for name on pathValue,
// in order: name itself when it holds a slash, and otherwise name in each
// absolute directory of pathValue.
func lookupCandidates(name, pathValue string) []string {
	if strings.ContainsRune(name, '/') {
		return []string{name}
	}
	var candidates []string
	for _, dir := range filepath.SplitList(pathValue) {
		if filepath.IsAbs(dir) {
			candidates = append(candidates, filepath.Join(dir, name))
		}
	}
	return candidates
}

// climbsOut reports whether the relative directory dir leaves the directory
// it is relative to.
func climbsOut(dir string) bool {
	clean := filepath.Clean(dir)
	return clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

// settingsCall is one settings command that exited 0 in this run, whose
// toolchain declares a witness: what the run asks the extension about.
type settingsCall struct {
	*witnessedSettings
	ref    string
	start  time.Time
	answer string
	// conflicting marks a command that answered twice with different answers
	// in one run: something moved while it ran, and nothing is recorded.
	conflicting bool
}

// settingsCalls are the settings calls of one run, by record key.
type settingsCalls struct {
	mu    sync.Mutex
	calls map[string]*settingsCall
}

// settingsCallsKey is the context key WithSettingsCalls sets.
type settingsCallsKey struct{}

// WithSettingsCalls returns ctx with an empty set of settings calls: each
// witnessed settings command that runs under it is kept there for
// RecordRuntimeToolchainSettings. A settings command that runs under no such
// context is not recorded.
func WithSettingsCalls(ctx context.Context) context.Context {
	return context.WithValue(ctx, settingsCallsKey{}, &settingsCalls{calls: map[string]*settingsCall{}})
}

// ran keeps, on the run's settings calls, that w answered answer when it
// started at start, for the toolchain ref. Two answers of one command keep
// the earlier start, and two different answers keep nothing.
func (w *witnessedSettings) ran(ctx context.Context, ref string, start time.Time, answer string) {
	if w == nil {
		return
	}
	calls, ok := ctx.Value(settingsCallsKey{}).(*settingsCalls)
	if !ok {
		return
	}
	calls.mu.Lock()
	defer calls.mu.Unlock()
	if kept, ok := calls.calls[w.key]; ok {
		kept.conflicting = kept.conflicting || kept.answer != answer
		if start.Before(kept.start) {
			kept.start = start
		}
		return
	}
	if len(calls.calls) >= maxSettingsCalls {
		return
	}
	calls.calls[w.key] = &settingsCall{witnessedSettings: w, ref: ref, start: start, answer: answer}
}

// SettingsWitnessQuestion is the settings command a run asks the witness of:
// the toolchain alias, the resolved executable and the settings arguments.
type SettingsWitnessQuestion struct {
	Toolchain  string
	Executable string
	Args       []string
}

// SettingsWitness is the extension's answer: the answer it got when it ran
// the command, whether the answer may be held, the absolute files it read,
// present or not, and the programs the toolchain looks up.
type SettingsWitness struct {
	Answer   string
	Holdable bool
	Files    []string
	Lookups  []string
}

// SettingsWitnessAsker asks the runtime of ext, under env, the environment
// the settings command ran with, for the witness of the command question
// names.
type SettingsWitnessAsker func(ctx context.Context, ext *model.ExtensionDescription, env []string, question SettingsWitnessQuestion) (SettingsWitness, error)

// RecordRuntimeToolchainSettings asks ask, for each settings call ctx keeps
// (WithSettingsCalls), the witness of its answer, and records the answer
// under it when the witness may hold it under margin (recordableSettings).
// The engine passes fileindex.Margin, Git's racy rule: a part younger than
// that may have moved within one timestamp tick of the command, where its
// identity does not show the move. It takes the calls, so a second call
// records nothing. A failed or refused answer records nothing and fails
// nothing: the next run runs the command again. It returns how many answers
// it recorded.
func RecordRuntimeToolchainSettings(ctx context.Context, margin time.Duration, ask SettingsWitnessAsker) int {
	calls, ok := ctx.Value(settingsCallsKey{}).(*settingsCalls)
	if !ok || ask == nil {
		return 0
	}
	calls.mu.Lock()
	taken := calls.calls
	calls.calls = map[string]*settingsCall{}
	calls.mu.Unlock()
	recorded := 0
	for _, key := range slices.Sorted(maps.Keys(taken)) {
		call := taken[key]
		if ctx.Err() != nil {
			break
		}
		if call.conflicting {
			continue
		}
		result, err := ask(ctx, call.ext, call.env, SettingsWitnessQuestion{
			Toolchain:  call.ref,
			Executable: call.executable,
			Args:       call.args,
		})
		if err != nil {
			continue
		}
		record, ok := recordableSettings(call, result, margin)
		if !ok {
			continue
		}
		if writeSettingsRecord(call.witnessedSettings, record) {
			recorded++
		}
	}
	return recorded
}

// recordableSettings returns the record of call under the witness result
// names, and false when the witness may not hold it: the extension marks the
// answer not holdable or answers another, a part cannot be stated or looked
// up, a part is a symbolic link to nothing, or a part is not older than the
// call's start by margin. The parts are the executable, which
// is still the file the key names, each witnessed file and the nearest
// existing directory above it, each resolved program, its link and its
// target, each absolute lookup's nearest existing directory, and each
// absolute PATH directory, or the nearest existing directory above one that
// is absent. Every stat is taken now.
func recordableSettings(call *settingsCall, result SettingsWitness, margin time.Duration) (settingsRecord, bool) {
	if !result.Holdable || result.Answer != call.answer {
		return settingsRecord{}, false
	}
	limit := call.start.Add(-margin).UnixNano()
	executable, ok := store.StatFileIdentity(call.executable)
	if !ok || executable != call.identity || executable.ModTimeNs >= limit || executable.ChangeTimeNs >= limit {
		return settingsRecord{}, false
	}
	record := settingsRecord{Schema: settingsRecordSchema, Key: call.key, Answer: call.answer}
	for _, path := range sortedUnique(result.Files) {
		if !filepath.IsAbs(path) {
			return settingsRecord{}, false
		}
		witnessed, ok := witnessFile(path)
		if !ok || dangling(witnessed) || !settledBefore(limit, witnessed.Link, witnessed.Target) || !ancestorSettledBefore(limit, path) {
			return settingsRecord{}, false
		}
		record.Files = append(record.Files, witnessed)
	}
	pathValue := call.pathValue()
	for _, name := range sortedUnique(result.Lookups) {
		lookedUp, ok := lookUpWitnessed(name, pathValue)
		if !ok {
			return settingsRecord{}, false
		}
		if strings.ContainsRune(name, '/') && (!filepath.IsAbs(name) || !ancestorSettledBefore(limit, name)) {
			return settingsRecord{}, false
		}
		// Each place the lookup tries, up to the file it resolves, settled:
		// a candidate whose mode moved since the start may have resolved
		// while the command ran.
		for _, candidate := range lookupCandidates(name, pathValue) {
			witnessed, ok := witnessFile(candidate)
			if !ok || dangling(witnessed) || !settledBefore(limit, witnessed.Link, witnessed.Target) {
				return settingsRecord{}, false
			}
			if candidate == lookedUp.Resolved {
				break
			}
		}
		record.Lookups = append(record.Lookups, lookedUp)
	}
	if len(result.Lookups) > 0 {
		for _, dir := range filepath.SplitList(pathValue) {
			if !filepath.IsAbs(dir) {
				continue
			}
			witnessed, ok := witnessFile(dir)
			if !ok || dangling(witnessed) || !settledBefore(limit, witnessed.Link, witnessed.Target) {
				return settingsRecord{}, false
			}
			if witnessed.Link == nil && !ancestorSettledBefore(limit, dir) {
				return settingsRecord{}, false
			}
		}
	}
	return record, true
}

// dangling reports whether witnessed is a symbolic link that names nothing:
// what it named while the command ran is unknown.
func dangling(witnessed settingsWitnessed) bool {
	return witnessed.Link != nil && witnessed.Target == nil
}

// sortedUnique is values sorted, each once.
func sortedUnique(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return slices.Compact(out)
}

// settledBefore reports whether each identity that is not nil has its
// modification and status-change times before limit.
func settledBefore(limit int64, identities ...*store.EntryIdentity) bool {
	for _, identity := range identities {
		if identity != nil && (identity.ModTimeNs >= limit || identity.ChangeTimeNs >= limit) {
			return false
		}
	}
	return true
}

// ancestorSettledBefore reports whether the nearest existing directory above
// path, its link and its target, settled before limit. Its times move when an
// entry of it is added, removed or renamed.
func ancestorSettledBefore(limit int64, path string) bool {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		witnessed, ok := witnessFile(dir)
		if !ok {
			return false
		}
		if witnessed.Link != nil {
			return !dangling(witnessed) && settledBefore(limit, witnessed.Link, witnessed.Target)
		}
		if parent := filepath.Dir(dir); parent == dir {
			return false
		}
	}
}

// writeSettingsRecord writes record for w by an atomic rename, and reports
// whether it did. A failed write is ignored: the next run runs the command.
func writeSettingsRecord(w *witnessedSettings, record settingsRecord) bool {
	data, err := json.Marshal(record)
	if err != nil || len(data) > maxSettingsRecord {
		return false
	}
	dir := filepath.Join(w.storeRoot, store.ToolchainSettingsDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	tmp, err := os.CreateTemp(dir, "."+w.key+"-")
	if err != nil {
		return false
	}
	tmpName := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(tmpName)
		return false
	}
	if err := os.Rename(tmpName, w.path()); err != nil {
		_ = os.Remove(tmpName)
		return false
	}
	return true
}
