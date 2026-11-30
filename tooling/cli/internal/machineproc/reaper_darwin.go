package machineproc

// macOS has no subreaper: the processes a worker's run started outlive a
// worker that ends during the run, as they outlive a CLI that ends then.

func becomeSubreaper() {}

func endOrphans() {}

func reapOrphans() {}

func reapOnExit() {}

// trackWorkers keeps nothing: with no orphans to reap, no worker pid is read.
func trackWorkers(func() map[int]bool) {}
