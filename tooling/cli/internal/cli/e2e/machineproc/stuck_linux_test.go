package machineproc_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/tooling/cli/internal/machineproc"
)

// lineLimit bounds each line the failure reports: test2json splits the
// output of a test at 1024 bytes, and the CLI reporter keeps the first part
// of each located line, the one that carries its file and line.
const lineLimit = 900

// reportStuckRun fails t with what a run at a terminal that did not end was
// doing, one bounded line per fact, each under its own location: the
// supervisor's workers, every process under the worker that took the run,
// with its state, its wait channel and whether it is in the foreground of its
// terminal, the reports the jobs wrote, the client's goroutines that wait in
// the CLI, and the end of what the terminal showed.
func reportStuckRun(t *testing.T, worker int, root string, terminalOutput string) {
	t.Helper()
	t.Errorf("the run did not end; %s", workers())
	for _, line := range packLines("processes under worker "+strconv.Itoa(worker)+":", processTree(worker)) {
		t.Error(line)
	}
	var reports []string
	paths, _ := filepath.Glob(filepath.Join(root, ".putnami", "out", "apps", "p000", "*", "report.txt"))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		entry := fmt.Sprintf("%s=%q", filepath.Base(filepath.Dir(path)), strings.TrimSpace(string(data)))
		if err != nil {
			entry += fmt.Sprintf("(%v)", err)
		}
		reports = append(reports, entry)
	}
	for _, line := range packLines(fmt.Sprintf("%d reports:", len(paths)), reports) {
		t.Error(line)
	}
	for _, line := range packLines("client goroutines:", cliGoroutines()) {
		t.Error(line)
	}
	t.Errorf("the terminal ends with %q", tail(stripEscapes(terminalOutput), lineLimit/2))
	t.FailNow()
}

// workers describes the supervisor's workers, or why the supervisor did not
// answer within five seconds: a stuck supervisor does not stop the report.
func workers() string {
	answer := make(chan string, 1)
	go func() {
		r, err := machineproc.Query("status")
		if err != nil {
			answer <- fmt.Sprintf("supervisor: %v", err)
			return
		}
		var b strings.Builder
		b.WriteString("workers:")
		for _, w := range r.Status.Workers {
			fmt.Fprintf(&b, " [pid %d busy %t runs %d]", w.PID, w.Busy, w.Runs)
		}
		answer <- b.String()
	}()
	select {
	case s := <-answer:
		return tail(s, lineLimit-100)
	case <-time.After(5 * time.Second):
		return "the supervisor did not answer its status in 5s"
	}
}

// packLines joins entries after head into lines under lineLimit, each entry
// whole unless it alone is longer.
func packLines(head string, entries []string) []string {
	if len(entries) == 0 {
		return []string{head + " none"}
	}
	var lines []string
	line := head
	for _, entry := range entries {
		entry = tail(entry, lineLimit-len(head)-1)
		if len(line)+1+len(entry) > lineLimit {
			lines = append(lines, line)
			line = head
		}
		line += " " + entry
	}
	return append(lines, line)
}

// processTree lists pid and its descendants, each as pid, command, state,
// wait channel and fg or bg, whether its process group is the foreground
// group of its terminal: a job stopped by its terminal shows state T, wait
// channel do_signal_stop, and bg.
func processTree(root int) []string {
	children := map[int][]int{}
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if st, ok := readStat(pid); ok {
			children[st.ppid] = append(children[st.ppid], pid)
		}
	}
	var out []string
	seen := map[int]bool{}
	var walk func(pid int)
	walk = func(pid int) {
		if seen[pid] {
			return
		}
		seen[pid] = true
		st, ok := readStat(pid)
		if !ok {
			out = append(out, fmt.Sprintf("%d gone", pid))
			return
		}
		wchan, _ := os.ReadFile(fmt.Sprintf("/proc/%d/wchan", pid))
		ground := "bg"
		if st.tpgid == st.pgrp {
			ground = "fg"
		} else if st.tty == 0 {
			ground = "no-tty"
		}
		out = append(out, fmt.Sprintf("[%d<%d %s %s %s %s]", pid, st.ppid, st.comm, st.state, string(wchan), ground))
		kids := children[pid]
		sort.Ints(kids)
		for _, kid := range kids {
			walk(kid)
		}
	}
	walk(root)
	return out
}

type procStat struct {
	comm, state                     string
	ppid, pgrp, session, tty, tpgid int
}

// readStat reads /proc/<pid>/stat: its command is in parentheses and may
// hold spaces, the fields after it are separated by single spaces.
func readStat(pid int) (procStat, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return procStat{}, false
	}
	s := string(data)
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return procStat{}, false
	}
	fields := strings.Fields(s[end+1:])
	if len(fields) < 6 {
		return procStat{}, false
	}
	n := func(i int) int { v, _ := strconv.Atoi(fields[i]); return v }
	return procStat{comm: s[open+1 : end], state: fields[0], ppid: n(1), pgrp: n(2), session: n(3), tty: n(4), tpgid: n(5)}, true
}

// cliGoroutines lists this process's goroutines that run CLI code, each as
// its wait state and its innermost CLI frames: the client of the run lives
// in the test process.
func cliGoroutines() []string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var out []string
	for _, g := range strings.Split(string(buf), "\n\n") {
		lines := strings.Split(g, "\n")
		if len(lines) == 0 || !strings.HasPrefix(lines[0], "goroutine ") || strings.Contains(g, "cliGoroutines") {
			continue
		}
		state := lines[0]
		if i, j := strings.IndexByte(state, '['), strings.IndexByte(state, ']'); i >= 0 && j > i {
			state = state[i+1 : j]
		}
		var frames []string
		for _, line := range lines[1:] {
			if strings.HasPrefix(line, "\t") || !strings.HasPrefix(line, "go.putnami.dev/tooling/cli/internal/") {
				continue
			}
			frame := strings.TrimPrefix(line, "go.putnami.dev/tooling/cli/internal/")
			if i := strings.LastIndexByte(frame, '('); i > 0 {
				frame = frame[:i]
			}
			frames = append(frames, frame)
			if len(frames) == 3 {
				break
			}
		}
		if len(frames) > 0 {
			out = append(out, "["+state+"] "+strings.Join(frames, " < "))
		}
	}
	return out
}

var escapes = regexp.MustCompile(`\x1b(\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[@-_])`)

func stripEscapes(s string) string { return escapes.ReplaceAllString(s, "") }

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}
