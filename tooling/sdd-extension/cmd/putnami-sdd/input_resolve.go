package main

import (
	"fmt"
	"io"
	"os"

	wsproto "go.putnami.dev/protocol/workspace"
	"go.putnami.dev/tooling/sdd/extension/internal/sdd"
)

// handleInputResolve answers the core's reserved input-resolve invocation for
// the input selectors the manifest lists in runtime.inputSelectors,
// decisions:project, decisions:workspace, docs:workspace, owners:workspace,
// recipes:workspace and specs:workspace, and reports
// handled=false for every other argv.
//
// The core spawns it with the workspace root as its working directory; each
// asked project is relative to that root.
func handleInputResolve(args []string, stdin io.Reader, stdout io.Writer) (bool, error) {
	return wsproto.ServeInputResolve(args, stdin, stdout, func(request wsproto.InputResolveRequest) (wsproto.InputResolveResult, error) {
		root, err := os.Getwd()
		if err != nil {
			return wsproto.InputResolveResult{}, fmt.Errorf("resolve workspace root: %w", err)
		}
		result := wsproto.InputResolveResult{Extension: extensionName}
		for _, query := range request.Inputs {
			if query.Selector == sdd.RecipesWorkspaceSelector {
				result.Inputs = append(result.Inputs, sdd.ResolveRecipeInputs(root, query))
				continue
			}
			if query.Selector == sdd.OwnersWorkspaceSelector {
				result.Inputs = append(result.Inputs, sdd.ResolveOwnerInputs(root, query))
				continue
			}
			if query.Selector == sdd.SpecsWorkspaceSelector {
				result.Inputs = append(result.Inputs, sdd.ResolveSpecInputs(root, query))
				continue
			}
			if query.Selector == sdd.DocsWorkspaceSelector {
				result.Inputs = append(result.Inputs, sdd.ResolveDocsInputs(root, query))
				continue
			}
			result.Inputs = append(result.Inputs, sdd.ResolveDecisionInputs(root, query))
		}
		return result, nil
	})
}
