package outpost

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity"
)

// renewCheckEvery is how often an outpost looks at how long its certificate has
// left. One is renewed a month before it ends, so a check that fails has many
// more behind it. Once it has ended the outpost is cut off, and looks more often.
var (
	renewCheckEvery = time.Hour
	endedCheckEvery = time.Minute
)

// KeepRenewed renews the outpost's certificate over its own connection until ctx
// ends (#1250). A simulator beside the outpost does it too, for itself: both
// have the same key, so both renewals hold.
//
// An outage can outlast the certificate. The connection cannot renew it then, and
// the token the outpost was started with gets another for the same key.
func KeepRenewed(ctx context.Context, id *identity.Identity, nc *nats.Conn, logger *slog.Logger) {
	for {
		wait := renewCheckEvery
		if busca.RenewDue(id.Certificate().Leaf, time.Now()) {
			if err := renewOrEnroll(ctx, id, nc); err != nil {
				logger.Warn("the outpost's certificate was not renewed, it will try again", "facility", "enrollment",
					"ends", id.Certificate().Leaf.NotAfter, "error", err.Error())
				if !id.Usable(time.Now()) && !errors.Is(err, identity.ErrRefused) {
					wait = endedCheckEvery
				}
			} else {
				logger.Info("renewed the outpost's certificate", "facility", "enrollment", "ends", id.Certificate().Leaf.NotAfter)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func renewOrEnroll(ctx context.Context, id *identity.Identity, nc *nats.Conn) error {
	if id.Usable(time.Now()) {
		return id.Renew(ctx, nc)
	}
	url, ca := id.Where()
	return id.Enroll(ctx, url, ca)
}
