package storagetest

import (
	"context"
	"errors"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// MatchAndApprove lets the driver's match propose and approves every first
// match, as someone with every right does, until none waits (#3889): a
// component that is linked can let its system match next. It is how a test gets
// a linked record, since a match never links one. It returns what the passes
// did in all.
func MatchAndApprove(ctx context.Context, gw storage.Gateway) (storage.MatchResult, error) {
	every := scope.Set{All: true}
	sc := storage.ApprovalScopes{LocationRead: every, RelationshipScopes: storage.RelationshipScopes{
		ComponentRead: every, ComponentUpdate: every, SystemRead: every, SystemUpdate: every, ComponentCommand: every}}
	var did storage.MatchResult
	for range 10 {
		res, err := gw.MatchRecords(ctx)
		did.Looked, did.Proposed, did.SetAside = did.Looked+res.Looked, did.Proposed+res.Proposed, did.SetAside+res.SetAside
		if err != nil {
			return did, err
		}
		items, err := gw.ListApprovals(ctx, storage.ApprovalFilter{Kind: storage.ApprovalFirstMatch}, sc)
		if err != nil || len(items) == 0 {
			return did, err
		}
		ds := make([]storage.ApprovalDecision, len(items))
		for i, a := range items {
			ds[i].ID = a.ID
		}
		done, err := gw.ApproveApprovals(ctx, "", ds, sc)
		if err != nil {
			return did, err
		}
		for _, d := range done {
			if d.Err != nil {
				return did, d.Err
			}
		}
	}
	return did, errors.New("storagetest: first matches kept coming")
}
