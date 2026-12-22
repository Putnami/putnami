package e2e

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"go.putnami.dev/sdk/extension/proctree"
)

// EnvTestBindings is the variable a test database provider reads its test
// binding from.
const EnvTestBindings = "DATABASE_TEST_BINDINGS"

// readyPrefix starts the line the provisioner prints once the database is
// made and migrated; the runtime binding follows it, base64-encoded, so it
// never lands in a file or a log.
const readyPrefix = "putnami-e2e: database ready "

// provisionScript runs in the project directory, so that @putnami/database
// resolves from the project. provision() makes a fresh database for each
// datasource the project declares, on the server the test binding names,
// applies the project's migration bundle and sets DATABASE_BINDINGS, which the
// script prints on its ready line. It then holds the database until its stdin
// closes, its lifeline to the step, or a SIGTERM or SIGINT arrives, even
// during provision(), and drops it with cleanup(), exiting 3 when the drop
// failed. A binding that says skip gets no database.
const provisionScript = `import { provision, TestProviderSkip } from "@putnami/database";
const datasources = JSON.parse(process.env.PUTNAMI_E2E_DATASOURCES || "[]");
const ready = (binding) => console.log("` + readyPrefix + `" + Buffer.from(binding).toString("base64"));
let db;
let released = false;
let finishing = false;
const finish = async () => {
  if (finishing || !db) return;
  finishing = true;
  // The step may be gone: nothing else bounds the drop.
  setTimeout(() => {
    console.error("putnami-e2e: the end-to-end database was not dropped within a minute");
    process.exit(4);
  }, 60_000).unref();
  let code = 0;
  try {
    await db.cleanup();
  } catch {
    console.error("putnami-e2e: the end-to-end database was not dropped");
    code = 3;
  }
  process.exit(code);
};
const release = () => {
  released = true;
  void finish();
};
process.stdin.on("end", release);
process.stdin.on("close", release);
process.stdin.resume();
process.on("SIGTERM", release);
process.on("SIGINT", release);
try {
  db = await provision({ datasources });
} catch (error) {
  if (error instanceof TestProviderSkip) {
    ready("");
    process.exit(0);
  }
  throw error;
}
if (released) await finish();
ready(process.env.DATABASE_BINDINGS ?? "");
`

// provisionTimeout bounds how long the provisioner may take to make and
// migrate the database; dropTimeout how long it may take to drop it.
const (
	provisionTimeout = 2 * time.Minute
	dropTimeout      = 70 * time.Second
)

// Database is the fresh database a run of the suite owns: made and migrated
// before the server starts, dropped by Drop.
type Database struct {
	// Bindings is the runtime binding the served app reads from
	// DATABASE_BINDINGS, or "" when the binding said to skip. It is a
	// CREDENTIAL: it reaches the served process and nothing else.
	Bindings string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	done     chan error
	dropped  bool
	dropErr  error
}

