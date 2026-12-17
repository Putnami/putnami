package stacks

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// listenerOwnerOf answers who holds the sockets that listen on port for a
// connection to 127.0.0.1, read from the proc file system.
func listenerOwnerOf(port int) listenerOwner {
	return procListenerOwner("/proc", os.Getpid(), port)
}

// procListenerOwner answers who holds the sockets that listen on port for a
// connection to 127.0.0.1, read from the proc file system mounted at proc:
// listenerOwned when every one of them is a socket of self or of a process
// self started, directly or not; listenerForeign when one is not; and
// listenerUnknown when proc names none.
func procListenerOwner(proc string, self, port int) listenerOwner {
	inodes := map[string]bool{}
	ipv4 := false
	if data, err := os.ReadFile(filepath.Join(proc, "net", "tcp")); err == nil {
		ipv4 = addListeningInodes(inodes, string(data), port, false)
	}
	// A kernel without IPv6 has no tcp6 table. Linux does not let a dual-stack
	// [::]:port socket coexist with an IPv4 bind on port, so when an IPv4
	// listener reaches 127.0.0.1 the tcp6 wildcard entries are IPv6-only: a
	// connection to 127.0.0.1 never reaches them.
	if data, err := os.ReadFile(filepath.Join(proc, "net", "tcp6")); err == nil {
		addListeningInodes(inodes, string(data), port, ipv4)
	}
	if len(inodes) == 0 {
		return listenerUnknown
	}
	for _, pid := range processTree(proc, self) {
		fds := filepath.Join(proc, strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(fds)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			link, err := os.Readlink(filepath.Join(fds, entry.Name()))
			if err != nil {
				continue
			}
			if inode, ok := strings.CutPrefix(link, "socket:["); ok {
				delete(inodes, strings.TrimSuffix(inode, "]"))
			}
		}
		if len(inodes) == 0 {
			return listenerOwned
		}
	}
	return listenerForeign
}

// loopbackListenAddresses are the local addresses of a /proc/net/tcp or tcp6
// line whose socket receives a connection to 127.0.0.1: the IPv4 wildcard and
// loopback, the IPv6 wildcard, and their IPv4-mapped forms. The kernel prints
// each 32-bit word in host byte order, so each address is listed in both.
var loopbackListenAddresses = map[string]bool{
	"00000000":                         true,
	"0100007F":                         true,
	"7F000001":                         true,
	ipv6Wildcard:                       true,
	"0000000000000000FFFF00000100007F": true,
	"00000000000000000000FFFF7F000001": true,
	"0000000000000000FFFF000000000000": true,
	"00000000000000000000FFFF00000000": true,
}

// tcpListenState is the state column of a listening socket in /proc/net/tcp.
const tcpListenState = "0A"

// ipv6Wildcard is the local address of an IPv6 wildcard socket, which
// /proc/net/tcp6 prints the same whether or not the socket is IPv6-only.
const ipv6Wildcard = "00000000000000000000000000000000"

// addListeningInodes adds to inodes the inode of every socket of table, the
// content of /proc/net/tcp or tcp6, that listens on port for a connection to
// 127.0.0.1, except the IPv6 wildcard sockets when skipIPv6Wildcard is set. It
// answers whether it added any socket.
func addListeningInodes(inodes map[string]bool, table string, port int, skipIPv6Wildcard bool) bool {
	added := false
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[3] != tcpListenState {
			continue
		}
		address, hexPort, ok := strings.Cut(fields[1], ":")
		if !ok || !loopbackListenAddresses[strings.ToUpper(address)] {
			continue
		}
		if skipIPv6Wildcard && strings.ToUpper(address) == ipv6Wildcard {
			continue
		}
		if local, err := strconv.ParseUint(hexPort, 16, 16); err != nil || int(local) != port {
			continue
		}
		if fields[9] != "0" {
			inodes[fields[9]] = true
			added = true
		}
	}
	return added
}

// processTree answers root and every process it started, directly or not, read
// from the stat file of each process under proc.
func processTree(proc string, root int) []int {
	children := map[int][]int{}
	entries, _ := os.ReadDir(proc)
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join(proc, entry.Name(), "stat"))
		if err != nil {
			continue
		}
		// The command name in parentheses may hold spaces and parentheses:
		// the fields after its last ")" are the state, then the parent pid.
		end := strings.LastIndexByte(string(stat), ')')
		if end < 0 {
			continue
		}
		fields := strings.Fields(string(stat[end+1:]))
		if len(fields) < 2 {
			continue
		}
		if parent, err := strconv.Atoi(fields[1]); err == nil {
			children[parent] = append(children[parent], pid)
		}
	}
	tree := []int{root}
	seen := map[int]bool{root: true}
	for i := 0; i < len(tree); i++ {
		for _, child := range children[tree[i]] {
			if !seen[child] {
				seen[child] = true
				tree = append(tree, child)
			}
		}
	}
	return tree
}
