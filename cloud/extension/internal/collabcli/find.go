package collabcli

import (
	"context"
	"slices"

	collab "go.putnami.dev/protocol/collaboration"
)

// findProposals answers proposals.find. Each proposal Source's list read
// answers closed is read once more through the status route, and the state
// that read answers wins. A find for merged proposals but not closed ones
// asks Source for both, on a page of the largest size and the caller's
// cursor, and answers only the states it was asked for. The answer holds at
// most the caller's page size, and the status reads stop once it is full. A
// status read that fails fails the find.
func findProposals(source Source, ctx context.Context, in *collab.ProposalFindInput) (*collab.ProposalListResult, error) {
	query := *in
	if len(in.States) > 0 && slices.Contains(in.States, collab.ProposalStateMerged) && !slices.Contains(in.States, collab.ProposalStateClosed) {
		query.States = append(slices.Clone(in.States), collab.ProposalStateClosed)
		query.Page = &collab.PageRequest{Size: collab.MaxPageSize}
		if in.Page != nil {
			query.Page.Cursor = in.Page.Cursor
		}
	}
	found, err := source.FindProposals(ctx, &query)
	if err != nil || found == nil {
		return found, err
	}
	size := pageSize(in.Page)
	items := make([]collab.Proposal, 0, min(len(found.Items), size))
	for _, item := range found.Items {
		if len(items) == size {
			break
		}
		if item.State == collab.ProposalStateClosed {
			read, err := source.ProposalStatus(ctx, &collab.ProposalRefInput{Ref: item.Ref})
			if err != nil {
				return nil, err
			}
			if read != nil && read.Proposal.State != "" {
				item.State = read.Proposal.State
			}
		}
		if len(in.States) == 0 || slices.Contains(in.States, item.State) {
			items = append(items, item)
		}
	}
	found.Items = items
	return found, nil
}

// pageSize is the number of items the caller's page holds at most.
func pageSize(page *collab.PageRequest) int {
	if page == nil || page.Size <= 0 {
		return collab.DefaultPageSize
	}
	return min(page.Size, collab.MaxPageSize)
}
