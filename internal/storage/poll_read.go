package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// PollRead is when one poll of one endpoint last completed a read (#3091):
// the run the outpost marked whole, stamped by the batch that landed it
// (poll_read). A property is stored only when it changes, so its own row says
// when it last changed; this says when the poll that emits it last saw it.
type PollRead struct {
	// ComponentID is the uuid of the component the endpoint belongs to.
	ComponentID string
	// Endpoint is the endpoint's name.
	Endpoint string
	// Poll is the driver poll's name; empty for the endpoint's reachability
	// probe, which is no driver function.
	Poll string
	// Instance, when set, is a row of the table Poll reads (table_instance),
	// and ReadAt the last complete read of that table that saw the row: a
	// row the latest read lacked (missing, or ended) stops there while the
	// poll's own stamp moves on.
	Instance string
	ReadAt   time.Time
}

// pollReadKey addresses one poll of one endpoint of one component.
type pollReadKey struct{ component, endpoint, poll, instance string }

// pollReads is the last complete read of each poll a read can name.
type pollReads map[pollReadKey]time.Time

// readsOf indexes reads by component, endpoint and poll. A poll retired and
// re-derived (its driver updated) can leave two tasks for one name in flight;
// the later read stands.
func readsOf(rs []PollRead) pollReads {
	out := pollReads{}
	for _, r := range rs {
		k := pollReadKey{r.ComponentID, r.Endpoint, r.Poll, r.Instance}
		if at, ok := out[k]; !ok || r.ReadAt.After(at) {
			out[k] = r.ReadAt
		}
	}
	return out
}

// observedAt is when a value of the given origin was last observed, its
// polls read on component (readComponent): for a polled value the latest
// complete read of any poll that emits it, for a probed value its endpoint's
// reachability probe's. Any other origin (a declaration, a calc rule, a
// default, a listener, a push) has no read to time it, and nil says so; so
// does a poll that has not completed a read since the stamp began. A value at
// instance that is a row of the table its poll reads takes the last read that
// saw the row, so a row gone from its table reads as old as its last sighting,
// never as fresh as the read that lacked it. Pure.
func (r pollReads) observedAt(o valueorigin.Origin, component, instance string) *time.Time {
	if component == "" {
		return nil
	}
	var polls []string
	switch o.Kind {
	case valueorigin.KindPolled:
		polls = o.Polls
	case valueorigin.KindProbed:
		polls = []string{""}
	default:
		return nil
	}
	var latest *time.Time
	for _, p := range polls {
		at, ok := r[pollReadKey{component, o.Endpoint, p, instance}]
		if !ok || instance == "" {
			at, ok = r[pollReadKey{component, o.Endpoint, p, ""}]
		}
		if ok && (latest == nil || at.After(*latest)) {
			latest = &at
		}
	}
	return latest
}

// PollReads returns the last complete read of every poll of every endpoint of
// the component whose uuid is componentID, with no scope check: the caller has
// already resolved the component in its read scope (the reachability read
// does, through GetComponent).
func (p *PG) PollReads(ctx context.Context, componentID string) ([]PollRead, error) {
	return loadPollReads(ctx, p.pool, []string{componentID})
}

// readComponent is the component whose poll times a value of origin o on an
// owner whose arc is ownerArc, "" when no poll does.
func readComponent(o valueorigin.Origin, ownerKind, ownerArc string) string {
	if o.Kind != valueorigin.KindPolled && o.Kind != valueorigin.KindProbed {
		return ""
	}
	if o.ConduitID != "" {
		return o.ConduitID
	}
	if ownerKind == "component" {
		return ownerArc
	}
	return ""
}

// loadPollReads reads the last complete read of each poll of the components'
// endpoints, one statement.
func loadPollReads(ctx context.Context, q querier, componentIDs []string) ([]PollRead, error) {
	ids := slices.Compact(slices.Sorted(slices.Values(componentIDs)))
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `select e.component::text, e.name, coalesce(k.spec->>'function', ''), '', max(r.read_at)
		from poll_read r
		join task k on k.id = r.task_id
		join endpoint e on e.id = k.endpoint_id
		where e.component = any($1::uuid[])
		group by 1, 2, 3
		union all
		select e.component::text, e.name, ti.function_name, ti.instance, ti.last_observed_at
		from table_instance ti
		join endpoint e on e.id = ti.endpoint_id
		where e.component = any($1::uuid[]) and ti.instance <> ''`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: poll reads: %w", err)
	}
	defer rows.Close()
	var out []PollRead
	for rows.Next() {
		var r PollRead
		if err := rows.Scan(&r.ComponentID, &r.Endpoint, &r.Poll, &r.Instance, &r.ReadAt); err != nil {
			return nil, fmt.Errorf("storage: scan poll read: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
