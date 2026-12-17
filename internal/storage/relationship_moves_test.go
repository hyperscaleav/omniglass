package storage_test

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// What a relationship write changes beside its own row (#3634): the rules
// that read which instances are in use, and the alarms that were quiet under
// the upstream.

// portRig is the correlation fixture with the shipped port rule's alarms on
// switch-1 read and its sustain passed by hand.
type portRig struct {
	*corrFixture
	conn *pgx.Conn
}

func newPortRig(t *testing.T) *portRig {
	t.Helper()
	f := newCorrFixture(t)
	return &portRig{f, connectDSN(t, f.dsn)}
}

func (r *portRig) link(t *testing.T, port, value string) {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "switch-1",
		Key: storage.PortLinkKey, Instance: port, Value: value, TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
}

func (r *portRig) elapse(t *testing.T) {
	t.Helper()
	mustExec(t, r.conn, `update component_event_rule_state set since = since - interval '20 seconds'`)
	if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// open is switch-1's open port alarms, each as its port and id.
func (r *portRig) open(t *testing.T) map[string]string {
	t.Helper()
	as, err := r.gw.ListAlarms(r.ctx, "switch-1", storage.AlarmFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, a := range as {
		if a.RaisedByRule != nil && *a.RaisedByRule == storage.PortLinkRule {
			out[a.Instance()] = a.ID
		}
	}
	return out
}

func (r *portRig) purge(t *testing.T, id string) {
	t.Helper()
	if err := r.gw.PurgeRelationship(r.ctx, "", id, allRelScopes()); err != nil {
		t.Fatal(err)
	}
}

// Port 3 is not outlet 3: the port rule reads the instances a connection is
// on, so one of any other type on the same instance raises nothing.
func TestAPortRuleReadsConnectionsOnly(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	for _, ty := range []string{"power", "host", "signal"} {
		relate(t, r.gw, ty, "speaker-1", "switch-1", "ge2")
	}
	r.link(t, "ge2", "down")
	r.elapse(t)
	if got := r.open(t); len(got) != 0 {
		t.Fatalf("ge2 down with a power, a host and a signal relationship on it raised %v, want nothing", got)
	}
	relate(t, r.gw, "connection", "speaker-1", "switch-1", "ge2")
	r.elapse(t)
	if got := r.open(t); len(got) != 1 || got["ge2"] == "" {
		t.Errorf("ge2 down with a connection on it raised %v, want one alarm about ge2", got)
	}
}

// Each list holds the instances of its own type, so a rule on an outlet can
// read which outlets power something as the port rule reads the ports.
func TestARuleReadsTheInstancesOfEachType(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	for ty, instance := range map[string]string{"power": "2", "connection": "ge2", "host": "slot-1", "signal": "out-1"} {
		relate(t, r.gw, ty, "speaker-1", "switch-1", instance)
		if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{Name: "in-use-" + ty, SampleKey: storage.PortLinkKey, FireEventType: "rule-fired", Severity: "warning",
			Fire: rules.Criteria{Expr: "instance in component.relationship_instances." + ty}}, r.all); err != nil {
			t.Fatal(err)
		}
		bindEverywhere(t, r.gw, "in-use-"+ty)
	}
	for _, instance := range []string{"2", "ge2", "slot-1", "out-1", "free"} {
		r.link(t, instance, "up")
	}
	got := snapshotRows(t, r.conn, `select r.name || ' ' || f.instance from component_event_rule_firing f join component_event_rule r on r.id = f.rule_id
		where r.name like 'in-use-%' order by 1`, true)
	want := []string{"in-use-connection ge2", "in-use-host slot-1", "in-use-power 2", "in-use-signal out-1"}
	if !slices.Equal(got, want) {
		t.Errorf("firing = %v, want %v", got, want)
	}
}

// The binding has one list for each type one component relies on another by,
// under the type's own name.
func TestTheInstanceListsAreTheTypesOfTheCatalog(t *testing.T) {
	t.Parallel()
	var lists, types []string
	for i, rt := 0, reflect.TypeOf(rules.RelationshipInstances{}); i < rt.NumField(); i++ {
		lists = append(lists, rt.Field(i).Tag.Get("expr"))
	}
	for _, ty := range relationship.Catalog() {
		if ty.Name != relationship.TypeObservation && ty.Name != relationship.TypeManagement {
			types = append(types, ty.Name)
		}
	}
	slices.Sort(lists)
	slices.Sort(types)
	if !slices.Equal(lists, types) {
		t.Errorf("the lists are %v, want one for each of %v", lists, types)
	}
}

// Making a connection by approving a proposal, and moving one to another port
// the same way, evaluate the port rule as a write by hand does. A purge of one
// that had ended changes nothing.
func TestAnApprovedConnectionEvaluatesThePortRule(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	r.link(t, "ge2", "down")
	r.link(t, "ge3", "down")
	propose := func(port string) string {
		t.Helper()
		var id string
		if err := r.conn.QueryRow(r.ctx, `insert into relationship_proposal (relationship_type, upstream_component_id, upstream_instance, downstream_component_id, source, evidence)
			select 'connection', u.id, $1, d.id, 'switch-tables', '[]' from component u, component d where u.name = 'switch-1' and d.name = 'speaker-1' returning id::text`, port).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	approve := func(port string) *storage.ApprovalDone {
		t.Helper()
		out := r.gw.DecideApprovals(r.ctx, "", storage.ApprovalApprove, []string{propose(port)}, inboxOf(scope.Set{All: true}))[0]
		if out.Err != nil {
			t.Fatal(out.Err)
		}
		return out.Done
	}
	approve("ge2")
	r.elapse(t)
	if got := r.open(t); len(got) != 1 || got["ge2"] == "" {
		t.Fatalf("after approving speaker-1 on ge2, port alarms = %v, want one about ge2", got)
	}
	moved := approve("ge3")
	r.elapse(t)
	if got := r.open(t); len(got) != 1 || got["ge3"] == "" {
		t.Fatalf("after approving the move to ge3, port alarms = %v, want one about ge3", got)
	}
	before := r.open(t)
	r.purge(t, moved.Ended.ID)
	if got := r.open(t); got["ge3"] != before["ge3"] || len(got) != 1 {
		t.Errorf("after the purge, port alarms = %v, want %v", got, before)
	}
}

// The owner skip passes over a reading that says what the last one said. A
// port's link stands at down while what is plugged into it changes, so the
// write makes the next reading count.
func TestARelationshipWriteIsNotPassedOverAsUnchanged(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	for range 3 {
		r.link(t, "ge2", "down")
	}
	rel := relate(t, r.gw, "connection", "speaker-1", "switch-1", "ge2")
	r.link(t, "ge2", "down")
	r.elapse(t)
	first := r.open(t)["ge2"]
	if first == "" {
		t.Fatal("ge2 raised nothing once speaker-1 was plugged into it")
	}
	if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
		t.Fatal(err)
	}
	r.link(t, "ge2", "down")
	if got := r.open(t); len(got) != 0 {
		t.Errorf("after the connection ended and ge2 read down again, %v stay open", got)
	}
}

// The trigger asks again about a quiet alarm on the downstream when a live
// relationship is made, ended, made live again, moved or removed. A purge of
// one that had ended asks nothing: its end did.
func TestEachRelationshipTypeMarksItsDownstreamForARecheck(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	marks := func() []string {
		t.Helper()
		out := snapshotRows(t, r.conn, `select c.name from alarm_root_recheck_due d join component c on c.id = d.component_id order by d.ctid`, true)
		mustExec(t, r.conn, `delete from alarm_root_recheck_due`)
		return out
	}
	for _, ty := range []string{"power", "connection", "host", "signal"} {
		marks()
		rel := relate(t, r.gw, ty, "speaker-1", "switch-1", "1")
		table := ty + "_relationship"
		expect := func(what string, want ...string) {
			t.Helper()
			if got := marks(); !slices.Equal(got, want) {
				t.Errorf("%s: %s marked %v, want %v", ty, what, got, want)
			}
		}
		expect("making one", "speaker-1")
		mustExec(t, r.conn, `update `+table+` set upstream_instance = '2' where id = $1`, rel.ID)
		expect("a changed instance", "speaker-1")
		mustExec(t, r.conn, `update `+table+` set created_at = created_at where id = $1`, rel.ID)
		expect("a write that moves nothing")
		if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
			t.Fatal(err)
		}
		expect("ending it", "speaker-1")
		mustExec(t, r.conn, `update `+table+` set ended_at = null where id = $1`, rel.ID)
		expect("clearing its end", "speaker-1")
		if err := r.gw.EndRelationship(r.ctx, "", rel.ID, allRelScopes()); err != nil {
			t.Fatal(err)
		}
		marks()
		r.purge(t, rel.ID)
		expect("purging one that had ended")
		live := relate(t, r.gw, ty, "speaker-1", "switch-1", "1")
		marks()
		mustExec(t, r.conn, `delete from `+table+` where id = $1`, live.ID)
		expect("removing a live one", "speaker-1")
	}
}

