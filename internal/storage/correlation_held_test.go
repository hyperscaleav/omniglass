package storage_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A key a rule reads stays in the catalog while the rule is on, and while an open
// alarm goes by an earlier form of it: with the key gone the rule would link nothing
// and still show as on, and the open alarm would come apart (#4197).
func TestAKeyACorrelationRuleReadsCannotBeDeleted(t *testing.T) {
	t.Parallel()
	for name, k := range map[string]struct {
		add    func(r *causeRig) error
		remove func(r *causeRig, key string) error
		gone   error
	}{
		"property": {
			func(r *causeRig) error {
				_, err := r.conn.Exec(r.ctx, `insert into property_type (name, label, data_type) values ('own-key', 'Own key', 'string'), ('other-key', 'Other key', 'string')`)
				return err
			},
			func(r *causeRig, key string) error { return r.gw.DeletePropertyType(r.ctx, "", key) }, storage.ErrPropertyTypeNotFound},
		"metric": {
			func(r *causeRig) error {
				_, err := r.conn.Exec(r.ctx, `insert into metric_type (name, label, data_type) values ('own-key', 'Own key', 'float'), ('other-key', 'Other key', 'float')`)
				return err
			},
			func(r *causeRig, key string) error { return r.gw.DeleteMetricType(r.ctx, "", key) }, storage.ErrMetricTypeNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			r.cameras(t, map[string]float64{"c1": -1})
			if err := k.add(r); err != nil {
				t.Fatal(err)
			}
			r.own(t, powerRule(`!event.has["own-key"]`))
			strip, c1 := r.down(t, "strip-1"), r.down(t, "c1")
			refused := func(when, says string) {
				t.Helper()
				var held *storage.KeyReadByWhenError
				if err := k.remove(r, "own-key"); !errors.As(err, &held) || !strings.Contains(err.Error(), "camera-lost-power") || !strings.Contains(err.Error(), says) {
					t.Errorf("%s: %v, want a refusal that names the rule and says %q", when, err, says)
				}
			}
			// A rule that is off, or gone, cannot be switched off: the refusal says what to wait for.
			const waits = "about twenty minutes after"
			earlier := func(when string) {
				t.Helper()
				refused(when, waits)
				if err := k.remove(r, "own-key"); err != nil && strings.Contains(strings.ToLower(err.Error()), "switch") {
					t.Errorf("%s: %v, want no word of switching a rule off", when, err)
				}
			}
			refused("while the rule is on", "Switch the rule off")
			if err := k.remove(r, "other-key"); err != nil {
				t.Errorf("a key no rule reads: %v", err)
			}
			r.enable(t, "camera-lost-power", false)
			earlier("while an open alarm goes by the rule as it was")
			r.recheck(t)
			if got := r.root(t, c1); got != "strip-1" {
				t.Errorf("the open alarm is under %q, want strip-1 still", got)
			}
			if err := r.gw.DeleteCorrelationRule(r.ctx, "", "camera-lost-power", storage.CorrelationInclude{}, r.all); err != nil {
				t.Fatal(err)
			}
			earlier("while an open alarm goes by a rule that is gone")
			r.exec(t, `update alarm set cleared_at = now() where id in ('`+strip.ID+`', '`+c1.ID+`')`)
			r.cleanedUp(t, r.conn)
			if err := k.remove(r, "own-key"); err != nil {
				t.Errorf("with the rule off and the alarms cleared: %v", err)
			}
			if err := k.remove(r, "own-key"); !errors.Is(err, k.gone) {
				t.Errorf("deleted twice: %v, want it not found", err)
			}
		})
	}
}

