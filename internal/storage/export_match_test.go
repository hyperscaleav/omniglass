package storage

import "context"

// FailMatchRoundsOf makes each matching round fail when fail returns an
// error for the services whose records the round reads, so a test can watch a
// failing round be split and set aside. It returns the function that puts
// the pass back.
func FailMatchRoundsOf(fail func(services []string) error) (restore func()) {
	matchRoundFault.Store(&fail)
	return func() { matchRoundFault.Store(nil) }
}

// MatchOneRound runs one round over what is due now, and no more.
func MatchOneRound(ctx context.Context, p *PG) (MatchResult, error) {
	ids, err := p.nextMarks(ctx)
	if err != nil {
		return MatchResult{}, err
	}
	r, _, err := p.matchRound(ctx, ids)
	return r, err
}
