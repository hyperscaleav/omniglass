package storage

// OnRecordPresenceRead runs f once, the next time a sync of the service's
// presence has read what to write and has not yet written it.
func OnRecordPresenceRead(service string, f func()) {
	recordPresenceAfterRead.Store(service, f)
}
