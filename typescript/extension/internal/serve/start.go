package serve

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// Server is a served project started in the background, for a task that
// drives it, such as an end-to-end suite, and stops it once done.
type Server struct {
	cmd  *exec.Cmd
	done chan error
	// exited is closed once the process exited; err then holds its wait error.
	exited chan struct{}
	err    error
	port   int
}

// Start starts the project's serve entrypoint with Bun on port, without
// watch, as `putnami serve --no-watch` does, and writes its output to out. It
// returns once the process started; WaitListening waits for its port.
func Start(bunBin, projectPath, entrypoint string, port int, params Params, out io.Writer) (*Server, error) {
	params.Watch = false
	params.Port = port
	args := buildServeArgs(entrypoint, port, params, false)
	env := buildServeEnv(params, false)
	resolved, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		resolved = projectPath
	}
	env = append(env, "PUTNAMI_PROJECT_ROOT="+resolved)
	cmd := serveCommand(bunBin, args, projectPath, env)
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the server: %w", err)
	}
	s := &Server{cmd: cmd, done: make(chan error, 1), exited: make(chan struct{}), port: port}
	go func() {
		err := cmd.Wait()
		s.err = err
		close(s.exited)
		s.done <- err
	}()
	return s, nil
}

// Address is the server's address on the loopback.
func (s *Server) Address() string {
	return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port))
}

// WaitListening waits until the server's port accepts a connection, and fails
// when the process exits first or timeout passes.
func (s *Server) WaitListening(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port))
	for {
		select {
		case <-s.exited:
			return fmt.Errorf("the server exited before it listened on port %d: %s", s.port, exitDescription(s.err))
		default:
		}
		if conn, err := net.DialTimeout("tcp", address, 200*time.Millisecond); err == nil {
			_ = conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the server did not listen on port %d within %s", s.port, timeout)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Stop asks the server to exit with SIGTERM, ends it with SIGKILL after
// terminateGrace, and waits for it.
func (s *Server) Stop() {
	select {
	case <-s.exited:
		return
	default:
	}
	_ = terminate(s.cmd.Process, s.done, terminateGrace, signalProcess)
}

// FreePort is a TCP port of the loopback no listener holds now.
func FreePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = listener.Close() }()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("the loopback listener has no TCP address")
	}
	return addr.Port, nil
}
