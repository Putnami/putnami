package cache

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

func TestSideEffectingTask(t *testing.T) {
	spectest.Proves(t, "cache/remote-cache-contract", "side-effecting-tasks-stay-local", "publish-is-side-effecting")
	cases := map[string]bool{
		"publish":         true,
		"publish~npm":     true,
		"publish~docker":  true,
		"build":           false,
		"build~transpile": false,
		"test~unit":       false,
		"":                false,
	}
	for task, want := range cases {
		if got := SideEffectingTask(task); got != want {
			t.Errorf("SideEffectingTask(%q) = %v, want %v", task, got, want)
		}
	}
}

// TestRemoteEligibility_SideEffectsOnly pins that remote eligibility reads the
// task alone: a side-effecting task stays local whatever its build, and every
// other task is eligible whatever its duration or output size.
func TestRemoteEligibility_SideEffectsOnly(t *testing.T) {
	spectest.Proves(t, "cache/remote-cache-contract", "side-effecting-tasks-stay-local", "every-other-task-is-eligible")
	tests := []struct {
		name string
		key  KeyRequest
		want bool
	}{
		{"publish, slow build", KeyRequest{Task: "publish~npm", DurationMs: 60_000, SizeBytes: 1000}, false},
		{"publish, files-less", KeyRequest{Task: "publish"}, false},
		{"build, cheap with output bytes", KeyRequest{Task: "build~transpile", DurationMs: 50, SizeBytes: 4096}, true},
		{"build, unknown duration with output bytes", KeyRequest{Task: "build~generate", SizeBytes: 4096}, true},
		{"build, fast with huge output", KeyRequest{Task: "build~bundle", DurationMs: 100, SizeBytes: 1 << 40}, true},
		{"build, slow with modest output", KeyRequest{Task: "build~transpile", DurationMs: 60_000, SizeBytes: 5_000_000}, true},
		{"validate, cheap files-less", KeyRequest{Task: "validate~specs", DurationMs: 50}, true},
	}
	for _, tt := range tests {
		if got := !SideEffectingTask(tt.key.Task); got != tt.want {
			t.Errorf("eligible(%s) = %v, want %v", tt.name, got, tt.want)
		}
	}
}
