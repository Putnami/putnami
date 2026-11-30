//go:build !(linux && (amd64 || arm64))

package scheduler

// startOutsideJobControl runs start. Only linux/amd64 and linux/arm64 ignore
// the job-control signals of a job that is not interactive
// (jobcontrol_linux.go): elsewhere, such a job that sets the terminal's
// attributes in the background of the run's terminal is still stopped by
// SIGTTOU.
func startOutsideJobControl(start func() error) error { return start() }

// startInTheForeground runs start, which starts an interactive job.
func startInTheForeground(start func() error) error { return start() }
