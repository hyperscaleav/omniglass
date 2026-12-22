package storage

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// ExportSlotPositionLockKey exposes the slot position lock key, so a test can
// hold the lock an assign or unassign takes.
func ExportSlotPositionLockKey(systemID, slotID string) string {
	return slotPositionLockKey(systemID, slotID)
}

// ExportLockMemberWrite takes the locks an assign holds from its membership
// write until commit, so a test can hold them open.
func ExportLockMemberWrite(ctx context.Context, tx pgx.Tx, componentID string) error {
	return lockMemberWrite(ctx, tx, componentID)
}

// ExportLockLabelRecompute takes the label lock, so a test can play an assign
// reaching it.
func ExportLockLabelRecompute(ctx context.Context, tx pgx.Tx) error {
	return lockLabelRecompute(ctx, tx)
}
