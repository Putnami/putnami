package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/typescript/extension/internal/bunlock"
)

// bunMigrateTimeout bounds one `bun pm migrate`, which installs nothing but
// may read a package manifest from a registry the member's .npmrc names.
const bunMigrateTimeout = 2 * time.Minute

// lockSeedListLimit is how many packages a warning names before it counts the
// rest.
const lockSeedListLimit = 40

// lockSeedCompanions are the files beside a project's lockfile that Bun's
// migration reads: the Yarn 2 configuration, and the pnpm workspace file
// that holds a pnpm project's catalogs and settings.
var lockSeedCompanions = []string{yarnBerryConfig, "pnpm-workspace.yaml", ".npmrc"}

// seedBunLockFromMembers carries, into the workspace's bun.lock, the resolved
// versions of each TypeScript member that brings its own pnpm, npm or Yarn
// lockfile and that the bun.lock does not list yet, so that moving a project
// into the workspace changes no version its lockfile resolved. Bun migrates
// the member's lockfile on its own, in a scratch directory, and the migrated
// packages join the workspace lock: at the top level where the workspace
// resolves them the same way or not at all, under the member's package name
// otherwise. The foreign packages the migration did not carry are listed by
// name and version.
//
// A member that cannot be migrated is reported and left to `bun install`,
// which resolves it from its package.json ranges, as without a seed. Once the
// bun.lock lists a member, its lockfile is never read again: delete the
// member's workspace entry from bun.lock to seed it anew, or its lockfile to
// resolve it afresh. A workspace with a binary bun.lockb gets no seed.
func seedBunLockFromMembers(ctx *pctx.Context, emit *jsonl.Emitter, bunBin string) error {
	root := ctx.WorkspaceRoot
	members := typeScriptMembers(root, ctx.WorkspaceProjects)
	if len(members) == 0 {
		return nil
	}
	lockPath := filepath.Join(root, bunlock.File)
	before, err := os.ReadFile(lockPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		before = nil
	case err != nil:
		return fmt.Errorf("read %s: %w", bunlock.File, err)
	}
	if before == nil && isRegularFile(filepath.Join(root, bunlock.BinaryBunLock)) {
		return nil
	}
	workspace := bunlock.New()
	if before != nil {
		if workspace, err = bunlock.Parse(before); err != nil {
			return err
		}
	}
	if _, ok := workspace.Workspaces[""]; !ok {
		rootEntry, err := rootWorkspaceEntry(root)
		if err != nil {
			return err
		}
		workspace.Workspaces[""] = rootEntry
		workspace.WorkspaceOrder = append([]string{""}, workspace.WorkspaceOrder...)
	}

	seeded := false
	for _, member := range members {
		if _, listed := workspace.Workspaces[member.Path]; listed {
			continue
		}
		lockfile := memberForeignLockfile(root, member.Path)
		if lockfile == "" {
			continue
		}
		if seedMember(emit, bunBin, root, member.Path, lockfile, workspace) {
			seeded = true
		}
	}
	if !seeded {
		return nil
	}
	after, err := workspace.Format()
	if err != nil {
		return err
	}
	if bytes.Equal(before, after) {
		return nil
	}
	return writeFileAtomic(lockPath, after)
}

// writeFileAtomic writes data to a file beside path, then renames it over
// path, so an interrupted install leaves the previous bun.lock whole. A
// symbolic link is written through to its target, and an existing file keeps
// its mode.
func writeFileAtomic(path string, data []byte) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// rootWorkspaceEntry is the root entry of a new bun.lock: the root
// package.json's name alone. Its dependency maps stay out, so that bun install
// resolves them as new dependencies instead of refusing a lock that lists them
// without their packages.
func rootWorkspaceEntry(root string) (json.RawMessage, error) {
	data, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		return nil, fmt.Errorf("read package.json: %w", err)
	}
	var pkg struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, fmt.Errorf("parse package.json: %w", err)
	}
	entry := map[string]string{}
	if pkg.Name != "" {
		entry["name"] = pkg.Name
	}
	return json.Marshal(entry)
}

// memberForeignLockfile returns the base name of the pnpm, npm or Yarn
// lockfile in the member's directory, "" when it holds none.
func memberForeignLockfile(root, memberPath string) string {
	dir := filepath.Join(root, filepath.FromSlash(memberPath))
	for _, name := range bunlock.ForeignLockfiles {
		if isRegularFile(filepath.Join(dir, name)) {
			return name
		}
	}
	return ""
}

