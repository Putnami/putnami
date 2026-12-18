package rootshare

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	extensionmodel "go.putnami.dev/cli/model/extension"
	"go.putnami.dev/protocol/features/spectest"
	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/cli/internal/store"
	"go.putnami.dev/tooling/cli/internal/workspace"
)

// The test binary is also the @test/lock extension: started with the
// root-share control arguments and helperModeEnv set, it answers one request
// in that mode and exits.
const (
	helperModeEnv = "PUTNAMI_ROOT_SHARE_HELPER_MODE"
	// helperLogEnv names a file the helper appends one line to per request,
	// holding the asked projects, comma-separated.
	helperLogEnv = "PUTNAMI_ROOT_SHARE_HELPER_LOG"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperModeEnv); mode != "" && wsproto.IsRootShareInvocation(os.Args[1:]) {
		os.Exit(serveHelper(mode))
	}
	os.Exit(m.Run())
}

// serveHelper answers one request in mode and returns the exit status.
//   - share: each asked project's share is the digest of the lines of the
//     file that start with "<project>=", and a project with no such line is
//     unattributed alone, as a project a lock lists no workspace for is.
//   - unattributed: every file is unattributed.
//   - misattributed: the answer names another extension.
//   - fail: no answer, an error on stderr and a failed exit.
func serveHelper(mode string) int {
	switch mode {
	case "fail":
		fmt.Fprint(os.Stderr, "bun.lock: cannot read")
		return 3
	case "misattributed":
		data, err := wsproto.DecodeRootShareDocument(os.Stdin)
		if err != nil {
			return 2
		}
		var request wsproto.RootShareRequest
		if err := json.Unmarshal(data, &request); err != nil {
			return 2
		}
		logRequest(request)
		result := wsproto.RootShareResult{Version: wsproto.RootShareProtocolVersion, Extension: "@test/other"}
		for _, file := range request.Files {
			result.Files = append(result.Files, wsproto.RootShareAnswer{Path: file.Path, Unattributed: "not mine"})
		}
		encoded, _ := json.Marshal(result)
		_, _ = os.Stdout.Write(append(encoded, '\n'))
		return 0
	}
	_, err := wsproto.ServeRootShare(os.Args[1:], os.Stdin, os.Stdout, func(request wsproto.RootShareRequest) (wsproto.RootShareResult, error) {
		logRequest(request)
		result := wsproto.RootShareResult{}
		for _, file := range request.Files {
			if mode == "unattributed" {
				result.Files = append(result.Files, wsproto.RootShareAnswer{Path: file.Path, Unattributed: "the lock does not parse"})
				continue
			}
			answer := wsproto.RootShareAnswer{Path: file.Path}
			for _, project := range file.Projects {
				share, ok := lineShare(file.Content, project)
				if !ok {
					answer.Shares = append(answer.Shares, wsproto.RootShare{Project: project, Unattributed: "no workspace at " + project})
					continue
				}
				answer.Shares = append(answer.Shares, wsproto.RootShare{Project: project, Digest: share})
			}
			result.Files = append(result.Files, answer)
		}
		return result, nil
	})
	if err != nil {
		fmt.Fprint(os.Stderr, err)
		return 2
	}
	return 0
}

// lineShare is the helper's share of project in content: the digest of the
// lines that start with "<project>=", and whether there is one.
func lineShare(content []byte, project string) (string, bool) {
	var lines []string
	for line := range strings.SplitSeq(string(content), "\n") {
		if strings.HasPrefix(line, project+"=") {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "", false
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:]), true
}

func logRequest(request wsproto.RootShareRequest) {
	log := os.Getenv(helperLogEnv)
	if log == "" {
		return
	}
	file, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close() //nolint:errcheck // a test log
	for _, query := range request.Files {
		_, _ = fmt.Fprintln(file, strings.Join(query.Projects, ","))
	}
}

// lockExtension is the @test/lock extension, which shares out bun.lock.
func lockExtension(digest string) *extensionmodel.ExtensionDescription {
	return &extensionmodel.ExtensionDescription{
		Name:          "@test/lock",
		RuntimeDigest: digest,
		Workspace:     &extensionmodel.WorkspaceAdapter{RootShares: []string{"bun.lock"}},
	}
}

