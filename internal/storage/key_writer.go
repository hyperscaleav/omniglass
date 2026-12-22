package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/writerclass"
)

// The write-side invariant (ADR-0161), the twin of scope injection: every
// metric, property and event type has exactly one writer class
// (internal/writerclass), and every gateway path that lands a sample or an
// event names its writer and is refused, before anything lands, when the key's
// class does not admit it. The class generalizes the calc rule's ownership of
// its output (WrittenBy, ErrKeyWrittenByCalcRule): one resolution, classOf, is
// what a type read reports and what a write is held to, so the two cannot
// disagree.

// ErrKeyWriterRefused marks a write refused because the key's writer class does
// not admit its writer. The *KeyWriterError carrying it names the key.
var ErrKeyWriterRefused = errors.New("storage: the key's writer class does not admit this writer")

// KeyWriterError is a refused write: the key, its class, the writer that tried,
// and, where it decides the refusal, the calc rule that owns the key, the
// instance an outpost named against the endpoint its task ran, or the component a
// outpost's row landed on against the one its task collects for.
type KeyWriterError struct {
	Key      string
	Class    writerclass.Class
	Writer   writerclass.Writer
	Rule     string
	Instance string
	Endpoint string
	// Owner and Component are set on an outpost's write refused for its binding:
	// the component the row would land on, and the one the task collects for
	// (empty when the writer's endpoint is no endpoint of it).
	Owner     string
	Component string
	binding   bool
	fanned    bool
	// self marks an outpost's self-report row refused (#1625): a key that is no
	// outpost-self key, or a row off the outpost's own platform component.
	self bool
}

func (e *KeyWriterError) Error() string {
	if e.binding {
		return fmt.Sprintf("%s: an outpost writes only for the component and the endpoint its task ran against "+
			"(the row's component %q; the task's component %q, endpoint %q)", e.Key, e.Owner, e.Component, e.Endpoint)
	}
	if e.self {
		return fmt.Sprintf("%s: an outpost reports of itself only the outpost-self platform keys, on its own platform component "+
			"(the row's component %q; the outpost's platform component %q)", e.Key, e.Owner, e.Component)
	}
	if e.fanned {
		return fmt.Sprintf("%s: a value a service reports lands only on a system or component it has a live manages relationship to "+
			"(the row's owner %q; the service %q)", e.Key, e.Owner, e.Component)
	}
	msg := writerclass.Refusal(e.Class, e.Key, e.Writer, e.Rule)
	if e.Class == writerclass.OutpostProbe && e.Writer == writerclass.Outpost {
		msg += fmt.Sprintf(" (instance %q, the task's endpoint %q)", e.Instance, e.Endpoint)
	}
	return msg
}

func (e *KeyWriterError) Unwrap() error { return ErrKeyWriterRefused }

// KeyWriter is who a write speaks for: the entry point it came through. The two
// a caller outside the gateway constructs are OutpostWriter and PushWriter (the
// ingest lanes); every other writer is the gateway's own path (a calc rule's
// tick, the health rollup, a command, an operator's declared value), built
// where that path writes.
type KeyWriter struct {
	Kind writerclass.Writer
	// Component is the component an outpost's task collects for (its id, or a
	// name ADR-0062 resolves), the only owner an outpost's row lands on. Outpost
	// writers only.
	Component string
	// Endpoint is the endpoint of Component's an outpost's task ran against, the
	// only instance an outpost-probe key lands under. Outpost writers only.
	Endpoint string
	// Outpost is the id of the outpost whose task collected the samples, recorded on
	// each metric series the writer starts (#1275): a task that moves to
	// another outpost starts a new series of the same logical key. Outpost writers
	// only; empty records none.
	Outpost string
	// bound is Component's id once admitWrites has resolved it; "" refuses
	// every row an outpost writer carries.
	bound string
	// calc is a calc rule's lineage; set only by the calc tick.
	calc *sampleLineage
	// fanOwners is the systems and components a fan-out writer's service
	// manages, each as kind and id, once they are read; a row on any other
	// owner is refused. Fan-out writers only.
	fanOwners map[string]bool
	// self holds the writer to an outpost's self-report (#1625): Component is the
	// outpost's platform component, and only an outpost-self key on it is admitted.
	self bool
}

// FanoutWriter writes a value a service reported about a system or another
// component (#1282, ADR-1282): observed, admitted only for a collected key,
// and only on what the service has a live manages relationship to.
// managedBy is the service's id.
func FanoutWriter(managedBy string) KeyWriter {
	return KeyWriter{Kind: writerclass.Fanout, Component: managedBy}
}

