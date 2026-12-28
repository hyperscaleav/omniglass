package storage

// OnRecordPresenceRead runs f once, the next time a sync of the service's
// presence has read what to write and has not yet written it.
func OnRecordPresenceRead(service string, f func()) {
	recordPresenceAfterRead.Store(service, f)
}

// OnRecordPresenceWrite runs f once, the next time a sync of the service's
// presence has worked out what to write, holds its locks, and has not yet
// written it.
func OnRecordPresenceWrite(service string, f func()) {
	recordPresenceBeforeWrite.Store(service, f)
}

// RecordPresenceWrite is recordPresenceWrite.
const RecordPresenceWrite = recordPresenceWrite
