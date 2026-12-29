package storage

import (
	"context"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/sim/impair"
)

// SimDevice is one component a simulator beside an outpost may serve: the
// component, its product's name (which selects the simulator profile), and
// the host its endpoints target.
type SimDevice struct {
	ComponentID string
	Name        string
	Label       string
	Product     string
	Address     string
	// Impairment is what is broken on the device; nil when it is healthy.
	Impairment *impair.Impairment
	// ImpairedSince is when the impairment was last set; nil when healthy.
	ImpairedSince *time.Time
	// Aliases are the components whose endpoints target this device's
	// address after it was made: they are served by this simulation, not
	// simulations of their own (#2461), so the simulator is never handed them.
	Aliases []SimAlias
	// AnsweredBy is the component whose simulation answers at this one's address
	// when the caller's scopes do not reach that component: this row stands in
	// the list on its own, and is still no simulation of its own. Nil otherwise.
	// The caller is told its name and label (ADR-3869); its id is the server's,
	// to check a change against.
	AnsweredBy *SimAlias
	// PoweredBy are the outlets the component's power dependencies name
	// (#1648), by the upstream's component id and the outlet, ordered by both:
	// what the simulator darkens it with while they are off (#2915).
	PoweredBy []SimPowerFeed
}

// AnswersFor is whether this simulation answers for the component: its own, or
// one whose endpoint is aimed at its address.
func (d SimDevice) AnswersFor(id string) bool {
	return d.ComponentID == id || slices.ContainsFunc(d.Aliases, func(al SimAlias) bool { return al.ComponentID == id })
}

// SimPowerFeed is one outlet that powers a simulated component: the component
// id of the power source and the outlet as its power dependency names it.
type SimPowerFeed struct {
	Source, Outlet string
}

// SimAlias is a component served by another component's simulation.
type SimAlias struct {
	ComponentID string
	Name        string
	Label       string
}

// OutpostSimDevices lists each component with an endpoint placed on the outpost,
// once, that both scopes reach: all-scope for the outpost's own simulator (the
// subject grant has already confined it to its outpost), and for a person their
// component:read, which decides the components they may open, with their
// simulation:read, which decides whose simulation they may see (#4089). A
// component either one leaves out is not listed. The address is the host of the component's first
// endpoint, by name, that targets one. An unknown outpost lists nothing.
func (p *PG) OutpostSimDevices(ctx context.Context, name string, read, simRead scope.Set) ([]SimDevice, error) {
	byOutpost, err := p.OutpostsSimDevices(ctx, []string{name}, read, simRead)
	return byOutpost[name], err
}

// OutpostsSimDevices is OutpostSimDevices for many outposts, keyed by name. The
// number of statements does not grow with the number of outposts.
func (p *PG) OutpostsSimDevices(ctx context.Context, names []string, read, simRead scope.Set) (map[string][]SimDevice, error) {
	if len(names) == 0 || read.Empty() || simRead.Empty() {
		return nil, nil
	}
	for _, set := range []scope.Set{read, simRead} {
		if err := checkScopeWiring(set, componentConfig.resource); err != nil {
			return nil, err
		}
	}
	placed, err := p.placedSimDevices(ctx, names)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, devs := range placed {
		for _, d := range devs {
			ids = append(ids, d.ComponentID)
		}
	}
	opens, err := inScopeIDs(ctx, p.pool, componentTable, ids, read)
	if err != nil {
		return nil, err
	}
	sees, err := inScopeIDs(ctx, p.pool, componentTable, ids, simRead)
	if err != nil {
		return nil, err
	}
	// Who answers for an address is settled within one outpost.
	lists := make([][]SimDevice, 0, len(names))
	for _, name := range names {
		placed[name] = foldAliases(placed[name], func(id string) bool { return opens[id] && sees[id] })
		lists = append(lists, placed[name])
	}
	if err := simPowerFeeds(ctx, p.pool, lists...); err != nil {
		return nil, err
	}
	return placed, nil
}

