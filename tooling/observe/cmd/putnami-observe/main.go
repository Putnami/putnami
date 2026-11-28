// Command putnami-observe is the runtime of the @putnami/observe extension.
//
// Usage:
//
//	putnami-observe __putnami runtime-info   (the runtime handshake)
//	putnami-observe run [flags]              (putnami observe)
//
// Putnami launches it as `putnami observe`, an interactive command that runs
// in the caller's directory, inside a workspace or not. It exits 0 whatever it
// observes, 2 on a usage error, and 1 when it cannot read its job context or
// write its output.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	diag "go.putnami.dev/protocol/diagnostic"
	"go.putnami.dev/protocol/evidence"
	"go.putnami.dev/protocol/job"
	sdkcli "go.putnami.dev/sdk/extension/cli"
	sdkcontext "go.putnami.dev/sdk/extension/context"
	"go.putnami.dev/sdk/extension/runtimeinfo"
	"go.putnami.dev/tooling/observe/internal/level3"
	"go.putnami.dev/tooling/observe/internal/observe"
	"go.putnami.dev/tooling/observe/internal/publish"
	"go.putnami.dev/tooling/observe/internal/relay"
	"go.putnami.dev/tooling/observe/internal/reports"
	"go.putnami.dev/tooling/observe/internal/upload"
)

// extensionName must equal the manifest's name: core compares the runtime
// handshake against the manifest that declared the runtime.
const extensionName = "@putnami/observe"

// runArg routes the executable to the observe command.
const runArg = "run"

// contextFlag carries the job context file the CLI appends to the arguments.
const contextFlag = "--putnamiContext"

// runtimeVersion returns the version of the manifest this runtime is installed
// under, read at run time so the executable links no version of its own and
// its bytes move only with its code (CLI ADR 0139). A runtime outside an
// installed tree answers "".
var runtimeVersion = sync.OnceValue(func() string { return runtimeinfo.ExecutableVersion(extensionName) })

// knownFlags are the flags `putnami observe` takes.
var knownFlags = []string{"base", "head", "junit", "coverage", "sbom", "base-sbom", "architecture", "archunit-classes", "moon-graph", "fetch", "evidence", "upload", "publish", "pants-graph", "bazel-graph", "decisions", "details", "open", "from-evidence", "history"}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	handled, err := runtimeinfo.HandleFromManifest(args, stdout, extensionName)
	if err != nil {
		fmt.Fprintf(stderr, "putnami-observe: %v\n", err)
		return 1
	}
	if handled {
		return 0
	}
	contextFile, args := splitContext(args)
	var launch *job.Context
	if contextFile != "" {
		parsed, err := job.ParseFile(contextFile)
		if err != nil {
			fmt.Fprintf(stderr, "putnami observe: read the job context: %v\n", err)
			return 1
		}
		launch = parsed
	}
	if len(args) == 0 || args[0] != runArg {
		fmt.Fprintln(stderr, "putnami-observe: unknown invocation; this runtime answers the Putnami runtime handshake and `run`")
		return 2
	}
	opts, out, err := parseRun(args[1:], launch)
	if err != nil {
		fmt.Fprintf(stderr, "putnami observe: %v\n", err)
		return 2
	}
	opts.Env = getenv
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if out.fromEvidence != "" {
		return runRelay(ctx, out, getenv, stdout, stderr)
	}
	if out.upload {
		// The code host lookup is a request off the machine: only a run that
		// uploads makes it.
		opts.ProjectID = func(ctx context.Context, provider, host, path string) (string, error) {
			return publish.ProjectID(ctx, publishClient, getenv, provider, host, path)
		}
	}
	if out.history > 0 {
		return runHistory(ctx, opts, out, getenv, stdout, stderr)
	}
	o := observe.Run(ctx, opts)
	uploaded, reportURL, preview, diags := writeAndUpload(ctx, o, out, getenv, stderr)
	o.Diagnostics = append(o.Diagnostics, diags...)
	if out.open && reportURL != "" {
		if _, inCI := evidence.DetectCISystem(getenv); !inCI {
			if err := openBrowser(reportURL); err != nil {
				fmt.Fprintf(stderr, "putnami observe: the browser did not open (%v); open %s\n", err, reportURL)
			}
		}
	}
	if out.publish {
		o.Diagnostics = append(o.Diagnostics, publish.Run(ctx, publish.Request{
			Observation: o, Upload: uploaded, ReportURL: reportURL, Preview: preview, Getenv: getenv, Client: publishClient, Output: stderr,
		})...)
	}
	if out.json {
		if err := observe.WriteJSON(stdout, o); err != nil {
			fmt.Fprintf(stderr, "putnami observe: %v\n", err)
			return 1
		}
		return 0
	}
	write := observe.WriteText
	if out.details {
		write = observe.WriteDetails
	}
	err = write(stdout, o)
	if err == nil {
		_, err = fmt.Fprintln(stdout, upload.Next(upload.Step{Getenv: getenv, Upload: uploaded, ReportURL: reportURL}))
	}
	if err != nil {
		fmt.Fprintf(stderr, "putnami observe: %v\n", err)
		return 1
	}
	return 0
}

