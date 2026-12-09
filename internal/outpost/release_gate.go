package outpost

import (
	"log/slog"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
)

// releaseWarnEvery is how often the outpost repeats its warning while the
// server runs a version it does not work with.
const releaseWarnEvery = 15 * time.Minute

// releaseGate is what the outpost knows of the server's version (#3403). The
// server names its version on each worklist reply; on one this outpost does
// not work with (collection.Compatible, the rule the server applies too), the
// server sends it no work and takes none of its data, so the outpost keeps
// collecting, holds the data in its spool, and says so.
type releaseGate struct {
	own    string // the version this outpost runs
	logger *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	held     bool
	warnedAt time.Time
}

func newReleaseGate(own string, logger *slog.Logger) *releaseGate {
	return &releaseGate{own: own, logger: logger, now: time.Now}
}

// observe takes the version a server reply named. A reply that names none (a
// server from before #3403) changes nothing.
func (g *releaseGate) observe(server string) {
	server = collection.CleanRelease(server)
	if server == "" {
		return
	}
	ok := collection.Compatible(server, g.own)
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	switch {
	case !ok && (!g.held || now.Sub(g.warnedAt) >= releaseWarnEvery):
		g.held, g.warnedAt = true, now
		g.logger.Warn("the server runs a version this outpost does not work with: update the outpost to "+server+
			". Until then the server accepts none of its data, and the outpost keeps collecting and holds it",
			"facility", "collection", "server_version", server, "outpost_version", g.own)
	case ok && g.held:
		g.held = false
		g.logger.Info("the server runs a compatible version again: sending the held data",
			"facility", "collection", "server_version", server, "outpost_version", g.own)
	}
}

// paused reports whether the last server version seen does not work with this
// outpost.
func (g *releaseGate) paused() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.held
}