// OutpostWriter is the outpost lane's writer: an outpost's own collection, for the
// component its task collects for and under the endpoint its task ran against
// (both resolved server-side from the task, never the outpost's to assert).
func OutpostWriter(component, endpoint string) KeyWriter {
	return KeyWriter{Kind: writerclass.Outpost, Component: component, Endpoint: endpoint}
}

// PushWriter is the telemetry push lane's writer.
func PushWriter() KeyWriter { return KeyWriter{Kind: writerclass.Push} }

// ProcessWriter is the Omniglass process's own writer: the platform class's
// one writer, which lands the platform keys (the health rollup, the server's
// own measures). Exported so the evaluation bench lands the platform keys
// through the writer class that owns them.
func ProcessWriter() KeyWriter { return gatewayWriter(writerclass.Process) }

// gatewayWriter is one of the gateway's own writers.
func gatewayWriter(kind writerclass.Writer) KeyWriter { return KeyWriter{Kind: kind} }

// calcWriter is a calc rule's tick, writing its output with lineage.
func calcWriter(l *sampleLineage) KeyWriter { return KeyWriter{Kind: writerclass.CalcRule, calc: l} }

// provenanceArgs is a sample row's provenance, source_rule, source_rule_version
// and source_rule_id: calculated naming the rule for a calc rule's tick,
// observed otherwise.
func (w KeyWriter) provenanceArgs() (string, any, any, any) {
	if w.Kind != writerclass.CalcRule {
		return "observed", nil, nil, nil
	}
	return w.calc.provenanceArgs()
}

// collector is the outpost a metric series records as its collector: the
// outpost's id for an outpost writer that names one, nil otherwise.
func (w KeyWriter) collector() any {
	if w.Kind != writerclass.Outpost || w.Outpost == "" {
		return nil
	}
	return w.Outpost
}

// managedBy is the managing component a fan-out writer's rows record by id
// (upstream_component_id, #1282), nil for any other writer.
func (w KeyWriter) managedBy() any {
	if w.Kind != writerclass.Fanout || !isUUID(w.Component) {
		return nil
	}
	return w.Component
}

// managedByID is managedBy as an id, "" for a writer that records none.
func managedByID(w KeyWriter) string {
	id, _ := w.managedBy().(string)
	return id
}

// sourceRendered is a sample row's source as a read shows it: a fanned row
// names its managing component by its current name (the component its
// upstream_component_id holds) and its endpoint, so a renamed managing component still reads
// as itself; a deleted one keeps the name it was written under; any other
// row reads its source as stored. alias is the sample table's alias.
func sourceRendered(alias string) string {
	return `case when ` + alias + `.upstream_component_id is null then ` + alias + `.source
		else coalesce((select c.name from component c where c.id = ` + alias + `.upstream_component_id)
			|| substr(` + alias + `.source, strpos(` + alias + `.source, '/')), ` + alias + `.source) end`
}

// rule is the calc rule writing, "" for any other writer.
func (w KeyWriter) rule() string {
	if w.Kind != writerclass.CalcRule {
		return ""
	}
	return w.calc.rule()
}

// writeLane is the catalog a written key resolves in.
type writeLane string

const (
	writeMetric   writeLane = "metric"
	writeProperty writeLane = "property"
	writeEvent    writeLane = "event"
)

// calcOwnedNamesSQL lists every metric and property name a calc rule outputs,
// enabled or not: the keys of the calc writer class.
const calcOwnedNamesSQL = `select t.name from ` + allCalcRulesSQL + ` c join metric_type t on t.id = c.output_metric_type_id
	union select t.name from ` + allCalcRulesSQL + ` c join property_type t on t.id = c.output_property_type_id`

// keyWriterOf is a key's resolved writer: its class, and for a calc key the
// rules that output it (id to name; one enabled rule writes a key, a disabled
// one keeps its claim).
type keyWriterOf struct {
	class writerclass.Class
	rules map[string]string
}

// classOf is a catalog row's writer class: the one resolution a type read
// reports and a write is held to.
func classOf(name string, calc *CalcWriter) writerclass.Class {
	return writerclass.Of(name, calc != nil)
}

