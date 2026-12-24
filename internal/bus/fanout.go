package bus

import (
	"cmp"
	"encoding/json"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/delivery"
	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/hyperscaleav/omniglass/internal/key"
	"github.com/hyperscaleav/omniglass/internal/storage"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
)

// The fan-out (#1282, ADR-1282, #3633): one step the outpost lane and the
// webhook lane both pass, which works out what each record a service reports
// is about. A sample naming a record (a key and its value) lands on the one
// system or component the service's live manages relationship for that
// record names, or on nothing at all, kept as an unmatched record. Nothing in
// the payload names an owner: the record is resolved only against the
// relationships of the service the batch is already confined to (the task's
// component on the outpost lane, the webhook token's component on the push
// lane).

// identifiedLogs is how many log lines of a batch name a record (#3739).
func identifiedLogs(ev *ogv1.TelemetryBatch) int {
	n := 0
	for _, l := range ev.GetLogs() {
		if l.GetIdentity() != nil {
			n++
		}
	}
	for _, l := range ev.GetTaskLogs() {
		if l.GetIdentity() != nil {
			n++
		}
	}
	return n
}

// splitIdentified takes a batch's identified samples out for the fan-out:
// own is the batch with only the managing component's own samples, and
// fanned holds every identified metric, property, event and log line, nil
// when the batch names no identity, so a batch that names none costs nothing
// more than before. A log line that names a record rides in fanned too; the
// log writes skip it (a line the fan-out cannot place comes back as its
// managing component's own, #3739).
func splitIdentified(ev *ogv1.TelemetryBatch) (own, fanned *ogv1.TelemetryBatch) {
	n := identifiedLogs(ev)
	for _, m := range ev.GetMetrics() {
		if m.GetIdentity() != nil {
			n++
		}
	}
	for _, p := range ev.GetProperties() {
		if p.GetIdentity() != nil {
			n++
		}
	}
	for _, e := range ev.GetEvents() {
		if e.GetIdentity() != nil {
			n++
		}
	}
	if n == 0 {
		return ev, nil
	}
	own = &ogv1.TelemetryBatch{TaskId: ev.GetTaskId(), OutpostId: ev.GetOutpostId(), Ts: ev.GetTs(), Labels: ev.GetLabels(),
		Owner: ev.GetOwner(), Source: ev.GetSource(), Logs: ev.GetLogs(), TaskLogs: ev.GetTaskLogs()}
	fanned = &ogv1.TelemetryBatch{Ts: ev.GetTs(), Source: ev.GetSource()}
	for _, l := range ev.GetLogs() {
		if l.GetIdentity() != nil {
			fanned.Logs = append(fanned.Logs, l)
		}
	}
	for _, l := range ev.GetTaskLogs() {
		if l.GetIdentity() != nil {
			fanned.TaskLogs = append(fanned.TaskLogs, l)
		}
	}
	for _, m := range ev.GetMetrics() {
		if m.GetIdentity() != nil {
			fanned.Metrics = append(fanned.Metrics, m)
		} else {
			own.Metrics = append(own.Metrics, m)
		}
	}
	for _, p := range ev.GetProperties() {
		if p.GetIdentity() != nil {
			fanned.Properties = append(fanned.Properties, p)
		} else {
			own.Properties = append(own.Properties, p)
		}
	}
	for _, e := range ev.GetEvents() {
		if e.GetIdentity() != nil {
			fanned.Events = append(fanned.Events, e)
		} else {
			own.Events = append(own.Events, e)
		}
	}
	return own, fanned
}