// placedSimDevices reads every component with an endpoint placed on each outpost,
// once for each outpost, whoever is asking.
func (p *PG) placedSimDevices(ctx context.Context, names []string) (map[string][]SimDevice, error) {
	rows, err := p.pool.Query(ctx, `
		select o.name, c.id, c.name, coalesce(c.label, ''), pr.name, coalesce(i.params->>'target', ''),
			si.unplugged, si.latency_ms, si.jitter_ms, si.loss_pct::float8, si.rate_kbit, si.faults, si.updated_at
		from outpost o
		cross join lateral endpoint_placement_for(array(`+candidateEndpointsSQL("o.name")+`)) pl
		join endpoint i on i.id = pl.endpoint_id
		join component c on c.id = i.component
		join product pr on pr.id = c.product_id
		left join sim_impairment si on si.component_id = c.id
		where o.name = any($1::text[]) and pl.outpost_id = o.user_id
		order by o.name, c.id, i.name`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: outpost sim devices: %w", err)
	}
	defer rows.Close()
	placed := make(map[string][]SimDevice, len(names))
	for rows.Next() {
		var d SimDevice
		var name, target string
		var unplugged *bool
		var latency, jitter, rate *int
		var loss *float64
		var changed *time.Time
		var faults []impair.ComponentFault
		if err := rows.Scan(&name, &d.ComponentID, &d.Name, &d.Label, &d.Product, &target, &unplugged, &latency, &jitter, &loss, &rate, &faults, &changed); err != nil {
			return nil, fmt.Errorf("storage: scan sim device: %w", err)
		}
		if unplugged != nil {
			imp := impair.Impairment{Unplugged: *unplugged, LatencyMs: *latency, JitterMs: *jitter, LossPct: *loss, RateKbit: *rate, Faults: faults}.Normalized()
			d.Impairment = &imp
			d.ImpairedSince = changed
		}
		d.Address = TargetHost(target)
		out := placed[name]
		if n := len(out); n > 0 && out[n-1].ComponentID == d.ComponentID {
			if out[n-1].Address == "" {
				out[n-1].Address = d.Address
			}
			continue
		}
		placed[name] = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: outpost sim devices: %w", err)
	}
	return placed, nil
}

// PusherSimImpairments is what an operator has broken on the simulated
// services named, by name: those that only push their data (#3633), which hold
// no endpoint and so are on no outpost's list. A component that holds an
// endpoint is never answered, since its own outpost's list says it; nor is a
// healthy one. The service's component is the one its own user is granted to
// push as and that has its name (devseed.GrantPusher), never whichever component
// has the name: names
// repeat between locations, so an operator of one could otherwise break another
// location's service through a component of the same name (ADR-4076).
func (p *PG) PusherSimImpairments(ctx context.Context, names []string) (map[string]impair.Impairment, error) {
	if len(names) == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, `
		select distinct on (m.name) m.name, si.unplugged, si.latency_ms, si.jitter_ms, si.loss_pct::float8, si.rate_kbit, si.faults
		from machine m
		join user_grant g on g.user_id = m.user_id and g.scope_kind = 'component'
		join component c on c.id::text = g.scope_id::text and c.name = m.name
		join sim_impairment si on si.component_id = c.id
		where m.name = any($1) and not exists (select 1 from endpoint e where e.component = c.id)
		order by m.name, c.id`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: pusher sim impairments: %w", err)
	}
	defer rows.Close()
	out := map[string]impair.Impairment{}
	for rows.Next() {
		var name string
		var imp impair.Impairment
		if err := rows.Scan(&name, &imp.Unplugged, &imp.LatencyMs, &imp.JitterMs, &imp.LossPct, &imp.RateKbit, &imp.Faults); err != nil {
			return nil, fmt.Errorf("storage: scan pusher sim impairment: %w", err)
		}
		out[name] = imp.Normalized()
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: pusher sim impairments: %w", err)
	}
	return out, nil
}

