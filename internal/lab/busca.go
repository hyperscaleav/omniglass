package lab

import (
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/busca"
)

// BusCAEnv carries the bus CA a lab made for this start to its seed.
const BusCAEnv = "OMNIGLASS_LAB_BUS_CA"

// withBusCA makes this start's bus CA and adds its fingerprint to each
// outpost's token, so a lab runs over TLS as an install does (#1250). Options
// that already carry a CA are returned as they are.
func (o Options) withBusCA(now time.Time) (Options, error) {
	if o.BusCA != "" {
		return o, nil
	}
	ca, err := busca.New(now)
	if err != nil {
		return o, fmt.Errorf("lab: %w", err)
	}
	if o.BusCA, err = ca.Encode(); err != nil {
		return o, fmt.Errorf("lab: %w", err)
	}
	pin := func(token string) (string, error) {
		if token == "" {
			return "", nil
		}
		return busca.EnrollmentToken(token, ca.CertPEM())
	}
	if o.OutpostToken, err = pin(o.OutpostToken); err != nil {
		return o, fmt.Errorf("lab: %w", err)
	}
	sites := make([]SiteOutpost, len(o.SiteOutposts))
	for i, s := range o.SiteOutposts {
		if s.Token, err = pin(s.Token); err != nil {
			return o, fmt.Errorf("lab: %w", err)
		}
		sites[i] = s
	}
	if o.SiteOutposts != nil {
		o.SiteOutposts = sites
	}
	return o, nil
}
