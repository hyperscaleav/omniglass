package storage_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A value a service reports about a record keeps both ends: the record it came
// from and, once a link says so, what it is about. Each test lands values as
// the ingest does and reads each side.

// sent is one record's report: a metric, a property or both, at a time.
type sent struct {
	record, state string
	count         float64
	at            time.Time
}

// sends lands a service's report as the ingest lands it: each record resolved
// against the live links first, and on nothing when none names it.
func (r *startRig) sends(service string, all ...sent) {
	r.t.Helper()
	r.must(landRecords(r.ctx, r.gw, r.ids[service], service, r.next(), all))
}

func landRecords(ctx context.Context, gw *storage.PG, id, service, batch string, all []sent) error {
	return landRecordsAt(ctx, gw, id, service, batch, "", all)
}

// landRecordsAt is landRecords with every value at one instance.
func landRecordsAt(ctx context.Context, gw *storage.PG, id, service, batch, instance string, all []sent) error {
	var keys []storage.IdentityKey
	for _, s := range all {
		keys = append(keys, storage.IdentityKey{Key: "ucc-device-id", Value: s.record})
	}
	res, err := gw.ResolveRecordOwners(ctx, map[string][]storage.IdentityKey{id: keys})
	if err != nil {
		return err
	}
	f := storage.FannedRows{Writer: storage.FanoutWriter(id)}
	b := storage.IngestBatch{BatchID: batch, Writer: storage.PushWriter(), Fanned: &f}
	for i, s := range all {
		ref := recordOf(res[id], keys[i])
		kind, owner := "record", ref.ID
		if o, ok := res[id].Owners[keys[i]]; ok {
			kind, owner = o.Kind, o.ID
			if !slices.Contains(f.Relationships, o.RelationshipID) {
				f.Relationships = append(f.Relationships, o.RelationshipID)
			}
		} else {
			b.Unmatched = append(b.Unmatched, storage.UnmatchedRecordWrite{ManagedByID: id, Key: "ucc-device-id", Value: s.record, Count: 1, FirstAt: s.at, LastAt: s.at})
		}
		if s.count != 0 {
			f.Metrics = append(f.Metrics, storage.MetricSampleWrite{OwnerKind: kind, OwnerID: owner, Key: "participant-count", Value: s.count, Source: service + "/push", TS: s.at, Record: ref, Instance: instance})
		}
		if s.state != "" {
			f.Properties = append(f.Properties, storage.PropertySampleWrite{OwnerKind: kind, OwnerID: owner, Key: "power-state", Value: s.state, Source: service + "/push", TS: s.at, Record: ref, Instance: instance})
		}
	}
	_, err = gw.LandBatch(ctx, b)
	return err
}

// recordOf is the record a resolution found under k, or one it has not seen.
func recordOf(res *storage.IdentityResolution, k storage.IdentityKey) *storage.RecordRef {
	if ref := res.Records[k]; ref != nil {
		return ref
	}
	return &storage.RecordRef{IdentityKey: k}
}

// count waits for what links left to be filled in, then counts.
func (r *startRig) count(sql string, args ...any) int {
	r.t.Helper()
	storage.ExportWaitRecordValues(r.gw)
	return r.matchRig.count(sql, args...)
}

// shows is what an owner reads of the two keys, oldest first, each value with
// its day.
func (r *startRig) shows(kind, id string) string {
	r.t.Helper()
	storage.ExportWaitRecordValues(r.gw)
	var out []string
	ms, err := r.gw.ListMetricSeries(r.ctx, kind, id, "participant-count", 0, 1000)
	r.must(err)
	for _, m := range slices.Backward(ms) {
		out = append(out, fmt.Sprintf("%g@%s", m.Value, r.when(m.TS)))
	}
	ps, err := r.gw.ListPropertySeries(r.ctx, kind, id, "power-state", 0, 1000)
	r.must(err)
	for _, p := range slices.Backward(ps) {
		out = append(out, fmt.Sprintf("%s@%s", p.Value, r.when(p.TS)))
	}
	return strings.Join(out, " ")
}

