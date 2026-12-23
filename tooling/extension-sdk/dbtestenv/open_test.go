package dbtestenv

import (
	"path/filepath"
	"strings"
	"testing"

	pdb "go.putnami.dev/protocol/database"
)

func TestOpenCommandNamesTheServerAndNeverThePassword(t *testing.T) {
	conn := pdb.Connection{Host: "127.0.0.1", Port: 55432, User: "putnami", Password: "s3cret", Database: "serve_web_default"}
	native := &nativeServer{stateRoot: filepath.Join(t.TempDir(), "it's here"), host: nativeHost{findBinDir: func() (string, bool) { return "", false }}}

	docker := NewProvisioner()
	got := docker.OpenCommand("abc", conn)
	if want := "docker exec -it " + docker.ContainerName("abc") + " psql -U putnami -d serve_web_default"; got != want {
		t.Errorf("docker command = %q, want %q", got, want)
	}

	got = native.OpenCommand("abc", conn)
	file := strings.ReplaceAll(filepath.Join(native.dataDir("abc"), passwordFile), "'", `'\''`)
	if want := `PGPASSWORD="$(cat '` + file + `')" psql -h 127.0.0.1 -p 55432 -U putnami -d serve_web_default`; got != want {
		t.Errorf("native command = %q, want %q", got, want)
	}
	if strings.Contains(got, conn.Password) {
		t.Errorf("the command holds the password: %q", got)
	}

	local := &LocalServer{docker: docker, native: native}
	if got := local.OpenCommand("abc", conn); !strings.HasPrefix(got, "docker exec") {
		t.Errorf("a digest the native half does not keep opens with %q, want docker", got)
	}
}
