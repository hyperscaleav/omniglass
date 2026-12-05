package api

import (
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

// guestLimits holds guest sign-in's admission (the shared per-address and
// all-address buckets, in memory, #3216) and the cap on live sessions.
type guestLimits struct {
	*ingress.Admission
	sessions int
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
		Admission: ingress.NewAdmission(rate, float64(burst), guestAllRate, guestAllBurst, guestBucketKeys),
		sessions:  sessions,
	}
}