func (r *startRig) when(at time.Time) string {
	return fmt.Sprintf("%.4g", at.Sub(r.day0).Hours()/24)
}

func (r *startRig) record(value string) string {
	r.t.Helper()
	var id string
	r.must(r.conn.QueryRow(r.ctx, `select id::text from service_record where value = $1`, value).Scan(&id))
	return id
}

func (r *startRig) wantShows(when, kind, id, want string) {
	r.t.Helper()
	if got := r.shows(kind, id); got != want {
		r.t.Errorf("%s: the %s shows %q, want %q", when, kind, got, want)
	}
}

// at is hours into the test, as a time.
func (r *startRig) hour(days float64) time.Time {
	return r.day0.Add(time.Duration(days * 24 * float64(time.Hour)))
}

// proposed is a record the match proposes for codec-1 on day 1, which has
// reported since day 0: a value at 0, 0.5, 1.5 and 2.5, on till day 2.
func (r *startRig) proposed() {
	r.t.Helper()
	r.sends("cloud", sent{"d1", "on", 1, r.hour(0)})
	r.day(1)
	r.sends("cloud", sent{"d1", "on", 2, r.hour(0.5)})
	r.says("codec-1", "serial-number", "SN1")
	r.hears("cloud", "ucc-device-id", "d1", "serial-number=SN1")
	r.match()
	r.day(3)
	r.sends("cloud", sent{"d1", "on", 3, r.hour(1.5)})
	r.sends("cloud", sent{"d1", "off", 4, r.hour(2.5)})
}

// A record nothing is linked to keeps every value at its own time, and no
// component shows them.
func TestAnUnlinkedRecordKeepsItsHistory(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.proposed()
	r.wantShows("unlinked", "record", r.record("d1"), "1@0 2@0.5 3@1.5 4@2.5 on@0 off@2.5")
	r.wantShows("unlinked", "component", r.ids["cloud"], "")
	r.wantShows("unlinked", "component", r.ids["codec-1"], "")
}

// An approval gives the component what the record sent since the match first
// proposed it, with each property as it stood then. What it sent before stays
// with the record. Two days in, one of the record's samples is carried and no
// more: the rest go with their series.
func TestAnApprovalGivesTheComponentTheValuesSinceTheProposal(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.proposed()
	r.approveOnly("proposed on day 1", "")
	r.wantShows("approved", "component", r.ids["codec-1"], "3@1.5 4@2.5 on@1 off@2.5")
	r.wantShows("approved", "record", r.record("d1"), "1@0 2@0.5 on@0")
	r.sends("cloud", sent{"d1", "off", 5, r.hour(3)})
	r.wantShows("the next report", "component", r.ids["codec-1"], "3@1.5 4@2.5 5@3 on@1 off@2.5")
	if n := r.count(`select count(*) from metric_series where component_id = $1 and upstream_component_id is not null`, r.ids["codec-1"]); n != 1 {
		t.Errorf("codec-1 has %d series of the one value, want 1", n)
	}
	if n := r.count(`select count(*) from record_value_move`); n != 0 {
		t.Errorf("%d moves are left, want none", n)
	}
}

// Ending a link leaves the component what it had. New values have no subject.
func TestEndingALinkKeepsTheComponentsPast(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.proposed()
	r.approveOnly("proposed on day 1", "")
	r.day(4)
	r.end("d1", "codec-1")
	r.sends("cloud", sent{"d1", "off", 6, r.hour(4)})
	r.wantShows("ended", "component", r.ids["codec-1"], "3@1.5 4@2.5 on@1 off@2.5")
	r.wantShows("ended", "record", r.record("d1"), "1@0 2@0.5 6@4 on@0 off@4")
}

