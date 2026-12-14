package commandmeta

import (
	"slices"
	"testing"
)

// The distance counts a transposition as one edit, ignores case, and allows
// one edit up to five letters, two beyond.
func TestClosestCommands(t *testing.T) {
	t.Parallel()
	known := []string{"build", "deploy", "test", "tsc", "projects"}
	for typo, want := range map[string][]string{
		"tset":     {"test"},
		"TEST":     {"test"},
		"tst":      {"test", "tsc"},
		"bulid":    {"build"},
		"dpeloy":   {"deploy"},
		"depl":     nil,
		"prjects":  {"projects"},
		"prjcts":   {"projects"},
		"xyz":      nil,
		"projectz": {"projects"},
	} {
		if got := closestCommands(typo, known); !slices.Equal(got, want) {
			t.Errorf("closestCommands(%q) = %v, want %v", typo, got, want)
		}
	}
	if got := closestCommands("tes", []string{"tea", "tee", "ted", "tex", "test"}); len(got) != maxCommandSuggestions {
		t.Errorf("closestCommands kept %v, want %d", got, maxCommandSuggestions)
	}
}
