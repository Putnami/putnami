package finalize

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	collab "go.putnami.dev/protocol/collaboration"
	wire "go.putnami.dev/protocol/extension/hostrpc"
	features "go.putnami.dev/protocol/features"
	job "go.putnami.dev/protocol/job"

	"go.putnami.dev/tooling/contributor/internal/screens"
)

// Host is what the command reaches through the putnami process that
// launched it: the collaboration providers, the owners of workspace paths,
// and restored verification reports. host.Channel is one.
type Host interface {
	Call(ctx context.Context, contract, operation string, input json.RawMessage) (collab.Envelope, error)
	Owners(ctx context.Context, paths []string) ([]wire.PathOwners, error)
	Recover(root string, report features.VerificationReportRef) ([]byte, error)
}

// Command is one run of `putnami change finalize`.
type Command struct {
	// Root is the workspace root, the directory putnami launches the
	// command in.
	Root string
	// ContextFile is the job context putnami passes with --putnamiContext.
	// Empty means none: the command then writes the text lines.
	ContextFile string
	Host        Host
	Stdout      io.Writer
	Stderr      io.Writer

	// Git, Wait, Now and Stages exist for tests: production leaves them
	// nil, and Stages then reads the agent session store.
	Git    Git
	Wait   func(context.Context, time.Duration) error
	Now    func() time.Time
	Stages SessionStages
}

func (c Command) stages() SessionStages {
	if c.Stages != nil {
		return c.Stages
	}
	return AgentSessionStages(c.Root)
}

// Run runs the command with args, the flags after `change finalize`, and
// returns the exit code: 2 for a usage error, 1 for a failure, 0 for a
// published proposal or one the branch already merged. A refused auto-merge
// request is reported on standard error and still exits 0.
func (c Command) Run(ctx context.Context, args []string) int {
	output := ""
	if c.ContextFile != "" {
		launch, err := job.ParseFile(c.ContextFile)
		if err != nil {
			fmt.Fprintf(c.Stderr, "change finalize: %v\n", err)
			return 1
		}
		if selection := refusedSelection(launch); selection != "" {
			fmt.Fprintf(c.Stderr, "change finalize takes no %s selection\n", selection)
			return 2
		}
		output = launch.Params.String("output")
	}
	options, err := ParseOptions(args)
	if err != nil {
		fmt.Fprintf(c.Stderr, "change finalize: %v\n", err)
		return 2
	}
	owners := onceOwners(c.Host.Owners)
	f := Finalizer{Root: c.Root, Git: c.Git, Wait: c.Wait, Now: c.Now, Call: c.Host.Call,
		Verify: DossierVerify(c.Root, c.Host.Recover), Workflow: HostedWorkflowVerify(c.Root, c.Host.Recover),
		Stages: c.stages(), Screens: HostScreens(c.Root, owners)}
	result, err := f.Run(ctx, options)
	if err != nil {
		fmt.Fprintf(c.Stderr, "change finalize: %v\n", err)
		return 1
	}
	for _, line := range result.Stripped {
		fmt.Fprintf(c.Stderr, "change finalize: removed line %d of the %s, which names an agent (%s): %s\n", line.Line, line.Field, line.Kind, line.Text)
	}
	merged := result.State == collab.ProposalStateMerged
	if merged {
		fmt.Fprintf(c.Stderr, "change finalize: proposal %s/%s is already merged; nothing was published\n", result.ProposalRef.Source, result.ProposalRef.ID)
	}
	if strings.HasPrefix(result.Gate, queueGatePrefix) {
		fmt.Fprintf(c.Stderr, "change finalize: the gate is the %s: the run waited for no check on the head\n", result.Gate)
	}
	if result.AutoMerge != nil && !result.AutoMerge.Enabled {
		fmt.Fprintf(c.Stderr, "change finalize: auto-merge is not on: %s; the proposal stays ready for review\n", result.AutoMerge.Refusal)
	}
	reportScreenshotsUpload(c.Stderr, result.ScreenshotsUpload)
	if protocolcli.OutputMode(output).IsMachineReadable() {
		data, err := json.Marshal(result)
		if err != nil {
			fmt.Fprintf(c.Stderr, "change finalize: %v\n", err)
			return 1
		}
		fmt.Fprintln(c.Stdout, string(data))
		return 0
	}
	ref, _ := json.Marshal(result.ProposalRef)
	fmt.Fprintf(c.Stdout, "PROPOSAL_REF=%s\n", ref)
	if result.ProposalURL != "" {
		fmt.Fprintf(c.Stdout, "PROPOSAL_URL=%s\n", result.ProposalURL)
	}
	if result.DeliveryRecord != nil {
		// DELIVERY_RECORD is the record of what the session owes the
		// hosted gate and the merge.
		fmt.Fprintf(c.Stdout, "DELIVERY_RECORD=%s\n", result.DeliveryRecord.Path)
	}
	if result.ChangeURL != "" {
		// CHANGE_URL is the change page in the proposals provider's console.
		fmt.Fprintf(c.Stdout, "CHANGE_URL=%s\n", result.ChangeURL)
	}
	if merged {
		fmt.Fprintf(c.Stdout, "PROPOSAL_STATE=%s\n", result.State)
	}
	if result.AutoMerge != nil {
		// AUTO_MERGE names the method auto-merge is on with, or off.
		state := "off"
		if result.AutoMerge.Enabled {
			state = string(result.AutoMerge.Method)
		}
		fmt.Fprintf(c.Stdout, "AUTO_MERGE=%s\n", state)
	}
	return 0
}

// reportScreenshotsUpload writes what became of the accepted screenshots:
// one line per manifest the provider stored, and a warning when it stored
// none.
func reportScreenshotsUpload(stderr io.Writer, upload *ScreenshotsUpload) {
	if upload == nil {
		return
	}
	for _, manifest := range upload.Manifests {
		fmt.Fprintf(stderr, "change finalize: uploaded the screenshots of %s: %s, %s sent\n", manifest.Project,
			screens.Plural(manifest.Captures, "capture"), screens.Plural(manifest.Uploaded, "file"))
	}
	if upload.Skipped != "" {
		fmt.Fprintf(stderr, "change finalize: warning: the screenshots were not uploaded: %s; the verification comment is unchanged\n", upload.Skipped)
	}
}

// refusedSelection names the project selection flag the launch carries, in
// the order the core checks them, or returns "" when it carries none.
// putnami forwards --projects raw, and writes it for --all and --impacted
// too. A tag or exclusion filter reaches the command only as a scoped
// selection, which does not say which of the three filters narrowed it.
func refusedSelection(launch *job.Context) string {
	selection := launch.Selection
	switch {
	case launch.Params.String("projects") != "":
		return "--projects"
	case launch.Params.Bool("all", false):
		return "--all"
	case selection != nil && selection.Mode == job.SelectionModeImpacted:
		return "--impacted"
	case launch.Params.String("baseline") != "":
		return "--baseline"
	case selection != nil && selection.Scoped:
		return "--tag, --exclude-tag or --exclude"
	}
	return ""
}