// A move gives the new component the values from when the move was proposed,
// taking them from the old one, which keeps what came before.
func TestAMoveSplitsTheValuesWhereItWasProposed(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.proposed()
	r.approveOnly("proposed on day 1", "")
	r.day(4)
	r.says("codec-1", "serial-number", "SN9")
	r.says("codec-2", "serial-number", "SN1")
	r.match()
	r.day(6)
	r.sends("cloud", sent{"d1", "on", 7, r.hour(5)})
	r.wantShows("waiting", "component", r.ids["codec-1"], "3@1.5 4@2.5 7@5 on@1 off@2.5 on@5")
	r.approveOnly("the move from day 4", "")
	r.wantShows("moved", "component", r.ids["codec-1"], "3@1.5 4@2.5 on@1 off@2.5")
	r.wantShows("moved", "component", r.ids["codec-2"], "7@5 off@4 on@5")
}

// A wrong link, ended, still shows its time on the wrong component. Purged, as
// never true, it gives those values back to the record, and the next link starts
// where the wrong one did, so the right component gets them.
func TestAWrongLinkIsUndone(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.proposed()
	r.approveOnly("proposed on day 1", "")
	r.day(4)
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.sends("cloud", sent{"d1", "off", 6, r.hour(4)})
	r.wantShows("ended", "component", r.ids["codec-1"], "3@1.5 4@2.5 on@1 off@2.5")
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	r.wantShows("purged", "component", r.ids["codec-1"], "")
	r.wantShows("purged", "record", r.record("d1"), "1@0 2@0.5 3@1.5 4@2.5 6@4 on@0 on@1 off@2.5 off@4")
	r.hand("d1", "codec-2")
	r.sends("cloud", sent{"d1", "off", 8, r.hour(4)})
	r.wantShows("the right link", "component", r.ids["codec-2"], "3@1.5 4@2.5 6@4 8@4 on@1 off@2.5 off@4")
}

// Deleting the service takes all it reported, linked or not. Deleting a
// component takes what is about it and leaves the record.
func TestDeletingEitherEnd(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.proposed()
	r.approveOnly("proposed on day 1", "")
	r.sends("cloud", sent{"d2", "on", 9, r.hour(3)})
	r.must(r.gw.DeleteComponent(r.ctx, "", "codec-1", all, all, storage.Edits{Components: all, Systems: all}))
	r.wantShows("the component deleted", "record", r.record("d1"), "1@0 2@0.5 on@0")
	r.sends("cloud", sent{"d1", "off", 5, r.hour(3)})
	r.wantShows("reported again", "record", r.record("d1"), "1@0 2@0.5 5@3 on@0 off@3")
	r.hand("d2", "codec-2")
	r.sends("cloud", sent{"d2", "on", 10, r.hour(3)})
	r.must(r.gw.DeleteComponent(r.ctx, "", "cloud", all, all, storage.Edits{Components: all, Systems: all}))
	r.wantShows("the service deleted", "component", r.ids["codec-2"], "")
	if n := r.count(`select (select count(*) from metric_series where upstream_component_id = $1) + (select count(*) from property where upstream_component_id = $1)
		+ (select count(*) from service_record)`, r.ids["cloud"]); n != 0 {
		t.Errorf("%d rows of the deleted service are left, want none", n)
	}
}

// Rules evaluate a record's values as the component's own from the moment it
// is linked, and nowhere before.
func TestALinkedValueIsEvaluatedAndAnUnlinkedOneIsNot(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	for name, key := range map[string]string{"slow": "participant-count", "left-off": "power-state"} {
		fire := `value > 3`
		if key == "power-state" {
			fire = `value == "off"`
		}
		_, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: name, SampleKey: key, Fire: exprCriteria(fire), Severity: "warning", FireEventType: "rule-fired"}, all)
		r.must(err)
		bindComponents(t, r.gw, name, "codec-1", "cloud")
	}
	alarms := func() int { return r.count(`select count(*) from alarm where cleared_at is null`) }
	r.proposed()
	r.must(r.gw.EventTick(r.ctx))
	if n := alarms(); n != 0 {
		t.Fatalf("%d alarms stand on a record nothing is linked to", n)
	}
	r.approveOnly("proposed on day 1", "")
	r.must(r.gw.EventTick(r.ctx))
	if n := r.count(`select count(*) from alarm where cleared_at is null and component_id = $1`, r.ids["codec-1"]); n != 2 || alarms() != 2 {
		t.Errorf("codec-1 has %d open alarms of %d, want both of its rules'", n, alarms())
	}
	r.sends("cloud", sent{"d1", "on", 1, r.hour(3)})
	r.must(r.gw.EventTick(r.ctx))
	if n := alarms(); n != 0 {
		t.Errorf("%d alarms stand after the record recovered", n)
	}
}

