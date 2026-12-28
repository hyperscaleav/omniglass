package storage

// PropertyLocks and PropertyLockName are propertyLocks and propertyLockName.
const PropertyLocks = propertyLocks

func PropertyLockName(ownerKind, ownerID string) string { return propertyLockName(ownerKind, ownerID) }
