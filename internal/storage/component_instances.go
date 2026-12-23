package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection/rejection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/valueorigin"
)

// A component's instances, key by key (#2889, ADR-2877's Consequences: the
// console's instance table). An instance names which value of one key on
// one owner a row is (a port, an outlet, a channel); this read lists, for
// each key of the component read from a table or declared with static
// instances (the architect's ruling of 2026-11-29 on #2889: a probe key's
// per-endpoint instances and a self-monitoring key's per-route ones are
// not instance tables), every instance that is live or missing, its latest value, who
// observed it and, for a table's row, when it was last observed, since when
// it is missing and when it ends unless it returns. Ended instances are left
// out: an ended row is gone from the component, its history readable on its
// own (the samples reads). The reads are the owner-level ones' (the
// perspective walk and liveInstanceSQL), so a row this lists as live is the
// one they reduce over.

// KeyInstances is one key of a component and its instances.
type KeyInstances struct {
	Key      string
	Lane     string // "property" or "metric"
	Label    string
	DataType string
	Unit     string // a metric's display unit; empty when none
	// Table is whether a table one of the component's endpoints reads emits
	// the key; Tables are those tables.
	Table bool
	// Static is whether a driver of the component's endpoints declares
	// static instances of the key (#1252, `name[instance]`).
	Static bool
	Tables []InstanceTable
	// Polls are the driver polls on the component's endpoints that emit the
	// key (a table read, or a poll declaring its static instances), each
	// with the noun its row takes (#2889): the console draws the keys one
	// table read emits as one table, named by that noun.
	Polls     []KeyPoll
	Instances []KeyInstance
}

// KeyPoll is a poll of one of the component's endpoints that emits a key:
// the endpoint, the poll, and its declared row noun (driver.Poll.Row, empty
// when it declares none).
type KeyPoll struct {
	Endpoint string
	Poll     string
	Row      string
	// emit is the key's place among the poll's emits, which orders the
	// keys of one table read as its poll lists them.
	emit int
}

// InstanceTable is a table a component's endpoint reads: its endpoint and
// poll, its expiry (driver.Poll.ExpiryOr), its latest complete read and,
// while the reads since have failed, since when it is stale.
type InstanceTable struct {
	Endpoint   string
	Poll       string
	Expiry     time.Duration
	ReadAt     time.Time
	StaleSince *time.Time
}

// KeyInstance is one live or missing instance of a key on a component.
type KeyInstance struct {
	Instance string
	Value    json.RawMessage
	TS       time.Time
	// Source is the observer of the value shown; Sources every live
	// observer of the instance, newest first (the one of a missing row's last
	// value, which no observer still sees).
	Source  string
	Sources []string
	// Endpoint is true when the instance names an endpoint of the component
	// (a probe key's instance).
	Endpoint bool
	Presence string // PresenceLive or PresenceMissing
	// The row's table, when the instance is a table's row: the endpoint and
	// poll that read it, when a complete read last saw it, since when it is
	// missing, the table's expiry and the instant it ends unless it returns
	// (missing rows only).
	TableEndpoint  string
	TablePoll      string
	LastObservedAt *time.Time
	MissingSince   *time.Time
	Expiry         time.Duration
	EndsAt         *time.Time
	// ValueOrigin is where the shown value came from (#2864): the observer's
	// driver and, for a table's row, the very poll that read the table, with
	// the managing component when fanned.
	ValueOrigin valueorigin.Origin
}

// instancePerspective is one observed perspective (an instance and the
// observer that read it) of one key, as instancePerspectivesSQL reads it.
type instancePerspective struct {
	Instance string
	Observer string
	Value    json.RawMessage
	TS       time.Time
	Live     bool
	Endpoint bool
	// The table row the observer reads the instance as, if any.
	RowPresence    string
	RowEndpoint    string
	RowPoll        string
	LastObservedAt *time.Time
	MissingSince   *time.Time
}

