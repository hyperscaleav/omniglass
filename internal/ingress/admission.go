package ingress

import (
	"net/netip"
	"time"
)

// Admission is the rate limit on a public route a caller reaches before it is
// anyone (guest sign-in, OAuth client registration): a bucket per client
// address and one shared by every address, so neither one address nor a
// spread of them passes its bound. It lives in this server's memory and
// nowhere else: a limit is a rate, not a record, so losing it on a restart
// loses nothing worth keeping, and on more than one server each bounds its
// own share.
type Admission struct {
	sources, all *Buckets
}

// NewAdmission holds each address to sourceBurst calls refilling at
// sourceRate a second, every address together to allBurst refilling at
// allRate, and at most keys addresses at once.
func NewAdmission(sourceRate, sourceBurst, allRate, allBurst float64, keys int) *Admission {
	return &Admission{
		sources: NewBuckets(sourceRate, sourceBurst, keys),
		all:     NewBuckets(allRate, allBurst, 1),
	}
}

// Admit takes a call from addr at now, or refuses it with the wait until one
// would pass. The address's own bucket is charged first, so one address's
// refused flood never spends what every other address shares.
func (a *Admission) Admit(addr string, now time.Time) (bool, time.Duration) {
	if ok, wait := a.sources.Allow(AddressKey(addr), now); !ok {
		return false, wait
	}
	return a.all.Allow("", now)
}

// AddressKey is the bucket an address is charged to: an IPv6 address's /64,
// the block one host or site is handed (so rotating through it is one
// caller), an IPv4 address (mapped or not) as itself, and anything that does
// not parse as given.
func AddressKey(addr string) string {
	ip, err := netip.ParseAddr(addr)
	if err != nil {
		return addr
	}
	ip = ip.Unmap()
	if ip.Is4() {
		return ip.String()
	}
	p, err := ip.Prefix(64)
	if err != nil {
		return addr
	}
	return p.String()
}
