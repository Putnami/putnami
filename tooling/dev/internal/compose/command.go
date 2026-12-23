package compose

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/sdk/extension/putnamihome"
	"go.putnami.dev/sdk/extension/resultv2"
)

// CommandPath is the `command` of every result envelope `putnami serve`
// writes through its supervisor, serve-up.
const CommandPath = "serve"

// Request is one `putnami serve` invocation, as putnami hands it to serve-up.
type Request struct {
	Ctx context.Context
	// Workspace is the membership the system plans against.
	Workspace *Workspace
	// Selection is what the invocation selects: the job context's supervisor
	// sets, and whether it named no selector.
	Selection Selection
	// Args are the invocation's flags after putnami consumed its own: those of
	// serve-up, and the serve verb's per-project flags, which reach the
	// selected members' runs as they are.
	Args []string
	// Profile is the deployment profile putnami resolved, which every member
	// run takes as --profile.
	Profile string
	// NoCache is the invocation's --no-cache, which every member run takes.
	NoCache bool
	// FailOnDrift is the invocation's --fail-on-drift, which every member run
	// takes: without it, a member run on this machine warns on drift.
	FailOnDrift bool
	// Flags are serve-up's own flags from the job context's params; nil reads
	// them from Args, as a direct run of serve-up gives them.
	Flags *ServeFlags
	// Output is the output mode putnami resolved for the invocation.
	Output protocolcli.OutputMode
	// Executable is the putnami CLI the members' serve runs start.
	Executable string
	// Home is the Putnami home whose serve state the system uses; empty
	// resolves it from the environment (PUTNAMI_HOME, else .putnami under
	// the user's home directory, else under the workspace root).
	Home string
	// Verbose, Quiet and NoColor are the invocation's --verbose, --quiet and
	// --no-color, which shape the members' serve logs.
	Verbose bool
	Quiet   bool
	NoColor bool
	// Warnings are the warnings of putnami's workspace load for the launch,
	// which putnami already wrote on stderr unless --quiet. Every result
	// envelope the command writes carries them in workspaceWarnings.
	Warnings []protocolcli.WorkspaceWarning
	Stdout   io.Writer
	Stderr   io.Writer
}

// providedDatabaseEnv names the Postgres server a pipeline provides, which
// every member shares: no database is created or dropped on it.
const providedDatabaseEnv = "PUTNAMI_TEST_PG_URL"

