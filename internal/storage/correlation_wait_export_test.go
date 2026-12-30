package storage

import "time"

// ExportCorrelationWait sets how long a raise waits for its round's inputs.
func ExportCorrelationWait(p *PG, d time.Duration) { p.correlationWait.Store(int64(d)) }
