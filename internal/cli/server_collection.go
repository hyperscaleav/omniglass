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
// holds by running the outpost engine in its own process. The server is no
// outpost row: the engine logs in to the server's own bus as the server, with
// a secret the bus made at boot, and uses the server token in its subjects.
// Nothing is enrolled or claimed, nothing is stored, and no token is handed to
// anyone.
//
// Only one server runs it at a time: it is a clock job, so the clock's lease
// (ADR-0419) decides which. A server that loses the lease stops its engine at
// once, and another takes over within a lease. Spreading it across servers is
// #3263.

// serverCollectionRetry is how long the job waits before it tries again after
// the engine stops on its own (a bus that refused it).
const serverCollectionRetry = 15 * time.Second

// guardSettings is the gateway's side of the job: the setting that says
// whether the server may dial private addresses.
type guardSettings interface {
	ServerPrivateRangesAllowed(ctx context.Context) (bool, error)
}

// serverBus is the bus's side of the job: its own address, and the login its
// server collection engine uses.
type serverBus interface {
	LocalURL() string
	ServerCollectionLogin() (name, password string)
	CACert() []byte
}

// serverCollectionWatch is how often a running engine re-reads the
// private-ranges setting, so a change applies without a restart. A variable so
// a test can shorten it.
var serverCollectionWatch = serverCollectionRetry

// engineRunner is outpost.Run, so a test can stand in for the engine.
type engineRunner func(context.Context, outpost.Config) (collection.WorklistReply, error)

// serverCollectionJob is the clock job that runs the engine on the server
// holding its lease. b is the server's bus, whose own address the engine
// dials and whose login it uses.
func serverCollectionJob(gw guardSettings, bus serverBus, version, dataDir string, log *slog.Logger) clock.Job {
	return clock.Job{
		Name:  "server-collection",
		Every: serverCollectionRetry,
		Run: func(ctx context.Context, _ clock.Fire) time.Duration {
			name, password := bus.ServerCollectionLogin()
			return runServerCollection(ctx, gw, outpost.Credentials{NatsURL: bus.LocalURL(), Username: name, Password: password, CACert: bus.CACert()}, version, dataDir, log, outpost.Run)
		},
	}
}

// runServerCollection reads the private-ranges setting and runs the engine
// with the server's login until ctx ends. While it runs it re-reads the setting;
// when the setting changes it stops the engine and starts it again with the new
// guard. It returns how long to wait before the next run.
func runServerCollection(ctx context.Context, gw guardSettings, creds outpost.Credentials, version, dataDir string, log *slog.Logger, run engineRunner) time.Duration {
	allowPrivate, err := gw.ServerPrivateRangesAllowed(ctx)
	if err != nil {
		// Never start without knowing the guard.
		log.Warn("server collection not started: the private-ranges setting was not read", "facility", "collection", "error", err.Error())
		return serverCollectionRetry
	}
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
func runUntilSettingChanges(ctx context.Context, gw guardSettings, cfg outpost.Config, current bool, log *slog.Logger, run engineRunner) (changed bool) {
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
// collects unguarded: loopback, link-local and metadata addresses and the
// host's own interface addresses (read at each engine start) are always
// refused, and allowPrivate (the setting
// collection.server_private_ranges_allowed) decides the private ranges.
func serverCollectionConfig(creds outpost.Credentials, version, dataDir string, allowPrivate bool) outpost.Config {
	return outpost.Config{
		Name:        storage.ServerToken,
		Credentials: &creds,
		Version:     version,
		DialGuard:   &collection.Guard{AllowPrivate: allowPrivate, Self: collection.SelfAddrs()},
		// The server's own log is kept as it is; the engine ships the logs it
		// writes through its own logger.
		KeepDefaultLogger:  true,
		SkipProcessFigures: true,
		SpoolDir:           filepath.Join(dataDir, "spool", "server-collection"),
	}
}