// ruleInstancesVersion is the migration that gives stored rules the new name
// of the list of ports in use.
const ruleInstancesVersion = "20261217200000"

// Every stored expression that names the old list of ports reads the new one
// after the upgrade, the rule's own and a binding's, however it was written.
// What the port rule held stays as it was: the firing, the alarm and a streak
// in progress keep their ids and times, the next boot finds the shipped rule
// as it ships, and the alarm clears when the port is back up.
func TestStoredRulesReadTheInstancesByTheirNewName(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	relate(t, r.gw, "connection", "speaker-1", "switch-1", "ge2")
	relate(t, r.gw, "connection", "display-1", "switch-1", "ge3")
	r.link(t, "ge2", "down")
	r.elapse(t)
	r.link(t, "ge3", "down") // its streak is still running
	alarm := r.open(t)["ge2"]
	if alarm == "" {
		t.Fatal("ge2 raised nothing")
	}
	held := func() []string {
		t.Helper()
		return snapshotRows(t, r.conn, `select 'alarm ' || id::text || ' ' || raised_at::text || ' ' || (cleared_at is null)::text from alarm where raised_by_rule_id is not null
			union all select 'firing ' || to_jsonb(f)::text from component_event_rule_firing f
			union all select 'streak ' || to_jsonb(s)::text from component_event_rule_state s order by 1`, true)
	}
	before := held()
	if len(before) < 3 {
		t.Fatalf("held %v, want an alarm, a firing and a streak", before)
	}

	if err := migrate.RollbackBelow(r.dsn, ruleInstancesVersion); err != nil {
		t.Fatal(err)
	}
	criteria := func(name string) string {
		t.Helper()
		return snapshotRows(t, r.conn, `select fire_criteria->>'expr' || ' | ' || coalesce(clear_criteria->>'expr', '') from component_event_rule where name = '`+name+`'`, true)[0]
	}
	old := `value == "down" && instance in component.dependent_ports | value == "up" || !(instance in component.dependent_ports)`
	if got := criteria(storage.PortLinkRule); got != old {
		t.Fatalf("the shipped rule after the rollback = %s, want the text it had, %s", got, old)
	}
	stored := map[string][2]string{
		"op-plain":   {`len(component.dependent_ports) > 2`, `len(component.relationship_instances.connection) > 2`},
		"op-chain":   {`instance in component?.dependent_ports`, `instance in component?.relationship_instances?.connection`},
		"op-index":   {`instance in component["dependent_ports"]`, `instance in component.relationship_instances.connection`},
		"op-let":     {`let c = component; instance in c.dependent_ports`, `let c = component; instance in c.relationship_instances.connection`},
		"op-text":    {`value == "dependent_ports"`, `value == "dependent_ports"`},
		"op-longer":  {`value == "x.dependent_ports_old"`, `value == "x.dependent_ports_old"`},
		"op-nothing": {`value == "down"`, `value == "down"`},
	}
	for name, c := range stored {
		mustExec(t, r.conn, `insert into component_event_rule (name, sample_key, sample_lane, fire_criteria, fire_event_type_id, enabled)
			values ($1, 'link-state', 'property', jsonb_build_object('expr', $2::text), (select id from event_type where name = 'rule-fired'), false)`, name, c[0])
		mustExec(t, r.conn, `insert into component_event_rule_binding (rule_id, component_id, fire_criteria, clear_criteria)
			select r.id, c.id, r.fire_criteria, r.fire_criteria from component_event_rule r, component c where r.name = $1 and c.name = 'switch-1'`, name)
	}

	if err := migrate.Run(r.dsn); err != nil {
		t.Fatal(err)
	}
	if got := held(); !slices.Equal(got, before) {
		t.Errorf("after the upgrade the rules hold\n%v\nwant\n%v", got, before)
	}
	for name, c := range stored {
		if got := criteria(name); got != c[1]+" | " {
			t.Errorf("%s reads %s, want %s", name, got, c[1])
		}
		if got := snapshotRows(t, r.conn, `select b.fire_criteria->>'expr' || (b.fire_criteria = b.clear_criteria)::text from component_event_rule_binding b
			join component_event_rule r on r.id = b.rule_id where r.name = '`+name+`'`, true)[0]; got != c[1]+"true" {
			t.Errorf("%s's binding reads %s, want %s", name, got, c[1])
		}
	}
	want := `value == "down" && instance in component.relationship_instances.connection | value == "up" || !(instance in component.relationship_instances.connection)`
	if got := criteria(storage.PortLinkRule); got != want {
		t.Errorf("the shipped rule = %s, want %s", got, want)
	}
	version := `select version::text || updated_at::text from component_event_rule where name = '` + storage.PortLinkRule + `'`
	at := snapshotRows(t, r.conn, version, true)
	if err := seed.Run(r.ctx, r.gw); err != nil {
		t.Fatal(err)
	}
	if got := snapshotRows(t, r.conn, version, true); !slices.Equal(got, at) {
		t.Errorf("the boot seed wrote the shipped rule again: %v, want %v", got, at)
	}
	if got := held(); !slices.Equal(got, before) {
		t.Errorf("after the next boot the rules hold\n%v\nwant\n%v", got, before)
	}
	if got := r.open(t)["ge2"]; got != alarm {
		t.Errorf("ge2's alarm = %s, want %s still open", got, alarm)
	}
	r.elapse(t)
	if got := r.open(t); got["ge3"] == "" {
		t.Errorf("ge3's streak did not go on to raise its alarm: %v", got)
	}
	r.link(t, "ge2", "up")
	if got := r.open(t); got["ge2"] != "" {
		t.Errorf("ge2 is up and its alarm stays open: %v", got)
	}
}
