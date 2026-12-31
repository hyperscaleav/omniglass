package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/scope"
)

// A component's ports (#3808, the port model of #3804). A port is a row of a
// poll whose driver declares the rows are ports (driver.Poll.Port): named by
// the row's instance, with the declared type and protocols. Every value the
// component reports under that instance belongs to the port, and rows of a
// poll the driver maps to a port (driver.Poll.PortOf, an LLDP neighbor found
// through port-index) are listed under it. Nothing is stored: the read
// regroups the instance read (ComponentInstances), and finds what is plugged
// into each port among its connections (a network link on a switch port, a power
// cord on an outlet).

// Port is one port of a component.
type Port struct {
	// Name is the instance the port's data is reported under (ge2, 3).
	Name string
	// Row is the noun its poll gives a row (port, outlet).
	Row string
	// Type and TypeLabel are its port type (rj45, RJ45).
	Type, TypeLabel string
	// Protocols are what it carries, in its declaration's order.
	Protocols []PortProtocol
	// Presence is its row's: live while its table's latest complete read saw
	// it, missing once one no longer did.
	Presence string
	// StateKey is the key it reports its first protocol's fact under
	// (link-state, outlet-state), empty when it reports none.
	StateKey string
	// Values are every value reported under its instance.
	Values []PortValue
	// Rows are the live rows of other polls the driver maps to it.
	Rows []PortRow
	// PluggedIn are the components plugged into it that its reader can read,
	// and Unopened the ones the reader cannot open, by name and label alone
	// (ADR-4472).
	PluggedIn []PortEnd
	Unopened  []NameOnly
}

// PortProtocol is one protocol a port carries.
type PortProtocol struct {
	Name, Label, Fact string
}

// PortValue is one key's latest value under a port's instance.
type PortValue struct {
	Key, Label, Lane, Unit string
	Value                  json.RawMessage
	TS                     time.Time
	// Lookup marks a key the driver's port_of looks a port up by (a
	// switch's port-index): a join key, not a fact about the port.
	Lookup bool
}

// PortRow is a row of another poll the driver maps to a port: its noun
// (neighbor, address), its own instance, and its values.
type PortRow struct {
	Row, Instance string
	Values        []PortValue
}

// PortEnd is a component plugged into a port: its id, name, label, the label
// of the system it serves first (empty when it serves none, or one its reader
// cannot read), and the kind of connection it is plugged in by.
type PortEnd struct {
	ID, Name, Label, SystemLabel, Kind string
}

// portPoll is a poll of one of the component's endpoints that declares a
// port or a port_of.
type portPoll struct {
	endpoint string
	poll     driver.Poll
}

// ComponentPorts is the ports read of a component, resolved within read
// (an out-of-scope component is its non-disclosing not-found). A plugged-in
// component outside read is a name and a label alone (ADR-4472), and a
// system outside systemRead is not named (ADR-3633 point 4).
func (p *PG) ComponentPorts(ctx context.Context, componentRef string, read, systemRead scope.Set) ([]Port, error) {
	arc, err := p.ownerArcValueInScope(ctx, p.pool, "component", componentRef, read)
	if err != nil {
		return nil, err
	}
	decls, err := p.componentPortPolls(ctx, arc)
	if err != nil {
		return nil, err
	}
	if len(decls) == 0 {
		return []Port{}, nil
	}
	keys, err := p.ComponentInstances(ctx, arc, "", read)
	if err != nil {
		return nil, err
	}
	ports, err := GroupPorts(keys, decls)
	if err != nil {
		return nil, err
	}
	if len(ports) == 0 {
		return ports, nil
	}
	ends, err := p.pluggedIn(ctx, arc, read, systemRead)
	if err != nil {
		return nil, err
	}
	for i := range ports {
		for _, e := range ends[ports[i].Name] {
			if e.ID == "" {
				ports[i].Unopened = append(ports[i].Unopened, NameOnly{Name: e.Name, Label: e.Label})
				continue
			}
			ports[i].PluggedIn = append(ports[i].PluggedIn, e)
		}
	}
	return ports, nil
}

