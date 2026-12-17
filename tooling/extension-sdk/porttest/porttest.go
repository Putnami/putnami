// Package porttest gives a test a loopback address that refuses every
// connection and that no other process can start to listen on.
//
// A port a test binds and releases to mean "nothing listens here" belongs to
// whoever binds it next. The tests of other packages run at the same time in
// other processes, and one of their servers can take the port before the test
// dials it: the test then talks to a foreign server. Refusing keeps a socket
// bound to the port, never listening, for the lifetime of the test: the kernel
// refuses every connection to it, and no other socket can bind it.
//
// Only tests and the helper packages that only tests import use this package;
// no product package imports it.
package porttest

import (
	"net"
	"testing"
)

// Refusing answers an address of 127.0.0.1 that refuses every connection
// until t and its subtests finish. A socket bound to it and never listening
// holds its port, so no server of this or another process can take it.
func Refusing(t testing.TB) *net.TCPAddr {
	t.Helper()
	port, release, err := bindLoopback()
	if err != nil {
		t.Fatalf("hold a refusing loopback port: %v", err)
	}
	t.Cleanup(func() { _ = release() })
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}
}