// helperResolver is a resolver of one run over the workspace at root whose
// @test/lock extension is the helper in mode, implemented by digest, that
// keeps its answers under storeRoot ("" keeps none), and the log of the
// requests it answers.
func helperResolver(t *testing.T, storeRoot, root, mode, digest string) (*Resolver, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "requests")
	ext := lockExtension(digest)
	resolver := newResolver([]*extensionmodel.ExtensionDescription{ext}, func(name string) provider {
		return &workspace.ExecProbeProvider{
			Extension:  name,
			Executable: os.Args[0],
			Dir:        root,
			Env:        append(os.Environ(), helperModeEnv+"="+mode, helperLogEnv+"="+log),
			Timeout:    30 * time.Second,
		}
	})
	if storeRoot != "" {
		resolver.records = newRecords(storeRoot, root, map[string]*extensionmodel.ExtensionDescription{ext.Name: ext})
	}
	return resolver, log
}

// requests returns the projects of each request the helper answered.
func requests(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

// lockWorkspace is a workspace root whose bun.lock lists apps/web and
// packages/ui, and the SHA-256 of the lock.
func lockWorkspace(t *testing.T, lock string) (root string, raw []byte) {
	t.Helper()
	root = t.TempDir()
	return root, writeLock(t, root, lock)
}

func writeLock(t *testing.T, root, lock string) []byte {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "bun.lock"), []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(lock))
	return sum[:]
}

const twoWorkspaces = "apps/web=react@19\npackages/ui=lit@3\n"

func shareQuery(root, project string) store.RootShareQuery {
	return store.RootShareQuery{Extension: "@test/lock", Root: root, Path: "bun.lock", Project: project}
}

func wantShare(t *testing.T, lock, project string) string {
	t.Helper()
	share, ok := lineShare([]byte(lock), project)
	if !ok {
		t.Fatalf("test lock lists no %s", project)
	}
	return share
}

// One call answers every primed project, and a later run, or another
// resolver over the same store, reads the record instead of asking: a
// recorded share answer spawns nothing.
func TestARecordedShareAnswerSpawnsNothing(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "root-file-share-keys", "a-recorded-share-answer-spawns-nothing")
	storeRoot := t.TempDir()
	root, raw := lockWorkspace(t, twoWorkspaces)

	first, log := helperResolver(t, storeRoot, root, "share", "impl-a")
	first.PrimeRootShares([]store.RootShareQuery{shareQuery(root, "apps/web"), shareQuery(root, "packages/ui")})
	if got := first.ShareRootFile(shareQuery(root, "apps/web"), raw); got != wantShare(t, twoWorkspaces, "apps/web") {
		t.Fatalf("web share = %q", got)
	}
	if got := first.ShareRootFile(shareQuery(root, "packages/ui"), raw); got != wantShare(t, twoWorkspaces, "packages/ui") {
		t.Fatalf("ui share = %q", got)
	}
	if got := requests(t, log); !slices.Equal(got, []string{"apps/web,packages/ui"}) {
		t.Fatalf("requests = %v, want one for both primed projects", got)
	}

	// A fresh process over the same bytes, from another checkout: no call.
	other, _ := lockWorkspace(t, twoWorkspaces)
	second, log := helperResolver(t, storeRoot, other, "share", "impl-a")
	if got := second.ShareRootFile(shareQuery(other, "packages/ui"), raw); got != wantShare(t, twoWorkspaces, "packages/ui") {
		t.Fatalf("recorded ui share = %q", got)
	}
	if got := second.ShareRootFile(shareQuery(other, "apps/web"), raw); got != wantShare(t, twoWorkspaces, "apps/web") {
		t.Fatalf("recorded web share = %q", got)
	}
	if got := requests(t, log); len(got) != 0 {
		t.Fatalf("a run with a recorded answer asked %v, want nothing", got)
	}

	// Another implementation does not read the record.
	third, log := helperResolver(t, storeRoot, root, "share", "impl-b")
	third.ShareRootFile(shareQuery(root, "apps/web"), raw)
	if got := requests(t, log); !slices.Equal(got, []string{"apps/web"}) {
		t.Fatalf("another implementation asked %v, want one call", got)
	}

	// New bytes ask again, once.
	edited := twoWorkspaces + "packages/ui=lit@4\n"
	raw = writeLock(t, root, edited)
	fourth, log := helperResolver(t, storeRoot, root, "share", "impl-a")
	if got := fourth.ShareRootFile(shareQuery(root, "packages/ui"), raw); got != wantShare(t, edited, "packages/ui") {
		t.Fatalf("ui share after an edit = %q", got)
	}
	if got := requests(t, log); len(got) != 1 {
		t.Fatalf("a run after an edit asked %v, want one call", got)
	}
}

