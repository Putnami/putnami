package telemetry

import (
	"fmt"
	"slices"
	"strings"
	"time"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/protocol/telemetry/cliusage"
)

// allowedCommands comes from the shared wire contract so producer and receiver
// enforce the exact same aggregate-key vocabulary.
var allowedCommands = func() map[string]struct{} {
	allowed := make(map[string]struct{}, len(cliusage.Commands))
	for _, command := range cliusage.Commands {
		allowed[command] = struct{}{}
	}
	return allowed
}()

// FlagPresence records whether the small, allowlisted telemetry flags were
// present in the invocation. Values are deliberately not retained.
type FlagPresence struct {
	Impacted bool
	Coverage bool
	Output   bool
	NoCache  bool
	Projects bool
	Watch    bool
}

// FirstPartyScope is the extension-name scope of Putnami's own extensions.
const FirstPartyScope = "@putnami/"

// SessionStart contains the closed-vocabulary dimensions of a session-start
// event. A command is recorded only when it is in the shared command
// vocabulary and an extension of FirstPartyScope declares it public; every
// other command is omitted, and a repeated command is recorded once.
type SessionStart struct {
	Commands []string
	// Declarers maps a command to the names of the loaded extensions that
	// declare it public. It decides which commands are recorded and is never
	// recorded itself.
	Declarers   map[string][]string
	Projects    int
	Jobs        int
	Flags       FlagPresence
	Interactive bool
}

// recordedCommands returns the commands of session that a session-start
// event records, in request order, each once and at most cliusage.MaxCommands
// of them: the receiver drops a record that repeats a command or names more.
func recordedCommands(session SessionStart) []string {
	commands := make([]string, 0, min(len(session.Commands), cliusage.MaxCommands))
	for _, command := range session.Commands {
		if len(commands) == cliusage.MaxCommands {
			break
		}
		if _, allowed := allowedCommands[command]; !allowed || slices.Contains(commands, command) {
			continue
		}
		if declaredByFirstParty(session.Declarers[command]) {
			commands = append(commands, command)
		}
	}
	return commands
}

// declaredByFirstParty reports whether an extension of FirstPartyScope is
// among declarers.
func declaredByFirstParty(declarers []string) bool {
	for _, name := range declarers {
		if strings.HasPrefix(name, FirstPartyScope) {
			return true
		}
	}
	return false
}

// SessionEnd contains the closed-vocabulary dimensions of a session-end event.
// ErrorCategory is derived from ExitCode rather than accepting arbitrary text.
type SessionEnd struct {
	ExitCode    int
	DurationMS  int64
	Interactive bool
}

// TrackSessionStart records the fixed session-start telemetry shape, with the
// run context of the client.
func (c *Client) TrackSessionStart(session SessionStart) {
	runContext := c.runContext.orNone()
	c.track(Event{
		Name: cliusage.EventSessionStart,
		Data: map[string]any{
			cliusage.AttrCI:           runContext.CI,
			cliusage.AttrAgent:        runContext.Agent,
			cliusage.AttrCommands:     recordedCommands(session),
			cliusage.AttrProjects:     session.Projects,
			cliusage.AttrJobs:         session.Jobs,
			cliusage.AttrInteractive:  session.Interactive,
			cliusage.AttrFlagImpacted: session.Flags.Impacted,
			cliusage.AttrFlagCoverage: session.Flags.Coverage,
			cliusage.AttrFlagOutput:   session.Flags.Output,
			cliusage.AttrFlagNoCache:  session.Flags.NoCache,
			cliusage.AttrFlagProjects: session.Flags.Projects,
			cliusage.AttrFlagWatch:    session.Flags.Watch,
		},
	})
}

// TrackSessionEnd records the fixed session-end telemetry shape, with the run
// context of the client and whether this session end is the machine's first of
// its UTC ISO week and of its UTC month.
func (c *Client) TrackSessionEnd(session SessionEnd) {
	c.trackSessionEndAt(session, time.Now().UTC())
}

func (c *Client) trackSessionEndAt(session SessionEnd, now time.Time) {
	if !c.CanCollect() {
		return
	}
	firstOfWeek, firstOfMonth := c.claimRunPeriods(now)
	runContext := c.runContext.orNone()
	data := map[string]any{
		cliusage.AttrSuccess:      session.ExitCode == protocolcli.ExitSuccess,
		cliusage.AttrDuration:     session.DurationMS,
		cliusage.AttrInteractive:  session.Interactive,
		cliusage.AttrCI:           runContext.CI,
		cliusage.AttrAgent:        runContext.Agent,
		cliusage.AttrFirstOfWeek:  firstOfWeek,
		cliusage.AttrFirstOfMonth: firstOfMonth,
	}
	if category, failed := errorCategoryForExitCode(session.ExitCode); failed {
		data[cliusage.AttrErrorCategory] = category
	}

	c.track(Event{Name: cliusage.EventSessionEnd, Data: data})
}

