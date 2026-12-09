package outpost

import (
	"log/slog"
	"time"
)

// The disk spool's caps (#3413): room for a long pause, settable. The age cap
// stays under the server's receipt horizon (24 hours, ADR-0311), so a batch
// sent again after a restart is still known to the server and never lands
// twice. The count cap bounds what the queue keeps in memory for each batch
// held on disk: at about one batch a second it outlasts the age cap.
const (
	DefaultSpoolMaxBytes = 256 << 20
	DefaultSpoolMaxAge   = maxSpoolAge
	MaxSpoolAge          = 20 * time.Hour
	diskSpoolBatches     = 50000
)

// attachDisk keeps spool's batches in cfg.SpoolDir and queues what an earlier
// run left there, at the disk caps. An outpost given no folder, or one it
// cannot use, keeps them in memory at the memory caps and says so: it still
// runs. It returns what lets the folder go.
func attachDisk(spool *telemetrySpool, cfg Config, logger *slog.Logger) func() {
	if cfg.SpoolDir == "" {
		return func() {}
	}
	st, carried, problems, err := openDiskStore(cfg.SpoolDir)
	if err != nil {
		logger.Warn("could not use the spool folder, so data this outpost cannot send is held in memory and lost if it stops; give it a folder it can write, of its own",
			"facility", "delivery", "folder", cfg.SpoolDir, "error", err.Error())
		return func() {}
	}
	for _, p := range problems {
		logger.Warn("spool folder: "+p, "facility", "delivery", "folder", cfg.SpoolDir)
	}
	spool.mu.Lock()
	spool.maxBatches = diskSpoolBatches
	spool.maxBytes = cfg.SpoolMaxBytes
	if spool.maxBytes <= 0 {
		spool.maxBytes = DefaultSpoolMaxBytes
	}
	spool.maxAge = cfg.SpoolMaxAge
	if spool.maxAge <= 0 {
		spool.maxAge = DefaultSpoolMaxAge
	}
	spool.mu.Unlock()
	spool.useStore(st, carried)
	if len(carried) > 0 {
		logger.Info("sending the data held from before the outpost stopped", "facility", "delivery", "batches", spool.pending(), "folder", cfg.SpoolDir)
	}
	return st.close
}
