//go:build unix

package security

import (
	"net"
	"strconv"
	"syscall"
	"testing"
)

// refusingAddr answers an address of 127.0.0.1 that refuses every connection
// until t finishes: a socket bound to it and never listening holds its port, so
// no server of this or another process can take it.
func refusingAddr(t *testing.T) string {
	t.Helper()
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, syscall.IPPROTO_TCP)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatalf("bind: %v", err)
	}
	bound, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatalf("getsockname: %v", err)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(bound.(*syscall.SockaddrInet4).Port))
}

func TestRefusingAddrRefusesAndHoldsItsPort(t *testing.T) {
	addr := refusingAddr(t)
	if conn, err := net.Dial("tcp", addr); err == nil {
		_ = conn.Close()
		t.Fatalf("%s accepted a connection", addr)
	}
	if listener, err := net.Listen("tcp", addr); err == nil {
		_ = listener.Close()
		t.Fatalf("another listener bound %s", addr)
	}
}
