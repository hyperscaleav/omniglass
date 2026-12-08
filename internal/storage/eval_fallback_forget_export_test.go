package storage

// ExportSetBatchHook fails a pipeline batch while h returns an error: stage
// is "series" for a component series batch and "calc" for a calc batch.
func (p *PG) ExportSetBatchHook(h func(stage string) error) { p.batchHook = h }
