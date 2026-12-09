package store

import (
	"runtime"
)

// measureAllocs returns the allocations and bytes one call of fn makes, on
// average over a fixed number of calls, the way testing.AllocsPerRun counts
// them, bytes included.
func measureAllocs(fn func()) (allocs, bytes float64) {
	const runs = 100
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	fn()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < runs; i++ {
		fn()
	}
	runtime.ReadMemStats(&after)
	return float64(after.Mallocs-before.Mallocs) / runs, float64(after.TotalAlloc-before.TotalAlloc) / runs
}
