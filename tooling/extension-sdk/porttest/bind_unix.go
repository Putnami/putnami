//go:build unix

package porttest

import (
	"fmt"
	"syscall"
)

// bindLoopback binds a TCP socket to an ephemeral port of 127.0.0.1 without
// listening on it, and answers the port and the function that closes the
// socket. The socket is not inherited by the processes the test starts.
func bindLoopback() (int, func() error, error) {
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, syscall.IPPROTO_TCP)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return 0, nil, fmt.Errorf("socket: %w", err)
	}
	release := func() error { return syscall.Close(fd) }
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		_ = release()
		return 0, nil, fmt.Errorf("bind: %w", err)
	}
	bound, err := syscall.Getsockname(fd)
	if err != nil {
		_ = release()
		return 0, nil, fmt.Errorf("getsockname: %w", err)
	}
	inet, ok := bound.(*syscall.SockaddrInet4)
	if !ok || inet.Port == 0 {
		_ = release()
		return 0, nil, fmt.Errorf("the socket bound %T, which names no port", bound)
	}
	return inet.Port, release, nil
}