// ProvisionDatabase runs the provisioner with Bun in projectPath, on the test
// binding testBinding, for the named datasources, and returns once the
// database is made and migrated. The provisioner runs in a process group of
// its own, so the signals that stop the step's group never cut its drop
// short; its stdin is its lifeline: when the step ends, however it ends, the
// pipe closes and the provisioner drops the database. Its diagnostics go to
// logs.
func ProvisionDatabase(bunBin, projectPath, testBinding string, datasources []string, logs io.Writer) (*Database, error) {
	names, err := json.Marshal(datasources)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bunBin, "--eval", provisionScript) //nolint:gosec // a fixed script
	cmd.Dir = projectPath
	cmd.Env = append(withoutVariables(os.Environ(), EnvTestBindings, "DATABASE_BINDINGS", "PUTNAMI_E2E_DATASOURCES"),
		EnvTestBindings+"="+testBinding, "PUTNAMI_E2E_DATASOURCES="+string(names))
	ownProcessGroup(cmd)
	// The pipes are files of this process rather than the ones StdinPipe
	// and its kin make: a Start that fails closes those, and on Windows
	// StartDetached then starts a copy of cmd, which needs them open.
	childStdin, stdin, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdout, childStdout, err := os.Pipe()
	if err != nil {
		closeAll(childStdin, stdin)
		return nil, err
	}
	stderr, childStderr, err := os.Pipe()
	if err != nil {
		closeAll(childStdin, stdin, stdout, childStdout)
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childStdin, childStdout, childStderr
	// On Windows the provisioner also breaks away from the job the runner
	// ends 5 seconds after the step stops, as a detached process does.
	cmd, err = proctree.StartDetached(cmd)
	// The child holds its ends now, or never will.
	closeAll(childStdin, childStdout, childStderr)
	if err != nil {
		closeAll(stdin, stdout, stderr)
		return nil, fmt.Errorf("start the database provisioner: %w", err)
	}
	db := &Database{cmd: cmd, stdin: stdin, done: make(chan error, 1)}
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(logs, stderr)
		close(copied)
	}()
	ready := make(chan *string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), 1<<20)
		found := false
		for scanner.Scan() {
			line := scanner.Text()
			if encoded, ok := strings.CutPrefix(line, readyPrefix); ok && !found {
				found = true
				decoded, err := base64.StdEncoding.DecodeString(encoded)
				binding := ""
				if err == nil {
					binding = string(decoded)
				}
				ready <- &binding
				continue
			}
			_, _ = fmt.Fprintln(logs, line)
		}
		if !found {
			ready <- nil
		}
		<-copied
		err := cmd.Wait()
		closeAll(stdout, stderr)
		db.done <- err
	}()
	select {
	case binding := <-ready:
		if binding == nil {
			_ = stdin.Close()
			err := <-db.done
			return nil, fmt.Errorf("the database provisioner exited before the database was ready: %v", exitText(err))
		}
		db.Bindings = strings.TrimSpace(*binding)
	case <-time.After(provisionTimeout):
		_ = db.Drop()
		return nil, fmt.Errorf("the database was not ready within %s", provisionTimeout)
	}
	return db, nil
}

// Pid is the provisioner's process id.
func (d *Database) Pid() int { return d.cmd.Process.Pid }

// Drop drops the database: it closes the provisioner's stdin, which runs
// cleanup(), and waits for it to exit, sending SIGTERM, then SIGKILL, past
// dropTimeout. It reports a drop that failed or did not finish. Drop is safe
// to call more than once.
func (d *Database) Drop() error {
	if d == nil || d.cmd == nil {
		return nil
	}
	if d.dropped {
		return d.dropErr
	}
	d.dropped = true
	_ = d.stdin.Close()
	var err error
	select {
	case err = <-d.done:
	case <-time.After(dropTimeout):
		_ = d.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case err = <-d.done:
		case <-time.After(5 * time.Second):
			_ = d.cmd.Process.Kill()
			err = errors.Join(fmt.Errorf("did not finish within %s", dropTimeout), <-d.done)
		}
	}
	if err != nil {
		d.dropErr = fmt.Errorf("the end-to-end database was not dropped: %s", exitText(err))
	}
	return d.dropErr
}

// closeAll closes each file, ignoring errors: the files are pipe ends this
// process no longer needs.
func closeAll(files ...*os.File) {
	for _, file := range files {
		_ = file.Close()
	}
}

func exitText(err error) string {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return fmt.Sprintf("exit code %d", exitErr.ExitCode())
	}
	if err == nil {
		return "exit code 0"
	}
	return err.Error()
}

// withoutVariables is env without the named variables.
func withoutVariables(env []string, names ...string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		drop := false
		for _, unwanted := range names {
			drop = drop || name == unwanted
		}
		if !drop {
			kept = append(kept, entry)
		}
	}
	return kept
}
