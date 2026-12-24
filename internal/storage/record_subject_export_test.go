package storage

// ExportWaitRecordValues waits until every value a link covers has its
// subject.
func ExportWaitRecordValues(p *PG) { p.waitRecordValues(false) }

// ExportHoldRecordValues keeps the filling in from starting until the function
// it returns is called.
func ExportHoldRecordValues(p *PG) (release func()) {
	set := func(closed bool) {
		p.settler.mu.Lock()
		p.settler.closed = closed
		p.settler.mu.Unlock()
	}
	set(true)
	return func() { set(false) }
}