// A failed call, and an answer core rejects, keys the whole file for the rest
// of the process, asking once, and is never recorded: the next run asks again.
func TestAFailedShareCallIsNotRecorded(t *testing.T) {
	for _, mode := range []string{"fail", "misattributed"} {
		t.Run(mode, func(t *testing.T) {
			storeRoot := t.TempDir()
			root, raw := lockWorkspace(t, twoWorkspaces)
			first, log := helperResolver(t, storeRoot, root, mode, "impl-a")
			for range 2 {
				if got := first.ShareRootFile(shareQuery(root, "apps/web"), raw); got != "" {
					t.Fatalf("share = %q, want the whole file", got)
				}
			}
			if got := first.ShareRootFile(shareQuery(root, "packages/ui"), raw); got != "" {
				t.Fatalf("ui share = %q, want the whole file", got)
			}
			if mode == "misattributed" {
				if got := requests(t, log); len(got) != 1 {
					t.Fatalf("requests = %v, want one: a failure is kept for the process", got)
				}
			}
			if entries, _ := os.ReadDir(filepath.Join(storeRoot, store.RootShareDir)); len(entries) != 0 {
				t.Fatalf("a failure left %d record shard(s)", len(entries))
			}

			second, log := helperResolver(t, storeRoot, root, "share", "impl-a")
			if got := second.ShareRootFile(shareQuery(root, "apps/web"), raw); got != wantShare(t, twoWorkspaces, "apps/web") {
				t.Fatalf("the next run answered %q, want the share", got)
			}
			if got := requests(t, log); len(got) != 1 {
				t.Fatalf("the next run asked %v, want one call", got)
			}
		})
	}
}

// A file unattributed as a whole keys every asked project on the whole file,
// from one call, and it is recorded: it is a function of the bytes.
func TestAnUnattributedShareIsRecorded(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "root-file-share-keys", "an-unattributed-share-keys-the-whole-file")
	storeRoot := t.TempDir()
	root, raw := lockWorkspace(t, twoWorkspaces)
	first, log := helperResolver(t, storeRoot, root, "unattributed", "impl-a")
	first.PrimeRootShares([]store.RootShareQuery{shareQuery(root, "apps/web"), shareQuery(root, "packages/ui")})
	for _, project := range []string{"apps/web", "packages/ui"} {
		if got := first.ShareRootFile(shareQuery(root, project), raw); got != "" {
			t.Fatalf("%s share = %q, want the whole file", project, got)
		}
	}
	if got := requests(t, log); !slices.Equal(got, []string{"apps/web,packages/ui"}) {
		t.Fatalf("requests = %v, want one for both primed projects", got)
	}
	second, log := helperResolver(t, storeRoot, root, "share", "impl-a")
	for _, project := range []string{"apps/web", "packages/ui"} {
		if got := second.ShareRootFile(shareQuery(root, project), raw); got != "" {
			t.Fatalf("recorded %s share = %q, want the recorded whole file", project, got)
		}
	}
	if got := requests(t, log); len(got) != 0 {
		t.Fatalf("a recorded unattributed answer asked %v, want nothing", got)
	}
}

// A project the extension cannot attribute keys the whole file alone, from
// the one call that answers every other project's share, and every answer of
// that call is recorded.
func TestAnUnattributedProjectKeysTheWholeFileAlone(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "root-file-share-keys", "an-unattributed-share-keys-the-whole-file")
	storeRoot := t.TempDir()
	root, raw := lockWorkspace(t, twoWorkspaces)
	want := map[string]string{
		"apps/web":      wantShare(t, twoWorkspaces, "apps/web"),
		"apps/unlisted": "",
		"packages/ui":   wantShare(t, twoWorkspaces, "packages/ui"),
	}
	first, log := helperResolver(t, storeRoot, root, "share", "impl-a")
	first.PrimeRootShares([]store.RootShareQuery{
		shareQuery(root, "apps/web"), shareQuery(root, "apps/unlisted"), shareQuery(root, "packages/ui"),
	})
	for _, project := range []string{"apps/web", "apps/unlisted", "packages/ui"} {
		if got := first.ShareRootFile(shareQuery(root, project), raw); got != want[project] {
			t.Fatalf("%s share = %q, want %q", project, got, want[project])
		}
	}
	if got := requests(t, log); !slices.Equal(got, []string{"apps/unlisted,apps/web,packages/ui"}) {
		t.Fatalf("requests = %v, want one for every primed project", got)
	}
	second, log := helperResolver(t, storeRoot, root, "share", "impl-a")
	for project, share := range want {
		if got := second.ShareRootFile(shareQuery(root, project), raw); got != share {
			t.Fatalf("recorded %s share = %q, want %q", project, got, share)
		}
	}
	if got := requests(t, log); len(got) != 0 {
		t.Fatalf("a recorded answer asked %v, want nothing", got)
	}
}