// Run starts the system the invocation selects and blocks until the process
// receives SIGINT or SIGTERM, then tears it down. It returns the exit code.
//
// The documents are the system at start and at exit: the result envelope in a
// structured output mode, a short member table otherwise. They are
// compose.Status projections, which carry section names, never configuration
// values. A member that fails, before or after it was ready, leaves the others
// running: its code, phase and last lines go to stderr, and the start document
// marks it down. A failure of the whole start is one envelope whose data names
// the composition, the failed member and what the teardown left behind. Every
// envelope carries the launch's workspace load warnings, Request.Warnings, in
// workspaceWarnings.
//
// The exit status is success only when no member was down at the stop and
// the teardown left nothing behind.
func Run(req Request) int {
	stdout, stderr := req.Stdout, req.Stderr
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	structured := structuredOutput(req.Output)
	emit := func(data any, err error) int {
		return resultv2.EmitWithWarnings(stdout, stderr, req.Output, CommandPath, "", data, err, req.Warnings)
	}

	parsed, err := parseServeArgs(req.Args)
	if err != nil {
		return emit(nil, err)
	}
	if flags := req.Flags; flags != nil {
		// A reset drops data: only the command line asks for one, never a
		// default a workspace option layer puts in the params.
		if flags.ResetDatabases != nil && parsed.resetSet {
			parsed.resetDatabases = *flags.ResetDatabases
		}
		if flags.Watch != nil {
			parsed.watch = *flags.Watch
		}
		if flags.Port != nil {
			parsed.port, parsed.portSet = *flags.Port, true
		}
		if flags.ReadyTimeout != nil {
			parsed.readyTimeout = *flags.ReadyTimeout
		}
	}
	targetPort, err := resolvePort(parsed.port, req.Workspace, req.Selection)
	if err != nil {
		return emit(nil, err)
	}
	readyTimeout, err := resolveReadyTimeout(parsed.readyTimeout)
	if err != nil {
		return emit(nil, err)
	}
	if parsed.resetDatabases && os.Getenv(providedDatabaseEnv) != "" {
		return emit(nil, protocolcli.Usagef("--reset-databases is refused while %s provides the database server: the members share its database, which putnami neither creates nor drops", providedDatabaseEnv))
	}

	signals, stopSignals := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()

	// Each member's serve run renders its serve log on stderr, as the
	// invocation's output flags ask, and it reaches this stderr as it arrives;
	// stdout stays the start and exit documents.
	comp, err := Up(signals, Options{
		Workspace:      req.Workspace,
		Selection:      req.Selection,
		Home:           serveHome(req.Home, req.Workspace),
		TargetPort:     targetPort,
		Watch:          parsed.watch,
		KeepRunning:    true,
		KeepDatabases:  true,
		ResetDatabases: parsed.resetDatabases,
		MemberArgs:     parsed.memberArgs,
		Profile:        req.Profile,
		NoCache:        req.NoCache,
		FailOnDrift:    req.FailOnDrift,
		ReadyTimeout:   readyTimeout,
		Executable:     req.Executable,
		Logs:           stderr,
		MemberDown:     func(err *Error) { writeMemberDown(stderr, err, structured) },
		Verbose:        req.Verbose,
		Quiet:          req.Quiet,
		NoColor:        structured || req.NoColor,
	})
	if err != nil {
		writeDetail(stderr, err, structured)
		return emit(failureData(err), err)
	}
	for _, failure := range comp.StartFailures() {
		writeMemberDown(stderr, failure, structured)
	}

	if err := writeStatus(stdout, req.Output, comp.Status(), req.Warnings); err != nil {
		fmt.Fprintf(stderr, "putnami: %v\n", err)
	}

	comp.Wait(signals)
	down := comp.Down()

	teardown, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	report := comp.Close(teardown)
	cancel()

	status := comp.Status()
	status.Cleanup = &report
	status.Reaped = nil
	var runErr error
	switch {
	case len(down) > 0:
		runErr = newError(CodeMemberDown, strings.Join(down, ", "), PhaseStart, "down when the system stopped")
	case report.State != CleanupClean:
		runErr = fmt.Errorf("composition %s stopped with a partial cleanup: %s", comp.ID(), strings.Join(report.Leftovers, "; "))
	}
	if runErr != nil && structured {
		// The one failure envelope carries the exit document, so a caller
		// reads the cleanup either way.
		return emit(status, runErr)
	}
	if err := writeStatus(stdout, req.Output, status, req.Warnings); err != nil {
		fmt.Fprintf(stderr, "putnami: %v\n", err)
	}
	if runErr == nil {
		return protocolcli.ExitSuccess
	}
	return emit(nil, runErr)
}

// serveArgs are a `putnami serve` invocation's flags: serve-up's own, and
// every other one, in order, for the selected members' runs.
type serveArgs struct {
	port    string
	portSet bool
	// resetSet reports that the command line names --reset-databases.
	resetSet       bool
	readyTimeout   string
	watch          bool
	resetDatabases bool
	memberArgs     []string
}