// outputs are what a run writes besides its summary.
type outputs struct {
	// evidence is the absolute path of the evidence document, "" for none.
	evidence string
	// upload hands the evidence document to the evidence reporter.
	upload bool
	// json prints the observation as one JSON document.
	json bool
	// publish posts a commit status and a summary note on the pull or merge
	// request.
	publish bool
	// details prints the detailed summary instead of the short one.
	details bool
	// open uploads with sign-in and opens the report outside a CI.
	open bool
	// fromEvidence is the absolute path of a kept evidence document to relay
	// instead of observing, "" for none.
	fromEvidence string
	// history is the window --history observes, 0 for a run on one change.
	history time.Duration
}

// relayExclusive are the flags --from-evidence refuses: it observes nothing,
// writes no document and opens no browser.
var relayExclusive = []string{"base", "head", "junit", "coverage", "sbom", "base-sbom", "architecture", "archunit-classes", "moon-graph", "fetch", "evidence", "pants-graph", "bazel-graph", "decisions", "details", "open"}

// runRelay relays the evidence document a fork's run kept: it checks it
// against the workflow_run job, uploads it on --upload and publishes it on
// --publish. It exits 0 whatever it refuses.
func runRelay(ctx context.Context, out outputs, getenv func(string) string, stdout, stderr io.Writer) int {
	r := relay.Load(ctx, relay.Request{Path: out.fromEvidence, Getenv: getenv, Client: publishClient})
	diags := slices.Clone(r.Diagnostics)
	uploaded, reportURL := publish.NotUploaded, ""
	var preview *level3.Preview
	if out.upload {
		if r.Document == nil {
			uploaded = publish.UploadFailed
		} else {
			var upDiags []diag.Diagnostic
			uploaded, reportURL, preview, upDiags = uploadDocument(ctx, r.Document, getenv, stderr)
			diags = append(diags, upDiags...)
		}
	}
	if out.publish && r.Document != nil {
		diags = append(diags, publish.Run(ctx, publish.Request{
			Observation: r.Observation, Upload: uploaded, ReportURL: reportURL, Preview: preview, Getenv: getenv, Client: publishClient, Output: stderr,
		})...)
	}
	if out.json {
		r.Observation.Diagnostics = append(r.Observation.Diagnostics, diags[len(r.Diagnostics):]...)
		if err := observe.WriteJSON(stdout, r.Observation); err != nil {
			fmt.Fprintf(stderr, "putnami observe: %v\n", err)
			return 1
		}
		return 0
	}
	err := relay.WriteText(stdout, r, diags)
	if err == nil && r.Document != nil {
		_, err = fmt.Fprintln(stdout, upload.Next(upload.Step{Getenv: getenv, Upload: uploaded, ReportURL: reportURL}))
	}
	if err != nil {
		fmt.Fprintf(stderr, "putnami observe: %v\n", err)
		return 1
	}
	return 0
}

// uploadDocument writes doc to a temporary file and hands it to the evidence
// reporter.
func uploadDocument(ctx context.Context, doc *evidence.Document, getenv func(string) string, stderr io.Writer) (publish.Upload, string, *level3.Preview, []diag.Diagnostic) {
	dir, err := os.MkdirTemp("", "putnami-evidence-")
	if err != nil {
		return publish.UploadFailed, "", nil, upload.Skipped()
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "evidence.json")
	data, err := json.Marshal(doc)
	if err == nil {
		err = os.WriteFile(path, append(data, '\n'), 0o600)
	}
	if err != nil {
		return publish.UploadFailed, "", nil, upload.Skipped()
	}
	reportURL, preview, diags := upload.Run(ctx, upload.Request{Path: path, Getenv: getenv, Output: stderr})
	if len(diags) > 0 {
		return publish.UploadFailed, "", nil, diags
	}
	return publish.Uploaded, reportURL, preview, nil
}

