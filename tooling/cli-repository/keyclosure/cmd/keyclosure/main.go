// Command keyclosure fails when the test key of a project does not hold every
// file of the Go closures its tests compile at run time (ADR 0004). A project
// whose module cannot require go.putnami.dev/tooling/cli/repository, a
// published framework module, runs it from a test:
//
//	GOWORK=off go run ./keyclosure/cmd/keyclosure -project <dir> -roots '<json>' [-linked]
//
// from tooling/cli-repository. -roots is a JSON array of keyclosure.Root; the
// command adds its own closure, which the caller compiles at run time. With
// -linked, the files of the packages the project's test binaries link are
// exempt: their identity keys them. It prints the files the key does not hold
// and exits 1, or exits 2 when a closure cannot be listed.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"go.putnami.dev/tooling/cli/repository/keyclosure"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	flags := flag.NewFlagSet("keyclosure", flag.ContinueOnError)
	project := flags.String("project", ".", "the project whose options.test.filePatterns is checked")
	rootsJSON := flags.String("roots", "[]", "a JSON array of the roots the project's tests compile")
	linked := flags.Bool("linked", false, "exempt the files of the packages the project's test binaries link")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	var roots []keyclosure.Root
	if err := json.Unmarshal([]byte(*rootsJSON), &roots); err != nil {
		fmt.Fprintf(os.Stderr, "keyclosure: decode -roots: %v\n", err)
		return 2
	}
	// The caller runs this command with GOWORK=off; a root without it is
	// listed in workspace mode, through the go.work that governs it.
	_ = os.Unsetenv("GOWORK")
	missing, err := keyclosure.ProjectMissing(*project, append(roots, keyclosure.CommandRoot()), *linked)
	if err != nil {
		fmt.Fprintf(os.Stderr, "keyclosure: %v\n", err)
		return 2
	}
	if len(missing) > 0 {
		fmt.Printf("options.test.filePatterns of %s/putnami.json holds none of these %d files its tests compile, "+
			"so a change to one replays a cached verdict; declare the trees they belong to:\n%s\n",
			*project, len(missing), strings.Join(missing, "\n"))
		return 1
	}
	return 0
}
