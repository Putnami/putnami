//go:build linux

package scheduler

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// jobStopPollInterval is how often the watch looks for a job's process that
// job control stopped. A process counts as stopped when two looks in a row
// find it so.
var jobStopPollInterval = time.Second

// stoppedProcess is a process of a job that job control stopped in the
// background of its terminal.
type stoppedProcess struct {
	PID     int
	Command string
	// Signal is SIGTTOU, SIGTTIN, or both names when the call the process
	// stopped in does not tell.
	Signal string
}

// message is what the run reports for a job that one of its processes,
// stopped by job control, would have held for good.
func (p stoppedProcess) message() string {
	return fmt.Sprintf("job control stopped process %d (%s) with %s: it used the run's terminal from the background, "+
		"where nothing would resume it, so the job was ended. Keep the command from using the terminal: "+
		"redirect its standard input from /dev/null and leave the terminal's settings alone.",
		p.PID, p.Command, p.Signal)
}

// stopWatch is the watch of one job's process group.
type stopWatch struct {
	report  func(stoppedProcess)
	stopped map[int]bool // the members the last look found stopped
}

// stopWatches holds the watched groups, by id. One goroutine looks at every
// process for all of them while one is watched.
var stopWatches struct {
	sync.Mutex
	groups  map[int]*stopWatch
	looking bool
}

// watchJobControlStops watches the process group id, the tree of a job that
// is not interactive, until the returned function is called. When a member
// stays stopped in the background of its controlling terminal across two
// looks, it calls report once, from the watch's goroutine, and stops
// watching. A job started with the job-control signals ignored is never
// stopped this way, but a process it starts may restore them: Node and Bun
// reset every signal of the processes they spawn.
func watchJobControlStops(id int, report func(stoppedProcess)) (unwatch func()) {
	// Without a controlling terminal, as in CI, no process of the job can be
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
		time.Sleep(jobStopPollInterval)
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
// terminal, which its jobs share. A worker takes one for each run.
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
func stoppedInTheBackground() map[int][]stoppedProcess {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	found := map[int][]stoppedProcess{}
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
		found[pgrp] = append(found[pgrp], stoppedProcess{PID: pid, Command: string(data[open+1 : end])})
	}
	return found
}

// stopSignal names the signal that stopped pid from the call it stopped in: a
// read of the terminal is stopped by SIGTTIN, a write or a change of its
// settings by SIGTTOU.
func stopSignal(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/syscall")
	if err == nil {
		if fields := bytes.Fields(data); len(fields) > 0 {
			switch nr, _ := strconv.Atoi(string(fields[0])); nr {
			case syscall.SYS_READ, syscall.SYS_READV, syscall.SYS_PREAD64, syscall.SYS_PREADV:
				return "SIGTTIN"
			case syscall.SYS_WRITE, syscall.SYS_WRITEV, syscall.SYS_PWRITE64, syscall.SYS_PWRITEV, syscall.SYS_IOCTL:
				return "SIGTTOU"
			}
		}
	}
	return "SIGTTOU or SIGTTIN"
}

// endStoppedGroup asks every process of the group id to exit, and continues
// the stopped ones so that they receive the request.
func endStoppedGroup(id int) {
	if id <= 0 {
		return
	}
	_ = syscall.Kill(-id, syscall.SIGTERM)
	_ = syscall.Kill(-id, syscall.SIGCONT)
}
