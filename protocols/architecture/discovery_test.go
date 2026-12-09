package architecture

import "testing"

func TestSkipDiscoveryDirectory(t *testing.T) {
	for name, want := range map[string]bool{
		"node_modules": true, "vendor": true, ".git": true, ".putnami": true,
		"testdata": false, "fixtures": false, "framework": false, "vendors": false,
	} {
		if got := SkipDiscoveryDirectory(name); got != want {
			t.Errorf("SkipDiscoveryDirectory(%q) = %v, want %v", name, got, want)
		}
	}
}
