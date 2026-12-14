package commandmeta

import (
	"fmt"
	"slices"
	"strings"

	protocolcli "go.putnami.dev/protocol/cli"
)

// maxCommandSuggestions caps how many equally close commands a refusal names
// for one unknown command.
const maxCommandSuggestions = 3

// MistypedCommands returns the usage error of a run of requested whose
// undeclared commands each sit close to a job command of jobCommands or to a
// core command, or nil when one of them does not: a command close to no known
// command more likely belongs to an extension the workspace does not name.
// The error names each unknown command with its closest commands, and
// carries, through protocolcli.WithNext, the command line with each unknown
// command replaced by the first of them.
func MistypedCommands(requested, undeclared, jobCommands []string) error {
	known := append(slices.Clone(jobCommands), coreCommands()...)
	suggestions := make(map[string][]string, len(undeclared))
	for _, command := range undeclared {
		closest := closestCommands(command, known)
		if len(closest) == 0 {
			return nil
		}
		suggestions[command] = closest
	}
	parts := make([]string, 0, len(undeclared))
	for _, command := range undeclared {
		parts = append(parts, fmt.Sprintf("%s (did you mean %s?)", command, joinAlternatives(suggestions[command])))
	}
	corrected := make([]string, 0, len(requested))
	for _, command := range requested {
		if closest, mistyped := suggestions[command]; mistyped {
			command = closest[0]
		}
		if !slices.Contains(corrected, command) {
			corrected = append(corrected, command)
		}
	}
	label := "unknown command"
	if len(undeclared) > 1 {
		label = "unknown commands:"
	}
	return protocolcli.WithNext(
		protocolcli.Usagef("%s %s", label, strings.Join(parts, ", ")),
		"putnami "+strings.Join(corrected, ","))
}

// joinAlternatives joins names as "a", "a or b", or "a, b or c".
func joinAlternatives(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// closestCommands returns the known commands closest to command, at most
// maxCommandSuggestions of them, in name order, or none when the closest is
// further than suggestionDistance allows. The distance ignores case and
// counts a transposition of two adjacent letters as one edit, so tset is one
// edit from test.
func closestCommands(command string, known []string) []string {
	limit := suggestionDistance(command)
	best := limit + 1
	var closest []string
	for _, candidate := range known {
		if candidate == "" || candidate == command {
			continue
		}
		distance := editDistance(strings.ToLower(command), strings.ToLower(candidate))
		switch {
		case distance > limit || distance > best:
			continue
		case distance < best:
			best = distance
			closest = closest[:0]
		}
		if !slices.Contains(closest, candidate) {
			closest = append(closest, candidate)
		}
	}
	slices.Sort(closest)
	if len(closest) > maxCommandSuggestions {
		closest = closest[:maxCommandSuggestions]
	}
	return closest
}

// suggestionDistance is the largest edit distance at which a known command
// still reads as what a user meant by command: one edit up to five letters,
// two beyond.
func suggestionDistance(command string) int {
	if len([]rune(command)) <= 5 {
		return 1
	}
	return 2
}

// editDistance returns the optimal string alignment distance between a and b:
// the fewest insertions, deletions, substitutions and transpositions of two
// adjacent runes that turn a into b, no substring edited twice.
func editDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	rows := make([][]int, len(ar)+1)
	for i := range rows {
		rows[i] = make([]int, len(br)+1)
		rows[i][0] = i
	}
	for j := range rows[0] {
		rows[0][j] = j
	}
	for i := 1; i <= len(ar); i++ {
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			rows[i][j] = min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+cost)
			if i > 1 && j > 1 && ar[i-1] == br[j-2] && ar[i-2] == br[j-1] {
				rows[i][j] = min(rows[i][j], rows[i-2][j-2]+1)
			}
		}
	}
	return rows[len(ar)][len(br)]
}

// coreCommands returns the root of every core command that help lists, once.
func coreCommands() []string {
	var roots []string
	for _, command := range catalog {
		if command.Category == "" {
			continue
		}
		if root := command.Root(); !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	return roots
}
