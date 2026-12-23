package dbtestenv

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	pdb "go.putnami.dev/protocol/database"
)

// DatabaseOpener names the shell command that opens a database of the server a
// provider started, for a person to paste. The command never holds the
// password: it reaches the server where none is asked, or reads the file that
// keeps it.
type DatabaseOpener interface {
	// OpenCommand opens the database conn names on the server of digest, or is
	// "" when the provider knows no command.
	OpenCommand(digest string, conn pdb.Connection) string
}

var (
	_ DatabaseOpener = (*Provisioner)(nil)
	_ DatabaseOpener = (*nativeServer)(nil)
	_ DatabaseOpener = (*LocalServer)(nil)
)

// OpenCommand runs psql inside the server's container, which asks for no
// password.
func (p *Provisioner) OpenCommand(digest string, conn pdb.Connection) string {
	return strings.Join([]string{"docker exec -it", p.ContainerName(digest), "psql -U", shellQuote(conn.User), "-d", shellQuote(conn.Database)}, " ")
}

// OpenCommand runs psql over loopback TCP, with the password read from the
// file the data directory keeps it in.
func (n *nativeServer) OpenCommand(digest string, conn pdb.Connection) string {
	return strings.Join([]string{
		`PGPASSWORD="$(cat ` + shellQuote(filepath.Join(n.dataDir(digest), passwordFile)) + `)"`,
		shellQuote(n.psqlCommand()), "-h", shellQuote(conn.Host), "-p", strconv.Itoa(conn.Port),
		"-U", shellQuote(conn.User), "-d", shellQuote(conn.Database),
	}, " ")
}

// psqlCommand is psql when PATH holds it, else the one beside the server's
// binaries.
func (n *nativeServer) psqlCommand() string {
	if _, err := exec.LookPath("psql"); err != nil {
		if binDir, ok := n.host.findBinDir(); ok {
			return filepath.Join(binDir, "psql")
		}
	}
	return "psql"
}

// OpenCommand is the command of the half that serves digest.
func (l *LocalServer) OpenCommand(digest string, conn pdb.Connection) string {
	if l.native.Serves(digest) {
		return l.native.OpenCommand(digest, conn)
	}
	return l.docker.OpenCommand(digest, conn)
}

// shellQuote quotes value for a POSIX shell when it holds more than the
// characters no shell reads.
func shellQuote(value string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./:", r)
	}
	if value != "" && strings.IndexFunc(value, func(r rune) bool { return !plain(r) }) < 0 {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
