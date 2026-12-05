package api

import (
	"time"

	"github.com/hyperscaleav/omniglass/internal/ingress"
)

// Anonymous client registration's bounds (#3235). Registration is open by
// necessity: an MCP client registers (RFC 7591) before its person has signed
// in anywhere, so it is held to a bucket per client address (the address the
// trusted proxies resolve, as guest sign-in's is) and a shared bucket for
// every address at once. What a registration stores is bounded separately,
// in the Storage Gateway: the unconsented clients are capped and expire.
const (
	// oauthRegisterSourceRate and oauthRegisterSourceBurst: one address
	// registers a handful of clients at once (several MCP clients behind one
	// office address), then one a minute.
	oauthRegisterSourceRate, oauthRegisterSourceBurst = 1.0 / 60, 10
	// oauthRegisterAllRate and oauthRegisterAllBurst bound every address
	// together, so a spread of addresses cannot churn the unconsented cap
	// faster than this: at one a second, a client that just registered keeps
	// its place for over a quarter of an hour, time enough for its person to
	// consent.
	oauthRegisterAllRate, oauthRegisterAllBurst = 1, 60
	// oauthRegisterBucketKeys bounds the addresses held at once.
	oauthRegisterBucketKeys = 10000
)

// registerLimits holds registration's buckets. They live in this server's
// memory and nowhere else: a limit is a rate, not a record, so losing it on
// a restart loses nothing worth keeping, and on more than one server each
// bounds its own share.
type registerLimits struct {
	sources, all *ingress.Buckets
}

func newRegisterLimits() *registerLimits {
	return &registerLimits{
		sources: ingress.NewBuckets(oauthRegisterSourceRate, oauthRegisterSourceBurst, oauthRegisterBucketKeys),
		all:     ingress.NewBuckets(oauthRegisterAllRate, oauthRegisterAllBurst, 1),
	}
}

// admit takes a registration from addr: its own bucket first, so one
// address's refused flood never spends what every other address shares.
func (l *registerLimits) admit(addr string, now time.Time) (bool, time.Duration) {
	if ok, wait := l.sources.Allow(addr, now); !ok {
		return false, wait
	}
	return l.all.Allow("", now)
}
