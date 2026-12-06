package sso

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/hyperscaleav/omniglass/internal/clock"
	"github.com/hyperscaleav/omniglass/internal/egress"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The re-check sweep (ADR-2361 point 9): every recheck_minutes it redeems
// the refresh token of each link with a live credential through it. An
// accepted refresh keeps the rotated token and restarts the link's grace; a
// refusal revokes, in one audited transaction, every session and API token
// through the link; anything else (a network error, a 5xx) is retried at the
// next pass, and once the grace runs out authentication refuses the link's
// credentials until a refresh is accepted.
//
// Several servers may sweep at once (#3265). Each link is claimed in Postgres
// before its token is redeemed, and the token redeemed is the one that claim
// read: a pass never redeems a token another server is redeeming or has
// already rotated, which a rotating provider would refuse as a reuse and the
// sweep would then revoke.

// idleEvery is how often a sweeper with no provider re-reads the settings.
const idleEvery = time.Minute

// claimLease is how long a link's claim holds before it lapses (a server that
// died holding it), and refreshTimeout bounds one redemption well inside it,
// so a claim never lapses while its redemption is still in flight.
const (
	claimLease     = 5 * time.Minute
	refreshTimeout = time.Minute
)

// Store is the slice of the Storage Gateway the sweep uses.
type Store interface {
	SSOProvider(ctx context.Context, name string) (*storage.SSOProvider, error)
	EgressPolicy(ctx context.Context) (egress.Policy, error)
	LinksToRecheck(ctx context.Context, issuer string) ([]storage.LinkRecheck, error)
	ClaimLinkRecheck(ctx context.Context, linkID string, lease time.Duration) (storage.LinkRecheck, bool, error)
	ReleaseLinkRecheck(ctx context.Context, linkID string, claim time.Time) error
	AcceptLinkRefresh(ctx context.Context, linkID string, claim time.Time, rotated string, grace time.Duration, groups *storage.IdPGroups) error
	RevokeLink(ctx context.Context, linkID string, claim time.Time, reason string) (int, error)
}

// Sweeper runs the re-check.
type Sweeper struct {
	store Store
	opts  egress.Options
	log   *slog.Logger
}

// NewSweeper re-checks through store, its provider calls tuned by opts (a
// test's certificate roots).
func NewSweeper(store Store, opts egress.Options, log *slog.Logger) *Sweeper {
	if log == nil {
		log = slog.Default()
	}
	return &Sweeper{store: store, opts: opts, log: log}
}

// Pass is one sweep's outcome. Superseded counts links whose claim a
// sign-in ended mid-redemption: the sign-in's newer token stands, and the
// pass neither keeps the rotation it got nor revokes on a refusal.
type Pass struct {
	Accepted, Revoked, Failed, Superseded int
}

// RunOnce sweeps every link of the configured provider once; the next delay
// is the provider's recheck interval (idleEvery with none).
func (s *Sweeper) RunOnce(ctx context.Context) (Pass, time.Duration, error) {
	p, err := s.store.SSOProvider(ctx, storage.SSOProviderDefault)
	if err != nil || p == nil {
		return Pass{}, idleEvery, err
	}
	links, err := s.store.LinksToRecheck(ctx, p.Issuer)
	if err != nil || len(links) == 0 {
		return Pass{}, p.Recheck, err
	}
	pol, err := s.store.EgressPolicy(ctx)
	if err != nil {
		return Pass{}, p.Recheck, err
	}
	c, err := Dial(ctx, p, egress.New(pol, s.opts).HTTPClient(), "")
	if err != nil {
		// The provider is unreachable: every link waits out its grace.
		return Pass{Failed: len(links)}, p.Recheck, err
	}
	var out Pass
	for _, listed := range links {
		l, ok, err := s.store.ClaimLinkRecheck(ctx, listed.LinkID, claimLease)
		if err != nil {
			return out, p.Recheck, err
		}
		if !ok {
			// Another server holds it, or it was revoked or unlinked since.
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, refreshTimeout)
		r, err := c.Refresh(rctx, l.RefreshToken)
		cancel()
		switch {
		case err == nil:
			// A refresh whose id_token carries the groups claim syncs the
			// person's idp memberships (#2363); one that does not verify is
			// still an accepted refresh, its groups left as they were.
			if r.ClaimsErr != nil {
				s.log.Warn("sso: a refresh's id_token did not verify; its groups are not synced", "link", l.LinkID, "err", r.ClaimsErr.Error())
			}
			err := s.store.AcceptLinkRefresh(ctx, l.LinkID, l.Claim, r.Rotated, p.Grace, RefreshGroups(r.Claims, l.Identifier, p.GroupsClaim))
			if errors.Is(err, storage.ErrRecheckClaimLost) {
				s.log.Info("sso: a sign-in replaced a link's token during its re-check; the sign-in's stands", "link", l.LinkID)
				out.Superseded++
				continue
			}
			if err != nil {
				return out, p.Recheck, err
			}
			out.Accepted++
		case errors.Is(err, ErrRefused):
			n, err := s.store.RevokeLink(ctx, l.LinkID, l.Claim, "the identity provider refused the refresh")
			if errors.Is(err, storage.ErrRecheckClaimLost) {
				s.log.Info("sso: a sign-in replaced a link's token during its re-check; the refusal of the old one revokes nothing", "link", l.LinkID)
				out.Superseded++
				continue
			}
			if err != nil {
				return out, p.Recheck, err
			}
			s.log.Info("sso: the provider refused a link's refresh; its credentials are revoked", "link", l.LinkID, "revoked", n)
			out.Revoked++
		default:
			s.log.Warn("sso: a link's refresh failed; retried at the next pass", "link", l.LinkID, "err", err.Error())
			if err := s.store.ReleaseLinkRecheck(ctx, l.LinkID, l.Claim); err != nil {
				return out, p.Recheck, err
			}
			out.Failed++
		}
	}
	return out, p.Recheck, nil
}

// JobName is the clock's name for the re-check.
const JobName = "sso-recheck"

// Job is the re-check as a job on the clock (ADR-0419, #3268): a pass runs on
// whichever server holds the job's lease, and the wait to the next is the
// provider's recheck interval, a minute while none is named. A pass run twice
// (a lease lost mid-pass) is safe: each link is claimed in Postgres before its
// token is redeemed (#3265), so no token is redeemed by two servers.
func (s *Sweeper) Job() clock.Job {
	return clock.Job{Name: JobName, Every: idleEvery, Run: func(ctx context.Context, _ clock.Fire) time.Duration {
		_, next, err := s.RunOnce(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("sso: the re-check pass failed", "err", err.Error())
		}
		return next
	}}
}