// componentPortPolls reads the polls of the component's endpoints that
// declare a port or a port_of, by endpoint, in the driver's order.
func (p *PG) componentPortPolls(ctx context.Context, arc string) ([]portPoll, error) {
	rows, err := p.pool.Query(ctx, `select e.name, d.spec from endpoint e join driver d on d.id = e.driver_id where e.component = $1::uuid order by e.name`, arc)
	if err != nil {
		return nil, fmt.Errorf("storage: the component's port polls: %w", err)
	}
	defer rows.Close()
	var out []portPoll
	for rows.Next() {
		var (
			endpoint string
			raw      []byte
		)
		if err := rows.Scan(&endpoint, &raw); err != nil {
			return nil, fmt.Errorf("storage: the component's port polls: %w", err)
		}
		var spec driver.Spec
		if json.Unmarshal(raw, &spec) != nil {
			continue
		}
		out = append(out, portPollsOf(endpoint, spec)...)
	}
	return out, rows.Err()
}

// portPollsOf is one endpoint's polls declaring a port or a port_of. Pure.
func portPollsOf(endpoint string, spec driver.Spec) []portPoll {
	var out []portPoll
	for _, pl := range spec.Polls {
		if pl.Port != nil || pl.PortOf != nil {
			out = append(out, portPoll{endpoint: endpoint, poll: pl})
		}
	}
	return out
}

// pluggedInSQL is each component connected to a port or an outlet of
// component $1, once a port and kind, with the label of the system it serves
// first when the reader can read that system. Of a component the reader cannot
// read only the port, its name and its label are selected: the id, the kind and
// the system are never read out, and it is listed once a port.
func pluggedInSQL(cf, sf readFilter) string {
	open := cf.Pred("c.id")
	return joinReadFilters(cf, sf) + ` select d.port, d.kind, ` + openOnly(open, `c.id::text`, `''`) + `, c.name, coalesce(c.label, ''),
		coalesce(case when ` + open + ` and s.id is not null and ` + sf.Pred("s.id") + ` then coalesce(nullif(s.label, ''), s.name) end, '')
	from (select distinct e.provider_port as port, e.dependent_component_id as component_id,
			` + openOnly(cf.Pred("e.dependent_component_id"), `r.kind`, `''`) + ` as kind
		from connection_edge e join connection_relationship r on r.id = e.connection_id
		where e.provider_component_id = $1::uuid and e.provider_port is not null) d
	join component c on c.id = d.component_id
	left join membership_relationship m on m.upstream_component_id = c.id and m.is_primary
	left join system s on s.id = m.downstream_system_id
	order by c.name, c.id`
}

// pluggedIn is what is plugged into each port of component arc, by port.
func (p *PG) pluggedIn(ctx context.Context, arc string, read, systemRead scope.Set) (map[string][]PortEnd, error) {
	cf := newNamedReadFilter(componentTable, read, 2, "vis_comp")
	sf := newNamedReadFilter(systemTable, systemRead, 2+len(cf.Args), "vis_sys")
	args := append(append([]any{arc}, cf.Args...), sf.Args...)
	rows, err := p.pool.Query(ctx, pluggedInSQL(cf, sf), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: what is plugged into the component's ports: %w", err)
	}
	defer rows.Close()
	out := map[string][]PortEnd{}
	for rows.Next() {
		var port string
		var e PortEnd
		if err := rows.Scan(&port, &e.Kind, &e.ID, &e.Name, &e.Label, &e.SystemLabel); err != nil {
			return nil, fmt.Errorf("storage: what is plugged into the component's ports: %w", err)
		}
		out[port] = append(out[port], e)
	}
	return out, rows.Err()
}

// MappedPortRow is one row of a poll the driver maps to a port: its endpoint,
// poll and noun, its instance, the key its port_of found, the port whose
// lookup value is that key (empty when none is), and its values.
type MappedPortRow struct {
	Endpoint, Poll, Row, Instance string
	Key, Port                     string
	Live                          bool
	Values                        []PortValue
}

