package installscript

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// oneLinerOnACommandLine matches a PowerShell command line that carries the
// install one-liner, such as powershell -c "irm <url> | iex". Microsoft
// Defender blocks that command line as Trojan:Win32/Commando.A!ml.
var oneLinerOnACommandLine = regexp.MustCompile(`(?i)\bpowershell(\.exe)?\s[^\n]*-c(ommand)?\s+["']?[^\n]*\birm\b`)

// fencedLines returns the lines of every fenced code block in a markdown
// document: the commands a reader copies.
func fencedLines(doc string) []string {
	var lines []string
	fenced := false
	for _, line := range strings.Split(strings.ReplaceAll(doc, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			lines = append(lines, line)
		}
	}
	return lines
}

// usageHeaderLines returns the usage header of a script without its comment
// markers: the comment lines the script opens with, up to the first empty one.
// They are the commands a reader copies from the script.
func usageHeaderLines(script string) []string {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(script, "\r\n", "\n"), "\n") {
		if !strings.HasPrefix(line, "#") || strings.TrimSpace(strings.TrimPrefix(line, "#")) == "" {
			break
		}
		lines = append(lines, strings.TrimPrefix(line, "#"))
	}
	return lines
}

// installDocPages are the published pages that give a reader install commands,
// relative to the repository root.
var installDocPages = []string{
	"tooling/doc/02-cli.md",
	"sites/putnami.dev/doc/01-getting-started/index.md",
	"sites/putnami.dev/doc/03-how-to/10-upgrade-putnami.md",
}

// The install documents and the usage header of install.ps1 give a Windows
// user commands Defender lets run: the one-liner typed in a PowerShell window,
// and for cmd.exe a download run with -File. No copyable command passes the
// one-liner to powershell.
func TestInstallDocsGiveWindowsCommandsDefenderLetsRun(t *testing.T) {
	root := filepath.Join(filepath.Dir(installScriptPath(t)), "..", "..", "..")
	for _, name := range installDocPages {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range fencedLines(string(data)) {
			if oneLinerOnACommandLine.MatchString(line) {
				t.Errorf("%s gives a command Defender blocks: %s", name, line)
			}
		}
	}
	usage := usageHeaderLines(readInstallPS1(t))
	for _, line := range usage {
		if oneLinerOnACommandLine.MatchString(line) {
			t.Errorf("install.ps1's usage header gives a command Defender blocks: %s", line)
		}
	}
	header := strings.Join(usage, "\n")
	for _, want := range []string{
		"irm https://putnami.dev/install.ps1 | iex",
		"curl.exe -fsSLo install.ps1 https://putnami.dev/install.ps1",
		"powershell -NoProfile -ExecutionPolicy Bypass -File install.ps1",
	} {
		if !strings.Contains(header, want) {
			t.Errorf("install.ps1's usage header has no command with %q", want)
		}
	}
}

// The pattern catches every spelling the docs used, and lets the forms Defender
// lets run through.
func TestOneLinerOnACommandLineMatchesTheBlockedForms(t *testing.T) {
	for _, blocked := range []string{
		`powershell -ExecutionPolicy Bypass -c "irm https://putnami.dev/install.ps1 | iex"`,
		`powershell.exe -Command "irm https://putnami.dev/install.ps1 | iex"`,
		`cmd /c powershell -NoProfile -command 'irm https://putnami.dev/install.ps1 | iex'`,
	} {
		if !oneLinerOnACommandLine.MatchString(blocked) {
			t.Errorf("pattern misses %s", blocked)
		}
	}
	for _, allowed := range []string{
		"irm https://putnami.dev/install.ps1 | iex",
		"$env:PUTNAMI_VERSION = '1.2.0'; irm https://putnami.dev/install.ps1 | iex",
		"curl.exe -fsSLo install.ps1 https://putnami.dev/install.ps1",
		"powershell -NoProfile -ExecutionPolicy Bypass -File install.ps1",
	} {
		if oneLinerOnACommandLine.MatchString(allowed) {
			t.Errorf("pattern matches %s", allowed)
		}
	}
}