// An answer gives each asked project its digest, or the whole file when it is
// unattributed as a whole or for that project; an answer that does not give
// exactly the asked projects, or gives a share no answer could give, is
// rejected.
func TestDecideReadsEachShareOfTheAskedProjects(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "root-file-share-keys", "an-unattributed-share-keys-the-whole-file")
	web, ui := wantShare(t, twoWorkspaces, "apps/web"), wantShare(t, twoWorkspaces, "packages/ui")
	asked := []string{"apps/web", "packages/ui"}
	cases := map[string]struct {
		answer wsproto.RootShareAnswer
		want   map[string]string
	}{
		"every share": {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: web}, {Project: "packages/ui", Digest: ui}}},
			want: map[string]string{"apps/web": web, "packages/ui": ui}},
		"a project unattributed": {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: web}, {Project: "packages/ui", Unattributed: "no workspace"}}},
			want: map[string]string{"apps/web": web, "packages/ui": ""}},
		"a project unattributed that carries a digest": {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: web, Unattributed: "no workspace"}, {Project: "packages/ui", Digest: ui}}},
			want: map[string]string{"apps/web": "", "packages/ui": ui}},
		"the file unattributed": {answer: wsproto.RootShareAnswer{Unattributed: "does not parse"},
			want: map[string]string{"apps/web": "", "packages/ui": ""}},
		"a project left out":     {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: web}}}},
		"a project shared twice": {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: web}, {Project: "apps/web", Digest: web}}}},
		"an unasked project":     {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: web}, {Project: "apps/docs", Digest: ui}, {Project: "packages/ui", Digest: ui}}}},
		"an extra share":         {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: web}, {Project: "packages/ui", Digest: ui}, {Project: "packages/ui", Digest: ui}}}},
		"a malformed digest":     {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web", Digest: "sha256:" + web}, {Project: "packages/ui", Digest: ui}}}},
		"no digest":              {answer: wsproto.RootShareAnswer{Shares: []wsproto.RootShare{{Project: "apps/web"}, {Project: "packages/ui", Digest: ui}}}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, _, ok := decide(tc.answer, asked)
			if ok != (tc.want != nil) || !maps.Equal(got, tc.want) {
				t.Fatalf("decide = %v, %t, want %v", got, ok, tc.want)
			}
		})
	}
}

// A file too large to send keys the whole file without preparing the
// extension's runtime or spawning it.
func TestAFileTooLargeToSendPreparesNothing(t *testing.T) {
	root := t.TempDir()
	lock := strings.Repeat("apps/web=react@19\n", wsproto.MaxProbeDocumentBytes/17)
	raw := writeLock(t, root, lock)
	log := filepath.Join(t.TempDir(), "requests")
	resolved := 0
	resolver := newResolver([]*extensionmodel.ExtensionDescription{lockExtension("impl-a")}, func(name string) provider {
		return &workspace.ExecProbeProvider{
			Extension: name,
			Resolve: func() (string, error) {
				resolved++
				return os.Args[0], nil
			},
			Dir:     root,
			Env:     append(os.Environ(), helperModeEnv+"=share", helperLogEnv+"="+log),
			Timeout: 30 * time.Second,
		}
	})
	if got := resolver.ShareRootFile(shareQuery(root, "apps/web"), raw); got != "" {
		t.Fatalf("share = %q, want the whole file", got)
	}
	if resolved != 0 || len(requests(t, log)) != 0 {
		t.Fatalf("a file too large to send resolved the runtime %d time(s) and asked %v", resolved, requests(t, log))
	}
}