// keyWriters resolves each row's key's writer: the reserved class by name, from
// code; else calc when a calc rule outputs the row the key reads in its
// namespace (the search path when none, #1433), from the catalog in one read
// per namespace; else collected. An event key is reserved or collected: no
// rule outputs an event. The map is keyed by keyedWrite.ref.
func keyWriters(ctx context.Context, q querier, lane writeLane, rows []keyedWrite) (map[string]keyWriterOf, error) {
	out := make(map[string]keyWriterOf, len(rows))
	lookup := map[string][]string{}
	var namespaces []string
	// An ingest batch reads a key's claims once for all its groups (#1582).
	var memo map[string]keyWriterOf
	if b, ok := q.(*batchTx); ok && b.writers != nil {
		if b.writers[lane] == nil {
			b.writers[lane] = map[string]keyWriterOf{}
		}
		memo = b.writers[lane]
	}
	var looked []string
	for _, r := range rows {
		ref := r.ref()
		if _, seen := out[ref]; seen {
			continue
		}
		if c, ok := writerclass.Reserved(r.key); ok {
			out[ref] = keyWriterOf{class: c}
			continue
		}
		if kw, ok := memo[ref]; ok {
			out[ref] = kw
			continue
		}
		out[ref] = keyWriterOf{class: writerclass.Collected}
		if lane != writeEvent {
			if _, ok := lookup[r.namespace]; !ok {
				namespaces = append(namespaces, r.namespace)
			}
			lookup[r.namespace] = append(lookup[r.namespace], r.key)
			looked = append(looked, ref)
		}
	}
	col, table := "output_metric_type_id", "metric_type"
	if lane == writeProperty {
		col, table = "output_property_type_id", "property_type"
	}
	for _, ns := range namespaces {
		keys := lookup[ns]
		rows, err := q.Query(ctx, `select t.name, c.id::text, c.name from `+allCalcRulesSQL+` c join `+catalogRows(table, ns)+` t on t.id = c.`+col+`
		where t.name = any($1)`, keys)
		if err != nil {
			return nil, fmt.Errorf("storage: read the writers of %v: %w", keys, err)
		}
		type owned struct{ key, id, name string }
		claims, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (owned, error) {
			var o owned
			return o, r.Scan(&o.key, &o.id, &o.name)
		})
		if err != nil {
			return nil, fmt.Errorf("storage: read the writers of %v: %w", keys, err)
		}
		for _, c := range claims {
			ref := keyedWrite{namespace: ns, key: c.key}.ref()
			kw := out[ref]
			if kw.rules == nil {
				kw = keyWriterOf{class: writerclass.Calc, rules: map[string]string{}}
			}
			kw.rules[c.id] = c.name
			out[ref] = kw
		}
	}
	if memo != nil {
		for _, k := range looked {
			memo[k] = out[k]
		}
	}
	return out, nil
}

// keyedWrite is one row a write path is about to land: its key and instance,
// and its resolved owner arc (kind and id), which an outpost's writer is held to.
type keyedWrite struct {
	// namespace is the catalog namespace key reads in; empty walks the search
	// path (#1433).
	namespace        string
	key, instance    string
	ownerKind, owner string
}

// ref is the row's key as keyWriters indexes it: the bare key, or the key
// qualified by its namespace.
func (r keyedWrite) ref() string {
	if r.namespace == "" {
		return r.key
	}
	return r.namespace + "/" + r.key
}

// admitWrites is the gateway's write check, run by every path that lands a
// sample or an event before it lands anything: each row's key must admit w,
// and an outpost's every row must land on its task's component. The first refusal
// returns, so a batch lands whole or not at all.
func admitWrites(ctx context.Context, q querier, lane writeLane, w KeyWriter, rows []keyedWrite) error {
	if len(rows) == 0 {
		return nil
	}
	if w.Kind == writerclass.Outpost {
		bound, err := outpostBinding(ctx, q, w)
		if err != nil {
			return err
		}
		w.bound = bound
	}
	if w.Kind == writerclass.Fanout && w.fanOwners == nil {
		owners, err := observedOwners(ctx, q, w.Component, rows)
		if err != nil {
			return err
		}
		w.fanOwners = owners
	}
	writers, err := keyWriters(ctx, q, lane, rows)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := admitWrite(writers[r.ref()], w, r); err != nil {
			return err
		}
	}
	return nil
}