// instancePerspectivesSQL classifies every observed perspective of one key on
// a component ($1 owner kind, $2 arc, $3 key, $4 the transport names, $5 the
// native probe keys): its newest value (as jsonb), the observer as a read
// shows it, whether it is live (liveInstanceSQL, the owner-level reads'
// test), whether the instance names an endpoint, and the table row its
// observer reads the instance as (a row of a table whose poll emits the key),
// with that row's presence, last observed and missing since (an ended row's too, so the reduction can leave it out).
func instancePerspectivesSQL(lane, metricLane string) string {
	var walk, from, value string
	switch lane {
	case "metric":
		from, value = observedMetricPerspectivesSQL(metricLane, "true"), "to_jsonb(x.value)"
	default:
		walk, from = observedPerspectivesSQL("property", observedValueExpr("value", keyDataTypeSQL), "component_id")
		value = "x.value"
	}
	return walk + `
		select ` + value + `, x.ts, x.instance, ` + sourceRendered("x") + `,
		       ` + liveInstanceSQL("x.instance", "x.source", "x.upstream_component_id", "$1", "$2::uuid", "$4", "$3", "$5") + `,
		       exists (select 1 from endpoint e where e.component = $2::uuid and e.name = x.instance),
		       coalesce(t.presence, ''), coalesce(t.endpoint_name, ''), coalesce(t.function_name, ''), t.last_observed_at, t.missing_since
		from ` + from + ` x
		left join lateral (
			select ` + presenceSQL("ti", "tr") + ` as presence, e.name as endpoint_name, ti.function_name, ti.last_observed_at, ti.missing_since
			from endpoint e
			join driver d on d.id = e.driver_id
			join table_instance ti on ti.endpoint_id = e.id
			join table_read tr on tr.endpoint_id = ti.endpoint_id and tr.function_name = ti.function_name
			where x.upstream_component_id is null and x.instance <> ''
			  and e.component = $2::uuid and e.name = x.source and ti.instance = x.instance
			  -- A row of a table whose poll emits this key, never another
			  -- table's row that shares its name (driverEmitsSQL's test).
			  and jsonb_path_exists(d.spec, '$.polls[*] ? (@.name == $f).emits[*] ? (@.name == $k)',
				jsonb_build_object('f', ti.function_name, 'k', $3::text))
			order by (ti.ended_at is null) desc, ti.last_observed_at desc limit 1) t on true`
}

