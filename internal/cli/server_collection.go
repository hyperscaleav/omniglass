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

// credentialMinter is the gateway's side of the job: the credential for the
// built-in outpost, and the setting that says whether the server may dial
// private addresses.
type credentialMinter interface {
	BuiltinOutpostCredential(ctx context.Context) (name, token string, err error)
	ServerPrivateRangesAllowed(ctx context.Context) (bool, error)
}

// serverCollectionWatch is how often a running engine re-reads the
// private-ranges setting, so a change applies without a restart. A variable so
// a test can shorten it.
var serverCollectionWatch = serverCollectionRetry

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

// runServerCollection mints the credential, reads the private-ranges setting
// and runs the engine until ctx ends. While it runs it re-reads the setting;
// when the setting changes it stops the engine and starts it again with the new
// guard. It returns how long to wait before the next run.
func runServerCollection(ctx context.Context, gw credentialMinter, busURL, version, dataDir string, log *slog.Logger, run engineRunner) time.Duration {
	name, token, err := gw.BuiltinOutpostCredential(ctx)
	if err != nil {
		log.Warn("server collection not started: its credential was not minted", "facility", "collection", "error", err.Error())
		return serverCollectionRetry
	}
	allowPrivate, err := gw.ServerPrivateRangesAllowed(ctx)
	if err != nil {
		// Never start without knowing the guard.
		log.Warn("server collection not started: the private-ranges setting was not read", "facility", "collection", "error", err.Error())
		return serverCollectionRetry
	}
	creds := outpost.Credentials{NatsURL: busURL, Username: name, Password: token}
	for {
		log.Info("server collection running", "facility", "collection", "private_ranges_allowed", allowPrivate)
		cfg := serverCollectionConfig(creds, version, dataDir, allowPrivate)
		changed := runUntilSettingChanges(ctx, gw, cfg, allowPrivate, log, run)
		if ctx.Err() != nil {
			return 0
		}
		if !changed {
			return serverCollectionRetry
		}
		allowPrivate = !allowPrivate
		log.Info("server collection restarting: the private-ranges setting changed", "facility", "collection", "private_ranges_allowed", allowPrivate)
	}
}

// runUntilSettingChanges runs the engine and watches the setting. It returns
// true when it stopped the engine because the setting no longer matches
// current, and false when the engine ended on its own or ctx ended. The
// watcher ends before it returns.
func runUntilSettingChanges(ctx context.Context, gw credentialMinter, cfg outpost.Config, current bool, log *slog.Logger, run engineRunner) (changed bool) {
	engineCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		// The credential lives only in cfg; the error text outpost.Run
		// returns never carries it.
		if _, err := run(engineCtx, cfg); err != nil && engineCtx.Err() == nil {
			log.Warn("server collection stopped", "facility", "collection", "error", err.Error())
		}
	}()
	tick := time.NewTicker(serverCollectionWatch)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return false
		case <-ctx.Done():
			stop()
			<-done
			return false
		case <-tick.C:
			v, err := gw.ServerPrivateRangesAllowed(ctx)
			if err != nil {
				// Keep running with the guard it has; try again next tick.
				continue
			}
			if v != current {
				stop()
				<-done
				return true
			}
		}
	}
}

// serverCollectionConfig is the one place the in-process engine's
// configuration is built. It always carries a dial guard, so the server never
// collects unguarded: loopback, link-local and metadata addresses are always
// refused, and allowPrivate (the setting
// collection.server_private_ranges_allowed) decides the private ranges.
func serverCollectionConfig(creds outpost.Credentials, version, dataDir string, allowPrivate bool) outpost.Config {
	return outpost.Config{
		Name:        storage.BuiltinOutpostName,
		Credentials: &creds,
		Version:     version,
		DialGuard:   &collection.Guard{AllowPrivate: allowPrivate},
		// The server's own log is kept as it is; the engine ships the logs it
		// writes through its own logger.
		KeepDefaultLogger: true,
		SpoolDir:          filepath.Join(dataDir, "spool", "server-collection"),
	}
}