// simPowerFeeds fills each device's PoweredBy from its power dependencies
// (#2915), in one read.
func simPowerFeeds(ctx context.Context, q querier, lists ...[]SimDevice) error {
	// A component placed on two outposts is in two lists.
	at := map[string][]*SimDevice{}
	var ids []string
	for _, devs := range lists {
		for i := range devs {
			at[devs[i].ComponentID] = append(at[devs[i].ComponentID], &devs[i])
			ids = append(ids, devs[i].ComponentID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `
		select distinct dependent_component_id::text, provider_component_id::text, provider_port from connection_edge
		where protocol = '`+connection.ProtocolACPower+`' and provider_port is not null and dependent_component_id = any($1::uuid[])
		order by 1, 2, 3`, ids)
	if err != nil {
		return fmt.Errorf("storage: sim power feeds: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var comp string
		var f SimPowerFeed
		if err := rows.Scan(&comp, &f.Source, &f.Outlet); err != nil {
			return fmt.Errorf("storage: scan sim power feed: %w", err)
		}
		for _, d := range at[comp] {
			d.PoweredBy = append(d.PoweredBy, f)
		}
	}
	return rows.Err()
}

// foldAliases keeps one device per address: the earliest component (ids are
// time-ordered, and the rows arrive in id order) owns it, and a later one
// aimed at the same address becomes its alias. A device with no address
// stands alone. Who owns an address is decided over every device, and only then
// does visible drop the ones the caller may not see: a visible component whose
// owner is not visible stays, naming that owner in AnsweredBy.
func foldAliases(devs []SimDevice, visible func(id string) bool) []SimDevice {
	owner := map[string]SimAlias{}
	at := map[string]int{}
	out := make([]SimDevice, 0, len(devs))
	for _, d := range devs {
		o, aliased := owner[d.Address]
		if d.Address != "" && !aliased {
			owner[d.Address] = SimAlias{ComponentID: d.ComponentID, Name: d.Name, Label: d.Label}
		}
		if !visible(d.ComponentID) {
			continue
		}
		if aliased {
			if i, ok := at[o.ComponentID]; ok {
				out[i].Aliases = append(out[i].Aliases, SimAlias{ComponentID: d.ComponentID, Name: d.Name, Label: d.Label})
				continue
			}
			d.AnsweredBy = &o
			// A fault left on it from before the other answered is applied by nothing.
			d.Impairment, d.ImpairedSince = nil, nil
		}
		at[d.ComponentID] = len(out)
		out = append(out, d)
	}
	return out
}

// TargetHost is the host part of an endpoint target: "10.0.0.5:80" and
// "10.0.0.5" are both 10.0.0.5, and "[::1]:80" is ::1.
func TargetHost(target string) string {
	if host, _, err := net.SplitHostPort(target); err == nil {
		return host
	}
	return target
}

// SimWebhook is a simulated component's webhook subscription (ADR-1370): the
// server path its webhook endpoint answers at (the token in it), the scheme
// its driver declares, and the secret the sender signs or authenticates with
// (the hmac key, the token, or user:password; empty for none).
type SimWebhook struct {
	Path   string
	Scheme string
	Secret string
	// Identities are the records the component manages a system by, in order
	// (#1747): a platform account's room ids, which the simulator adds to the account
	// so its reports name every room it manages.
	Identities []string
}

// simulatedBlock is the address block the dev seed and the simulated fleet's
// plan allocate simulated components from (sim/simfleet), and nothing
// else does.
var simulatedBlock = &net.IPNet{IP: net.IPv4(127, 60, 0, 0), Mask: net.CIDRMask(16, 32)}

// OutpostSimWebhooks reads, for each simulated component on the outpost, the
// subscription of its webhook endpoint, keyed by component id (ADR-1370). The
// simulator plays the external service that posts to it, so it is handed what
// that service would hold. Any outpost credential may pull its device list, so
// the fence is two facts the server holds and an outpost cannot assert: the
// database carries the lab mark (set only by the lab's trusted seed), and the
// component's address is in the simulated block, which only the seed
// allocates. A database with no lab mark hands out nothing, and a component on
// the network or on any other address never appears.
func (p *PG) OutpostSimWebhooks(ctx context.Context, name string) (map[string]SimWebhook, error) {
	st, err := p.LabState(ctx)
	if err != nil {
		return nil, err
	}
	if !st.Marked {
		return nil, nil
	}
	devices, err := p.OutpostSimDevices(ctx, name, scope.Set{All: true}, scope.Set{All: true})
	if err != nil {
		return nil, err
	}
	simulated := map[string]bool{}
	for _, d := range devices {
		if ip := net.ParseIP(d.Address); ip != nil && simulatedBlock.Contains(ip) {
			simulated[d.ComponentID] = true
		}
	}
	if len(simulated) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(simulated))
	for id := range simulated {
		ids = append(ids, id)
	}
	rows, err := p.pool.Query(ctx, `
		select e.component::text from webhook_token w join endpoint e on e.id = w.endpoint_id
		where e.component = any($1::uuid[])`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: outpost sim webhooks %q: %w", name, err)
	}
	var comps []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan sim webhook: %w", err)
		}
		comps = append(comps, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: outpost sim webhooks %q: %w", name, err)
	}
	observed, err := p.observedSystemValues(ctx, comps)
	if err != nil {
		return nil, fmt.Errorf("storage: outpost sim webhooks %q: %w", name, err)
	}
	out := map[string]SimWebhook{}
	for _, c := range comps {
		tok, _, err := p.outpostSecretFields(ctx, WebhookTokenSecret, c)
		if err != nil {
			continue // the token was deleted: nothing to post to until it is minted again
		}
		t, err := p.ResolveWebhook(ctx, WebhookTokenHash(tok["token"]))
		if err != nil {
			continue
		}
		out[c] = SimWebhook{Path: "/api/v1/webhooks/" + tok["token"], Scheme: t.Scheme, Secret: webhookSenderSecret(t.Scheme, t.Credential), Identities: observed[c]}
	}
	return out, nil
}

// observedSystemValues reads the distinct record values each service manages
// a system by, in order, keyed by the service's id: the room ids a platform
// account lists. A record that is a component's is a device's id, which the
// account lists as a device, never as a room (#2757).
func (p *PG) observedSystemValues(ctx context.Context, observers []string) (map[string][]string, error) {
	if len(observers) == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, `
		select distinct upstream_component_id::text, value from `+recordRows+` r
		where upstream_component_id = any($1::uuid[]) and downstream_system_id is not null and ended_at is null order by 1, 2`, observers)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var c, v string
		if err := rows.Scan(&c, &v); err != nil {
			return nil, err
		}
		out[c] = append(out[c], v)
	}
	return out, rows.Err()
}

