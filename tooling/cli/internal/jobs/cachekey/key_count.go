package cachekey

import "sync/atomic"

// keysComputed counts the task keys ComputeJobCacheHashWith derived since the
// process started.
var keysComputed atomic.Int64

// KeysComputed is the number of task keys derived since the process started,
// execution and selection keys alike. A test reads it around a run.
func KeysComputed() int64 { return keysComputed.Load() }
