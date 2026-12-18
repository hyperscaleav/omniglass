package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// TestApprovalKind is a kind of approval a test makes up, to show that a
// second kind plugs into the inbox without a change to the list, the
// decisions or the first kind (#3754).
type TestApprovalKind struct {
	Load    func(ctx context.Context, ids []string) (map[string]ApprovalDetail, error)
	Approve func(ctx context.Context, tx pgx.Tx, actorID, id string) (*ApprovalDone, error)
	Reject  func(ctx context.Context, tx pgx.Tx, actorID, id string) (*ApprovalDone, error)
}

// AddApprovalKindForTest gives this gateway, besides the shipped kinds, one
// more of the given name.
func (p *PG) AddApprovalKindForTest(name string, k TestApprovalKind) {
	kinds := map[string]approvalKind{}
	for n, shipped := range approvalKinds {
		kinds[n] = shipped
	}
	kinds[name] = approvalKind{
		load: func(ctx context.Context, _ querier, ids []string, _ ApprovalScopes) (map[string]ApprovalDetail, error) {
			return k.Load(ctx, ids)
		},
		approve: func(ctx context.Context, tx pgx.Tx, actorID, id string, _ ApprovalScopes) (*ApprovalDone, error) {
			return k.Approve(ctx, tx, actorID, id)
		},
		reject: func(ctx context.Context, tx pgx.Tx, actorID, id string, _ ApprovalScopes) (*ApprovalDone, error) {
			return k.Reject(ctx, tx, actorID, id)
		},
	}
	p.approvalKindsOverride = kinds
}
