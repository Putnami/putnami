package stacks

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"go.putnami.dev/protocol/runtime"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/procstat"
)

// CodePortTaken reports that another process listens on the port of a server
// a serve job started: the server cannot take it, and the job does not
// announce it ready.
const CodePortTaken = "stacks.port_taken"

const (
	// stopGrace is how long a stopped process has to exit before it is killed.
	// It is shorter than the CLI's own kill delay, so the job reaps the process.
	stopGrace = 3 * time.Second
	// readyPollInterval is how often AnnounceReady checks that the server
	// accepts connections.
	readyPollInterval = 50 * time.Millisecond
	// foreignPollInterval is how often AnnounceReady checks the port again
	// once another process's listener answers on it.
	foreignPollInterval = time.Second
)

// FreePort answers a TCP port no process listens on. The port is released
// when FreePort answers, so another process can take it before the server
// binds it; on Linux, AnnounceReady never announces that process's listener.
func FreePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = listener.Close() }()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("the listener bound %s, which has no TCP port", listener.Addr())
	}
	return address.Port, nil
}

// listenerOwner says who holds the sockets that listen on a port.
type listenerOwner int

const (
	// listenerUnknown: the platform does not say.
	listenerUnknown listenerOwner = iota
	// listenerOwned: this process or a process it started, directly or not.
	listenerOwned
	// listenerForeign: another process.
	listenerForeign
)

// AnnounceReady emits the ready events of the server on port and of the
// workload once the server accepts a connection, or nothing when serving ends
// first. Where the platform tells which process holds a listening socket, the
// server is a process this one started: a listener of another process on port
// is never announced, and is reported once as an error with CodePortTaken.
func AnnounceReady(serving context.Context, emit *jsonl.Emitter, port int) {
	announceReady(serving, emit, port, listenerOwnerOf)
}

// announceReady is AnnounceReady with the reader of a listener's owner.
func announceReady(serving context.Context, emit *jsonl.Emitter, port int, ownerOf func(port int) listenerOwner) {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ticker := time.NewTicker(readyPollInterval)
	defer ticker.Stop()
	reported := false
	for {
		if connection, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			_ = connection.Close()
			if ownerOf(port) != listenerForeign {
				emit.Ready(runtime.ReadyData{
					Target:    runtime.ReadyTargetServer,
					Endpoints: []runtime.ReadyEndpoint{{Scheme: runtime.ReadySchemeHTTP, Host: "localhost", Port: port}},
				})
				emit.Ready(runtime.ReadyData{Target: runtime.ReadyTargetWorkload})
				return
			}
			if !reported {
				reported = true
				emit.DiagnosticWithCode("error", fmt.Sprintf("another process listens on port %d: the server this job started cannot take it, and is not announced ready", port), "", 0, 0, CodePortTaken)
				ticker.Reset(foreignPollInterval)
			}
		}
		select {
		case <-serving.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunForeground runs program in the project directory of root until it exits
// or the user stops the job. The job's stdout carries its protocol: forward
// turns the program's output into log events, and a nil forward sends it to
// stderr. It answers the exit code and whether the user stopped it; an error
// says the program did not start.
func RunForeground(root RootStep, program string, env []string, forward *jsonl.Emitter, args ...string) (int, bool, error) {
	stopping, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd := exec.CommandContext(stopping, program, args...) //nolint:gosec // the stack's own program
	cmd.Dir = root.Project
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopGrace
	err := runAttached(cmd, forward)
	stopped := stopping.Err() != nil
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), stopped, nil
	}
	if err != nil && stopped {
		return 0, true, nil
	}
	return 0, stopped, err
}

// runAttached runs cmd with its output sent as RunForeground describes.
func runAttached(cmd *exec.Cmd, forward *jsonl.Emitter) error {
	if forward == nil {
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		return procstat.Run(cmd)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := procstat.Start(cmd); err != nil {
		return err
	}
	var readers sync.WaitGroup
	readers.Add(2)
	go jsonl.ForwardPipe(forward, stdout, "info", &readers)
	go jsonl.ForwardPipe(forward, stderr, "info", &readers)
	readers.Wait()
	return procstat.Wait(cmd)
}
