package pkg

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// copyTree copies the tree at src to dst, which must not exist yet. It is the
// copy `cp -R src dst` makes, in Go, so packaging needs no external program on
// any OS:
//   - a directory or a regular file gets the permission bits of its source,
//     less the process umask,
//   - a symbolic link is copied as a link and never followed, src included,
//   - any other file type fails the copy.
//
// A source directory without owner permissions is still filled, as cp fills
// it: each directory is created with every owner permission and receives its
// own bits after its content is copied.
func copyTree(src, dst string) error {
	return copyTreeSkipping(src, dst, nil)
}

// copyTreeSkipping is copyTree without the entries skip names: a skipped
// directory is not entered. skip receives the slash-separated path under src.
func copyTreeSkipping(src, dst string, skip func(relSlash string, entry fs.DirEntry) bool) error {
	type directory struct {
		path string // slash-separated, under the destination root
		perm fs.FileMode
	}
	var directories []directory
	// src itself is never followed, as cp -R does not follow it: a link there
	// is copied as a link, while a directory is opened as a root so that the
	// walk below cannot be redirected out of it.
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if srcInfo.Mode()&fs.ModeSymlink != 0 {
		link, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(link, dst)
	}
	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer func() { _ = srcRoot.Close() }()
	// dstRoot is opened over dst once the walk has created it, as the first
	// entry the walk visits is the source directory itself.
	var dstRoot *os.Root
	defer func() {
		if dstRoot != nil {
			_ = dstRoot.Close()
		}
	}()
	err = fs.WalkDir(srcRoot.FS(), ".", func(relSlash string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if skip != nil && relSlash != "." && skip(relSlash, entry) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		path := src
		if relSlash != "." {
			path = filepath.Join(src, filepath.FromSlash(relSlash))
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch mode := info.Mode(); {
		case mode&fs.ModeSymlink != 0:
			link, err := srcRoot.Readlink(relSlash)
			if err != nil {
				return err
			}
			return dstRoot.Symlink(link, relSlash)
		case mode.IsDir():
			// Mkdir applies the umask. The owner bits the source lacks are
			// removed once the directory is filled.
			var created fs.FileInfo
			if relSlash == "." {
				if err := os.Mkdir(dst, mode.Perm()|0o700); err != nil {
					return err
				}
				if dstRoot, err = os.OpenRoot(dst); err != nil {
					return err
				}
			} else if err := dstRoot.Mkdir(relSlash, mode.Perm()|0o700); err != nil {
				return err
			}
			created, err = dstRoot.Lstat(relSlash)
			if err != nil {
				return err
			}
			directories = append(directories, directory{path: relSlash, perm: created.Mode().Perm() & (mode.Perm() | 0o077)})
			return nil
		case mode.IsRegular():
			return copyRegularFile(srcRoot, dstRoot, relSlash, mode.Perm())
		default:
			return fmt.Errorf("copy %s: unsupported file type %s", path, mode.Type())
		}
	})
	if err != nil {
		return err
	}
	for i := len(directories) - 1; i >= 0; i-- {
		if err := dstRoot.Chmod(directories[i].path, directories[i].perm); err != nil {
			return err
		}
	}
	return nil
}

// copyRegularFile creates rel, which must not exist, under dstRoot with perm
// less the process umask, and copies the bytes of rel under srcRoot into it.
func copyRegularFile(srcRoot, dstRoot *os.Root, rel string, perm fs.FileMode) (err error) {
	in, err := srcRoot.Open(rel)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	out, err := dstRoot.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}