// The resolver asks nothing about the root project, a file the extension does
// not list, or bytes the file no longer has, and keeps nothing for them.
func TestAShareIsAskedOnlyForAListedFileOfAProject(t *testing.T) {
	root, raw := lockWorkspace(t, twoWorkspaces)
	resolver, log := helperResolver(t, "", root, "share", "impl-a")
	for _, query := range []store.RootShareQuery{
		shareQuery(root, "."),
		shareQuery(root, "../outside"),
		{Extension: "@test/lock", Root: root, Path: "package-lock.json", Project: "apps/web"},
		{Extension: "@test/other", Root: root, Path: "bun.lock", Project: "apps/web"},
	} {
		if got := resolver.ShareRootFile(query, raw); got != "" {
			t.Fatalf("%+v answered %q, want the whole file", query, got)
		}
	}
	stale := sha256.Sum256([]byte("other bytes"))
	if got := resolver.ShareRootFile(shareQuery(root, "apps/web"), stale[:]); got != "" {
		t.Fatalf("stale bytes answered %q, want the whole file", got)
	}
	if got := requests(t, log); len(got) != 0 {
		t.Fatalf("requests = %v, want none", got)
	}
	var nilResolver *Resolver
	nilResolver.PrimeRootShares([]store.RootShareQuery{shareQuery(root, "apps/web")})
	if got := nilResolver.ShareRootFile(shareQuery(root, "apps/web"), raw); got != "" {
		t.Fatalf("a nil resolver answered %q", got)
	}
}

// Concurrent keys of several projects ask the extension once.
func TestConcurrentSharesAskOnce(t *testing.T) {
	root, raw := lockWorkspace(t, twoWorkspaces)
	resolver, log := helperResolver(t, "", root, "share", "impl-a")
	projects := []string{"apps/web", "packages/ui"}
	var queries []store.RootShareQuery
	for _, project := range projects {
		queries = append(queries, shareQuery(root, project))
	}
	resolver.PrimeRootShares(queries)
	var wg sync.WaitGroup
	for range 4 {
		for _, project := range projects {
			wg.Go(func() {
				if got := resolver.ShareRootFile(shareQuery(root, project), raw); got != wantShare(t, twoWorkspaces, project) {
					t.Errorf("%s share = %q", project, got)
				}
			})
		}
	}
	wg.Wait()
	if got := requests(t, log); len(got) != 1 {
		t.Fatalf("requests = %v, want one", got)
	}
}

// A record that does not answer exactly its key, or holds a value no answer
// gives, is not read.
func TestARecordIsReadOnlyWhenItHoldsAnAnswer(t *testing.T) {
	storeRoot := t.TempDir()
	root, raw := lockWorkspace(t, twoWorkspaces)
	ext := lockExtension("impl-a")
	kept := newRecords(storeRoot, root, map[string]*extensionmodel.ExtensionDescription{ext.Name: ext})
	key := fileKey{extension: ext.Name, path: "bun.lock", digest: hex.EncodeToString(raw)}
	path, recordKey, ok := kept.file(key)
	if !ok {
		t.Fatal("no record path")
	}
	share := wantShare(t, twoWorkspaces, "apps/web")
	for name, record := range map[string]shareRecord{
		"another key":    {Schema: recordSchema, Key: recordKey + "x", Shares: map[string]string{"apps/web": share}},
		"another schema": {Schema: recordSchema + 1, Key: recordKey, Shares: map[string]string{"apps/web": share}},
		"a bad digest":   {Schema: recordSchema, Key: recordKey, Shares: map[string]string{"apps/web": "ABC"}},
		"the root":       {Schema: recordSchema, Key: recordKey, Shares: map[string]string{".": share}},
		"no share":       {Schema: recordSchema, Key: recordKey},
	} {
		data, _ := json.Marshal(record)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := kept.read(key); ok {
			t.Fatalf("a record with %s was read", name)
		}
	}
	kept.write(key, map[string]string{"apps/web": share, "apps/unlisted": ""})
	got, ok := kept.read(key)
	if !ok || got["apps/web"] != share || got["apps/unlisted"] != "" || len(got) != 2 {
		t.Fatalf("recorded shares = %v, %v", got, ok)
	}
	var none *records
	if _, ok := none.read(key); ok {
		t.Fatal("nil records read a record")
	}
	none.write(key, got)
	noIdentity := newRecords(storeRoot, root, map[string]*extensionmodel.ExtensionDescription{})
	if _, _, ok := noIdentity.file(key); ok {
		t.Fatal("an extension with no implementation identity has a record path")
	}
}

