//go:build !linux

package jobcontrol

// Stopped is a process that job control stopped in the background of its
// terminal. Only Linux watches for one (stop_linux.go).
type Stopped struct {
	PID     int
	Command string
	Signal  string
}

// WatchStops watches nothing outside Linux.
func WatchStops(int, func(Stopped)) (unwatch func()) { return func() {} }

// EndGroup does nothing outside Linux.
func EndGroup(int) {}
