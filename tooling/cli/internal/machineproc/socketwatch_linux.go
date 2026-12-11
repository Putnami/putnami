package machineproc

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// socketWatchMask is what changes the supervisor's directory reports to its
// socket watch: an entry removed, moved out or in, created, and the
// directory's own removal or move.
const socketWatchMask = unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO | unix.IN_CREATE |
	unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_ONLYDIR | unix.IN_DONT_FOLLOW

// watchSocket calls check after each change of dir's entries, until dir is
// gone: the supervisor stops at once when its socket is removed or
// replaced, rather than at its next idle check. A watch that cannot start
// leaves that idle check alone to notice it.
func watchSocket(dir string, check func()) {
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return
	}
	if _, err := unix.InotifyAddWatch(fd, dir, socketWatchMask); err != nil {
		_ = unix.Close(fd)
		return
	}
	// A non-blocking descriptor in an os.File reads through the runtime's
	// poller, so the reader holds no thread while it waits.
	f := os.NewFile(uintptr(fd), "machine-socket-watch")
	go func() {
		defer f.Close() //nolint:errcheck // a watch
		buf := make([]byte, 4096)
		for {
			n, err := f.Read(buf)
			if err != nil || n == 0 {
				check()
				return
			}
			check()
			if gone(buf[:n]) {
				return
			}
		}
	}()
}

// gone reports whether events hold the watched directory's end: its removal,
// its move, or the watch's removal.
func gone(events []byte) bool {
	for off := 0; off+unix.SizeofInotifyEvent <= len(events); {
		ev := (*unix.InotifyEvent)(unsafe.Pointer(&events[off])) //nolint:gosec // the kernel's event layout
		if ev.Mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF|unix.IN_IGNORED) != 0 {
			return true
		}
		off += unix.SizeofInotifyEvent + int(ev.Len)
	}
	return false
}
