//go:build linux && (amd64 || arm64)

package scheduler

import (
	"bytes"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// ignoredSignals returns the SigIgn mask that a shell started by start reads
// for itself in /proc. It fails t from the test's own goroutine only.
func ignoredSignals(t *testing.T, start func(func() error) error) uint64 {
	t.Helper()
	mask, err := readIgnoredSignals(start)
	if err != nil {
		t.Fatal(err)
	}
	return mask
}

func readIgnoredSignals(start func(func() error) error) (uint64, error) {
	var out bytes.Buffer
	cmd := exec.Command("sh", "-c", "grep SigIgn /proc/self/status")
	cmd.Stdout = &out
	if err := start(cmd.Start); err != nil {
		return 0, err
	}
	if err := cmd.Wait(); err != nil {
		return 0, err
	}
	mask, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(out.String(), "SigIgn:")), 16, 64)
	if err != nil {
		return 0, fmt.Errorf("SigIgn %q: %w", out.String(), err)
	}
	return mask, nil
}

const stopSignalsMask = 1<<(21-1) | 1<<(22-1) // SIGTTIN, SIGTTOU

// defaultStopSignals gives SIGTTOU and SIGTTIN their default disposition in
// this process until t ends: the test binary runs as a job, which a CLI may
// have started with them ignored.
func defaultStopSignals(t *testing.T) {
	t.Helper()
	jobStarts.Lock()
	defer jobStarts.Unlock()
	for _, sig := range stopSignals {
		var old sigaction
		if err := setSigaction(sig, &sigaction{}, &old); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = setSigaction(sig, &old, nil) })
	}
}

func TestAJobThatIsNotInteractiveStartsWithTheStopSignalsIgnored(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"an-interactive-job-keeps-the-cli-dispositions")
	defaultStopSignals(t)
	direct := func(start func() error) error { return start() }
	if got := ignoredSignals(t, direct); got&stopSignalsMask != 0 {
		t.Fatalf("a process this test starts ignores %#x before any job starts", got)
	}
	if got := ignoredSignals(t, startOutsideJobControl); got&stopSignalsMask != stopSignalsMask {
		t.Errorf("a job that is not interactive ignores %#x, want SIGTTOU and SIGTTIN", got)
	}
	// This process gets its own dispositions back once the job started.
	if got := ignoredSignals(t, direct); got&stopSignalsMask != 0 {
		t.Errorf("a process started after the job ignores %#x, want neither SIGTTOU nor SIGTTIN", got)
	}
	if got := ignoredSignals(t, startInTheForeground); got&stopSignalsMask != 0 {
		t.Errorf("an interactive job ignores %#x, want neither SIGTTOU nor SIGTTIN", got)
	}
}

func TestAnInteractiveJobNeverInheritsTheStopSignalsOfConcurrentStarts(t *testing.T) {
	spectest.Proves(t, "cli/job-planning-execution", "a-background-job-is-never-held-by-its-terminal",
		"an-interactive-job-keeps-the-cli-dispositions")
	defaultStopSignals(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				got, err := readIgnoredSignals(startOutsideJobControl)
				if err != nil {
					t.Error(err)
					return
				}
				if got&stopSignalsMask != stopSignalsMask {
					t.Errorf("a job that is not interactive ignores %#x", got)
				}
			}
		}()
	}
	for range 10 {
		if got := ignoredSignals(t, startInTheForeground); got&stopSignalsMask != 0 {
			t.Errorf("an interactive job ignores %#x", got)
		}
	}
	wg.Wait()
	if got := ignoredSignals(t, func(start func() error) error { return start() }); got&stopSignalsMask != 0 {
		t.Errorf("after every start, a process ignores %#x", got)
	}
}
