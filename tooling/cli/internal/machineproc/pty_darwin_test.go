package machineproc

import (
	"bufio"
	"strings"
	"testing"
)

// A line written to the slave reaches the master: the slave openPTY opens is
// the master's own.
func TestOpenPTYPairsTheMasterWithItsSlave(t *testing.T) {
	master, slave, err := openPTY()
	if err != nil {
		t.Fatalf("open pty: %v", err)
	}
	defer master.Close()
	defer slave.Close()

	if _, err := slave.WriteString("ping\n"); err != nil {
		t.Fatalf("write slave: %v", err)
	}
	line, err := bufio.NewReader(master).ReadString('\n')
	if err != nil {
		t.Fatalf("read master: %v", err)
	}
	if got := strings.TrimRight(line, "\r\n"); got != "ping" {
		t.Fatalf("master read %q, want ping", got)
	}
}
