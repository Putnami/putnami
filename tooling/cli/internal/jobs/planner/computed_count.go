package planner

import "sync/atomic"

// plansComputed counts the plans Plan computed since the process started.
var plansComputed atomic.Int64

// PlansComputed is the number of plans Plan computed since the process
// started. A test reads it around a run.
func PlansComputed() int64 { return plansComputed.Load() }
