package configcmd

import (
	"os"

	protocolcli "go.putnami.dev/protocol/cli"
	"go.putnami.dev/tooling/cli/internal/commands/shared"
	"go.putnami.dev/tooling/cli/internal/iox"
	"go.putnami.dev/tooling/cli/internal/telemetry"
)

// TelemetryOn enables telemetry collection.
func TelemetryOn() error {
	if err := telemetry.Enable(); err != nil {
		return err
	}
	iox.Fprintln(os.Stdout, "  Telemetry enabled.")
	iox.Fprintln(os.Stdout, "  Anonymous usage data is recorded after the first-run notice.")
	iox.Fprintln(os.Stdout, "  It includes command names, counts, durations, and whether a run is in CI")
	iox.Fprintln(os.Stdout, "  or under a coding agent; never code, paths, identifiers, or personal details.")
	iox.Fprintln(os.Stdout, "  Inspect them with 'putnami telemetry show'.")
	iox.Fprintln(os.Stdout, "  Details and your rights: https://putnami.dev/docs/concepts/cli-telemetry")
	return nil
}

// TelemetryOff disables telemetry collection and removes buffered data.
func TelemetryOff() error {
	if err := telemetry.Disable(); err != nil {
		return err
	}
	iox.Fprintln(os.Stdout, "  Telemetry disabled. Buffered data removed.")
	return nil
}

// TelemetryStatus shows the current telemetry status.
func TelemetryStatus() error {
	cfg := telemetry.Status()
	state := telemetry.EffectiveState()
	iox.Fprintln(os.Stdout)
	if state.Enabled {
		iox.Fprintln(os.Stdout, "  Telemetry: enabled")
	} else {
		iox.Fprintln(os.Stdout, "  Telemetry: disabled")
	}
	iox.Fprintf(os.Stdout, "  Effective rule: %s\n", state.Decision)
	runContext := telemetry.DetectRunContext()
	iox.Fprintf(os.Stdout, "  This run: ci=%s, agent=%s\n", runContext.CI, runContext.Agent)
	if cfg.NoticeShownAt != "" {
		iox.Fprintf(os.Stdout, "  Notice shown: %s\n", cfg.NoticeShownAt)
	}
	iox.Fprintln(os.Stdout)
	return nil
}

// TelemetryShow displays buffered telemetry events.
func TelemetryShow(outputFormat string) error {
	events, err := telemetry.Show()
	if err != nil {
		return err
	}

	if protocolcli.OutputMode(outputFormat).IsStructured() {
		// The data is an array at every count, empty included.
		if events == nil {
			events = []telemetry.Event{}
		}
		return shared.WriteResult(outputFormat, "telemetry show", events, nil)
	}

	if len(events) == 0 {
		iox.Fprintln(os.Stdout, "  No buffered telemetry events.")
		return nil
	}

	iox.Fprintf(os.Stdout, "\n  Buffered events: %d\n\n", len(events))
	for _, ev := range events {
		iox.Fprintf(os.Stdout, "  %s  %s\n", ev.Timestamp, ev.Name)
		if ev.Data != nil {
			for k, v := range ev.Data {
				iox.Fprintf(os.Stdout, "    %s: %v\n", k, v)
			}
		}
	}
	iox.Fprintln(os.Stdout)
	return nil
}
