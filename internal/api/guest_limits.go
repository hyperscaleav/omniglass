package api

import (
	"time"

	"github.com/hyperscaleav/omniglass/internal/ingress"
)

// Guest sign-in's bounds (#3226). It is public and every call starts a
// session, so it is held to a small bucket per client address (the address
// the trusted proxies resolve, as a credential is stamped with), a shared
// bucket for every address at once, and a cap on the guest's live sessions.
const (
	// guestSourceRate and guestSourceBurst: a visitor starts a handful of
	// sessions at once, then one a minute.
	guestSourceRate, guestSourceBurst = 1.0 / 60, 5
	// guestAllRate and guestAllBurst bound every address together, so a
	// spread of addresses cannot mint sessions faster than this.
	guestAllRate, guestAllBurst = 2, 20
	// guestBucketKeys bounds the addresses held at once.
	guestBucketKeys = 10000
	// guestSessions caps the guest's live sessions: past it, the oldest end
	// as new ones start.
	guestSessions = 1000
)

// guestLimits holds guest sign-in's buckets. They live in this server's
// memory and nowhere else: a limit is a rate, not a record, so losing it on a
// restart loses nothing worth keeping (#3216), and on more than one server
// each bounds its own share.
type guestLimits struct {
	sources, all *ingress.Buckets
	sessions     int
}

// newGuestLimits builds the bounds; zero keeps each default.
func newGuestLimits(rate float64, burst, sessions int) *guestLimits {
	if rate <= 0 {
		rate = guestSourceRate
	}
	if burst <= 0 {
		burst = guestSourceBurst
	}
	if sessions <= 0 {
		sessions = guestSessions
	}
	return &guestLimits{
		sources:  ingress.NewBuckets(rate, float64(burst), guestBucketKeys),
		all:      ingress.NewBuckets(guestAllRate, guestAllBurst, 1),
		sessions: sessions,
	}
}

// admit takes a sign-in from addr: its own bucket first, so one address's
// refused flood never spends what every other address shares.
func (g *guestLimits) admit(addr string, now time.Time) (bool, time.Duration) {
	if ok, wait := g.sources.Allow(addr, now); !ok {
		return false, wait
	}
	return g.all.Allow("", now)
}