// The projects the extension's probe watches a shared file for are asked
// about at once, whichever one a key asks first; the root, another file and
// another extension's projects are not.
func TestAWatchedProjectIsAskedWithTheFirst(t *testing.T) {
	root, raw := lockWorkspace(t, twoWorkspaces)
	resolver, log := helperResolver(t, "", root, "share", "impl-a")
	resolver.Watch([]wsproto.ProbeResult{
		{Version: 1, Extension: "@test/lock", Projects: []wsproto.ProbeProject{
			{Path: ".", WatchedFiles: []string{"bun.lock"}},
			{Path: "apps/web", WatchedFiles: []string{"package.json", "bun.lock"}},
			{Path: "apps/docs", WatchedFiles: []string{"package.json"}},
			{Path: "packages/ui", WatchedFiles: []string{"bun.lock"}},
		}},
		{Version: 1, Extension: "@test/other", Projects: []wsproto.ProbeProject{
			{Path: "apps/go", WatchedFiles: []string{"bun.lock"}},
		}},
	})
	if got := resolver.ShareRootFile(shareQuery(root, "packages/ui"), raw); got != wantShare(t, twoWorkspaces, "packages/ui") {
		t.Fatalf("ui share = %q", got)
	}
	if got := resolver.ShareRootFile(shareQuery(root, "apps/web"), raw); got != wantShare(t, twoWorkspaces, "apps/web") {
		t.Fatalf("web share = %q", got)
	}
	if got := requests(t, log); !slices.Equal(got, []string{"apps/web,packages/ui"}) {
		t.Fatalf("requests = %v, want one for both watched projects", got)
	}
	var nilResolver *Resolver
	nilResolver.Watch(nil)
}

// --impacted reads the shares of bytes it holds, such as a root file at the
// diff base, through the same answers and records as the keys: one call asks
// every project for those bytes, a project the extension cannot digest comes
// with its reason, and the key that later reads the same bytes in the tree
// spawns nothing.
func TestRootFileSharesAnswerBytesTheTreeDoesNotHold(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-root-file-change-selects-only-the-projects-whose-share-moved")
	root := t.TempDir()
	resolver, log := helperResolver(t, t.TempDir(), root, "share", "impl-a")
	base := []byte(twoWorkspaces)
	shares, err := resolver.RootFileShares("@test/lock", "bun.lock", base, []string{"apps/admin", "apps/web", "packages/ui"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := shares["apps/web"].Digest, wantShare(t, twoWorkspaces, "apps/web"); got != want {
		t.Errorf("apps/web share = %q, want %q", got, want)
	}
	if got := shares["apps/admin"]; got.Digest != "" || got.Reason != "no workspace at apps/admin" {
		t.Errorf("apps/admin share = %+v, want the whole file with the extension's reason", got)
	}
	if got := requests(t, log); !slices.Equal(got, []string{"apps/admin,apps/web,packages/ui"}) {
		t.Fatalf("requests = %v, want one for every project", got)
	}
	raw := writeLock(t, root, twoWorkspaces)
	if got, want := resolver.ShareRootFile(shareQuery(root, "packages/ui"), raw), wantShare(t, twoWorkspaces, "packages/ui"); got != want {
		t.Errorf("key share = %q, want %q", got, want)
	}
	if again, err := resolver.RootFileShares("@test/lock", "bun.lock", base, []string{"apps/web"}); err != nil || !maps.Equal(map[string]workspace.RootShare{"apps/web": shares["apps/web"]}, again) {
		t.Errorf("second read = %v, %v", again, err)
	}
	if got := requests(t, log); len(got) != 1 {
		t.Errorf("requests = %v, want the first alone", got)
	}
	if _, err := resolver.RootFileShares("@test/lock", "yarn.lock", base, []string{"apps/web"}); err == nil {
		t.Error("a file the extension does not list was answered")
	}
}

// A call that fails answers the error for those bytes for the rest of the
// process, and asks once.
func TestRootFileSharesFailWithTheCall(t *testing.T) {
	spectest.Proves(t, "cli/workspace-discovery-selection", "impacted-root-file-comparison",
		"a-project-without-a-share-on-either-side-is-selected-and-the-run-says-why")
	resolver, log := helperResolver(t, "", t.TempDir(), "fail", "impl-a")
	for range 2 {
		if _, err := resolver.RootFileShares("@test/lock", "bun.lock", []byte(twoWorkspaces), []string{"apps/web"}); err == nil {
			t.Fatal("a failed call answered shares")
		}
	}
	if got := requests(t, log); len(got) > 1 {
		t.Errorf("requests = %v, want at most one", got)
	}
}
