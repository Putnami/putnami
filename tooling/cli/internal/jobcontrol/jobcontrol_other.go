//go:build !(linux && (amd64 || arm64))

package jobcontrol

// StartInTheBackground runs start. Only linux/amd64 and linux/arm64 ignore
// the job-control signals of a job that is not interactive
// (jobcontrol_linux.go): elsewhere, such a job that sets the terminal's
// attributes in the background of the run's terminal is still stopped by
// SIGTTOU.
func StartInTheBackground(start func() error) error { return start() }

// StartInTheForeground runs start, which starts an interactive job.
func StartInTheForeground(start func() error) error { return start() }
