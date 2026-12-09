package agentsession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"go.putnami.dev/tooling/contributor/internal/childenv"
)

// The checks of an edited file.
//
// When an agent edits a file, PostToolUse adds as context the checks that
// apply to it, as `putnami context pack --files <file>` gives them: the
// decisions whose checks read it, the requirements and budgets its tests
// prove, and the architecture boundary its dependency declaration crosses.
// Each check is given once per session; a file no check binds adds nothing,
// and so does a CLI that fails or overruns fileChecksTimeout.

// fileChecksTimeout bounds the CLI call of one edit. A source workspace's
// wrapper may rebuild its CLI first; an edit then goes without its checks.
const fileChecksTimeout = 10 * time.Second

// fileChecksKeysMax bounds the check keys a session remembers as delivered.
const fileChecksKeysMax = 512

// editTools maps each tool whose call edits one file to the input member that
// names it.
var editTools = map[string]string{
	"Edit":         "file_path",
	"Write":        "file_path",
	"MultiEdit":    "file_path",
	"NotebookEdit": "notebook_path",
}

// fileCheck is one entry of `context pack --files --output=json`.
type fileCheck struct {
	Key  string `json:"key"`
	Line string `json:"line"`
}

// fileChecksData is the data of the context pack envelope.
type fileChecksData struct {
	Decisions    []fileCheck    `json:"decisions"`
	Requirements []fileCheck    `json:"requirements"`
	Boundaries   []fileCheck    `json:"boundaries"`
	Omitted      map[string]int `json:"omitted"`
}

// isEditTool reports a tool whose call edits one file.
func isEditTool(toolName string) bool {
	_, ok := editTools[toolName]
	return ok
}

// hookEditChecks answers the context of one edit: the checks of the edited
// file not yet given to the session, or nothing.
func (e *Env) hookEditChecks(ctx context.Context, engine string, input hookInput) (*hookOutput, error) {
	file := editedFile(input)
	if file == "" || e.FileChecks == nil {
		return nil, nil
	}
	root := e.Root
	rel := file
	if filepath.IsAbs(file) {
		var err error
		if rel, err = filepath.Rel(root, file); err != nil {
			return nil, nil
		}
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return nil, nil
	}
	callContext, cancel := context.WithTimeout(ctx, fileChecksTimeout)
	defer cancel()
	checks, err := e.FileChecks(callContext, root, rel)
	if err != nil {
		return nil, fmt.Errorf("read the checks of %s: %w", rel, err)
	}
	path := e.files(engine, input.SessionID).checksPath()
	delivered := readDeliveredChecks(path)
	given := make(map[string]bool, len(delivered))
	for _, key := range delivered {
		given[key] = true
	}
	var lines, keys []string
	for _, section := range [][]fileCheck{checks.Decisions, checks.Requirements, checks.Boundaries} {
		for _, check := range section {
			if check.Key == "" || check.Line == "" || given[check.Key] {
				continue
			}
			lines = append(lines, "- "+boundedText(check.Line, sheetLineMax*2))
			keys = append(keys, check.Key)
		}
	}
	if len(lines) == 0 {
		return nil, nil
	}
	text := fmt.Sprintf("Checks that apply to %s (putnami context pack --files %s):\n%s", rel, rel, strings.Join(lines, "\n"))
	omitted := 0
	for _, section := range []string{"decisions", "requirements", "boundaries"} {
		omitted += checks.Omitted[section]
	}
	if omitted > 0 {
		text += fmt.Sprintf("\n- and %d more: run putnami context pack --files %s", omitted, rel)
	}
	text = truncateBytes(text, hookContextMax)
	if err := writeDeliveredChecks(path, delivered, keys); err != nil {
		return nil, err
	}
	return contextOutput(hookEventPostToolUse, text), nil
}

// editedFile is the file an edit tool's input names, or "".
func editedFile(input hookInput) string {
	member, ok := editTools[input.ToolName]
	if !ok {
		return ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input.ToolInput, &fields); err != nil {
		return ""
	}
	var file string
	if err := json.Unmarshal(fields[member], &file); err != nil {
		return ""
	}
	return strings.TrimSpace(file)
}

// checksPath is the file of the check keys given to the session.
func (f sessionFiles) checksPath() string {
	return strings.TrimSuffix(f.cache, ".json") + ".checks"
}

// readDeliveredChecks reads the keys given to the session, oldest first.
func readDeliveredChecks(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var keys []string
	for _, key := range strings.Split(string(data), "\n") {
		if key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

// writeDeliveredChecks appends keys to delivered and keeps the newest
// fileChecksKeysMax: past it the oldest check can be given again. Two edits
// that run at once may both give a check: a check reaches the agent at least
// once.
func writeDeliveredChecks(path string, delivered, keys []string) error {
	all := append(append([]string(nil), delivered...), keys...)
	if len(all) > fileChecksKeysMax {
		all = all[len(all)-fileChecksKeysMax:]
	}
	return writeFileAtomic(path, []byte(strings.Join(all, "\n")+"\n"))
}

// workspaceFileChecks runs the workspace CLI's `context pack --files file
// --output=json` in root: its putnamiw wrapper when it has one, else the
// putnami on PATH.
func workspaceFileChecks(ctx context.Context, root, file string) (fileChecksData, error) {
	executable := "putnami"
	if runtime.GOOS != "windows" {
		wrapper := filepath.Join(root, "putnamiw")
		if info, err := os.Stat(wrapper); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			executable = wrapper
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fileChecksData{}, err
		}
	}
	command := exec.CommandContext(ctx, executable, "context", "pack", "--files", file, "--output=json") // #nosec G204 -- the workspace's own CLI.
	command.Dir = root
	command.Env = childenv.WithoutHostChannel(os.Environ())
	// A wrapper's child that keeps the output open past the deadline does not
	// hold the hook.
	command.WaitDelay = time.Second
	var stdout bytes.Buffer
	command.Stdout = &stdout
	if err := command.Run(); err != nil {
		return fileChecksData{}, err
	}
	var envelope struct {
		Data fileChecksData `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		return fileChecksData{}, fmt.Errorf("read the context pack answer: %w", err)
	}
	return envelope.Data, nil
}
