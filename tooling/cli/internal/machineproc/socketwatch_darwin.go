package machineproc

// watchSocket watches nothing on macOS, whose FSEvents needs cgo: the
// supervisor's idle check notices a removed or replaced socket.
func watchSocket(string, func()) {}
