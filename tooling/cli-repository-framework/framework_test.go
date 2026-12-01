// Package repositoryframework runs the tests of @putnami/cli that execute the
// TypeScript framework's sources: the extension cases and the client
// generation whose workspaces link an extension or a package of the framework.
// Each marks itself with repotest.RequireFramework.
//
// They are not @putnami/cli-repository's: that project's key would then hold
// the framework's sources, and an edit of a framework library would run every
// test that reads this repository, about three minutes, instead of these.
package repositoryframework

import (
	"testing"

	"go.putnami.dev/protocol/features/spectest"
	"go.putnami.dev/tooling/cli/repository/markedrun"
)

// TestTheCLITestsThatExecuteTheFramework runs every test of @putnami/cli
// marked with repotest.RequireFramework, in its own package, with the marker's
// environment set, and reports each one as a subtest.
func TestTheCLITestsThatExecuteTheFramework(t *testing.T) {
	markedrun.Run(t, markedrun.Framework, raceEnabled, prove)
}

// prove declares a check a marked test proved, from this project's tree, which
// is the one that reports it.
func prove(t *testing.T, proof markedrun.Proof) {
	t.Helper()
	spectest.Proves(t, proof.Feature, proof.Requirement, proof.Check)
}

// TestTheInventoryListsEveryMarkedTest keeps the README's list of the tests
// this project runs equal to the marked tests.
func TestTheInventoryListsEveryMarkedTest(t *testing.T) {
	markedrun.CheckInventory(t, markedrun.Framework)
}