// ComponentInstances is the instance read of a component (see the file's
// head): every key read from a table or declared with static instances,
// with its live and missing instances, live ones first; or, with key, that
// key alone whenever it has one (drawnAsTable). Resolved within read, so an out-of-scope
// component is its non-disclosing not-found.
func (p *PG) ComponentInstances(ctx context.Context, componentRef, key string, read scope.Set) ([]KeyInstances, error) {
	arc, err := p.ownerArcValueInScope(ctx, p.pool, "component", componentRef, read)
	if err != nil {
		return nil, err
	}
	tables, err := p.componentTables(ctx, arc)
	if err != nil {
		return nil, err
	}
	lane, err := p.metricLane(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	// The candidate keys: a key with more than one instance has one that is
	// not the empty instance, and so does every table row, so a key holding
	// the empty instance alone is never one (unless named).
	cands, err := p.instanceCandidates(ctx, arc, key)
	if err != nil {
		return nil, err
	}
	polls, static, err := p.componentEmits(ctx, arc)
	if err != nil {
		return nil, err
	}
	var out []KeyInstances
	for _, c := range cands {
		rows, err := p.pool.Query(ctx, instancePerspectivesSQL(c.lane, lane), "component", arc, c.key, transportNames(), nativeKeys())
		if err != nil {
			return nil, fmt.Errorf("storage: instances of %s on %s: %w", c.key, componentRef, err)
		}
		var ps []instancePerspective
		for rows.Next() {
			var (
				x     instancePerspective
				value []byte
			)
			if err := rows.Scan(&value, &x.TS, &x.Instance, &x.Observer, &x.Live, &x.Endpoint,
				&x.RowPresence, &x.RowEndpoint, &x.RowPoll, &x.LastObservedAt, &x.MissingSince); err != nil {
				rows.Close()
				return nil, fmt.Errorf("storage: instances of %s on %s: %w", c.key, componentRef, err)
			}
			x.Value = copyRaw(value)
			ps = append(ps, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("storage: instances of %s on %s: %w", c.key, componentRef, err)
		}
		k := reduceKeyInstances(c.key, c.lane, ps, tables)
		k.Static = static[c.key]
		if !drawnAsTable(k, key != "") {
			continue
		}
		k.Label, k.DataType, k.Unit, k.Polls = c.label, c.dataType, c.unit, polls[c.key]
		out = append(out, k)
	}
	orderByRead(out)
	return out, p.fillInstanceOrigins(ctx, arc, out)
}

// orderByRead orders a component's keys as their table reads lay them out:
// by the first poll that emits each (its endpoint, then its name), the keys
// of one poll in the order it emits them (a table's columns), then by name;
// a key no poll emits comes after, by name. Pure.
func orderByRead(keys []KeyInstances) {
	slices.SortStableFunc(keys, func(a, b KeyInstances) int {
		if len(a.Polls) == 0 || len(b.Polls) == 0 {
			return cmp.Or(cmp.Compare(btoi(len(a.Polls) == 0), btoi(len(b.Polls) == 0)), cmp.Compare(a.Key, b.Key))
		}
		pa, pb := a.Polls[0], b.Polls[0]
		return cmp.Or(cmp.Compare(pa.Endpoint, pb.Endpoint), cmp.Compare(pa.Poll, pb.Poll), cmp.Compare(pa.emit, pb.emit), cmp.Compare(a.Key, b.Key))
	})
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// drawnAsTable is whether the read lists a key: one it was asked for by name
// whenever it has an instance, else one read from a table or declared with
// static instances (the architect's ruling of 2026-11-29 on #2889). Pure.
func drawnAsTable(k KeyInstances, named bool) bool {
	if len(k.Instances) == 0 {
		return false
	}
	return named || k.Table || k.Static
}

// componentEmits reads which polls of the component's endpoints emit each
// key, by its bare name (a static instance's emit, `key[instance]`, names its
// key), each poll once with its row noun and the key's place among its emits,
// ordered by endpoint and poll; and every key a driver declares a static
// instance of (#1252), on a poll or a listener.
func (p *PG) componentEmits(ctx context.Context, arc string) (map[string][]KeyPoll, map[string]bool, error) {
	rows, err := p.pool.Query(ctx, `select e.name, d.spec from endpoint e join driver d on d.id = e.driver_id where e.component = $1::uuid order by e.name`, arc)
	if err != nil {
		return nil, nil, fmt.Errorf("storage: the component's driver specs: %w", err)
	}
	defer rows.Close()
	polls, static := map[string][]KeyPoll{}, map[string]bool{}
	for rows.Next() {
		var (
			endpoint string
			raw      []byte
		)
		if err := rows.Scan(&endpoint, &raw); err != nil {
			return nil, nil, fmt.Errorf("storage: the component's driver specs: %w", err)
		}
		var spec driver.Spec
		if json.Unmarshal(raw, &spec) != nil {
			continue
		}
		for k, ps := range pollsEmitting(endpoint, spec) {
			polls[k] = append(polls[k], ps...)
		}
		for _, l := range spec.Listeners {
			for _, e := range l.Emits {
				if bare, instance, err := driver.SplitEmitName(e.Name); err == nil && instance != "" {
					static[bare] = true
				}
			}
		}
		for _, pl := range spec.Polls {
			for _, e := range pl.Emits {
				if bare, instance, err := driver.SplitEmitName(e.Name); err == nil && instance != "" {
					static[bare] = true
				}
			}
		}
	}
	for k := range polls {
		slices.SortStableFunc(polls[k], func(a, b KeyPoll) int {
			return cmp.Or(cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Poll, b.Poll))
		})
	}
	return polls, static, rows.Err()
}

// pollsEmitting is, for one endpoint's driver spec, each key its table reads
// emit and each key a poll declares static instances of, with the polls that
// do, each poll once per key with its row noun and the key's first place
// among its emits. A scalar poll that also emits a table's key is no table
// read of it, so it is left out (it would split the key from its table's
// other keys). Pure.
func pollsEmitting(endpoint string, spec driver.Spec) map[string][]KeyPoll {
	out := map[string][]KeyPoll{}
	for _, pl := range spec.Polls {
		table := pl.ReadsTable()
		for i, e := range pl.Emits {
			bare, instance, err := driver.SplitEmitName(e.Name)
			if err != nil || (!table && instance == "") || slices.ContainsFunc(out[bare], func(k KeyPoll) bool { return k.Poll == pl.Name }) {
				continue
			}
			out[bare] = append(out[bare], KeyPoll{Endpoint: endpoint, Poll: pl.Name, Row: pl.Row, emit: i})
		}
	}
	return out
}

type instanceCandidate struct {
	key, lane, label, dataType, unit string
}

// instanceCandidates lists the keys ComponentInstances reads, with their
// catalog facts, by name: each observed key holding an instance other than
// the empty one on either lane, or key alone (on whichever lane holds it).
// A key is held when a service keeps it under a record that names the
// component, too (#3820). The keys are found by the instances their rows are
// at (ownPropertyTypesSQL), so none reads the history a record keeps.
func (p *PG) instanceCandidates(ctx context.Context, arc, key string) ([]instanceCandidate, error) {
	// Unasked for by name, a key counts by an instance of its own other than the
	// empty one, which a record's value never has.
	types, want, linked := "", "x.instance <> ''", ""
	if key != "" {
		types, want = "= (select k.id from property_type_in_effect() k where k.name = $2)", "true"
		linked = ` or exists (select 1 from ` + recordLinksSQL("$1::uuid", false) + ` l join property v on v.component_id = l.service
			and v.property_type_id = pt.id and v.instance = l.record and v.upstream_component_id is null and v.provenance = 'observed')`
	}
	rows, err := p.pool.Query(ctx, `
		select pt.name, 'property', coalesce(pt.label, ''), pt.data_type, ''
		from property_type_in_effect() pt
		where (pt.id in (select t.id from `+ownPropertyTypesSQL("$1::uuid", types, want)+` t)`+linked+`)
		  and ($2 = '' or pt.name = $2)
		union all
		select mt.name, 'metric', coalesce(mt.label, ''), mt.data_type, coalesce(mt.unit, '')
		from metric_type_in_effect() mt
		where exists (select 1 from `+metricSeriesOfSQL("= $1::uuid", "= mt.id", false)+` s where s.owner_kind = 'component' and s.owner_id = $1::uuid
			and s.metric_type_id = mt.id and s.provenance = 'observed' and ($2 <> '' or s.instance <> '')
			and not (s.upstream_component_id is null and `+ownRecordInstanceSQL("$1::uuid", "s.instance")+`))
		  and ($2 = '' or mt.name = $2)
		order by 1, 2`, arc, key)
	if err != nil {
		return nil, fmt.Errorf("storage: the keys with instances: %w", err)
	}
	defer rows.Close()
	var out []instanceCandidate
	for rows.Next() {
		var c instanceCandidate
		if err := rows.Scan(&c.key, &c.lane, &c.label, &c.dataType, &c.unit); err != nil {
			return nil, fmt.Errorf("storage: the keys with instances: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// readTable is a table a component's endpoint reads, and the keys its
// poll emits.
type readTable struct {
	InstanceTable
	emits []string
}

// componentTables reads the tables the component's endpoints read, each with
// its poll as its driver declares it now, so its expiry is the one the
// lifecycle sweep ends its rows by (EndTableInstances) and its keys are the
// bare names its emits write. A table whose poll no longer reads one is left
// out: the sweep ends its rows.
func (p *PG) componentTables(ctx context.Context, arc string) ([]readTable, error) {
	rows, err := p.pool.Query(ctx, `select e.name, tr.function_name, tr.read_at, tr.stale_since,
			coalesce(jsonb_path_query_first(d.spec, '$.polls[*] ? (@.name == $f)', jsonb_build_object('f', tr.function_name)), '{}'::jsonb)
		from table_read tr join endpoint e on e.id = tr.endpoint_id join driver d on d.id = e.driver_id
		where e.component = $1::uuid
		order by e.name, tr.function_name`, arc)
	if err != nil {
		return nil, fmt.Errorf("storage: the component's tables: %w", err)
	}
	defer rows.Close()
	var out []readTable
	for rows.Next() {
		var (
			t    readTable
			poll []byte
		)
		if err := rows.Scan(&t.Endpoint, &t.Poll, &t.ReadAt, &t.StaleSince, &poll); err != nil {
			return nil, fmt.Errorf("storage: the component's tables: %w", err)
		}
		var pl driver.Poll
		if json.Unmarshal(poll, &pl) != nil || !pl.ReadsTable() {
			continue
		}
		t.Expiry = pl.ExpiryOr()
		for _, e := range pl.Emits {
			if bare, _, err := driver.SplitEmitName(e.Name); err == nil {
				t.emits = append(t.emits, bare)
			}
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// A read its endpoint's gate holds is never attempted, so it leaves no
	// failed read to mark its table (#2908): the gate the outpost published
	// says the table is stale.
	refs := make([]endpointRef, len(out))
	for i, t := range out {
		refs[i] = endpointRef{arc, t.Endpoint}
	}
	gates, err := latestRejections(ctx, p.pool, refs)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].StaleSince = gateStaleSince(out[i].StaleSince, out[i].ReadAt, gates[i])
	}
	return out, nil
}

// reduceKeyInstances reduces a key's classified perspectives to its
// instances. An instance any live perspective reads is live, its value the
// newest live one's and its sources every live observer, newest first; one
// with no live perspective whose observer's table row is missing is missing,
// its value the newest such and its end the row's last observed plus its
// table's expiry; any other (an ended row, a retired observer's frozen
// reading) is left out. Live instances come first, then missing ones, each
// in their names' natural order (port 2 before port 10). Pure.
func reduceKeyInstances(key, lane string, ps []instancePerspective, tables []readTable) KeyInstances {
	out := KeyInstances{Key: key, Lane: lane}
	tableOf := map[[2]string]readTable{}
	for _, t := range tables {
		tableOf[[2]string{t.Endpoint, t.Poll}] = t
		if slices.Contains(t.emits, key) {
			out.Table = true
			out.Tables = append(out.Tables, t.InstanceTable)
		}
	}
	byInstance := map[string][]instancePerspective{}
	var names []string
	for _, x := range ps {
		if x.RowPresence != "" {
			out.Table = true
		}
		if _, seen := byInstance[x.Instance]; !seen {
			names = append(names, x.Instance)
		}
		byInstance[x.Instance] = append(byInstance[x.Instance], x)
	}
	for _, name := range names {
		group := byInstance[name]
		slices.SortStableFunc(group, func(a, b instancePerspective) int { return b.TS.Compare(a.TS) })
		var live, missing []instancePerspective
		for _, x := range group {
			switch {
			case x.Live:
				live = append(live, x)
			case x.RowPresence == PresenceMissing:
				missing = append(missing, x)
			}
		}
		var in KeyInstance
		switch {
		case len(live) > 0:
			in = instanceOf(live[0], PresenceLive)
			for _, x := range live {
				if !slices.Contains(in.Sources, x.Observer) {
					in.Sources = append(in.Sources, x.Observer)
				}
				if x.LastObservedAt != nil && (in.LastObservedAt == nil || x.LastObservedAt.After(*in.LastObservedAt)) {
					in.LastObservedAt, in.TableEndpoint, in.TablePoll = x.LastObservedAt, x.RowEndpoint, x.RowPoll
				}
			}
		case len(missing) > 0:
			x := missing[0]
			in = instanceOf(x, PresenceMissing)
			in.Sources = []string{x.Observer}
			in.LastObservedAt, in.MissingSince, in.TableEndpoint, in.TablePoll = x.LastObservedAt, x.MissingSince, x.RowEndpoint, x.RowPoll
			in.Expiry = driver.DefaultTableExpiry
			if t, ok := tableOf[[2]string{x.RowEndpoint, x.RowPoll}]; ok {
				in.Expiry = t.Expiry
			}
			if x.LastObservedAt != nil {
				ends := x.LastObservedAt.Add(in.Expiry)
				in.EndsAt = &ends
			}
		default:
			continue
		}
		out.Instances = append(out.Instances, in)
	}
	slices.SortStableFunc(out.Instances, func(a, b KeyInstance) int {
		if a.Presence != b.Presence {
			if a.Presence == PresenceLive {
				return -1
			}
			return 1
		}
		return naturalCompare(a.Instance, b.Instance)
	})
	return out
}

func instanceOf(x instancePerspective, presence string) KeyInstance {
	return KeyInstance{Instance: x.Instance, Value: x.Value, TS: x.TS, Source: x.Observer, Endpoint: x.Endpoint, Presence: presence}
}

// naturalCompare orders two instance names as a reader counts them: runs of
// digits compare by their number, so outlet 2 comes before outlet 10 and
// ge-0/0/9 before ge-0/0/10, and everything else compares as text. Pure.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		ra, rb := leadingRun(a), leadingRun(b)
		if isDigit(ra[0]) && isDigit(rb[0]) {
			na, _ := strconv.ParseUint(ra, 10, 64)
			nb, _ := strconv.ParseUint(rb, 10, 64)
			if c := cmp.Compare(na, nb); c != 0 {
				return c
			}
		}
		if c := cmp.Compare(ra, rb); c != 0 {
			return c
		}
		a, b = a[len(ra):], b[len(rb):]
	}
	return cmp.Compare(len(a), len(b))
}

// leadingRun is s's leading run of digits, or of non-digits. s is not empty.
func leadingRun(s string) string {
	d := isDigit(s[0])
	i := 1
	for i < len(s) && isDigit(s[i]) == d {
		i++
	}
	return s[:i]
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// gateStaleSince is a table's staleness as its endpoint's gate leaves it
// (#2908). A read its gate holds is never attempted, so no failed read lands
// to set the table's own stale_since; the gate the outpost published
// (published, the endpoint-rejection value) says the table has not been read
// since it closed. A table is stale from the earlier of its stored failure
// and its gate's earliest reason (unreachable, disrupted, upstream: each
// holds every poll of the endpoint), never from before readAt, the complete
// read that confirmed its rows. A refusal names no instant and holds a
// rung, so it is not read here. Pure.
func gateStaleSince(stored *time.Time, readAt time.Time, published string) *time.Time {
	_, _, reasons := rejection.ParseSet(published)
	since := stored
	for _, r := range reasons {
		at := r.Since
		if at.Before(readAt) {
			at = readAt
		}
		if since == nil || at.Before(*since) {
			since = &at
		}
	}
	return since
}