// identityKeys is every distinct valid identity a fanned batch names, the one
// read's input.
func identityKeys(fanned *ogv1.TelemetryBatch) []storage.IdentityKey {
	seen := map[storage.IdentityKey]bool{}
	var out []storage.IdentityKey
	add := func(id *ogv1.Identity) {
		k, ok := identityKey(id)
		if ok && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for _, m := range fanned.GetMetrics() {
		add(m.GetIdentity())
	}
	for _, p := range fanned.GetProperties() {
		add(p.GetIdentity())
	}
	for _, e := range fanned.GetEvents() {
		add(e.GetIdentity())
	}
	for _, l := range fanned.GetLogs() {
		add(l.GetIdentity())
	}
	for _, l := range fanned.GetTaskLogs() {
		add(l.GetIdentity())
	}
	return out
}

// fanStray is a log line that named a record and stays on its managing component: task
// says it rode the task lane (a collected line), else the push lane.
type fanStray struct {
	line *ogv1.LogLine
	task bool
}

// fanStrays is every log line of a fanned batch, as strays.
func fanStrays(fanned *ogv1.TelemetryBatch) []fanStray {
	var out []fanStray
	for _, l := range fanned.GetLogs() {
		out = append(out, fanStray{line: l})
	}
	for _, l := range fanned.GetTaskLogs() {
		out = append(out, fanStray{line: l, task: true})
	}
	return out
}

// identityKey reads a received identity, or refuses it: an identity is a
// claim from an outpost or a sender, so the server holds it again to the
// engine's own bounds (driver.ValidIdentity: a key and a value each
// non-empty, at most 256 bytes, valid UTF-8, free of control characters, a
// NUL among them, which would fail the batch's one transaction) before it
// reaches a read or the unmatched records.
func identityKey(id *ogv1.Identity) (storage.IdentityKey, bool) {
	k := storage.IdentityKey{Key: id.GetKey(), Value: id.GetValue()}
	if driver.ValidIdentity(driver.Identity{Key: k.Key, Value: k.Value}) != nil {
		return storage.IdentityKey{}, false
	}
	return k, true
}

// maxKeysCarried bounds the keys one unmatched record remembers.
const maxKeysCarried = 32

// fanPlan is what the fan-out derives from one batch's identified samples:
// the rows that land on what their records are about, the unmatched records
// no relationship names, the fields of each record a driver compares, and how
// many samples named no valid record.
type fanPlan struct {
	rows      storage.FannedRows
	unmatched []storage.UnmatchedRecordWrite
	records   []storage.ServiceRecordWrite
	invalid   int
	// strays are the log lines that named a record no relationship places on a
	// component: they stay on the managing component (#3739).
	strays []fanStray
}

// pushedRecordSource names the observer of a record pushed with no source of
// its own (#3633), so its rows still read <service>/<observer>.
const pushedRecordSource = "push"

// planFanOut derives the fanned rows (pure). Each sample whose record is
// placed lands on its owner's arc through the lane's own derivation, with the
// fan-out writer (collected keys only), at the instance the sample names (an
// identified table's row, ADR-2865, else empty: the service's endpoint is no
// endpoint of the owner, ADR-1282 point 6) and naming its observer in source
// as <component>/<endpoint>. The rows carry the id of every relationship that
// placed one, for the landing to check. Each unmatched record is counted: how
// many samples named it, first and last, and the keys they carried. now dates
// a sample that carries no time. t counts each sample that lands no row under
// its outcome (#1641): unidentified, unmatched, or its lane's refusal.
func planFanOut(fanned *ogv1.TelemetryBatch, managedByID, managedByName, endpoint string,
	owners map[storage.IdentityKey]storage.IdentityOwner, records map[storage.IdentityKey]*storage.RecordRef, reg collection.Catalog, now time.Time, t *delivery.Tally) fanPlan {
	w := storage.FanoutWriter(managedByID)
	p := fanPlan{rows: storage.FannedRows{Writer: w}}
	source := managedByName + "/" + cmp.Or(endpoint, pushedRecordSource)
	type heard struct {
		count       int64
		first, last time.Time
		keys        []string
	}
	unmatched := map[storage.IdentityKey]*heard{}
	var order []storage.IdentityKey
	// hear counts one sample of an unmatched record, dated by the server's
	// clock (a component's or payload's time would let an old record age out the
	// moment it lands, or a future one outlive the window), and remembers its
	// key only when the lane's catalog holds it, at most maxKeysCarried, so
	// the row names only keys a relationship would land.
	hear := func(k storage.IdentityKey, key string, known bool) {
		h, ok := unmatched[k]
		if !ok {
			h = &heard{first: now, last: now}
			unmatched[k] = h
			order = append(order, k)
		}
		h.count++
		if known && len(h.keys) < maxKeysCarried && !slices.Contains(h.keys, key) {
			h.keys = append(h.keys, key)
		}
	}
	// route sorts one sample into its record's sub-batch: about the owner the
	// record is linked to, or with no subject, about the record itself, when
	// it is not. One that names no valid record goes nowhere.
	byRecord := map[storage.IdentityKey]*ogv1.TelemetryBatch{}
	var named []storage.IdentityKey
	used := map[string]bool{}
	ref := func(k storage.IdentityKey) *storage.RecordRef {
		if records[k] == nil {
			if records == nil {
				records = map[storage.IdentityKey]*storage.RecordRef{}
			}
			records[k] = &storage.RecordRef{IdentityKey: k}
		}
		return records[k]
	}
	arcOf := func(k storage.IdentityKey) sampleArc {
		if o, ok := owners[k]; ok {
			return sampleArc{Kind: o.Kind, ID: o.ID}
		}
		return sampleArc{Kind: "record", ID: ref(k).ID}
	}
	sub := func(k storage.IdentityKey) *ogv1.TelemetryBatch {
		if placed, ok := owners[k]; ok && !used[placed.RelationshipID] {
			used[placed.RelationshipID] = true
			p.rows.Relationships = append(p.rows.Relationships, placed.RelationshipID)
		}
		b, ok := byRecord[k]
		if !ok {
			b = &ogv1.TelemetryBatch{Ts: fanned.GetTs(), Source: source}
			byRecord[k] = b
			named = append(named, k)
		}
		return b
	}
	keep := newRecordFields(managedByID, reg)
	route := func(kind delivery.Kind, id *ogv1.Identity, name string, known bool) (storage.IdentityKey, bool) {
		k, ok := identityKey(id)
		if !ok {
			p.invalid++
			t.Add(kind, delivery.Unidentified, 1)
			return k, false
		}
		keep.named(k)
		if _, ok := owners[k]; !ok {
			hear(k, name, known)
		}
		return k, true
	}
	for _, m := range fanned.GetMetrics() {
		_, known := reg.MetricIn(m.GetNamespace(), m.GetName())
		if k, ok := route(delivery.Metric, m.GetIdentity(), m.GetName(), known); ok {
			b := sub(k)
			b.Metrics = append(b.Metrics, &ogv1.MetricSample{Namespace: m.GetNamespace(), Name: m.GetName(), Instance: m.GetInstance(), Value: m.GetValue(), Ts: m.GetTs()})
			if _, linked := owners[k]; !linked {
				keep.metric(k, m)
			}
		}
	}
	for _, s := range fanned.GetProperties() {
		_, known := reg.PropertyIn(s.GetNamespace(), s.GetName())
		if k, ok := identityKey(s.GetIdentity()); ok {
			keep.add(k, s)
		}
		if k, ok := route(delivery.Property, s.GetIdentity(), s.GetName(), known); ok {
			b := sub(k)
			b.Properties = append(b.Properties, &ogv1.PropertySample{Namespace: s.GetNamespace(), Name: s.GetName(), Instance: s.GetInstance(), ValueJson: s.GetValueJson(), Ts: s.GetTs()})
			if _, linked := owners[k]; !linked {
				keep.property(k, s)
			}
		}
	}
	for _, e := range fanned.GetEvents() {
		_, known := reg.EventIn(e.GetNamespace(), e.GetName())
		if k, ok := route(delivery.Event, e.GetIdentity(), e.GetName(), known); ok {
			b := sub(k)
			b.Events = append(b.Events, &ogv1.EventSample{Namespace: e.GetNamespace(), Name: e.GetName(), Instance: e.GetInstance(), Message: e.GetMessage(), Payload: e.GetPayload(), Ts: e.GetTs()})
		}
	}
	// The owner passed to the lanes names no endpoint, so a lane stamps no
	// endpoint as an instance: a sample's own (an identified row) stands.
	none := storage.TaskOwner{}
	for _, k := range named {
		b, o, r := byRecord[k], arcOf(k), ref(k)
		for _, m := range deriveMetrics(b, o, none, reg, w, t) {
			m.Record = r
			p.rows.Metrics = append(p.rows.Metrics, m)
		}
		for _, s := range deriveProperties(b, o, none, reg, w, t) {
			s.Record = r
			p.rows.Properties = append(p.rows.Properties, s)
		}
		for _, e := range deriveEvents(b, o, none, reg, w, t) {
			e.Record = r
			p.rows.Events = append(p.rows.Events, e)
		}
	}
	// A log line names a record as a value does (#3739). One placed on a
	// component lands there once, naming the managing component in upstream_component_id.
	// A line of an unmatched record is kept under the record (#3820), on the managing
	// component's Logs until a link moves it to what the link names. A line about a
	// system or an invalid record stays on the managing component (a system keeps no
	// log of its own). Its record is heard when no relationship places it, so it
	// shows among the unmatched records.
	placeLine := func(l *ogv1.LogLine, task bool) {
		k, ok := identityKey(l.GetIdentity())
		if ok {
			o, found := owners[k]
			if !found {
				hear(k, "", false)
			}
			if !found || o.Kind == "component" {
				arc := arcOf(k)
				if found && !used[o.RelationshipID] {
					used[o.RelationshipID] = true
					p.rows.Relationships = append(p.rows.Relationships, o.RelationshipID)
				}
				w := storage.LogLineWrite{OwnerKind: arc.Kind, OwnerID: arc.ID, UpstreamID: managedByID, Record: ref(k),
					Severity: l.GetSeverity(), Facility: l.GetFacility(), Message: l.GetMessage(),
					Attributes: l.GetAttributes(), Labels: l.GetLabels(), CorrelationID: l.GetCorrelationId(), TS: lineTime(fanned, l)}
				// The managing component's endpoint is no endpoint of the component the line
				// is about, so the line names none as its instance (ADR-1282
				// point 6).
				if task {
					w.Source = cmp.Or(l.GetSource(), endpoint)
				} else {
					w.Source = lineSource(fanned, l)
				}
				p.rows.LogLines = append(p.rows.LogLines, w)
				return
			}
		}
		p.strays = append(p.strays, fanStray{line: l, task: task})
	}
	for _, l := range fanned.GetLogs() {
		placeLine(l, false)
	}
	for _, l := range fanned.GetTaskLogs() {
		placeLine(l, true)
	}
	for _, k := range order {
		h := unmatched[k]
		keys := slices.Clone(h.keys)
		slices.Sort(keys)
		p.unmatched = append(p.unmatched, storage.UnmatchedRecordWrite{ManagedByID: managedByID, Key: k.Key, Value: k.Value,
			Count: h.count, FirstAt: h.first, LastAt: h.last, Keys: keys})
	}
	p.records = keep.writes
	return p
}

// recordFields gathers the fields of each record a batch names that some
// driver matches records by (#3760), whether or not the record is placed: the
// matching pass reads them once the batch has landed.
type recordFields struct {
	service string
	reg     collection.Catalog
	at      map[storage.IdentityKey]int
	writes  []storage.ServiceRecordWrite
}

func newRecordFields(service string, reg collection.Catalog) *recordFields {
	return &recordFields{service: service, reg: reg, at: map[storage.IdentityKey]int{}}
}

// named keeps a record's own ID when that is a field some driver compares.
func (f *recordFields) named(k storage.IdentityKey) {
	if f.reg.Compared(k.Key) {
		f.of(k)[k.Key] = k.Value
	}
}

// add keeps one property of a record when it is one compared.
func (f *recordFields) add(k storage.IdentityKey, s *ogv1.PropertySample) {
	if !f.reg.Compared(s.GetName()) {
		return
	}
	if v, ok := f.propertyValue(s); ok {
		f.of(k)[s.GetName()] = v
	}
}

// propertyValue is a property sample's value as text. A value its type
// refuses is no value, and neither is one on an instance, which is about a
// part of the thing, nor one whose type is not the one its bare name names:
// the record's fields are kept by name.
func (f *recordFields) propertyValue(s *ogv1.PropertySample) (string, bool) {
	if s.GetInstance() != "" {
		return "", false
	}
	pt, ok := f.reg.PropertyIn(s.GetNamespace(), s.GetName())
	if bare, _ := f.reg.Property(s.GetName()); !ok || bare.Namespace != pt.Namespace {
		return "", false
	}
	raw := json.RawMessage(s.GetValueJson())
	if key.ValidateValue(pt.DataType, raw, pt.Validation) != nil {
		return "", false
	}
	return propertyText(raw), true
}

// property keeps the latest value of a property a record no relationship
// names sent, for a person to read on the unmatched list. A compared one is
// kept as a field already.
func (f *recordFields) property(k storage.IdentityKey, s *ogv1.PropertySample) {
	if f.reg.Compared(s.GetName()) {
		return
	}
	if v, ok := f.propertyValue(s); ok {
		f.value(k, storage.RecordValue{Name: s.GetName(), Value: v})
	}
}

// metric keeps the latest value of a metric a record no relationship names
// sent, as property does.
func (f *recordFields) metric(k storage.IdentityKey, m *ogv1.MetricSample) {
	v := m.GetValue()
	if m.GetInstance() != "" || math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	mt, ok := f.reg.MetricIn(m.GetNamespace(), m.GetName())
	if bare, _ := f.reg.Metric(m.GetName()); !ok || bare.Namespace != mt.Namespace {
		return
	}
	f.value(k, storage.RecordValue{Name: m.GetName(), Metric: true, Value: strconv.FormatFloat(v, 'g', -1, 64)})
}

// value keeps one value of a record, the later of two of one name winning.
func (f *recordFields) value(k storage.IdentityKey, v storage.RecordValue) {
	f.of(k)
	w := &f.writes[f.at[k]]
	for i, had := range w.Values {
		if had.Name == v.Name && had.Metric == v.Metric {
			w.Values[i] = v
			return
		}
	}
	w.Values = append(w.Values, v)
}

// of is a record's fields, made the first time it has one.
func (f *recordFields) of(k storage.IdentityKey) map[string]string {
	i, ok := f.at[k]
	if !ok {
		i = len(f.writes)
		f.at[k] = i
		f.writes = append(f.writes, storage.ServiceRecordWrite{ServiceID: f.service, Key: k.Key, Value: k.Value, Fields: map[string]string{}})
	}
	return f.writes[i].Fields
}

// unmatchedWarnWindow is how often the ingest warns about one service's
// unmatched records: once per service per window, never per sample (#1200's
// discipline); the service's unmatched records hold the detail.
const unmatchedWarnWindow = 5 * time.Minute

// unmatchedWarner remembers, per service, when it last warned and how many
// samples of unmatched records it has heard since.
type unmatchedWarner struct {
	mu    sync.Mutex
	last  map[string]time.Time
	quiet map[string]int
}

// note counts n samples of unmatched records on a service and warns when the
// service's window has closed, naming what the window held. Entries whose
// window closed long ago are forgotten, so the map is bounded by the services
// heard recently.
func (u *unmatchedWarner) note(managedBy, name string, n, records int, now time.Time) {
	u.mu.Lock()
	if u.last == nil {
		u.last, u.quiet = map[string]time.Time{}, map[string]int{}
	}
	at, seen := u.last[managedBy]
	if seen && now.Sub(at) < unmatchedWarnWindow {
		u.quiet[managedBy] += n
		u.mu.Unlock()
		return
	}
	suppressed := u.quiet[managedBy]
	u.last[managedBy], u.quiet[managedBy] = now, 0
	for c, t := range u.last {
		if now.Sub(t) > 2*unmatchedWarnWindow {
			delete(u.last, c)
			delete(u.quiet, c)
		}
	}
	u.mu.Unlock()
	slog.Warn("a service reported records no relationship names, kept as its unmatched records",
		"facility", "ingest", "managed_by", name, "samples", n, "records", records,
		"suppressed_since_last_warning", suppressed, "window", unmatchedWarnWindow.String())
}
