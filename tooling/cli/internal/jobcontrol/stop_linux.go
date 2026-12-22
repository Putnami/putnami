//go:build linux

package jobcontrol

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// pollInterval is how often the watch looks for a process that job control
// stopped. A process counts as stopped when two looks in a row
// find it so.
var pollInterval = time.Second

// Stopped is a process that job control stopped in the background of its
// terminal.
type Stopped struct {
	PID     int
	Command string
	// Signal is SIGTTOU, SIGTTIN, or both names when neither the kernel nor
	// the call the process stopped in tells.
	Signal string
}

// stopWatch is the watch of one process group.
type stopWatch struct {
	report  func(Stopped)
	stopped map[int]bool // the members the last look found stopped
}

// stopWatches holds the watched groups, by id. One goroutine looks at every
// process for all of them while one is watched.
var stopWatches struct {
	sync.Mutex
	groups  map[int]*stopWatch
	looking bool
}

// WatchStops watches the process group id, the tree of a job that is not
// interactive or of a workspace hook, until the returned function is called.
// When a member stays stopped in the background of its controlling terminal
// across two looks, it calls report once, from the watch's goroutine, and stops
// watching. A job started with the job-control signals ignored is never
// stopped this way, but a process it starts may restore them: Node and Bun
// reset every signal of the processes they spawn.
func WatchStops(id int, report func(Stopped)) (unwatch func()) {
	// Without a controlling terminal, as in CI, no process of the group can be
	// in the background of one.
	if id <= 0 || !hasControllingTerminal() {
		return func() {}
	}
	w := &stopWatch{report: report}
	stopWatches.Lock()
	if stopWatches.groups == nil {
		stopWatches.groups = map[int]*stopWatch{}
	}
	stopWatches.groups[id] = w
	if !stopWatches.looking {
		stopWatches.looking = true
		go lookForStoppedJobs()
	}
	stopWatches.Unlock()
	return func() {
		stopWatches.Lock()
		if stopWatches.groups[id] == w {
			delete(stopWatches.groups, id)
		}
		stopWatches.Unlock()
	}
}

func lookForStoppedJobs() {
	for {
		time.Sleep(pollInterval)
		stopWatches.Lock()
		if len(stopWatches.groups) == 0 {
			stopWatches.looking = false
			stopWatches.Unlock()
			return
		}
		stopWatches.Unlock()

		found := stoppedInTheBackground()

		stopWatches.Lock()
		var reports []func()
		for id, w := range stopWatches.groups {
			now := found[id]
			for _, p := range now {
				if w.stopped[p.PID] {
					delete(stopWatches.groups, id)
					report, p := w.report, p
					p.Signal = stopSignal(p.PID)
					reports = append(reports, func() { report(p) })
					break
				}
			}
			w.stopped = map[int]bool{}
			for _, p := range now {
				w.stopped[p.PID] = true
			}
		}
		stopWatches.Unlock()
		for _, report := range reports {
			report()
		}
	}
}

// hasControllingTerminal reports whether this process has a controlling
// terminal, which its jobs and hooks share. A worker takes one for each run.
func hasControllingTerminal() bool {
	data, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return true
	}
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return true
	}
	fields := bytes.Fields(data[end+1:])
	return len(fields) < 5 || string(fields[4]) != "0"
}

// stoppedInTheBackground returns, by process group, the processes stopped in
// the background of their controlling terminal: state T, a terminal, and a
// foreground group of that terminal that is not theirs.
func stoppedInTheBackground() map[int][]Stopped {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	found := map[int][]Stopped{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}
		open, end := bytes.IndexByte(data, '('), bytes.LastIndexByte(data, ')')
		if open < 0 || end < open {
			continue
		}
		// After the command: state ppid pgrp session tty_nr tpgid …
		fields := bytes.Fields(data[end+1:])
		if len(fields) < 6 || string(fields[0]) != "T" {
			continue
		}
		pgrp, _ := strconv.Atoi(string(fields[2]))
		tty, _ := strconv.Atoi(string(fields[4]))
		tpgid, _ := strconv.Atoi(string(fields[5]))
		if tty == 0 || tpgid <= 0 || tpgid == pgrp {
			continue
		}
		found[pgrp] = append(found[pgrp], Stopped{PID: pid, Command: string(data[open+1 : end])})
	}
	return found
}

// stopSignal names the signal that stopped pid: the one the kernel reports
// (reportedStopSignal), else the one its threads' calls tell
// (threadsStopSignal).
func stopSignal(pid int) string {
	switch reportedStopSignal("/proc/" + strconv.Itoa(pid)) {
	case syscall.SIGTTOU:
		return "SIGTTOU"
	case syscall.SIGTTIN:
		return "SIGTTIN"
	}
	return threadsStopSignal(pid)
}