// A record no link ever named goes, with all it sent, once it has not been
// heard for the window. One a link names or named stays.
func TestARecordNeverLinkedAgesOut(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	for _, d := range []string{"d1", "d2", "d3"} {
		r.sends("cloud", sent{d, "on", 1, r.hour(0)})
	}
	r.hand("d1", "codec-1")
	r.hand("d2", "codec-2")
	r.end("d2", "codec-2")
	r.day(40)
	r.sends("cloud", sent{"d4", "on", 1, r.hour(40)})
	for {
		n, err := r.gw.PruneRecords(r.ctx, r.hour(10), 1)
		r.must(err)
		if n == 0 {
			break
		}
	}
	if got := r.count(`select count(*) from service_record`); got != 3 || r.count(`select count(*) from service_record where value = 'd3'`) != 0 {
		t.Errorf("%d records are left, want d1, d2 and d4", got)
	}
	if n := r.count(`select count(*) from property p join service_record s on s.id = p.record_id`); n != r.count(`select count(*) from property where upstream_component_id is not null`) {
		t.Errorf("rows of the aged record are left")
	}
}

// Samples on both sides of the start, some folded into blocks and hourly
// trends, read the same after the split as the raw rows do.
func TestASplitSeriesReadsWhole(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	var early []sent
	for i := range 4 * 24 * 12 {
		early = append(early, sent{record: "d1", count: float64(i + 1), at: r.hour(float64(i) / (24 * 12))})
	}
	r.day(4)
	r.sends("cloud", early...)
	fold := func() {
		_, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30)
		r.must(err)
		_, err = r.gw.CompactMetricBlocks(r.ctx, storage.BlockFold{MaxDays: 30, LaneDays: 30, Verify: true})
		r.must(err)
	}
	fold()
	if n := r.count(`select count(*) from metric_block b join metric_series s on s.id = b.series_id where s.record_id is not null`); n == 0 {
		t.Fatal("nothing folded: the test splits no block")
	}
	// A link from the middle of day 2, as a move or an old proposal gives.
	_, err := r.conn.Exec(r.ctx, `update service_record set proposed_since = array[$1::timestamptz], candidate_ids = array[$2::uuid], outcome = 'matched', first_match = true`,
		r.hour(1.3), r.ids["codec-1"])
	r.must(err)
	r.hand("d1", "codec-1")
	check := func(when string) {
		t.Helper()
		storage.ExportWaitRecordValues(r.gw)
		for _, side := range []struct {
			kind, id string
			n        int
		}{{"record", r.record("d1"), 375}, {"component", r.ids["codec-1"], len(early) - 375}} {
			got, err := r.gw.ListMetricSeries(r.ctx, side.kind, side.id, "participant-count", 0, 5000)
			r.must(err)
			if len(got) != side.n {
				t.Errorf("%s: the %s reads %d samples, want %d", when, side.kind, len(got), side.n)
			}
		}
	}
	check("split")
	fold()
	check("folded again")
	for table, sql := range map[string]string{
		"trend hours": `select coalesce(sum(count), 0) from metric_trend t join metric_series s on s.id = t.series_id where s.component_id = $1`,
		"samples":     `select count(*) from ` + storagetest.MetricRows + ` m join metric_type t on t.id = m.metric_type_id where m.component_id = $1 and t.name = 'participant-count' and m.ts < (select compacted_through from metric_trend_mark)`,
	} {
		t.Logf("%s: %d", table, r.count(sql, r.ids["codec-1"]))
	}
	if a, b := r.count(`select coalesce(sum(count), 0) from metric_trend t join metric_series s on s.id = t.series_id where s.component_id = $1`, r.ids["codec-1"]),
		r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.component_id = $1 and m.ts < (select compacted_through from metric_trend_mark)`, r.ids["codec-1"]); a != b {
		t.Errorf("codec-1's trend hours count %d samples, its rows %d", a, b)
	}
}

// wrongLink is a record the match offers two components for since day 1, and
// a person takes the wrong one on day 3, with a rule of each lane, one that
// waits, and a calc rule on it.
func (r *startRig) wrongLink() (samples int) {
	r.t.Helper()
	t := r.t
	for name, spec := range map[string]storage.EventRuleSpec{
		"many":     {SampleKey: "participant-count", Fire: exprCriteria(`value > 3`)},
		"left-off": {SampleKey: "power-state", Fire: exprCriteria(`value == "off"`)},
		"long-off": {SampleKey: "power-state", Fire: exprCriteria(`value == "off"`), FireSustain: 48 * time.Hour},
	} {
		spec.Name, spec.Severity, spec.FireEventType = name, "warning", "rule-fired"
		_, err := r.gw.CreateEventRule(r.ctx, "", spec, all)
		r.must(err)
		bindComponents(t, r.gw, name, "codec-1", "codec-2")
	}
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "count-twice", DataType: "float"})
	r.must(err)
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "twice", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count"}}, Reduce: rules.CalcReduce{Expr: "avg(n) * 2"}, OutputKey: "count-twice"}, all)
	r.must(err)
	for _, c := range []string{"codec-1", "codec-2"} {
		_, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: c}, storage.CalcRuleOverrides{})
		r.must(err)
	}
	r.says("codec-2", "serial-number", "SN1")
	r.proposed()
	r.approveOnly("two fit", "codec-1")
	r.sends("cloud", sent{"d1", "off", 5, r.hour(3)})
	r.looks()
	return r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.upstream_component_id = $1`, r.ids["cloud"])
}

