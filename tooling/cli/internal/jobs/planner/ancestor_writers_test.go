package planner

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// searchAncestorWriter is the reference answer: a depth-first search of
// start's functional ancestors for the writer of the highest topological
// position, "" when none is.
func searchAncestorWriter(start string, writers map[string]bool, deps map[string][]string, pos map[string]int) string {
	best, bestPos := "", -1
	seen := make(map[string]bool)
	stack := append([]string(nil), deps[start]...)
	for len(stack) > 0 {
		k := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[k] {
			continue
		}
		seen[k] = true
		if writers[k] && pos[k] > bestPos {
			best, bestPos = k, pos[k]
		}
		stack = append(stack, deps[k]...)
	}
	return best
}

// On random acyclic graphs, whose topological order is not their order of
// keys, the pass picks for every reader the writer the search picks.
func TestTheAncestorWriterPassPicksTheWriterTheSearchPicks(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		rng := rand.New(rand.NewPCG(seed, seed))
		n := 2 + rng.IntN(60)
		// order is a random topological order of the nodes.
		order := rng.Perm(n)
		key := func(i int) string { return fmt.Sprintf("/p%02d:job", order[i]) }
		pos := make(map[string]int, n)
		deps := make(map[string][]string, n)
		writers := make(map[string]bool)
		for i := range n {
			pos[key(i)] = i
			for j := range i {
				if rng.IntN(4) == 0 {
					deps[key(i)] = append(deps[key(i)], key(j))
				}
			}
			if rng.IntN(3) == 0 {
				writers[key(i)] = true
			}
		}
		pass := ancestorWriters(writers, deps, pos)
		// Readers are asked in random order, so the memo is filled from
		// anywhere in the graph.
		for _, i := range rng.Perm(n) {
			if got, want := pass(key(i)), searchAncestorWriter(key(i), writers, deps, pos); got != want {
				t.Fatalf("seed %d: the pass picks %q for %s, the search %q", seed, got, key(i), want)
			}
		}
	}
}
