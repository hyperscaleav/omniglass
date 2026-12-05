package api

import (
	"github.com/hyperscaleav/omniglass/internal/ingress"
)

// Anonymous client registration's bounds (#3235). Registration is open by
// necessity: an MCP client registers (RFC 7591) before its person has signed
// in anywhere. So is authorize, which stores a metadata-document client on its
// first read. Both store a client nobody has consented to yet, so both are
// charged to one admission: a bucket per client address (the address the
// trusted proxies resolve) and a shared bucket for every address at once.
// What they store is bounded separately, in the Storage Gateway: the
// unconsented clients are capped and expire.
const (
	// oauthRegisterSourceRate and oauthRegisterSourceBurst: one address
	// registers a handful of clients at once (several MCP clients behind one
	// office address), then one a minute.
	oauthRegisterSourceRate, oauthRegisterSourceBurst = 1.0 / 60, 10
	// oauthRegisterAllRate and oauthRegisterAllBurst bound every address on
	// this server together, which bounds how fast the unconsented cap turns
	// over: at one a second, a client that just registered keeps its place
	// for over a quarter of an hour per server, time enough for its person to
	// consent.
	oauthRegisterAllRate, oauthRegisterAllBurst = 1, 60
	// oauthRegisterBucketKeys bounds the addresses held at once.
	oauthRegisterBucketKeys = 10000
)

func newRegisterAdmission() *ingress.Admission {
	return ingress.NewAdmission(oauthRegisterSourceRate, oauthRegisterSourceBurst,
		oauthRegisterAllRate, oauthRegisterAllBurst, oauthRegisterBucketKeys)
}
