package extension

import (
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"weak"
)

// The sorted patterns of a catalog, computed once per catalog. Class runs for
// every variable of every task's environment, and listing and sorting the
// patterns on each call made it the hottest function of a run the cache
// serves whole.
//
// The index lives beside the catalog, keyed by a weak pointer to it, rather
// than in it: a catalog stays a plain value that compares, copies and
// serializes as before, and the index of a catalog no longer reachable is
// dropped with it, so a long-lived process that loads catalogs on every run
// does not accumulate them.

// patternIndex maps a weak pointer to a catalog to its catalogPatterns.
var patternIndex sync.Map

// catalogPatterns are the sorted patterns of a catalog's Variables, with
// the map and the length they were listed from: a catalog whose Variables
// were replaced or resized since is listed again. The index holds the map
// itself, so another map cannot take its address while it is indexed. A
// catalog is not edited once queried: an edit that keeps the map and its
// length, such as a pattern renamed in place, is not seen.
type catalogPatterns struct {
	variables map[string]EnvironmentVariable
	size      int
	patterns  []string
}

func (c *EnvironmentCatalog) sortedPatterns() []string {
	key := weak.Make(c)
	variables, size := reflect.ValueOf(c.Variables).Pointer(), len(c.Variables)
	if cached, ok := patternIndex.Load(key); ok {
		if index, ok := cached.(*catalogPatterns); ok && reflect.ValueOf(index.variables).Pointer() == variables && index.size == size {
			return index.patterns
		}
	}
	index := &catalogPatterns{variables: c.Variables, size: size, patterns: listPatterns(c.Variables)}
	if _, loaded := patternIndex.Swap(key, index); !loaded {
		runtime.AddCleanup(c, func(key weak.Pointer[EnvironmentCatalog]) { patternIndex.Delete(key) }, key)
	}
	return index.patterns
}

// listPatterns returns the names of variables that are patterns, sorted.
func listPatterns(variables map[string]EnvironmentVariable) []string {
	var patterns []string
	for name := range variables {
		if strings.Contains(name, "*") {
			patterns = append(patterns, name)
		}
	}
	sort.Strings(patterns)
	return patterns
}