// seedMember migrates the member's lockfile with Bun and merges it into
// workspace. It reports false, after a warning, when the member cannot be
// seeded.
func seedMember(emit *jsonl.Emitter, bunBin, root, memberPath, lockfile string, workspace *bunlock.Lock) bool {
	source := memberPath + "/" + lockfile
	warn := func(reason string) bool {
		emit.Log("warn", fmt.Sprintf("%s: %s; bun install resolves %s from the ranges of its package.json", source, reason, memberPath))
		return false
	}
	dir := filepath.Join(root, filepath.FromSlash(memberPath))
	foreignData, err := os.ReadFile(filepath.Join(dir, lockfile))
	if err != nil {
		return warn("cannot be read: " + err.Error())
	}
	foreign, err := bunlock.ForeignPackages(lockfile, foreignData)
	if err != nil {
		return warn(err.Error())
	}
	project, err := migrateMemberLock(bunBin, dir, lockfile)
	if err != nil {
		return warn(err.Error())
	}
	carriedFields := map[string]bool{"lockfileVersion": true, "configVersion": true}
	var dropped []string
	for _, field := range project.Fields {
		if !carriedFields[field.Key] {
			dropped = append(dropped, field.Key)
		}
	}
	if len(workspace.Fields) == 0 {
		for _, field := range project.Fields {
			if carriedFields[field.Key] {
				workspace.Fields = append(workspace.Fields, field)
			}
		}
	}
	unplaced, err := bunlock.Merge(workspace, project, memberPath)
	if errors.Is(err, bunlock.ErrNotStandalone) {
		return warn("it describes a workspace of its own, which bun.lock cannot carry as one member")
	}
	if err != nil {
		return warn(err.Error())
	}

	emit.Log("info", fmt.Sprintf("%s: bun.lock takes the %d packages it resolves", source, len(project.Packages)))
	if unmapped := bunlock.Unmapped(foreign, project); len(unmapped) > 0 {
		names := make([]string, len(unmapped))
		for i, pkg := range unmapped {
			names[i] = pkg.String()
		}
		emit.Log("warn", fmt.Sprintf("%s: %d packages are not carried into bun.lock, and bun install resolves them from their ranges: %s", source, len(names), listLimited(names)))
	}
	if len(unplaced) > 0 {
		emit.Log("warn", fmt.Sprintf("%s: %d packages resolve a dependency to another version in the workspace: %s", source, len(unplaced), listLimited(unplaced)))
	}
	if len(dropped) > 0 {
		emit.Log("warn", fmt.Sprintf("%s: its %s apply to the whole workspace and are not carried; declare them in the root package.json", source, strings.Join(dropped, ", ")))
	}
	return true
}

// migrateMemberLock copies the member's package.json, its lockfile and the
// files the migration reads into a scratch directory, runs `bun pm migrate`
// there, and returns the bun.lock it writes.
func migrateMemberLock(bunBin, dir, lockfile string) (*bunlock.Lock, error) {
	scratch, err := os.MkdirTemp("", "putnami-lock-seed-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	for _, name := range append([]string{"package.json", lockfile}, lockSeedCompanions...) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) && name != "package.json" && name != lockfile {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		if err := os.WriteFile(filepath.Join(scratch, name), data, 0o644); err != nil {
			return nil, err
		}
	}
	if err := bunMigrateFunc(bunBin, scratch); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(scratch, bunlock.File))
	if err != nil {
		return nil, fmt.Errorf("bun pm migrate wrote no %s: %w", bunlock.File, err)
	}
	return bunlock.Parse(data)
}

// bunMigrateFunc runs `bun pm migrate` in dir. Tests replace it.
var bunMigrateFunc = func(bunBin, dir string) error {
	result, err := runBunWithin(context.Background(), "bun pm migrate", bunBin, []string{"pm", "migrate"}, dir, bunMigrateTimeout)
	if err != nil {
		return err
	}
	if !result.Success {
		return fmt.Errorf("bun pm migrate failed: %s", managerFailureOutput(result))
	}
	return nil
}

// listLimited joins the first lockSeedListLimit items and counts the rest.
func listLimited(items []string) string {
	if len(items) <= lockSeedListLimit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:lockSeedListLimit], ", "), len(items)-lockSeedListLimit)
}