// MappedPortRows finds the port of each row of a poll declaring a port_of:
// its key, evaluated over the row, matched against the lookup's value on the
// ports of the same endpoint. A row whose key cannot be read is left out; a
// row whose key no port carries keeps its key and no port. In the polls'
// declared order, each poll's rows in natural order. Pure.
func MappedPortRows(keys []KeyInstances, decls []portPoll) ([]MappedPortRow, error) {
	type rowID struct{ endpoint, poll, instance string }
	byID := map[rowID]*MappedPortRow{}
	texts := map[rowID]map[string]string{}
	var order []rowID
	lookup := map[[2]string]map[string]string{} // (endpoint, key) -> value -> port
	ports := portNames(keys, decls)
	for _, k := range keys {
		for _, d := range decls {
			if !emittedBy(k, d) {
				continue
			}
			for _, in := range k.Instances {
				if d.poll.Port != nil {
					if !ports[in.Instance] {
						continue
					}
					m := lookup[[2]string{d.endpoint, k.Key}]
					if m == nil {
						m = map[string]string{}
						lookup[[2]string{d.endpoint, k.Key}] = m
					}
					m[rawText(in.Value)] = in.Instance
					continue
				}
				id := rowID{d.endpoint, d.poll.Name, in.Instance}
				r := byID[id]
				if r == nil {
					r = &MappedPortRow{Endpoint: d.endpoint, Poll: d.poll.Name, Row: d.poll.Row, Instance: in.Instance}
					byID[id], texts[id] = r, map[string]string{}
					order = append(order, id)
				}
				r.Live = r.Live || in.Presence == PresenceLive
				r.Values = append(r.Values, portValueOf(k, in))
				texts[id][k.Key] = rawText(in.Value)
			}
		}
	}
	pollAt := map[[2]string]int{}
	for i, d := range decls {
		pollAt[[2]string{d.endpoint, d.poll.Name}] = i
	}
	slices.SortStableFunc(order, func(a, b rowID) int {
		return cmp.Or(cmp.Compare(pollAt[[2]string{a.endpoint, a.poll}], pollAt[[2]string{b.endpoint, b.poll}]), naturalCompare(a.instance, b.instance))
	})
	var out []MappedPortRow
	for _, id := range order {
		d := decls[pollAt[[2]string{id.endpoint, id.poll}]]
		key, err := driver.CompilePortKey(d.poll.PortOf.Key)
		if err != nil {
			return nil, fmt.Errorf("storage: poll %s of %s port_of key: %w", d.poll.Name, d.endpoint, err)
		}
		v, err := key.Of(id.instance, texts[id])
		if err != nil {
			continue
		}
		r := byID[id]
		r.Key, r.Port = v, lookup[[2]string{id.endpoint, d.poll.PortOf.Lookup}][v]
		out = append(out, *r)
	}
	return out, nil
}

// GroupPorts regroups a component's key instances by port: each row of a
// port poll is a port (once by name, however many endpoints report it),
// every instance of any key named as a port belongs to it, and each live
// row a port_of maps to a port is listed under it. Ports in natural order.
// Pure.
func GroupPorts(keys []KeyInstances, decls []portPoll) ([]Port, error) {
	byName := map[string]*Port{}
	for _, k := range keys {
		for _, d := range decls {
			if d.poll.Port == nil || !emittedBy(k, d) {
				continue
			}
			for _, in := range k.Instances {
				if in.Instance == "" {
					continue
				}
				pt := byName[in.Instance]
				if pt == nil {
					pt = newPort(in.Instance, d.poll)
					byName[in.Instance] = pt
				}
				if in.Presence == PresenceLive {
					pt.Presence = PresenceLive
				}
			}
		}
	}
	if len(byName) == 0 {
		return []Port{}, nil
	}
	mappedPolls := map[[2]string]bool{}
	lookups := map[string]bool{}
	for _, d := range decls {
		if d.poll.PortOf != nil {
			mappedPolls[[2]string{d.endpoint, d.poll.Name}] = true
			lookups[d.poll.PortOf.Lookup] = true
		}
	}
	for _, k := range keys {
		if slices.ContainsFunc(k.Polls, func(kp KeyPoll) bool { return mappedPolls[[2]string{kp.Endpoint, kp.Poll}] }) {
			continue
		}
		for _, in := range k.Instances {
			if pt := byName[in.Instance]; pt != nil {
				v := portValueOf(k, in)
				v.Lookup = lookups[k.Key]
				pt.Values = append(pt.Values, v)
			}
		}
	}
	rows, err := MappedPortRows(keys, decls)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if pt := byName[r.Port]; pt != nil && r.Live {
			pt.Rows = append(pt.Rows, PortRow{Row: r.Row, Instance: r.Instance, Values: r.Values})
		}
	}
	out := make([]Port, 0, len(byName))
	for _, pt := range byName {
		pt.StateKey = stateKeyOf(*pt)
		out = append(out, *pt)
	}
	slices.SortFunc(out, func(a, b Port) int { return naturalCompare(a.Name, b.Name) })
	return out, nil
}

