package cli

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/outpost"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// Server collection (#3513): the server collects the endpoints no outpost
// holds by running the outpost engine in its own process, as the built-in
// outpost. The engine is unchanged; the server hands it a credential it minted
// for itself and the address of its own bus, so nothing is enrolled or claimed
// and no token is handed to anyone.
//
// Only one server runs it at a time: it is a clock job, so the clock's lease
// (ADR-0419) decides which. A server that loses the lease stops its engine at
// once, and another takes over within a lease. Spreading it across servers is
// #3263.

// serverCollectionRetry is how long the job waits before it tries again after
// the engine stops on its own (a failed mint, a bus that refused it).
const serverCollectionRetry = 15 * time.Second

// credentialMinter is the gateway's credential for the built-in outpost.
type credentialMinter interface {
	BuiltinOutpostCredential(ctx context.Context) (name, token string, err error)
}

// engineRunner is outpost.Run, so a test can stand in for the engine.
type engineRunner func(context.Context, outpost.Config) (collection.WorklistReply, error)

// serverCollectionJob is the clock job that runs the engine on the server
// holding its lease. b is the server's bus, whose own address the engine
// dials.
func serverCollectionJob(gw credentialMinter, bus interface{ LocalURL() string }, version, dataDir string, log *slog.Logger) clock.Job {
	return clock.Job{
		Name:  "server-collection",
		Every: serverCollectionRetry,
		Run: func(ctx context.Context, _ clock.Fire) time.Duration {
			return runServerCollection(ctx, gw, bus.LocalURL(), version, dataDir, log, outpost.Run)
		},
	}
}

// runServerCollection mints the credential and runs the engine until ctx
// ends. It returns how long to wait before the next run.
func runServerCollection(ctx context.Context, gw credentialMinter, busURL, version, dataDir string, log *slog.Logger, run engineRunner) time.Duration {
	name, token, err := gw.BuiltinOutpostCredential(ctx)
	if err != nil {
		log.Warn("server collection not started: its credential was not minted", "facility", "collection", "error", err.Error())
		return serverCollectionRetry
	}
	log.Info("server collection running", "facility", "collection")
	cfg := serverCollectionConfig(outpost.Credentials{NatsURL: busURL, Username: name, Password: token}, version, dataDir)
	// The credential lives only in cfg; the error text outpost.Run returns
	// never carries it.
	if _, err := run(ctx, cfg); err != nil && ctx.Err() == nil {
		log.Warn("server collection stopped", "facility", "collection", "error", err.Error())
	}
	if ctx.Err() != nil {
		return 0
	}
	return serverCollectionRetry
}

// serverCollectionConfig is the one place the in-process engine's
// configuration is built. The address guard for what the server may dial (the
// loopback, link-local and metadata refusals, and the private-range setting
// collection.server_private_ranges_allowed) is wired here, on this Config,
// once the engine's guard field lands.
func serverCollectionConfig(creds outpost.Credentials, version, dataDir string) outpost.Config {
	return outpost.Config{
		Name:        storage.BuiltinOutpostName,
		Credentials: &creds,
		Version:     version,
		// The server's own log is kept as it is; the engine ships the logs it
		// writes through its own logger.
		KeepDefaultLogger: true,
		SpoolDir:          filepath.Join(dataDir, "spool", "server-collection"),
	}
}