// The commands of cliusage.FirstRunCommands, whose first run on a machine the
// CLI reports.
const (
	FirstRunInit  = "init"
	FirstRunServe = "serve"
)

// FirstRun is the closed shape of a first-run:outcome record: a command of
// cliusage.FirstRunCommands and whether its first run on this machine
// succeeded.
type FirstRun struct {
	Command string
	Success bool
}

// ReportFirstRun records the outcome of the machine's first run of
// run.Command and flushes it to the local buffer, and reports whether this
// report claimed the command. Only the first report of an armed command
// counts: it disarms the command whether or not this run may collect, so a
// later run never reports as the first one.
func (c *Client) ReportFirstRun(run FirstRun) bool {
	if !c.claimFirstRun(run.Command) {
		return false
	}
	runContext := c.runContext.orNone()
	c.track(Event{
		Name: cliusage.EventFirstRunOutcome,
		Data: map[string]any{
			cliusage.AttrCommand: run.Command,
			cliusage.AttrSuccess: run.Success,
			cliusage.AttrCI:      runContext.CI,
			cliusage.AttrAgent:   runContext.Agent,
		},
	})
	_ = c.Flush()
	return true
}

func errorCategoryForExitCode(exitCode int) (string, bool) {
	switch exitCode {
	case protocolcli.ExitSuccess:
		return "", false
	case protocolcli.ExitUsage:
		return cliusage.ErrorCategoryUsage, true
	case protocolcli.ExitAuth:
		return cliusage.ErrorCategoryAuth, true
	case protocolcli.ExitAPI:
		return cliusage.ErrorCategoryAPI, true
	default:
		return cliusage.ErrorCategoryFailure, true
	}
}

// validateEventVocabulary is the data-minimization backstop. Session and
// first-run events are constructed only in this package, and this guard keeps
// additions to their attributes and string values inside the compiled-in
// vocabulary. It sources the allow/require sets, command names, the first-run
// commands, and the error-category enum from the shared
// cliusage package.
func validateEventVocabulary(event Event) error {
	allowedAttributes, knownEvent := cliusage.AllowedAttributes[event.Name]
	if !knownEvent {
		return fmt.Errorf("telemetry event %q is not in the vocabulary", event.Name)
	}
	for key, value := range event.Data {
		if _, allowed := allowedAttributes[key]; !allowed {
			return fmt.Errorf("telemetry attribute %q is not in the vocabulary", key)
		}
		switch key {
		case cliusage.AttrCommands:
			commands, ok := value.([]string)
			if !ok {
				return fmt.Errorf("telemetry commands must be []string, got %T", value)
			}
			for _, command := range commands {
				if _, allowed := allowedCommands[command]; !allowed {
					return fmt.Errorf("telemetry command %q is not in the command registry", command)
				}
			}
		case cliusage.AttrCommand:
			command, ok := value.(string)
			if !ok {
				return fmt.Errorf("telemetry command must be string, got %T", value)
			}
			if !cliusage.IsFirstRunCommand(command) {
				return fmt.Errorf("telemetry first-run command %q is not in the vocabulary", command)
			}
		case cliusage.AttrErrorCategory:
			category, ok := value.(string)
			if !ok {
				return fmt.Errorf("telemetry error category must be string, got %T", value)
			}
			if !cliusage.IsErrorCategory(category) {
				return fmt.Errorf("telemetry error category %q is not in the vocabulary", category)
			}
		case cliusage.AttrCI, cliusage.AttrAgent:
			text, ok := value.(string)
			if !ok {
				return fmt.Errorf("telemetry attribute %q must be string, got %T", key, value)
			}
			if !cliusage.IsStringAttributeValue(key, text) {
				return fmt.Errorf("telemetry %s %q is not in the vocabulary", key, text)
			}
		case cliusage.AttrProjects, cliusage.AttrJobs:
			if _, ok := value.(int); !ok {
				return fmt.Errorf("telemetry attribute %q must be int, got %T", key, value)
			}
		case cliusage.AttrDuration:
			if _, ok := value.(int64); !ok {
				return fmt.Errorf("telemetry duration must be int64, got %T", value)
			}
		default:
			if _, ok := value.(bool); !ok {
				return fmt.Errorf("telemetry attribute %q must be bool, got %T", key, value)
			}
		}
	}
	for key := range cliusage.RequiredAttributes[event.Name] {
		if _, present := event.Data[key]; !present {
			return fmt.Errorf("telemetry event %q is missing required attribute %q", event.Name, key)
		}
	}
	if event.Name == cliusage.EventSessionEnd {
		success, ok := event.Data[cliusage.AttrSuccess].(bool)
		if !ok {
			return fmt.Errorf("telemetry success must be bool, got %T", event.Data[cliusage.AttrSuccess])
		}
		_, hasCategory := event.Data[cliusage.AttrErrorCategory]
		if success && hasCategory {
			return fmt.Errorf("successful telemetry session cannot have an error category")
		}
		if !success && !hasCategory {
			return fmt.Errorf("failed telemetry session must have an error category")
		}
	}
	return nil
}
