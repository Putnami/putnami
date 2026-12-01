package repositoryframework

import (
	"testing"

	"go.putnami.dev/tooling/cli/repository/keyclosure"
)

// TestTheKeyHoldsEveryGoFileTheMarkedTestsCompile keeps the test key whole
// (@putnami/cli-repository's ADR 0003): the marked tests compile the CLI's
// module with its tests, and every extension a marked test builds from source,
// outside the binary this project links. A file of those closures the key does
// not hold is one whose change replays a cached verdict, so an import that
// grows a closure fails here until the project declares what it reaches.
func TestTheKeyHoldsEveryGoFileTheMarkedTestsCompile(t *testing.T) {
	keyclosure.Check(t)
}
