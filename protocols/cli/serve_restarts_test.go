package cli

import "testing"

func TestServeRestartedByWatchReadsTheWatchValueOnly(t *testing.T) {
	for _, tc := range []struct {
		value string
		set   bool
		want  bool
	}{
		{set: false, want: false},
		{value: "", set: true, want: false},
		{value: "watch", set: true, want: true},
		{value: " watch\n", set: true, want: true},
		{value: "1", set: true, want: false},
		{value: "WATCH", set: true, want: false},
	} {
		if tc.set {
			t.Setenv(ServeRestartsEnv, tc.value)
		} else {
			t.Setenv(ServeRestartsEnv, "")
		}
		if got := ServeRestartedByWatch(); got != tc.want {
			t.Errorf("%s=%q: ServeRestartedByWatch() = %v, want %v", ServeRestartsEnv, tc.value, got, tc.want)
		}
	}
}
