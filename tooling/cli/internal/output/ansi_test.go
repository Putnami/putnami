package output

import (
	"testing"
)

func TestSetColorsEnabled(t *testing.T) {
	// Save initial state
	initial := colorsEnabled()
	defer setColorsEnabled(initial)

	setColorsEnabled(false)
	if colorsEnabled() {
		t.Error("colorsEnabled = true after setColorsEnabled(false)")
	}

	setColorsEnabled(true)
	if !colorsEnabled() {
		t.Error("colorsEnabled = false after setColorsEnabled(true)")
	}
}

func TestColorize_Enabled(t *testing.T) {
	initial := colorsEnabled()
	defer setColorsEnabled(initial)

	setColorsEnabled(true)
	got := colorize("hello", Red)
	want := Red + "hello" + Reset
	if got != want {
		t.Errorf("colorize = %q, want %q", got, want)
	}
}

func TestColorize_Disabled(t *testing.T) {
	initial := colorsEnabled()
	defer setColorsEnabled(initial)

	setColorsEnabled(false)
	got := colorize("hello", Red)
	if got != "hello" {
		t.Errorf("colorize disabled = %q, want %q", got, "hello")
	}
}

func TestColorize_EmptyColor(t *testing.T) {
	initial := colorsEnabled()
	defer setColorsEnabled(initial)

	setColorsEnabled(true)
	got := colorize("hello", "")
	if got != "hello" {
		t.Errorf("colorize empty color = %q, want %q", got, "hello")
	}
}

func TestColorConstants(t *testing.T) {
	// Verify ANSI constants are non-empty
	constants := []struct {
		name  string
		value string
	}{
		{"Reset", Reset},
		{"Bold", Bold},
		{"Dim", Dim},
		{"Red", Red},
		{"Green", Green},
		{"Yellow", Yellow},
		{"Blue", Blue},
		{"Cyan", Cyan},
		{"Gray", Gray},
		{"ClearLine", ClearLine},
		{"HideCursor", HideCursor},
		{"ShowCursor", ShowCursor},
	}

	for _, c := range constants {
		if c.value == "" {
			t.Errorf("ANSI constant %s is empty", c.name)
		}
	}
}