func (r *startRig) looks() {
	r.t.Helper()
	storage.ExportWaitRecordValues(r.gw)
	r.must(r.gw.EventTick(r.ctx))
	_, err := r.gw.CalcTick(r.ctx)
	r.must(err)
	r.must(r.gw.EventTick(r.ctx))
}

// holds is what stands on a component: its open alarms, its streaks and what
// its calc rule says now.
func (r *startRig) holds(component string) string {
	r.t.Helper()
	twice, err := r.gw.EffectiveMetrics(r.ctx, "component", r.ids[component], all)
	r.must(err)
	calc := "none"
	for _, m := range twice {
		if m.MetricTypeName == "count-twice" && m.Value != nil {
			calc = string(m.Value)
		}
	}
	return fmt.Sprintf("%d alarms, %d streaks, twice %s", r.count(`select count(*) from alarm where cleared_at is null and component_id = $1`, r.ids[component]),
		r.count(`select count(*) from component_event_rule_state where component_id = $1 and pending is not null`, r.ids[component]), calc)
}

// A link approved to the wrong component, taken back and purged, then approved
// to the right one: the wrong one shows none of the record's values, the right
// one all of them from the time of the first proposal, and the service still
// has every one. Nothing stands on the wrong one: its alarms closed, and stay
// in its history.
func TestAWrongLinkGivesEverythingToTheRightOne(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	samples := r.wrongLink()
	r.wantShows("the wrong link", "component", r.ids["codec-1"], "3@1.5 4@2.5 5@3 on@1 off@2.5")
	if got := r.holds("codec-1"); got != "2 alarms, 1 streaks, twice 10" {
		t.Errorf("the wrong link: codec-1 holds %s", got)
	}
	r.day(4)
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.looks()
	if got := r.holds("codec-1"); !strings.HasPrefix(got, "0 alarms, 0 streaks") {
		t.Errorf("ended: codec-1 holds %s", got)
	}
	r.sends("cloud", sent{"d1", "off", 6, r.hour(4)})
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	r.looks()
	r.wantShows("purged", "component", r.ids["codec-1"], "")
	t.Logf("purged: codec-1 holds %s; its closed alarms: %d", r.holds("codec-1"), r.count(`select count(*) from alarm where cleared_at is not null and component_id = $1`, r.ids["codec-1"]))
	r.match()
	r.day(5)
	r.approveOnly("the right one", "")
	r.looks()
	r.wantShows("the right link", "component", r.ids["codec-2"], "3@1.5 4@2.5 5@3 6@4 on@1 off@2.5 off@4")
	r.wantShows("the right link", "record", r.record("d1"), "1@0 2@0.5 on@0")
	if got := r.holds("codec-2"); got != "2 alarms, 1 streaks, twice 12" {
		t.Errorf("the right link: codec-2 holds %s", got)
	}
	if n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id where s.upstream_component_id = $1`, r.ids["cloud"]); n != samples+1 {
		t.Errorf("the service has %d samples, want all %d", n, samples+1)
	}
	if n := r.count(`select count(*) from property_observed where component_id = $1 and observer like $2 || '/%'`, r.ids["codec-1"], r.ids["cloud"]); n != 0 {
		t.Errorf("codec-1 still says it saw %d of the record's properties", n)
	}
	for _, c := range []string{"codec-1", "codec-2"} {
		n := r.count(`select count(*) from metric m join metric_series s on s.id = m.series_id join metric_type t on t.id = s.metric_type_id where s.component_id = $1 and t.name = 'count-twice'`, r.ids[c])
		t.Logf("%s keeps %d calculated samples", c, n)
	}
	// The hours the values were folded into, on both sides.
	r.day(8)
	_, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30)
	r.must(err)
	_, err = r.gw.CompactPropertyStateTrends(r.ctx, 1000, 30)
	r.must(err)
	for _, table := range []string{"metric_trend t join metric_series s on s.id = t.series_id join metric_type m on m.id = s.metric_type_id where m.name = 'participant-count' and s.component_id", "property_state_trend t join property_type p on p.id = t.property_type_id where p.name = 'power-state' and t.component_id"} {
		if a, b := r.count(`select count(*) from `+table+` = $1`, r.ids["codec-1"]), r.count(`select count(*) from `+table+` = $1`, r.ids["codec-2"]); a != 0 || b == 0 {
			t.Errorf("%.20s: codec-1 has %d hours and codec-2 %d, want none and some", table, a, b)
		}
	}
}

// The same with the hours folded while the wrong link stood.
func TestAWrongLinksFoldedHoursGoWithItsValues(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	r.says("codec-2", "serial-number", "SN1")
	r.proposed()
	r.approveOnly("two fit", "codec-1")
	fold := func() {
		t.Helper()
		storage.ExportWaitRecordValues(r.gw)
		_, err := r.gw.CompactMetricTrends(r.ctx, 1000, 30)
		r.must(err)
		_, err = r.gw.CompactPropertyStateTrends(r.ctx, 1000, 30)
		r.must(err)
	}
	r.day(9)
	fold()
	hours := func(c string) string {
		return fmt.Sprint(r.count(`select count(*) from metric_trend t join metric_series s on s.id = t.series_id where s.component_id = $1`, r.ids[c]), " ",
			r.count(`select count(*) from property_state_trend t join property_type p on p.id = t.property_type_id where p.name = 'power-state' and component_id = $1`, r.ids[c]))
	}
	was := hours("codec-1")
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	fold()
	if got := hours("codec-1"); got != "0 0" {
		t.Errorf("codec-1 keeps %s folded hours (it had %s), want none", got, was)
	}
	r.match()
	r.approveOnly("the right one", "")
	fold()
	if got := hours("codec-2"); got != was {
		t.Errorf("codec-2 has %s folded hours, want the %s codec-1 had", got, was)
	}
}

// A calc rule that folds days of a component's values keeps each closed hour.
// The hours a wrong link brought go with it, though its series change subject
// whole and no sample is carried.
func TestAWrongLinksValuesLeaveAFold(t *testing.T) {
	t.Parallel()
	r := newStartRig(t)
	_, err := r.gw.CreateMetricType(r.ctx, "", storage.MetricTypeSpec{Name: "count-sum", DataType: "float"})
	r.must(err)
	rule, err := r.gw.CreateCalcRule(r.ctx, "", storage.CalcRuleSpec{ComponentRead: all, Name: "sum", OwnerKind: rules.OwnerComponent,
		Inputs: []rules.CalcInput{{Alias: "n", Key: "participant-count", Lane: rules.LaneMetric, WindowExpr: "last_10d", Fold: "sum"}},
		Reduce: rules.CalcReduce{Expr: "n"}, OutputKey: "count-sum"}, all)
	r.must(err)
	for _, c := range []string{"codec-1", "codec-2"} {
		_, err := r.gw.BindCalcRuleUnfit(r.ctx, "component", rule.Name, storage.CalcRulePoint{Component: c}, storage.CalcRuleOverrides{})
		r.must(err)
	}
	r.hand("d2", "codec-1")
	r.hand("d3", "codec-2")
	var early []sent
	for i := range 96 {
		at := r.hour(float64(i)/24 + 0.001)
		early = append(early, sent{record: "d1", count: 100, at: at}, sent{record: "d2", count: 1, at: at}, sent{record: "d3", count: 2, at: at})
	}
	r.day(4)
	r.sends("cloud", early...)
	_, err = r.gw.CompactMetricTrends(r.ctx, 1000, 30)
	r.must(err)
	sum := func(component string) string {
		t.Helper()
		storage.ExportWaitRecordValues(r.gw)
		_, err := r.conn.Exec(r.ctx, `insert into component_calc_rule_pending (rule_id, component_id, eval_key) values ($1::uuid, $2::uuid, 'fleet') on conflict do nothing`, rule.ID, r.ids[component])
		r.must(err)
		_, err = r.gw.DrainCalcPending(r.ctx, 100)
		r.must(err)
		var v string
		r.must(r.conn.QueryRow(r.ctx, `select coalesce((select m.value::text from metric m join metric_series s on s.id = m.series_id join metric_type t on t.id = s.metric_type_id
			where s.component_id = $1 and t.name = 'count-sum' order by m.id desc limit 1), '')`, r.ids[component]).Scan(&v))
		return v
	}
	if a, b := sum("codec-1"), sum("codec-2"); a != "96" || b != "192" {
		t.Fatalf("before any link of d1 the sums are %s and %s, want 96 and 192", a, b)
	}
	if n := r.count(`select count(*) from component_calc_rule_fold_hour`); n == 0 {
		t.Fatal("no hour was kept: the test proves nothing")
	}
	link := func(component string) {
		t.Helper()
		_, err := r.conn.Exec(r.ctx, `update service_record set proposed_since = array[$1::timestamptz], candidate_ids = array[$2::uuid], outcome = 'matched', first_match = true where value = 'd1'`,
			r.day0, r.ids[component])
		r.must(err)
		r.hand("d1", component)
	}
	link("codec-1")
	if a := sum("codec-1"); a != "9696" {
		t.Errorf("the wrong link: codec-1's sum is %s, want 9696", a)
	}
	id := r.relationship("manages_relationship", "cloud", "d1")
	r.end("d1", "codec-1")
	r.must(r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()))
	if a := sum("codec-1"); a != "96" {
		t.Errorf("taken back: codec-1's sum is %s, want 96", a)
	}
	link("codec-2")
	if b := sum("codec-2"); b != "9792" {
		t.Errorf("the right link: codec-2's sum is %s, want 9792", b)
	}
}
