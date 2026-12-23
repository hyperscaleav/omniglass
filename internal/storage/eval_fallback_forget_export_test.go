package storage

// ExportSetBatchHook fails a pipeline batch while h returns an error: stage
// is "series" for a component series batch and "calc" for a calc batch.
func (p *PG) ExportSetBatchHook(h func(stage string) error) { p.batchHook = h }

// ExportSetLinkSeriesCap sets the most rule series one transaction ending
// record links locks.
func (p *PG) ExportSetLinkSeriesCap(n int) { p.linkSeriesCap = n }

// ExportSetLinkHook calls h at the stages of an end of record links: "reach"
// before its locks, "locked" once it holds every series lock.
func (p *PG) ExportSetLinkHook(h func(stage string)) { p.linkHook = h }

// ExportSetKeptHook sets the test seam on PruneKeptRecords.
func (p *PG) ExportSetKeptHook(h func(stage string)) { p.keptHook = h }