// newPort is a port named name, as poll declares it, missing until a live
// row of it is seen.
func newPort(name string, poll driver.Poll) *Port {
	pt := &Port{Name: name, Row: poll.Row, Type: poll.Port.Type, Presence: PresenceMissing, Protocols: []PortProtocol{}, Values: []PortValue{}, Rows: []PortRow{}}
	if t, ok := connection.PortTypeByName(poll.Port.Type); ok {
		pt.TypeLabel = t.Label
	}
	for _, name := range poll.Port.Protocols {
		pr := PortProtocol{Name: name}
		if c, ok := connection.ProtocolByName(name); ok {
			pr.Label, pr.Fact = c.Label, c.Fact
		}
		pt.Protocols = append(pt.Protocols, pr)
	}
	return pt
}

// stateKeyOf is the key a port reports its first protocol's fact under,
// taking the protocols in order, empty when it reports none of them. Pure.
func stateKeyOf(pt Port) string {
	for _, pr := range pt.Protocols {
		c, ok := connection.ProtocolByName(pr.Name)
		if ok && slices.ContainsFunc(pt.Values, func(v PortValue) bool { return v.Key == c.FactKey }) {
			return c.FactKey
		}
	}
	return ""
}

// portNames is every instance a port poll's key names. Pure.
func portNames(keys []KeyInstances, decls []portPoll) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		for _, d := range decls {
			if d.poll.Port == nil || !emittedBy(k, d) {
				continue
			}
			for _, in := range k.Instances {
				if in.Instance != "" {
					out[in.Instance] = true
				}
			}
		}
	}
	return out
}

// emittedBy is whether a key is emitted by the declaring poll. Pure.
func emittedBy(k KeyInstances, d portPoll) bool {
	return slices.ContainsFunc(k.Polls, func(kp KeyPoll) bool { return kp.Endpoint == d.endpoint && kp.Poll == d.poll.Name })
}

func portValueOf(k KeyInstances, in KeyInstance) PortValue {
	return PortValue{Key: k.Key, Label: k.Label, Lane: k.Lane, Unit: k.Unit, Value: in.Value, TS: in.TS}
}

// rawText is a JSON value as plain text: a string unquoted, a whole number
// without a fraction, anything else as written. Pure.
func rawText(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var f float64
	if json.Unmarshal(v, &f) == nil && f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10)
	}
	return string(v)
}

// ReconcilePortTypes holds port_type to the catalog's port types (#3808):
// each upserted, and a row the catalog no longer ships deleted, in one
// transaction. The table has no operator write path (relationship_type's
// carve-out).
func (p *PG) ReconcilePortTypes(ctx context.Context, types []connection.PortType) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin reconcile port types: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, t.Name)
		if _, err := tx.Exec(ctx, `insert into port_type (name, protocols) values ($1, $2)
			on conflict (name) do update set protocols = excluded.protocols`, t.Name, t.Protocols); err != nil {
			return fmt.Errorf("storage: seed port type %s: %w", t.Name, err)
		}
	}
	if _, err := tx.Exec(ctx, `delete from port_type where name <> all($1::text[])`, names); err != nil {
		return fmt.Errorf("storage: reconcile port types: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit reconcile port types: %w", err)
	}
	return nil
}
