package storagetest

import (
	"context"
	"fmt"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/jackc/pgx/v5"
)

// EveryApprovalRight is what someone who may see and decide every item holds.
func EveryApprovalRight() storage.ApprovalScopes {
	every := scope.Set{All: true}
	return storage.ApprovalScopes{RelationshipScopes: LinkScopes(every), LocationRead: every}
}

// ProposeNetworkLink writes, as a pass over a switch's tables does, that the
// component with uuid to is on port of the switch with uuid from. One proposed
// before is pending again.
func ProposeNetworkLink(ctx context.Context, conn *pgx.Conn, from, port, to string) error {
	_, err := conn.Exec(ctx, `insert into connection_proposal (from_component_id, from_port, to_component_id, kind, source, evidence, port_neighbors)
		values ($1::uuid, $2, $3::uuid, $4, $5, jsonb_build_array(jsonb_build_object('table', 'lldpRemTable', 'row', '0.1.1', 'field', 'lldpRemSysName', 'value', 'seen', 'port', $2::text)), 1)
		on conflict on constraint connection_proposal_key do update set state = 'pending', decided_at = null, decided_by = null`,
		from, port, to, connection.KindNetworkLink, storage.SourceSwitchTables)
	return err
}

// ApproveNetworkLink approves the pending proposal that puts the component with
// uuid to on port, as someone with every right does, and returns the uuid of the
// connection made.
func ApproveNetworkLink(ctx context.Context, gw storage.Gateway, actor, port, to string) (string, error) {
	sc := EveryApprovalRight()
	items, err := gw.ListApprovals(ctx, storage.ApprovalFilter{Kind: storage.ApprovalProposedConnection, Component: to}, sc)
	if err != nil {
		return "", err
	}
	for _, a := range items {
		if a.Subject.Name != port || a.Choices[0].ID != to {
			continue
		}
		res, err := gw.ApproveApprovals(ctx, actor, []storage.ApprovalDecision{{ID: a.ID}}, sc)
		if err != nil {
			return "", err
		}
		return res[0].RelationshipID, res[0].Err
	}
	return "", fmt.Errorf("storagetest: nothing pending puts %s on %s", to, port)
}