// parseServeArgs reads serve-up's own flags, --port, --watch (and --no-watch),
// --ready-timeout and --reset-databases, and keeps every other argument, in
// order, for the selected members' serve runs.
//
// It binds words to flags as putnami does (buildCommandParams): a flag with
// neither an inline value nor the no- prefix takes the next word as its value
// when that word is no flag, and putnami hands an inline value as its own word,
// so `--reset-databases=0` arrives as `--reset-databases 0`. A boolean flag's
// value reads as the job context's params read it: true, 1, yes or on, and
// false, 0, no or off. Any other value of a boolean flag, and a word no flag
// takes, can only be a project written after a flag, which putnami promotes to
// the selector only in first position: both are usage errors, before anything
// starts. putnami consumes --watch as a global switch, so serve-up receives
// --no-watch, or --watch only when it runs directly.
func parseServeArgs(args []string) (serveArgs, error) {
	parsed := serveArgs{watch: true}
	strayWord := func(word string) error {
		return protocolcli.Usagef("%q is no flag value: write the project first, `putnami serve %s <flags>`, or select it with --projects", word, word)
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			// Every word after "--" is the members' own, as typed.
			parsed.memberArgs = append(parsed.memberArgs, args[i:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			return parsed, strayWord(arg)
		}
		name, inline, hasInline := strings.Cut(arg, "=")
		negated := strings.HasPrefix(name, "--no-")
		// next is the word putnami binds as this flag's value, if any.
		next := func() (string, bool) {
			if hasInline {
				return inline, true
			}
			if negated || i+1 >= len(args) || !isFlagValueWord(args[i+1]) {
				return "", false
			}
			i++
			return args[i], true
		}
		boolean := func() (bool, error) {
			value, ok := next()
			if !ok {
				return true, nil
			}
			on, known := paramBool(value)
			if !known && hasInline {
				return false, protocolcli.Usagef("%q is not a boolean for %s (true, false, 1, 0, yes, no, on, off)", value, name)
			}
			if !known {
				return false, protocolcli.Usagef("%q is not a boolean for %s (true, false, 1, 0, yes, no, on, off); a project goes first: `putnami serve %s <flags>`", value, name, value)
			}
			return on, nil
		}
		switch name {
		case "--port", "--ready-timeout":
			value, ok := next()
			if !ok {
				return parsed, protocolcli.Usagef("flag %s requires a value", name)
			}
			if name == "--port" {
				parsed.port, parsed.portSet = value, true
			} else {
				parsed.readyTimeout = value
			}
		case "--watch":
			on, err := boolean()
			if err != nil {
				return parsed, err
			}
			parsed.watch = on
		case "--no-watch":
			if hasInline {
				off, known := paramBool(inline)
				if !known {
					return parsed, protocolcli.Usagef("%s=%s is not a boolean (true, false, 1, 0, yes, no, on, off)", name, inline)
				}
				parsed.watch = !off
				continue
			}
			parsed.watch = false
			// `--no-watch=true` arrives as `--no-watch true`: putnami binds
			// no value to a no- flag and reads it as watch off whatever the
			// word, so the word is the negation's own and changes nothing.
			if i+1 < len(args) {
				if _, known := paramBool(args[i+1]); known {
					i++
				}
			}
		case "--reset-databases":
			on, err := boolean()
			if err != nil {
				return parsed, err
			}
			parsed.resetDatabases, parsed.resetSet = on, true
		default:
			// A member's flag, with the word putnami binds as its value.
			parsed.memberArgs = append(parsed.memberArgs, arg)
			if value, ok := next(); ok && !hasInline {
				parsed.memberArgs = append(parsed.memberArgs, value)
			}
		}
	}
	return parsed, nil
}

// isFlagValueWord reports whether putnami binds word as the value of the flag
// before it (isFlagValue in the CLI): it is no flag, or it holds a space.
func isFlagValueWord(word string) bool {
	return !strings.HasPrefix(word, "-") || strings.ContainsFunc(word, unicode.IsSpace)
}

// paramBool reads a boolean as the job context's params read one
// (job.Params.Bool), and reports whether value is in that vocabulary.
func paramBool(value string) (on, known bool) {
	switch value {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	}
	return false, false
}

// ServeFlags are serve-up's own flags as putnami resolved them into the job
// context's params. Run reads them in place of its argv reading.
type ServeFlags struct {
	// Each is nil when the params carry no value for the flag, which then
	// keeps the value Run read from its arguments. ResetDatabases applies only
	// when the arguments name --reset-databases: the params also carry the
	// workspace's option layers, and a reset is never a default.
	ResetDatabases *bool
	Watch          *bool
	Port           *string
	ReadyTimeout   *string
}

// structuredOutput reports whether mode writes documents rather than text.
func structuredOutput(mode protocolcli.OutputMode) bool {
	return mode.IsStructured() || mode == protocolcli.OutputCloudLogging
}

// failureData returns the `data` of a failed composition's envelope: the
// composition error's code, composition id, member, phase and teardown
// report, so a start that failed after acquiring resources says what it left
// behind. Any other error has none.
func failureData(err error) any {
	var composeErr *Error
	if !errors.As(err, &composeErr) {
		return nil
	}
	return failureDocument{
		Code:    composeErr.Code,
		ID:      composeErr.ID,
		Member:  composeErr.Member,
		Phase:   composeErr.Phase,
		Cleanup: composeErr.Cleanup,
		Reaped:  composeErr.Reaped,
	}
}

// failureDocument is the `data` member of a failed composition's envelope. It
// carries no member output.
type failureDocument struct {
	Code    string         `json:"code"`
	ID      string         `json:"id,omitempty"`
	Member  string         `json:"member,omitempty"`
	Phase   string         `json:"phase"`
	Cleanup *CleanupReport `json:"cleanup,omitempty"`
	Reaped  []reapedLease  `json:"reaped,omitempty"`
}

// writeDetail prints the last lines of a failed member's output on stderr, in
// text output only. The output is the workload's own and may repeat the
// configuration it received, so it stays out of the error message and out of
// every structured document.
func writeDetail(stderr io.Writer, err error, structured bool) {
	writeLastOutput(stderr, err, structured)
}

// writeMemberDown reports on stderr a member that failed or stopped while the
// system keeps running: its code, phase and message, then, in text output,
// its last lines.
func writeMemberDown(stderr io.Writer, err *Error, structured bool) {
	fmt.Fprintf(stderr, "putnami: %s\n", err.Error())
	writeLastOutput(stderr, err, structured)
}

// writeLastOutput prints the last lines of a failed member's output.
func writeLastOutput(stderr io.Writer, err error, structured bool) {
	var composeErr *Error
	if structured || !errors.As(err, &composeErr) || len(composeErr.Detail) == 0 {
		return
	}
	fmt.Fprintf(stderr, "last output of %s:\n", composeErr.Member)
	for _, line := range composeErr.Detail {
		fmt.Fprintf(stderr, "  | %s\n", line)
	}
}

// serveHome is the Putnami home whose serve state the system uses: home when
// set, else the one the environment names, else .putnami under the workspace
// root.
func serveHome(home string, ws *Workspace) string {
	if home != "" {
		return home
	}
	if resolved := putnamihome.Resolve(os.Getenv); resolved != "" {
		return resolved
	}
	if ws == nil {
		return ""
	}
	return filepath.Join(ws.Root, putnamihome.DirName)
}

// resolvePort is the --port value for the one selected serveable project,
// nil when the invocation names none: the member then takes its derived port
// on a primary run and an ephemeral one on a secondary run. options.serve.port
// places no member of a system. With several selected projects
// --port is a usage error.
func resolvePort(raw string, ws *Workspace, sel Selection) (*int, error) {
	serveable := make(map[string]bool, len(sel.Serveable))
	for _, id := range sel.Serveable {
		serveable[id] = true
	}
	excluded := make(map[string]bool, len(sel.Excluded))
	for _, id := range sel.Excluded {
		excluded[id] = true
	}
	var selected []*Project
	for _, id := range sortedUnique(sel.Selected) {
		if project := ws.ProjectByID(id); project != nil && !excluded[id] && (sel.Serveable == nil || serveable[id]) {
			selected = append(selected, project)
		}
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if len(selected) > 1 {
		return nil, protocolcli.Usagef("--port sets the port of one member: select one project (`putnami serve <project> --port <n>`)")
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 0 || port > 65535 {
		return nil, protocolcli.Usagef("--port %q is not a TCP port (0-65535; 0 picks an ephemeral port)", raw)
	}
	return &port, nil
}

func resolveReadyTimeout(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return DefaultReadyTimeout, nil
	}
	timeout, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || timeout <= 0 {
		return 0, protocolcli.Usagef("--ready-timeout %q is not a positive duration (for example 60s or 2m)", raw)
	}
	return timeout, nil
}

// writeOpenLines ends the human start output with the addresses a person or a
// program opens for each selected member that is ready: its stable address on
// 127.0.0.1 first, which every client reaches, a test runner's request context
// included, then its shortest front URL, the name a browser resolves. A front
// URL is a name under .localhost that Node's resolver does not answer. The last
// line says the front's own URL is an index of the members, not an app. A
// secondary run opens no front proxy: its lines name the stable address alone.
// The member's own log may name the port its process listens on behind that
// address, which changes at each restart. With several such members, each line
// names its project.
func writeOpenLines(w io.Writer, front string, members []memberStatus) {
	type target struct{ project, address, url string }
	var targets []target
	for _, member := range members {
		if !member.Selected || member.State != StateReady || member.Address == "" {
			continue
		}
		t := target{project: member.Project, address: member.Address}
		if len(member.URLs) > 0 {
			t.url = slices.MinFunc(member.URLs, func(a, b string) int { return len(a) - len(b) })
		}
		targets = append(targets, t)
	}
	if len(targets) == 0 {
		return
	}
	fmt.Fprintln(w)
	for _, target := range targets {
		line := "  open " + target.address
		if target.url != "" {
			line += "  or  " + target.url
		}
		if len(targets) > 1 {
			line += "  (" + target.project + ")"
		}
		fmt.Fprintln(w, line)
	}
	if front != "" {
		fmt.Fprintf(w, "  %s is an index of the members, not an app\n", front)
	}
}

// writeStatus prints a composition document: the result envelope in a
// structured mode, a short member table otherwise. The envelope carries
// warnings, the launch's workspace load warnings, in workspaceWarnings.
func writeStatus(w io.Writer, mode protocolcli.OutputMode, status Status, warnings []protocolcli.WorkspaceWarning) error {
	if structuredOutput(mode) {
		if !mode.IsStructured() {
			mode = protocolcli.OutputJSONL
		}
		result := protocolcli.NewResult(CommandPath, status, nil)
		result.WorkspaceWarnings = warnings
		_, err := protocolcli.WriteResult(w, mode, result)
		return err
	}
	if status.Cleanup == nil {
		for _, reaped := range status.Reaped {
			fmt.Fprintf(w, "  reaped composition %s (%s)\n", reaped.ID, reaped.Target)
			for _, leftover := range reaped.Leftovers {
				fmt.Fprintf(w, "    left behind: %s\n", leftover)
			}
		}
		fmt.Fprintf(w, "  system %s: %d member(s) (isolation %s, %s run)\n", status.ID, len(status.Members), status.Isolation, status.Run)
		if status.Front != "" {
			fmt.Fprintf(w, "    index %s\n", status.Front)
		} else {
			fmt.Fprintf(w, "    secondary run: this worktree's serve lock is held, by another putnami serve of it or, for a few seconds, by a collection of the record a deleted worktree left at its path; ephemeral addresses, no front proxy, databases of this run\n")
		}
		for _, member := range status.Members {
			sections := "no injected configuration"
			if len(member.ConfigSections) > 0 {
				sections = strings.Join(member.ConfigSections, ", ")
			}
			watch := ""
			if member.Watch {
				watch = ", watch"
			}
			fmt.Fprintf(w, "    %s  %s  %s in %dms  (%s%s)\n", member.Project, member.Address, member.State, member.ReadyMs, sections, watch)
			for _, url := range member.URLs {
				fmt.Fprintf(w, "      %s\n", url)
			}
			for _, database := range member.databaseAccess {
				fmt.Fprintf(w, "      database %s: %s\n", database.datasource, database.url)
				if database.open != "" {
					fmt.Fprintf(w, "        open it: %s\n", database.open)
				}
			}
			if member.Failure != nil {
				fmt.Fprintf(w, "      failed: %s (phase %s)\n", member.Failure.Code, member.Failure.Phase)
			}
			for _, note := range member.Notes {
				fmt.Fprintf(w, "      note: %s\n", note)
			}
		}
		for _, excluded := range status.Excluded {
			fmt.Fprintf(w, "    %s  %s  excluded: start it there with `%s`\n", excluded.Project, excluded.Address, excluded.Command)
		}
		for _, skipped := range status.Skipped {
			fmt.Fprintf(w, "    skipped %s: not serveable\n", skipped)
		}
		writeOpenLines(w, status.Front, status.Members)
		return nil
	}
	fmt.Fprintf(w, "  composition %s stopped: cleanup %s\n", status.ID, status.Cleanup.State)
	for _, leftover := range status.Cleanup.Leftovers {
		fmt.Fprintf(w, "    left behind: %s\n", leftover)
	}
	return nil
}
