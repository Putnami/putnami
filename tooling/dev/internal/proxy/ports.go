package proxy

import (
	"crypto/sha256"
	"encoding/binary"
	"net"
	"strconv"
	"time"
)

// The port ranges of the allocation. Member ports wrap around their range
// from the preferred port; front ports are searched upward from the first.
const (
	MemberPortFirst = 20000
	MemberPortCount = 10000
	FrontPortFirst  = 3000
	FrontPortLast   = 19999
)

// PreferredMemberPort is the port a member asks for first: 20000 + (n mod
// 10000), where n is the first four bytes of the SHA-256 of its project id
// read as a big-endian unsigned integer.
func PreferredMemberPort(projectID string) int {
	sum := sha256.Sum256([]byte(projectID))
	n := binary.BigEndian.Uint32(sum[:4])
	return MemberPortFirst + int(n%MemberPortCount)
}

// memberCandidates lists the member ports from the preferred one, wrapping
// around the range once.
func memberCandidates(preferred int) func(yield func(int) bool) {
	return func(yield func(int) bool) {
		offset := preferred - MemberPortFirst
		for i := range MemberPortCount {
			if !yield(MemberPortFirst + (offset+i)%MemberPortCount) {
				return
			}
		}
	}
}

// frontCandidates lists the front ports from the first one up.
func frontCandidates(yield func(int) bool) {
	for port := FrontPortFirst; port <= FrontPortLast; port++ {
		if !yield(port) {
			return
		}
	}
}

// probeDialTimeout bounds one connection attempt of PortFree.
const probeDialTimeout = 100 * time.Millisecond

// PortFree reports whether a TCP port is free on the loopback: it can be
// bound on 127.0.0.1 now, and on ::1 too where the machine has an IPv6
// loopback, and no listener accepts a connection to either address, so a URL
// of localhost:<port> reaches nothing else. The dial covers a wildcard
// listener that a bind with SO_REUSEADDR does not see.
func PortFree(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), probeDialTimeout)
		if err == nil {
			_ = conn.Close()
			return false
		}
	}
	v4, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	defer func() { _ = v4.Close() }()
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	if err != nil {
		return !ipv6Loopback()
	}
	_ = v6.Close()
	return true
}

// ipv6Loopback reports whether ::1 can be bound at all on this machine.
func ipv6Loopback() bool {
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		return false
	}
	_ = listener.Close()
	return true
}
