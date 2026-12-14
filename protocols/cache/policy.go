package cache

import "strings"

// Remote-cache eligibility policy. These helpers operate purely on the wire
// contract's own fields so the build-system client and the cloud server make
// the SAME decision about which keys participate in remote caching. A key is
// remote-eligible unless its task is side-effecting: no duration or size rule
// leaves a result out of the shared cache.

// sideEffectingCommands are task commands whose execution has external side
// effects. Their results must never be served from or written to a shared
// cache — doing so would skip the side effect itself (e.g. an artifact that is
// reported as published but never actually pushed).
var sideEffectingCommands = map[string]bool{
	"publish": true,
}

// commandOf returns the root command of a task name, i.e. the segment before
// the first "~" ("publish~npm" → "publish"); a task with no "~" is its own
// command.
func commandOf(task string) string {
	if i := strings.IndexByte(task, '~'); i >= 0 {
		return task[:i]
	}
	return task
}

// SideEffectingTask reports whether task (e.g. "publish~npm") belongs to a
// side-effecting command and must never be remote-cached.
func SideEffectingTask(task string) bool {
	return sideEffectingCommands[commandOf(task)]
}