// A rule that is gone holds a key it read only for the alarms it can still be asked
// about: not for any other alarm that opened in its time. The refusal says which.
func TestAKeyIsHeldOnlyForTheAlarmsThatGoByTheRule(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.exec(t, `insert into property_type (name, label, data_type) values ('own-key', 'Own key', 'string')`)
	r.own(t, powerRule(`!event.has["own-key"]`))
	strip, c1 := r.down(t, "strip-1"), r.down(t, "c1")
	lamp := r.wornLamp(t, "display-1")
	if err := r.gw.DeleteCorrelationRule(r.ctx, "", "camera-lost-power", storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
	r.exec(t, `update past_correlation_rule set replaced_at = '2026-01-02 03:04:05Z'`)
	err := r.gw.DeletePropertyType(r.ctx, "", "own-key")
	if err == nil || !strings.Contains(err.Error(), "camera-lost-power (alarms about "+powerRule("").Event[0].SampleKey+" from before 2026-01-02 03:04 UTC)") {
		t.Errorf("with one of its alarms open: %v, want a refusal that says which alarms hold it", err)
	}
	// Just after the change an alarm may still be opening under it, unseen.
	r.exec(t, `update alarm set cleared_at = now() where id in ('`+strip.ID+`', '`+c1.ID+`'); update past_correlation_rule set replaced_at = now()`)
	r.gw.ExportLookAtPastRulesAgain()
	r.sweep(t)
	var held *storage.KeyReadByWhenError
	if err := r.gw.DeletePropertyType(r.ctx, "", "own-key"); !errors.As(err, &held) {
		t.Errorf("a moment after the change: %v, want it refused still", err)
	}
	r.cleanedUp(t, r.conn)
	if err := r.gw.DeletePropertyType(r.ctx, "", "own-key"); err != nil {
		t.Errorf("with only a worn lamp's alarm open: %v", err)
	}
	if got := r.alarm(t, lamp.ComponentName, lamp.ID); got.ClearedAt != nil {
		t.Error("the lamp's alarm has cleared, so this proves nothing")
	}
}

// A change that takes in the open alarms leaves none that goes by the rule as it was, so
// a key it read can be deleted at once.
func TestAKeyIsFreeOnceTheOpenAlarmsAreIncluded(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.exec(t, `insert into property_type (name, label, data_type) values ('own-key', 'Own key', 'string')`)
	r.own(t, powerRule(`!event.has["own-key"]`))
	r.down(t, "strip-1")
	c1 := r.down(t, "c1")
	r.include(t, "camera-lost-power", false)
	if got := r.root(t, c1); got != "" {
		t.Errorf("the open alarm is under %q, want it on its own", got)
	}
	if err := r.gw.DeletePropertyType(r.ctx, "", "own-key"); err != nil {
		t.Errorf("after a change with the open alarms: %v", err)
	}
}

// The first rule ever to read a value is written while the value is being deleted. The
// delete waits for it, and is refused.
func TestADeleteOfAKeyWaitsForARuleBeingWritten(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.exec(t, `insert into property_type (name, label, data_type) values ('own-key', 'Own key', 'string')`)
	r.own(t, powerRule(""))
	r.exec(t, `delete from past_correlation_rule`)
	write, err := r.second(t).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = write.Rollback(r.ctx) }()
	// As a write to a rule does: the version first, then the rule.
	for _, sql := range []string{`update correlation_rule_version set version = version + 1`,
		`update correlation_rule set "when" = '!event.has["own-key"]' where name = 'camera-lost-power'`} {
		if _, err := write.Exec(r.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	deleted := make(chan error, 1)
	go func() { deleted <- r.gw.DeletePropertyType(r.ctx, "", "own-key") }()
	select {
	case err := <-deleted:
		t.Fatalf("the delete did not wait for the rule being written: %v", err)
	case <-time.After(time.Second):
	}
	if err := write.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	var held *storage.KeyReadByWhenError
	if err := <-deleted; !errors.As(err, &held) {
		t.Errorf("the delete says %v, want it refused", err)
	}
}

// An earlier form of a rule stays while a transaction from before the change is open,
// however long: an alarm may be opening under it there.
func TestAnEarlierFormWaitsForTheTransactionsOfItsTime(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.own(t, powerRule(""))
	strip := r.down(t, "strip-1")
	r.sweep(t)
	late, _ := r.lateBelow(t, "c1", strip)
	beside := r.second(t)
	if _, err := beside.Exec(r.ctx, `update alarm set cleared_at = now() where id = $1::uuid`, strip.ID); err != nil {
		t.Fatal(err)
	}
	off := false
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", "camera-lost-power", storage.CorrelationRulePatch{Enabled: &off}, storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
	kept := func() (n int) {
		t.Helper()
		if err := beside.QueryRow(r.ctx, `select count(*) from past_correlation_rule where rule_name = 'camera-lost-power'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Old enough to go by the clock, so only the open transaction can hold it.
	if _, err := beside.Exec(r.ctx, `update past_correlation_rule set replaced_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		r.gw.ExportLookAtPastRulesAgain()
		r.sweep(t)
	}
	if n := kept(); n != 1 {
		t.Errorf("%d earlier forms are kept while an alarm is still opening, want 1", n)
	}
	if err := late.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.cleanedUp(t, beside)
}

// The key such a form reads stays too: the alarm that is opening would come apart.
func TestAKeyWaitsForAnAlarmStillOpeningUnderAnEarlierForm(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.exec(t, `insert into property_type (name, label, data_type) values ('own-key', 'Own key', 'string')`)
	r.own(t, powerRule(`!event.has["own-key"]`))
	strip := r.down(t, "strip-1")
	r.sweep(t)
	r.lateBelow(t, "c1", strip)
	beside := r.second(t)
	if err := r.gw.DeleteCorrelationRule(r.ctx, "", "camera-lost-power", storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{`update alarm set cleared_at = now() where id = '` + strip.ID + `'`, `update past_correlation_rule set replaced_at = now() - interval '1 hour'`} {
		if _, err := beside.Exec(r.ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		r.gw.ExportLookAtPastRulesAgain()
		r.sweep(t)
	}
	var held *storage.KeyReadByWhenError
	if err := r.gw.DeletePropertyType(r.ctx, "", "own-key"); !errors.As(err, &held) {
		t.Errorf("with an alarm still opening: %v, want it refused", err)
	}
}

// An alarm that commits under a root long after a change took in the open alarms is asked
// once more, before the trace of the change goes: the change could not see it.
func TestAnAlarmThatCommitsLongAfterAChangeIsAskedAgain(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.own(t, powerRule(""))
	strip := r.down(t, "strip-1")
	r.sweep(t)
	tx, late := r.lateBelow(t, "c1", strip)
	if _, err := tx.Exec(r.ctx, `update alarm set correlation_version = (select correlation_version from alarm where id = $1::uuid) where id = $2::uuid`, strip.ID, late.ID); err != nil {
		t.Fatal(err)
	}
	r.include(t, "camera-lost-power", false)
	beside := r.second(t)
	// Every ask by the clock is over.
	if _, err := beside.Exec(r.ctx, `update past_correlation_rule set replaced_at = replaced_at - interval '1 minute', asked = 4`); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if err := tx.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	if got := r.root(t, late); got != "strip-1" {
		t.Fatalf("it is under %q before the last look, so this proves nothing", got)
	}
	r.cleanedUp(t, r.conn)
	for range 3 {
		r.sweep(t)
	}
	if got := r.root(t, late); got != "" {
		t.Errorf("it is under %q, want it on its own: the rule was switched off for the open alarms too", got)
	}
}

// The same for a transaction that began after the change did, and before it was
// committed: it still reads the rule as it was.
func TestAnEarlierFormWaitsForATransactionThatBeganBesideTheChange(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"c1": -1})
	r.own(t, powerRule(""))
	strip := r.down(t, "strip-1")
	r.sweep(t)
	change, err := r.second(t).Begin(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = change.Rollback(r.ctx) }()
	if _, err := change.Exec(r.ctx, `insert into past_correlation_rule (rule_id, rule_name, event_sample_key, related_sample_key, related_alarm_effect, side, protocols, same_port, time_limit, "when", rule_official, since, until, replaced_at)
		select id, 'beside', event_sample_key, related_sample_key, related_alarm_effect, side, protocols, same_port, time_limit, "when", official, 0, 1, now() - interval '1 hour' from correlation_rule where name = 'camera-lost-power'`); err != nil {
		t.Fatal(err)
	}
	late, _ := r.lateBelow(t, "c1", strip)
	if err := change.Commit(r.ctx); err != nil {
		t.Fatal(err)
	}
	beside := r.second(t)
	for range 3 {
		r.gw.ExportLookAtPastRulesAgain()
		r.sweep(t)
	}
	var kept int
	if err := beside.QueryRow(r.ctx, `select count(*) from past_correlation_rule where rule_name = 'beside'`).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("%d forms are kept (%v) while an alarm is still opening, want 1", kept, err)
	}
	if err := late.Rollback(r.ctx); err != nil {
		t.Fatal(err)
	}
	r.cleanedUp(t, beside)
}

// cleanedUp sweeps until no earlier form of a rule is kept, each being old enough. The
// tests share one database server, and a transaction open in another test holds them.
func (r *causeRig) cleanedUp(t *testing.T, q *pgx.Conn) {
	t.Helper()
	if _, err := q.Exec(r.ctx, `update past_correlation_rule set replaced_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	kept := 0
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		r.gw.ExportLookAtPastRulesAgain()
		r.sweep(t)
		if err := q.QueryRow(r.ctx, `select count(*) from past_correlation_rule`).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		if kept == 0 {
			return
		}
	}
	t.Errorf("%d earlier forms of rules are still kept, want none", kept)
}

// A preview reads the connections above the closed alarms' components, and with a rule
// about a port those of what is plugged into them. Those are all of them: checked
// against every connection there was, over a random fleet with loops. The rest of the
// fleet is not read.
func TestAPreviewReadsTheConnectionsInReach(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	const n = 60
	r.exec(t, fmt.Sprintf(`select setseed(0.4);
		insert into component (name, product_id) select 'reach-' || i, (select product_id from component where name = 'switch-1') from generate_series(1, %[1]d) i;
		insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, "by", from_port, to_port, created_at, ended_at)
			select a.id, b.id, 'power-cord', 'power-cord', false, 'hand', 'p' || i, 'q' || i, now() - interval '20 days', case i %% 4 when 0 then now() - interval '1 day' when 1 then now() - interval '15 days' end
			from (select i, 1 + floor(random() * %[1]d)::int as x, 1 + floor(random() * %[1]d)::int as y from generate_series(1, 90) i) g
			join component a on a.name = 'reach-' || x join component b on b.name = 'reach-' || y where x <> y;
		insert into connection_relationship_protocol (connection_id, protocol, direction, provider)
			select id, 'ac_power', 'forward', (array['from', 'to', 'none'])[1 + floor(random() * 3)::int] from connection_relationship where from_port like 'p%%' and to_port like 'q%%'`, n))
	from := time.Now().Add(-10 * 24 * time.Hour)
	all := map[string][2]string{}
	rows, err := r.conn.Query(r.ctx, `select format('%s under %s by %s, port "%s" to "%s", ended %s', dep, up, protocol, port, dep_port, ended), dep, up from (
		select distinct case p.provider when 'from' then c.to_component_id else c.from_component_id end::text as dep, case p.provider when 'from' then c.from_component_id else c.to_component_id end::text as up, p.protocol,
			coalesce(case p.provider when 'from' then c.from_port else c.to_port end, '') as port, coalesce(case p.provider when 'from' then c.to_port else c.from_port end, '') as dep_port, (c.ended_at is not null)::text as ended
		from connection_relationship c join connection_relationship_protocol p on p.connection_id = c.id where p.provider <> 'none' and (c.ended_at is null or c.ended_at > $1)
		union select d.component_id::text, d.upstream_id::text, 'host', '', '', 'false' from component_dependency d) x`, from)
	if err != nil {
		t.Fatal(err)
	}
	var text, dep, up string
	if _, err := pgx.ForEachRow(rows, []any{&text, &dep, &up}, func() error { all[text] = [2]string{dep, up}; return nil }); err != nil {
		t.Fatal(err)
	}
	var of []string
	if err := r.conn.QueryRow(r.ctx, `select array_agg(id::text) from component where name in ('reach-1', 'reach-2', 'reach-3', 'reach-4')`).Scan(&of); err != nil {
		t.Fatal(err)
	}
	for _, ports := range []bool{false, true} {
		reach := map[string]bool{}
		for _, id := range of {
			reach[id] = true
		}
		if ports {
			for _, e := range all {
				if slices.Contains(of, e[1]) {
					reach[e[0]] = true
				}
			}
		}
		for size := -1; size != len(reach); {
			size = len(reach)
			for _, e := range all {
				if reach[e[0]] {
					reach[e[1]] = true
				}
			}
		}
		var want []string
		for text, e := range all {
			if reach[e[0]] {
				want = append(want, text)
			}
		}
		got, err := r.gw.ExportPastEdges(r.ctx, from, of, ports, r.all)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) || len(got) == 0 || len(got) == len(all) {
			t.Errorf("with ports %t it reads %d connections, want the %d in reach of %d", ports, len(got), len(want), len(all))
		}
	}
}

// The database gives a preview only what its reader may open: no alarm, connection or
// component of the rest is read and then dropped.
func TestAPreviewReadsOnlyWhatItsReaderMayOpen(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.cameras(t, map[string]float64{"mine": -1, "hidden": -1})
	r.own(t, powerRule(""))
	mine := r.down(t, "mine")
	strip := r.down(t, "strip-1")
	r.down(t, "hidden")
	of := []string{r.comps["mine"], r.comps["hidden"]}
	for name, c := range map[string]struct {
		read  []string
		adopt []string
		edges int
	}{
		"one component":             {[]string{"mine"}, []string{mine.ID}, 0},
		"it and what it depends on": {[]string{"mine", "strip-1"}, []string{mine.ID, strip.ID}, 1},
		"nothing":                   {nil, nil, 0},
	} {
		read := scope.Set{IDs: []string{}}
		var want []string
		for _, comp := range c.read {
			read.IDs, want = append(read.IDs, r.comps[comp]), append(want, r.comps[comp])
		}
		got, adopt, err := r.gw.ExportOpenWorld(r.ctx, read)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: it reads the components %v, want %v", name, got, want)
		}
		for _, id := range adopt {
			if !slices.Contains(c.adopt, id) {
				t.Errorf("%s: it reads alarm %s, which they may not open", name, id)
			}
		}
		edges, err := r.gw.ExportPastEdges(r.ctx, time.Now().Add(-time.Hour), of, true, read)
		if err != nil || len(edges) != c.edges {
			t.Errorf("%s: for closed alarms it reads the connections %v (%v), want %d", name, edges, err, c.edges)
		}
	}
	if got, _, err := r.gw.ExportOpenWorld(r.ctx, r.all); err != nil || !slices.Contains(got, r.comps["hidden"]) {
		t.Errorf("a reader of everything reads %v (%v), want the hidden camera too", got, err)
	}
}
