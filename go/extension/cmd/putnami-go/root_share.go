package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/sdk/extension/rootshare"
)

// The Go answer to the reserved root-share call: the digest of the part each
// project reads of go.work and of putnami.workspace.json, the files the
// manifest lists in workspace.rootShares. Core keys a task on its project's
// share, and --impacted selects a project when its share moved.

// goWorkFile is the workspace file of the go command.
const goWorkFile = "go.work"

// handleRootShare answers core's reserved root-share call, and reports
// handled=false for every other argv.
func handleRootShare(args []string, stdin io.Reader, stdout io.Writer) (bool, error) {
	return rootshare.Serve(args, stdin, stdout, goRootSharers)
}

// goRootSharers name the sharer of each root file the manifest lists in
// workspace.rootShares.
var goRootSharers = map[string]rootshare.Sharer{
	goWorkFile:            shareGoWork,
	goWorkspaceConfigFile: rootshare.WorkspaceDocument(goExtensionName),
}

// goWorkSettings renders what of a go.work applies to every module: the go
// version, the toolchain, the godebug settings and the replaces.
func goWorkSettings(work *modfile.WorkFile) string {
	var settings string
	if work.Go != nil {
		settings += "go " + work.Go.Version + "\n"
	}
	if work.Toolchain != nil {
		settings += "toolchain " + work.Toolchain.Name + "\n"
	}
	for _, debug := range work.Godebug {
		settings += "godebug " + debug.Key + "=" + debug.Value + "\n"
	}
	for _, replace := range work.Replace {
		settings += fmt.Sprintf("replace %s %s => %s %s\n", replace.Old.Path, replace.Old.Version, replace.New.Path, replace.New.Version)
	}
	return settings
}

// goWorkShareTag opens every go.work share digest, so a change of what a
// share covers is a new tag rather than a silent collision.
const goWorkShareTag = "go.work/share/v1"

// shareGoWork digests, for each asked module, the part of go.work it builds
// with: what applies to every module (the go version, the toolchain, the
// godebug settings, the replaces and the use entries of modules outside the
// workspace root, which no project carries) and the module's own use entry,
// or its absence. A workspace module a module imports reaches its key through
// the module's go.mod, which the key holds: workspace sync writes there a
// relative replace for every workspace module its import graph reaches. So a
// use added for a module it does not depend on keeps its share, and comments
// and layout keep every share. A go.work that does not parse, or that uses one
// directory twice, or whose use spells a backslash, which the go command reads
// as a separator on Windows alone, is unattributed: core keys every asked
// module on the whole file. A share reads paths the same way on every host.
func shareGoWork(share rootshare.Share) wsproto.RootShareAnswer {
	work, err := modfile.ParseWork(goWorkFile, share.Content, nil)
	if err != nil {
		return rootshare.UnattributedShare(share, "go.work does not parse: %v", err)
	}
	uses := map[string]bool{}
	var outside []string
	for _, use := range work.Use {
		if strings.Contains(use.Path, "\\") {
			return rootshare.UnattributedShare(share, "go.work uses %s, which the go command reads differently by host", use.Path)
		}
		dir, inside := goWorkUseDir(use.Path)
		if !inside {
			outside = append(outside, dir)
			continue
		}
		if uses[dir] {
			return rootshare.UnattributedShare(share, "go.work uses %s twice", dir)
		}
		uses[dir] = true
	}
	slices.Sort(outside)
	common := goWorkSettings(work)
	for _, dir := range outside {
		common += "use " + dir + "\n"
	}
	answer := wsproto.RootShareAnswer{Path: share.Path}
	for _, project := range share.Projects {
		digest := sha256.New()
		writeGoWorkShareField(digest, goWorkShareTag)
		writeGoWorkShareField(digest, common)
		if uses[project] {
			writeGoWorkShareField(digest, "use "+project)
		} else {
			writeGoWorkShareField(digest, "unused")
		}
		answer.Shares = append(answer.Shares, wsproto.RootShare{Project: project, Digest: hex.EncodeToString(digest.Sum(nil))})
	}
	return answer
}

// goWorkUseDir cleans a slash use path and reports whether it names a directory under the workspace root,
// rather than an absolute path, a volume or a path that climbs out of it.
func goWorkUseDir(use string) (string, bool) {
	dir := path.Clean(use)
	if path.IsAbs(dir) || (len(dir) >= 2 && dir[1] == ':') || dir == ".." || strings.HasPrefix(dir, "../") {
		return dir, false
	}
	return dir, true
}

// writeGoWorkShareField writes one length-prefixed field of a share digest,
// so no two field sequences write the same bytes. A hash never fails a write.
func writeGoWorkShareField(w io.Writer, field string) {
	_, _ = w.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
	_, _ = io.WriteString(w, field)
}