// reportedStopSignal returns the signal that stopped the process at dir, from
// the exit_code of its stat, which Linux sets for a stopped process since
// 5.17, or 0 where the kernel does not report it or a parent that waits for
// stopped children took it.
func reportedStopSignal(dir string) syscall.Signal {
	data, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return 0
	}
	// After the command: state, field 3 of proc_pid_stat(5), to exit_code,
	// field 52.
	fields := bytes.Fields(data[bytes.LastIndexByte(data, ')')+1:])
	if len(fields) < 50 {
		return 0
	}
	code, err := strconv.Atoi(string(fields[49]))
	if err != nil {
		return 0
	}
	return syscall.Signal(code)
}

// threadsStopSignal names the signal that stopped pid from the call one of its
// threads stopped in: a read of its terminal is stopped by SIGTTIN, a write or
// a change of its settings by SIGTTOU. Job control stops every thread of the
// process, and the call that used the terminal may be any thread's: a Go or
// Node process makes it from whichever thread runs the code at that moment,
// so the threads are read in turn, the process's main thread first. It
// can be that none is in that call: when another thread takes the signal, the
// one that used the terminal starts its call again, and can be stopped just
// before it.
func threadsStopSignal(pid int) string {
	dir := "/proc/" + strconv.Itoa(pid)
	terminal, ok := controllingTerminal(dir)
	if !ok {
		return "SIGTTOU or SIGTTIN"
	}
	threads := []string{strconv.Itoa(pid)}
	if entries, err := os.ReadDir(dir + "/task"); err == nil {
		for _, entry := range entries {
			if entry.Name() != threads[0] {
				threads = append(threads, entry.Name())
			}
		}
	}
	for _, tid := range threads {
		if signal := terminalCallSignal(dir, tid, terminal); signal != "" {
			return signal
		}
	}
	return "SIGTTOU or SIGTTIN"
}

// device is a device number, split into its major and minor numbers.
type device struct{ major, minor uint32 }

// processTerminal is /dev/tty, which names the controlling terminal of the
// process that opens it.
var processTerminal = device{5, 0}

// controllingTerminal returns the controlling terminal of the process at dir,
// from the tty_nr of its stat.
func controllingTerminal(dir string) (device, bool) {
	data, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return device{}, false
	}
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return device{}, false
	}
	// After the command: state ppid pgrp session tty_nr …
	fields := bytes.Fields(data[end+1:])
	if len(fields) < 5 {
		return device{}, false
	}
	nr, err := strconv.ParseUint(string(fields[4]), 10, 32)
	if err != nil || nr == 0 {
		return device{}, false
	}
	// The kernel's encoding: minor bits 0-7, major bits 8-19, the rest of the
	// minor bits 20-31.
	return device{major: uint32(nr >> 8 & 0xfff), minor: uint32(nr&0xff | nr>>12&0xfff00)}, true
}

// terminalCallSignal returns the signal that stops the call thread tid of the
// process at dir is in, when that call reads, writes or controls terminal,
// the process's controlling terminal, directly or through /dev/tty, and ""
// otherwise: another thread may be in a read or a write of a pipe, a file or
// another terminal, which job control does not stop.
func terminalCallSignal(dir, tid string, terminal device) string {
	data, err := os.ReadFile(dir + "/task/" + tid + "/syscall")
	if err != nil {
		return ""
	}
	// The call's number, then its arguments in hexadecimal: the first is the
	// file descriptor of each call below.
	fields := bytes.Fields(data)
	if len(fields) < 2 {
		return ""
	}
	var signal string
	switch nr, _ := strconv.Atoi(string(fields[0])); nr {
	case syscall.SYS_READ, syscall.SYS_READV, syscall.SYS_PREAD64, syscall.SYS_PREADV:
		signal = "SIGTTIN"
	case syscall.SYS_WRITE, syscall.SYS_WRITEV, syscall.SYS_PWRITE64, syscall.SYS_PWRITEV, syscall.SYS_IOCTL:
		signal = "SIGTTOU"
	default:
		return ""
	}
	fd, err := strconv.ParseUint(strings.TrimPrefix(string(fields[1]), "0x"), 16, 31)
	if err != nil {
		return ""
	}
	var st syscall.Stat_t
	if err := syscall.Stat(dir+"/fd/"+strconv.FormatUint(fd, 10), &st); err != nil ||
		st.Mode&syscall.S_IFMT != syscall.S_IFCHR {
		return ""
	}
	used := device{major: unix.Major(st.Rdev), minor: unix.Minor(st.Rdev)}
	if used != terminal && used != processTerminal {
		return ""
	}
	return signal
}

// EndGroup asks every process of the group id to exit, and continues
// the stopped ones so that they receive the request.
func EndGroup(id int) {
	if id <= 0 {
		return
	}
	_ = syscall.Kill(-id, syscall.SIGTERM)
	_ = syscall.Kill(-id, syscall.SIGCONT)
}