// outpostBinding resolves an outpost writer to the id of the component its task
// collects for; "" when it names none, or none that resolves, which refuses
// every row the writer carries. The outpost lane builds the writer from the task
// (ResolveTaskOwner reads the component and the endpoint off one endpoint
// row), so the pair it names is always one endpoint's.
func outpostBinding(ctx context.Context, q querier, w KeyWriter) (string, error) {
	if w.Component == "" || w.Endpoint == "" {
		return "", nil
	}
	if isUUID(w.Component) {
		return w.Component, nil
	}
	b, _ := q.(*batchTx)
	if b != nil && b.bindings != nil {
		if id, ok := b.bindings[w.Component]; ok {
			return id, nil
		}
	}
	c, err := scopedByName(ctx, q, componentConfig, w.Component)
	var amb *ErrAmbiguousName
	id := ""
	switch {
	case errors.Is(err, ErrComponentNotFound), errors.As(err, &amb):
	case err != nil:
		return "", fmt.Errorf("storage: resolve the outpost's component %q: %w", w.Component, err)
	default:
		id = c.ID
	}
	if b != nil && b.bindings != nil {
		b.bindings[w.Component] = id
	}
	return id, nil
}

// fanEvalKey is one owner of a fan-out writer's set: its kind and id.
func fanEvalKey(kind, id string) string { return kind + "\x00" + id }

// observedOwners reads, in one statement, which of the rows' owners the
// service manages now: the fan-out writer's fence for rows written outside a
// batch, read in the write's own transaction, so a relationship ended since
// refuses the row. A service that is no uuid manages nothing. A batch's
// fence is fanGroups.
func observedOwners(ctx context.Context, q querier, managedBy string, rows []keyedWrite) (map[string]bool, error) {
	owners := map[string]bool{}
	if !isUUID(managedBy) {
		return owners, nil
	}
	var ids []string
	for _, r := range rows {
		if isUUID(r.owner) {
			ids = append(ids, r.owner)
		}
	}
	if len(ids) == 0 {
		return owners, nil
	}
	got, err := q.Query(ctx, `select case when downstream_system_id is not null then 'system' else 'component' end,
			coalesce(downstream_component_id, downstream_system_id)::text
		from `+recordRows+` r where ended_at is null and upstream_component_id = $1::uuid
			and (downstream_component_id = any($2::uuid[]) or downstream_system_id = any($2::uuid[]))`, managedBy, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: read what the service manages: %w", err)
	}
	defer got.Close()
	for got.Next() {
		var kind, id string
		if err := got.Scan(&kind, &id); err != nil {
			return nil, fmt.Errorf("storage: read what the service manages: %w", err)
		}
		owners[fanEvalKey(kind, id)] = true
	}
	return owners, got.Err()
}

// admitWrite holds one row to its key's resolved writer. Pure. Beyond the
// class's ruling: an outpost writes only on the component its task collects for,
// and an outpost-probe key only under the endpoint its task ran against (an outpost
// cannot speak for a component or an endpoint it does not hold); and a calc
// rule writes only a key it outputs.
func admitWrite(kw keyWriterOf, w KeyWriter, r keyedWrite) error {
	refuse := &KeyWriterError{Key: r.key, Class: kw.class, Writer: w.Kind, Instance: r.instance, Endpoint: w.Endpoint}
	for _, name := range kw.rules {
		if refuse.Rule == "" || name < refuse.Rule {
			refuse.Rule = name
		}
	}
	if !writerclass.Admits(kw.class, w.Kind, r.key) {
		return refuse
	}
	if w.Kind == writerclass.Outpost && (w.bound == "" || r.ownerKind != "component" || r.owner != w.bound) {
		refuse.Owner, refuse.Component, refuse.binding = r.owner, w.bound, true
		return refuse
	}
	if w.self && !admitOutpostSelf(w, r) {
		refuse.Owner, refuse.Component, refuse.self = r.owner, w.Component, true
		return refuse
	}
	if w.Kind == writerclass.Fanout && !w.fanOwners[fanEvalKey(r.ownerKind, r.owner)] {
		refuse.Owner, refuse.Component, refuse.fanned = r.owner, w.Component, true
		return refuse
	}
	switch {
	case kw.class == writerclass.OutpostProbe && w.Kind == writerclass.Outpost:
		if w.Endpoint == "" || r.instance != w.Endpoint {
			return refuse
		}
	case kw.class == writerclass.Calc && w.Kind == writerclass.CalcRule:
		if _, ok := kw.rules[w.rule()]; !ok {
			return refuse
		}
	}
	return nil
}

// reservedName refuses an operator-created type taking a reserved key's name,
// on any lane (ADR-0161): the reserved family's names are declared in code and
// belong to it whether or not its type is seeded yet. The seed's authoritative
// upsert is the only writer of a reserved type (and takes over an operator's
// type a later release ships a reserved key under, ADR-0161 point 6).
func reservedName(name string) error {
	if c, ok := writerclass.Reserved(name); ok {
		return fmt.Errorf("%q is a reserved name (writer class %s), closed to an operator-created type on every lane", name, c)
	}
	return nil
}

