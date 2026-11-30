// Package jobcontrol keeps a process the CLI starts in the background of its
// terminal from being held for good by job control: a job that is not
// interactive, and a workspace hook. Each runs in a process group of its own,
// outside the terminal's foreground group, where the kernel stops a process
// that sets the terminal's attributes or reads it.
//
// On Linux amd64 and arm64, StartInTheBackground starts such a process with
// SIGTTOU and SIGTTIN ignored; elsewhere it only starts it. On Linux,
// WatchStops finds a process of the group that restored them, or never
// ignored them, and was stopped anyway, so the caller ends the group and says
// why; elsewhere it watches nothing.
package jobcontrol
