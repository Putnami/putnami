// Package imageload loads the image a stack extension packages into the local
// Docker daemon, for package --docker-load. Run is the job of the uncached
// package-docker-load task every such extension declares: it loads the
// candidate the cached package-docker step recorded, so a cache hit of that
// step still loads the image.
package imageload

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.putnami.dev/sdk/extension/cli"
	pctx "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/jsonl"
	"go.putnami.dev/sdk/extension/oci"
	"go.putnami.dev/sdk/extension/pkgmeta"
	"go.putnami.dev/sdk/extension/procstat"
)

// callTimeout bounds each docker call, and drainDelay how long its output may
// drain once the call ends, even when a process it started holds the output.
const (
	callTimeout = 5 * time.Minute
	drainDelay  = 5 * time.Second
)

// Run loads the image that package recorded in <command-output>/docker into
// the local Docker daemon, under each tag of its manifest. It reads only the
// manifest and the layout, which a cache hit of the docker step restores, so
// the load does not depend on the step having run. It loads nothing without
// --docker-load, on a dry run, or for a project the docker step packaged no
// image for, such as a library: its docker output is empty.
func Run(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
	flags := cli.ParseFlags(args)
	// The step runs on every image package, so the docker step stays a leaf
	// of the plan when --docker-load is off: the job reads the flag itself.
	if !cli.FlagBool(flags, "docker-load", ctx.Params.Bool("docker-load", false, "dockerLoad")) {
		emit.Summary("--docker-load is off: no image to load")
		return "SKIP", nil, nil
	}
	if cli.FlagBool(flags, "dry-run", ctx.Params.Bool("dry-run", false, "dryRun")) {
		emit.Summary("Dry run: no image to load")
		return "OK", map[string]any{"dryRun": true}, nil
	}
	manifest, err := pkgmeta.ReadDockerManifest(ctx.WorkspaceRoot, ctx.Project.Path)
	if errors.Is(err, fs.ErrNotExist) {
		emit.Summary("No image packaged for " + ctx.Project.Name + ", so none to load")
		return "SKIP", nil, nil
	}
	if err != nil {
		err = fmt.Errorf("read the docker manifest of %s: %w", ctx.Project.Name, err)
		emit.Diagnostic("error", err.Error(), "", 0)
		return "FAILED", nil, err
	}
	if manifest.Layout == "" {
		err := fmt.Errorf("the docker manifest of %s records no layout", ctx.Project.Name)
		emit.Diagnostic("error", err.Error(), "", 0)
		return "FAILED", nil, err
	}
	// The layout stays inside the docker output the manifest sits in.
	layout := filepath.Clean(manifest.Layout)
	if filepath.IsAbs(layout) || layout == "." || layout == ".." || strings.HasPrefix(layout, ".."+string(filepath.Separator)) {
		err := fmt.Errorf("the docker manifest of %s records the layout %q outside its docker output", ctx.Project.Name, manifest.Layout)
		emit.Diagnostic("error", err.Error(), "", 0)
		return "FAILED", nil, err
	}
	layout = filepath.Join(pkgmeta.PackageOutputDir(ctx.WorkspaceRoot, ctx.Project.Path, "docker"), layout)
	if err := Load(layout, manifest.Tags, emit); err != nil {
		emit.Diagnostic("error", err.Error(), "", 0)
		return "FAILED", nil, err
	}
	emit.Summary("Loaded into the docker daemon: " + strings.Join(manifest.Tags, ", "))
	return "OK", map[string]any{"tags": manifest.Tags}, nil
}

// Load loads the image of the OCI layout into the local Docker daemon as
// tags[0], then tags it with each other tag. Each docker call runs at most five
// minutes, and its output goes to the job's log through emit, standard output
// as info and standard error as warn, or to stderr when emit is nil.
func Load(layoutDir string, tags []string, emit *jsonl.Emitter) error {
	if len(tags) == 0 {
		return errors.New("no tag to load the image as")
	}
	archive, err := os.CreateTemp("", "putnami-image-*.tar")
	if err != nil {
		return err
	}
	_ = archive.Close()
	defer func() { _ = os.Remove(archive.Name()) }()
	if err := oci.WriteDockerTarball(layoutDir, tags[0], archive.Name()); err != nil {
		return fmt.Errorf("write the docker tarball: %w", err)
	}
	if err := docker(emit, "load", "-i", archive.Name()); err != nil {
		return fmt.Errorf("docker load %s: %w", tags[0], err)
	}
	for _, alias := range tags[1:] {
		if err := docker(emit, "tag", tags[0], alias); err != nil {
			return fmt.Errorf("docker tag %s: %w", alias, err)
		}
	}
	return nil
}

// docker runs docker with args, its output sent as Load describes. The output
// goes through writers, not pipes the caller reads, so drainDelay bounds the
// copy once docker exits.
func docker(emit *jsonl.Emitter, args ...string) error {
	timed, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	cmd := exec.CommandContext(timed, "docker", args...) //nolint:gosec // fixed verbs with the task's own tags
	cmd.WaitDelay = drainDelay
	if emit == nil {
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return procstat.Run(cmd)
	}
	stdout, stderr := &lineLog{emit: emit, level: "info"}, &lineLog{emit: emit, level: "warn"}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := procstat.Run(cmd)
	stdout.flush()
	stderr.flush()
	return err
}

// lineLog forwards each line it receives to the job's log as jsonl.ForwardPipe
// does: a structured log record keeps its fields, and any other line logs at
// level.
type lineLog struct {
	emit    *jsonl.Emitter
	level   string
	mu      sync.Mutex
	pending bytes.Buffer
}

var _ io.Writer = (*lineLog)(nil)

func (l *lineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending.Write(p)
	for {
		line, err := l.pending.ReadString('\n')
		if err != nil {
			l.pending.WriteString(line)
			return len(p), nil
		}
		jsonl.ForwardLine(l.emit, strings.TrimSuffix(line[:len(line)-1], "\r"), l.level)
	}
}

// flush writes the last line, one with no newline.
func (l *lineLog) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending.Len() > 0 {
		jsonl.ForwardLine(l.emit, strings.TrimSuffix(l.pending.String(), "\r"), l.level)
		l.pending.Reset()
	}
}
