//go:build !unix

package markedrun

// lowerProcessPriority leaves the priority as it is where the host has no
// niceness to set.
func lowerProcessPriority(int, int) {}