// outpostClockSkew is how far ahead of the database's clock an outpost-probe sample
// may be dated and keep its own time. An outpost's clock drifts, so a little is the
// outpost's to keep; but an outpost-probe key's latest row is the outpost's current
// account of an endpoint (and the gate and pin control reads take it), so a
// sample dated further ahead would hold that account current after the outpost
// stopped holding the endpoint (ADR-0161).
const outpostClockSkew = 5 * time.Minute

// sampleClock caps a sample's time at the database's now when it is dated
// further ahead than outpostClockSkew, reading the clock once, on first need,
// for two kinds of row. An outpost-probe sample, whose latest row is the
// outpost's current account of an endpoint (ADR-0161). And a row that lands
// where a service keeps a record's rows (#3820): the record's values form one
// series, read by whichever component the record is linked to at the time,
// so a row dated ahead would read as the newest value of the record's next
// component, ahead of every real report there, until its date came. Where it
// lands is what counts (its instance is a record's, ParseRecordInstance), not
// who wrote it: a push may name that instance itself. The instance alone
// says so, so no row costs a read of the service's records. Any other row
// keeps the time its producer sent.
type sampleClock struct {
	q   querier
	now time.Time
}

func (c *sampleClock) cap(ctx context.Context, key, instance string, ts time.Time) (time.Time, error) {
	_, _, kept := ParseRecordInstance(instance)
	if class, ok := writerclass.Reserved(key); !kept && (!ok || class != writerclass.OutpostProbe) {
		return ts, nil
	}
	if c.now.IsZero() {
		now, err := dbNow(ctx, c.q)
		if err != nil {
			return ts, err
		}
		c.now = now
	}
	if ts.After(c.now.Add(outpostClockSkew)) {
		return c.now, nil
	}
	return ts, nil
}

// ErrContractKeyReserved refuses a product, standard or location-type contract
// line naming a reserved key (ADR-0161): a contract's default resolves as the
// key's value where nothing else says one, so on an outpost-probe key it would
// stand in for the outpost's observation, on a platform key for the platform's
// verdict, and on a command's lifecycle event for a command nobody issued.
var ErrContractKeyReserved = errors.New("storage: a contract may not declare a reserved key")

// contractKey refuses a contract line on a reserved key, on the operator's
// path and the seed's alike, naming the key and who writes it.
func contractKey(name string) error {
	if c, ok := writerclass.Reserved(name); ok {
		return fmt.Errorf("%w: %s, so no contract declares it or gives it a default",
			ErrContractKeyReserved, writerclass.Refusal(c, name, writerclass.Operator, ""))
	}
	return nil
}

// contractKeyRef is contractKey for a contract line's catalog reference, which
// the API edge hands as a uuid where the row is a shipped one the operator's
// row of the same name shadows (#1434): the reserved check reads the name that
// uuid's row carries, so a uuid is never a way past it. A uuid naming no row
// passes here, and the line's own type check refuses it.
func contractKeyRef(ctx context.Context, q querier, table, ref string) error {
	if isUUID(ref) {
		err := q.QueryRow(ctx, `select name from `+table+` where id = $1`, ref).Scan(&ref)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("storage: read %s %s: %w", table, ref, err)
		}
	}
	return contractKey(ref)
}

// writeIdentity is what a writer stamps on every row it lands beyond the
// row's own fields: its collecting outpost, its managing component, its provenance and
// lineage. Writers of one identity land their rows in one statement (#1582).
func (w KeyWriter) writeIdentity() string {
	provenance, rule, version, ruleID := w.provenanceArgs()
	return fmt.Sprint(w.collector(), "\x00", w.managedBy(), "\x00", provenance, "\x00", rule, "\x00", version, "\x00", ruleID)
}

// sharedWriter is the writer a multi-set write stamps its rows with: the
// first set's, which every set must share by identity (writeIdentity).
func sharedWriter[S any](lane writeLane, sets []S, writer func(S) KeyWriter) (KeyWriter, error) {
	if len(sets) == 0 {
		return KeyWriter{}, nil
	}
	w := writer(sets[0])
	for _, s := range sets[1:] {
		if writer(s).writeIdentity() != w.writeIdentity() {
			return KeyWriter{}, fmt.Errorf("storage: %s write: sets of more than one row identity", lane)
		}
	}
	return w, nil
}