// openBrowser opens the report URL outside a CI. Tests replace it.
var openBrowser = upload.OpenBrowser

// publishClient sends the requests of --publish; nil is the default client.
// Tests replace it.
var publishClient *http.Client

// writeAndUpload writes the evidence document when --evidence or --upload asks
// for it, hands it to the evidence reporter on --upload, and returns what the
// upload did, the report URL and the level 3 preview the reporter answered
// and the diagnostics of both. Without --evidence the document lives in a temporary file for the
// upload alone.
func writeAndUpload(ctx context.Context, o observe.Observation, out outputs, getenv func(string) string, stderr io.Writer) (publish.Upload, string, *level3.Preview, []diag.Diagnostic) {
	path := out.evidence
	if path == "" && out.upload {
		dir, err := os.MkdirTemp("", "putnami-evidence-")
		if err != nil {
			return publish.UploadFailed, "", nil, upload.Skipped()
		}
		defer os.RemoveAll(dir)
		path = filepath.Join(dir, "evidence.json")
	}
	if path == "" {
		return publish.NotUploaded, "", nil, nil
	}
	diags := observe.WriteEvidence(path, o, time.Now())
	if !out.upload {
		return publish.NotUploaded, "", nil, diags
	}
	if len(diags) > 0 {
		return publish.UploadFailed, "", nil, append(diags, upload.Skipped()...)
	}
	_, inCI := evidence.DetectCISystem(getenv)
	reportURL, preview, diags := upload.Run(ctx, upload.Request{Path: path, Getenv: getenv, Output: stderr, SignIn: out.open && !inCI})
	if len(diags) > 0 {
		return publish.UploadFailed, "", nil, diags
	}
	return publish.Uploaded, reportURL, preview, nil
}

