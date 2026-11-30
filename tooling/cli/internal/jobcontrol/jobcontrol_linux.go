//go:build linux && (amd64 || arm64)

package jobcontrol

import (
	"sync"
	"syscall"
	"unsafe"
)

// sigaction is the kernel's struct sigaction on linux/amd64 and linux/arm64.
type sigaction struct {
	handler  uintptr
	flags    uint64
	restorer uintptr
	mask     uint64
}

// sigIgn is SIG_IGN.
const sigIgn = 1

// stopSignals are the job-control signals the kernel sends a process that
// uses its controlling terminal from a background process group.
var stopSignals = [...]syscall.Signal{syscall.SIGTTOU, syscall.SIGTTIN}

// startsInTheBackground counts the starts of jobs that are not interactive
// in progress, and keeps the dispositions they replaced. jobStarts orders them
// against the start of an interactive job, which must not inherit the
// ignored signals.
var (
	jobStarts             sync.RWMutex
	startsInTheBackground struct {
		sync.Mutex
		n   int
		old [len(stopSignals)]sigaction
	}
)

// StartInTheBackground runs start, which starts a job that is not
// interactive or a workspace hook, with SIGTTOU and SIGTTIN ignored in it.
// Such a job runs in a process group of its own, in the background of the
// run's terminal, where the kernel stops a process that sets the terminal's
// attributes, or writes to it under tostop, with SIGTTOU, and one that reads
// it with SIGTTIN. Nothing would resume it, and the run would wait for good.
// With the signals ignored, the kernel lets the job set the attributes and
// write, and a read fails with EIO: the job ends and the run reports it.
//
// A child inherits the dispositions of the process that forks it, and an
// ignored signal stays ignored across exec and through a shell, which resets
// a blocked one. A disposition belongs to the whole process: this process
// ignores the signals while a job that is not interactive starts, so another
// process it starts meanwhile (a provider, git) inherits them too, in the
// background as well. The Go runtime handles neither signal, so their
// disposition is this process's to set. An interactive job starts with
// StartInTheForeground and never inherits them. A process of the job may
// restore them, as Node and Bun do for the processes they spawn: the watch of
// stop_linux.go then lets the caller end it and say why.
func StartInTheBackground(start func() error) error {
	jobStarts.RLock()
	defer jobStarts.RUnlock()
	ignoreStopSignals()
	defer restoreStopSignals()
	return start()
}

// StartInTheForeground runs start, which starts an interactive job, while no
// job that is not interactive starts: the interactive job inherits this
// process's own dispositions, and takes the terminal's foreground with it.
func StartInTheForeground(start func() error) error {
	jobStarts.Lock()
	defer jobStarts.Unlock()
	return start()
}

func ignoreStopSignals() {
	s := &startsInTheBackground
	s.Lock()
	defer s.Unlock()
	s.n++
	if s.n > 1 {
		return
	}
	ignore := sigaction{handler: sigIgn}
	for i, sig := range stopSignals {
		if setSigaction(sig, &ignore, &s.old[i]) != nil {
			// The signal keeps its disposition: the job starts as before.
			s.old[i] = sigaction{handler: ^uintptr(0)}
		}
	}
}

func restoreStopSignals() {
	s := &startsInTheBackground
	s.Lock()
	defer s.Unlock()
	s.n--
	if s.n > 0 {
		return
	}
	for i, sig := range stopSignals {
		if s.old[i].handler != ^uintptr(0) {
			_ = setSigaction(sig, &s.old[i], nil)
		}
	}
}

func setSigaction(sig syscall.Signal, act, old *sigaction) error {
	_, _, errno := syscall.RawSyscall6(syscall.SYS_RT_SIGACTION, uintptr(sig),
		uintptr(unsafe.Pointer(act)), uintptr(unsafe.Pointer(old)), unsafe.Sizeof(act.mask), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
