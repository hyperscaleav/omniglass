package storage

// ExportSlotPositionLockKey exposes the slot position lock key, so a test can
// hold the lock an assign or unassign takes.
func ExportSlotPositionLockKey(systemID, slotID string) string {
	return slotPositionLockKey(systemID, slotID)
}