// parseRun reads the flags of `run` against the job context, nil outside
// Putnami, and returns the options and what the run writes.
func parseRun(args []string, launch *job.Context) (observe.Options, outputs, error) {
	for _, arg := range args {
		if len(arg) == 0 || arg[0] != '-' {
			continue
		}
		name := flagName(arg)
		if !slices.Contains(knownFlags, name) {
			return observe.Options{}, outputs{}, fmt.Errorf("unknown flag %s", arg)
		}
	}
	if positional := positionals(args); len(positional) > 0 {
		return observe.Options{}, outputs{}, fmt.Errorf("takes no argument, got %q", positional[0])
	}
	flags := sdkcli.ParseFlags(args)
	fetch, err := boolFlag(flags, "fetch", true)
	if err != nil {
		return observe.Options{}, outputs{}, err
	}
	uploadFlag, err := boolFlag(flags, "upload", false)
	if err != nil {
		return observe.Options{}, outputs{}, err
	}
	publishFlag, err := boolFlag(flags, "publish", false)
	if err != nil {
		return observe.Options{}, outputs{}, err
	}
	details, err := boolFlag(flags, "details", false)
	if err != nil {
		return observe.Options{}, outputs{}, err
	}
	openFlag, err := boolFlag(flags, "open", false)
	if err != nil {
		return observe.Options{}, outputs{}, err
	}
	if _, ok := flags["from-evidence"]; ok {
		for _, name := range relayExclusive {
			if _, set := flags[name]; set {
				return observe.Options{}, outputs{}, fmt.Errorf("--from-evidence relays a kept document and observes nothing, so it takes no --%s", name)
			}
		}
	}
	history, err := historyFlag(flags)
	if err != nil {
		return observe.Options{}, outputs{}, err
	}
	if history > 0 {
		if flags["fetch"] == "true" {
			return observe.Options{}, outputs{}, fmt.Errorf("--history reads the local clone and fetches nothing: run git fetch first instead of --fetch")
		}
		for _, name := range historyConflicts {
			if _, ok := flags[name]; ok {
				return observe.Options{}, outputs{}, fmt.Errorf("--history observes each commit against its parent without reports: it does not take --%s", name)
			}
		}
	}
	for _, name := range []string{"base", "head", "junit", "coverage", "sbom", "base-sbom", "architecture", "archunit-classes", "evidence", "moon-graph", "pants-graph", "bazel-graph", "decisions", "from-evidence"} {
		if value, ok := flags[name]; ok && (value == "" || value == "true") {
			return observe.Options{}, outputs{}, fmt.Errorf("--%s needs a value", name)
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return observe.Options{}, outputs{}, err
	}
	opts := observe.Options{
		Dir:             dir,
		JUnit:           reports.SplitList(flags["junit"]),
		Coverage:        reports.SplitList(flags["coverage"]),
		SBOM:            reports.SplitList(flags["sbom"]),
		BaseSBOM:        reports.SplitList(flags["base-sbom"]),
		Architecture:    reports.SplitList(flags["architecture"]),
		ArchUnitClasses: reports.SplitList(flags["archunit-classes"]),
		Decisions:       reports.SplitList(flags["decisions"]),
		Fetch:           fetch,
		Producer:        observe.Producer{Name: extensionName, Version: runtimeVersion()},
		Resolve:         func(p string) string { return absolute(dir, sdkcontext.ResolvePath(launch, p)) },
	}
	if flags["moon-graph"] != "" {
		opts.MoonGraph = opts.Resolve(flags["moon-graph"])
	}
	if flags["pants-graph"] != "" {
		opts.PantsGraph = opts.Resolve(flags["pants-graph"])
	}
	if flags["bazel-graph"] != "" {
		opts.BazelGraph = opts.Resolve(flags["bazel-graph"])
	}
	opts.Overrides.Base = flags["base"]
	opts.Overrides.Head = flags["head"]
	out := outputs{upload: uploadFlag || openFlag, publish: publishFlag, details: details, open: openFlag, history: history}
	if launch != nil {
		switch launch.Params.String("output") {
		case "json", "jsonl", "cloud-logging":
			out.json = true
		}
	}
	if flags["evidence"] != "" {
		out.evidence = opts.Resolve(flags["evidence"])
	}
	if flags["from-evidence"] != "" {
		out.fromEvidence = opts.Resolve(flags["from-evidence"])
	}
	return opts, out, nil
}

// historyConflicts are the flags a --history run refuses: each names a base,
// a head, a report or an export of one commit, or posts on a change request.
var historyConflicts = []string{"base", "head", "junit", "coverage", "sbom", "base-sbom", "architecture", "archunit-classes", "moon-graph", "pants-graph", "bazel-graph", "publish", "details", "from-evidence"}

// historyFlag reads --history: absent or --no-history is 0, a bare
// --history the default window, else the duration it names.
func historyFlag(flags map[string]string) (time.Duration, error) {
	value, ok := flags["history"]
	switch {
	case !ok, value == "false":
		return 0, nil
	case value == "true":
		value = ""
	}
	return observe.ParseHistoryWindow(value)
}

// boolFlag reads a boolean flag: absent is fallback, --name is true and
// --no-name is false.
func boolFlag(flags map[string]string, name string, fallback bool) (bool, error) {
	switch value, ok := flags[name]; {
	case !ok:
		return fallback, nil
	case value == "true":
		return true, nil
	case value == "false":
		return false, nil
	default:
		return false, fmt.Errorf("--%s takes no value, got %q", name, value)
	}
}

// flagName returns the name of a flag token, without dashes, value or the
// no- negation.
func flagName(arg string) string {
	name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	if negated, ok := strings.CutPrefix(name, "no-"); ok {
		return negated
	}
	return name
}

// positionals returns the arguments that are neither a flag nor a flag's
// value, by the rule sdkcli.ParseFlags reads values with.
func positionals(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			out = append(out, arg)
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if strings.Contains(name, "=") || strings.HasPrefix(name, "no-") {
			continue
		}
		if i+1 < len(args) && (!strings.HasPrefix(args[i+1], "-") || strings.ContainsFunc(args[i+1], unicode.IsSpace)) {
			i++
		}
	}
	return out
}

// splitContext removes the --putnamiContext <file> pairs and returns the last
// file.
func splitContext(args []string) (string, []string) {
	file := ""
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == contextFlag && i+1 < len(args) {
			file = args[i+1]
			i++
			continue
		}
		out = append(out, args[i])
	}
	return file, out
}

func absolute(dir, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}