// webhookSenderSecret is the secret a sender holds for a scheme, from the
// endpoint's credential fields: the hmac key, the shared token, or
// user:password.
func webhookSenderSecret(scheme string, f map[string]string) string {
	switch scheme {
	case driver.WebhookHMAC:
		return f["key"]
	case driver.WebhookToken:
		return f["token"]
	case driver.WebhookBasic:
		if f["username"] == "" && f["password"] == "" {
			return ""
		}
		return f["username"] + ":" + f["password"]
	}
	return ""
}

// ComponentPlace is where a component sits: its primary system's name and the
// names of the locations from the root down to its location. Either is empty for a
// component with no primary system or no location. The Platform health
// simulation table reads it to tell repeated device names apart (#1724).
type ComponentPlace struct {
	System string
	Path   []string
}

// ComponentPlaces reads the place of each component id, keyed by id; an id that
// is no component has no entry. The caller's read scopes bound the names it
// returns, the way the fleet view's dots are bounded: a component's primary
// system is named only when systemRead admits that system, and its path holds
// only the locations locationRead admits, so reading a component never
// discloses a system or a place the caller cannot read.
func (p *PG) ComponentPlaces(ctx context.Context, ids []string, systemRead, locationRead scope.Set) (map[string]ComponentPlace, error) {
	out := map[string]ComponentPlace{}
	if len(ids) == 0 {
		return out, nil
	}
	sf := newReadFilter(systemTable, systemRead, 2)
	rows, err := p.pool.Query(ctx, sf.With+`
		select c.id::text, coalesce((select s.name from system s join membership_relationship m on m.downstream_system_id = s.id
		                              where m.upstream_component_id = c.id and m.is_primary and `+sf.Pred("s.id")+`), '')
		from component c where c.id = any($1::uuid[])`, append([]any{ids}, sf.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: component places: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, system string
		if err := rows.Scan(&id, &system); err != nil {
			return nil, fmt.Errorf("storage: scan component place: %w", err)
		}
		out[id] = ComponentPlace{System: system}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: component places: %w", err)
	}
	if locationRead.Empty() {
		return out, nil
	}
	locIDs, err := planeRootLocationIDs(ctx, p.pool, componentTable, ids)
	if err != nil {
		return nil, err
	}
	seeds := make([]string, 0, len(locIDs))
	for _, l := range locIDs {
		if l != nil {
			seeds = append(seeds, *l)
		}
	}
	if len(seeds) == 0 {
		return out, nil
	}
	lf := newReadFilter(locationTable, locationRead, 2)
	with := "with recursive "
	if lf.cte != "" {
		with += lf.cte + ", "
	}
	chain, err := p.pool.Query(ctx, with+`anc(origin, id, parent_id, name, depth) as (
			select id, id, parent_id, name, 0 from location where id = any($1::uuid[])
			union all
			select anc.origin, l.id, l.parent_id, l.name, anc.depth + 1
			from location l join anc on l.id = anc.parent_id
		) cycle id set is_cycle using path
		select origin::text, name from anc where `+lf.Pred("anc.id")+` order by origin, depth desc`, append([]any{seeds}, lf.Args...)...)
	if err != nil {
		return nil, fmt.Errorf("storage: component place paths: %w", err)
	}
	defer chain.Close()
	byLoc := map[string][]string{}
	for chain.Next() {
		var origin, name string
		if err := chain.Scan(&origin, &name); err != nil {
			return nil, fmt.Errorf("storage: scan component place path: %w", err)
		}
		byLoc[origin] = append(byLoc[origin], name)
	}
	if err := chain.Err(); err != nil {
		return nil, fmt.Errorf("storage: component place paths: %w", err)
	}
	for id, l := range locIDs {
		cp, ok := out[id]
		if !ok || l == nil {
			continue
		}
		cp.Path = byLoc[*l]
		out[id] = cp
	}
	return out, nil
}
