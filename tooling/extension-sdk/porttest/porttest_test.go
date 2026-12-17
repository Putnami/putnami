package porttest

import (
	"errors"
	"net"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestRefusingRefusesEveryConnection(t *testing.T) {
	addr := Refusing(t)
	if !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) || addr.Port == 0 {
		t.Fatalf("address %s, want a port of 127.0.0.1", addr)
	}
	for range 3 {
		conn, err := net.DialTimeout("tcp", addr.String(), 5*time.Second)
		if err == nil {
			_ = conn.Close()
			t.Fatalf("%s accepted a connection", addr)
		}
		if runtime.GOOS != "windows" && !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("dial %s: %v, want the connection refused", addr, err)
		}
	}
}

func TestRefusingKeepsItsPortFromEveryOtherListener(t *testing.T) {
	addr := Refusing(t)
	if listener, err := net.Listen("tcp", addr.String()); err == nil {
		_ = listener.Close()
		t.Fatalf("another listener bound %s", addr)
	}
	if runtime.GOOS == "linux" {
		// Linux refuses a wildcard address on a port a loopback socket holds.
		if listener, err := net.Listen("tcp4", ":"+strconv.Itoa(addr.Port)); err == nil {
			_ = listener.Close()
			t.Fatalf("a wildcard listener bound port %d", addr.Port)
		}
	}
}

func TestRefusingAnswersADistinctPortEachCall(t *testing.T) {
	first, second := Refusing(t), Refusing(t)
	if first.Port == second.Port {
		t.Fatalf("two calls answered port %d", first.Port)
	}
}
