package storage_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/connection"
	"github.com/hyperscaleav/omniglass/internal/correlate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The correlation rules (#4174, ADR-4174): what caused what is a row a person
// can read and switch off, and each grouped alarm names the row.

// strips gives display-1 a power strip for each name.
func (r *causeRig) strips(t *testing.T, names ...string) {
	t.Helper()
	for i, n := range names {
		c, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: n}, r.all, r.all, r.all, r.all, r.all)
		if err != nil {
			t.Fatal(err)
		}
		r.comps[n] = c.ID
		if _, err := storagetest.Connect(r.ctx, r.gw, "", "display-1", storagetest.Link{Upstream: n, Kind: connection.KindPowerCord, Port: string(rune('1' + i))}, r.all); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *causeRig) enable(t *testing.T, rule string, on bool) {
	t.Helper()
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", rule, storage.CorrelationRulePatch{Enabled: &on}, storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
}

// own writes a rule of an operator's and switches it on.
func (r *causeRig) own(t *testing.T, s storage.CorrelationRuleSpec) {
	t.Helper()
	made, err := r.gw.CreateCorrelationRule(r.ctx, "", s, r.all, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if made.Enabled {
		t.Errorf("the new rule %s is on, want it off until somebody switches it on", s.Name)
	}
	r.enable(t, s.Name, true)
}

// causedWhen says whether display-1's alarm is caused when it fails so long
// after its strip did.
func TestATimeLimitSaysHowLongAfterItsCauseAnAlarmMayCome(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		strips []string
		ago    time.Duration
		caused bool
	}{
		{"nine minutes after its only strip", []string{"pdu-1"}, 9 * time.Minute, true},
		{"eleven minutes after its only strip", []string{"pdu-1"}, 11 * time.Minute, false},
		{"thirty days after one strip of two", []string{"pdu-1", "pdu-2"}, 30 * 24 * time.Hour, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			r.strips(t, c.strips...)
			pdu := r.down(t, "pdu-1")
			r.sent(t)
			r.opened(t, pdu, c.ago)
			display := r.down(t, "display-1")
			got := r.alarm(t, "display-1", display.ID)
			told := r.sent(t)[display.ID] > 0
			if got.Caused() != c.caused || told == c.caused {
				t.Fatalf("the display's alarm: caused %v, people told %v, want caused %v and told %v", got.Caused(), told, c.caused, !c.caused)
			}
			if c.caused && (got.Cause == nil || got.Cause.AlarmID != pdu.ID || got.Cause.ComponentName != "pdu-1" || got.Cause.RuleName != "upstream-power-lost" ||
				got.Cause.ViaName != "pdu-1" || got.Cause.Protocol != "ac_power" || got.Cause.Port != "1") {
				t.Errorf("its cause = %+v, want pdu-1's alarm by upstream-power-lost over ac_power from port 1", got.Cause)
			}
			if !c.caused && got.Cause != nil {
				t.Errorf("an alarm that stands alone names the cause %+v", got.Cause)
			}
			if err := r.gw.SweepEventRules(r.ctx, time.Now()); err != nil {
				t.Fatal(err)
			}
			if again := r.alarm(t, "display-1", display.ID); again.Caused() != c.caused {
				t.Errorf("after a sweep caused = %v, want it as it was", again.Caused())
			}
		})
	}
}

// A strip that cannot be monitored says nothing when it dies. What fed it does,
// so the display names that, and the relationship is the display's own: to the
// strip.
func TestACausePassesThroughAStripWeCannotMonitor(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.strips(t, "pdu-1")
	if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: "ups-1"}, r.all, r.all, r.all, r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := storagetest.Connect(r.ctx, r.gw, "", "pdu-1", storagetest.Link{Upstream: "ups-1", Kind: connection.KindPowerCord, Port: "4"}, r.all); err != nil {
		t.Fatal(err)
	}
	ups := r.down(t, "ups-1")
	got := r.alarm(t, "display-1", r.down(t, "display-1").ID)
	if got.RootAlarmID != ups.ID || got.Cause == nil || got.Cause.AlarmID != ups.ID || got.Cause.ViaName != "pdu-1" {
		t.Errorf("the display's alarm = root %s cause %+v, want the UPS's %s through pdu-1", got.RootAlarmID, got.Cause, ups.ID)
	}
}

// In a chain each alarm names the one next to it as its cause, and the first as
// its root, whichever is noticed first.
func TestAChainNamesEachDirectCauseAndOneRoot(t *testing.T) {
	t.Parallel()
	for _, order := range [][]string{{"core-1", "switch-1", "display-1"}, {"display-1", "switch-1", "core-1"}, {"switch-1", "display-1", "core-1"}, {"display-1", "core-1", "switch-1"}} {
		r := newCauseRig(t)
		r.throughCore(t)
		id := map[string]string{}
		for _, c := range order {
			id[c] = r.down(t, c).ID
		}
		r.sweep(t)
		for comp, up := range map[string]string{"display-1": "switch-1", "switch-1": "core-1"} {
			got := r.alarm(t, comp, id[comp])
			if got.RootAlarmID != id["core-1"] || got.Cause == nil || got.Cause.AlarmID != id[up] || got.Cause.RuleName != "upstream-network-lost" {
				t.Errorf("noticed %v: %s = root %s cause %+v, want root core-1 caused by %s", order, comp, got.RootAlarmID, got.Cause, up)
			}
		}
	}
}

// Switched off, a shipped rule links nothing, on every server at once. The
// choice outlives a restart and an upgrade that ships new words for the rule.
// Nothing else of a shipped rule is the operator's.
func TestAShippedRuleSwitchedOffStaysOff(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	other, err := storage.NewPG(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	r.down(t, "switch-1")
	if got := r.root(t, r.down(t, "display-1")); got != "switch-1" {
		t.Fatalf("with the rule on the display is under %q, want switch-1", got)
	}
	off := false
	if _, err := other.UpdateCorrelationRule(r.ctx, "", "upstream-network-lost", storage.CorrelationRulePatch{Enabled: &off}, storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `update correlation_rule set label = 'Old words' where name = 'upstream-network-lost'`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(r.ctx, r.gw); err != nil {
		t.Fatal(err)
	}
	rule, err := r.gw.GetCorrelationRule(r.ctx, "upstream-network-lost")
	if err != nil {
		t.Fatal(err)
	}
	if rule.Enabled || rule.Label != "Upstream network lost" || !rule.Official {
		t.Errorf("after the upgrade = %+v, want it off with the shipped words", rule)
	}
	display := r.down(t, "display-2")
	if got := r.root(t, display); got != "" {
		t.Errorf("with the rule off a display is under %q, want it alone", got)
	}
	if r.sent(t)[display.ID] == 0 {
		t.Error("nobody was told of the display that stands alone")
	}
	r.enable(t, "upstream-network-lost", true)
	if got := r.root(t, r.down(t, "decoder-1")); got != "switch-1" {
		t.Errorf("with the rule on again the decoder is under %q, want switch-1", got)
	}
	label := "Mine"
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", "upstream-network-lost", storage.CorrelationRulePatch{Label: &label}, storage.CorrelationInclude{}, r.all); !errors.Is(err, storage.ErrCorrelationRuleOfficial) {
		t.Errorf("renaming a shipped rule = %v, want it refused", err)
	}
	if err := r.gw.DeleteCorrelationRule(r.ctx, "", "upstream-network-lost", storage.CorrelationInclude{}, r.all); !errors.Is(err, storage.ErrCorrelationRuleOfficial) {
		t.Errorf("deleting a shipped rule = %v, want it refused", err)
	}
}

// With every rule off nothing is linked and nothing breaks.
func TestWithNoRuleOnEveryAlarmStandsAlone(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	for _, n := range []string{"upstream-power-lost", "upstream-network-lost", "host-down", "switch-port-down", "source-down"} {
		r.enable(t, n, false)
	}
	r.down(t, "display-1")
	r.down(t, "switch-1")
	if got := r.root(t, r.down(t, "decoder-1")); got != "" {
		t.Errorf("the decoder is under %q, want it alone", got)
	}
	r.sweep(t)
}

// ownRule is a rule an operator may write: a stream lost for want of a network.
func ownRule() storage.CorrelationRuleSpec {
	return storage.CorrelationRuleSpec{Name: "not-a-shipped-rule", Event: []storage.CorrelationEvent{{SampleKey: correlate.SignalKey}},
		Related:      []storage.CorrelationRelated{{CorrelationEvent: storage.CorrelationEvent{SampleKey: correlate.ReachableKey}, AlarmEffect: "outage"}},
		Relationship: storage.CorrelationRelationship{Side: "upstream", Protocols: []string{"network"}},
		TimeLimit:    10 * time.Minute, Type: storage.CorrelationCausedBy}
}

// An operator's own rule links as a shipped one does. Deleted, it leaves the
// cause it gave and no longer names itself.
func TestAnOperatorsRuleLinksAlarms(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.down(t, "switch-1")
	if got := r.root(t, r.noSignal(t, "decoder-1")); got != "" {
		t.Fatalf("before the rule the decoder is under %q, want it alone", got)
	}
	r.own(t, ownRule())
	signal := r.noSignal(t, "display-1")
	got := r.alarm(t, "display-1", signal.ID)
	if got.RootComponentName != "switch-1" || got.Cause == nil || got.Cause.RuleName != "not-a-shipped-rule" || got.Cause.Protocol != "network" {
		t.Fatalf("the display's signal alarm = %+v, want it under switch-1 by not-a-shipped-rule", got)
	}
	if err := r.gw.DeleteCorrelationRule(r.ctx, "", "not-a-shipped-rule", storage.CorrelationInclude{}, r.all); err != nil {
		t.Fatal(err)
	}
	if got := r.alarm(t, "display-1", signal.ID); !got.Caused() || got.Cause == nil || got.Cause.ComponentName != "switch-1" || got.Cause.RuleName != "" {
		t.Errorf("after the delete = %+v cause %+v, want it still under switch-1 with no rule named", got, got.Cause)
	}
}

// What a rule may not say is refused with a message that says so, and one
// needs an all-scope grant.
func portRule(s *storage.CorrelationRuleSpec) {
	s.Event[0].SampleKey, s.Related[0].SampleKey, s.Related[0].Caused = "link-state", "endpoint-reachable", new(true)
	s.Event[0].SamePort = true
	s.Relationship = storage.CorrelationRelationship{Side: "downstream", Protocols: []string{"network"}}
}

func TestACorrelationRuleSaysOnlyWhatIsRead(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	for name, c := range map[string]struct {
		change func(*storage.CorrelationRuleSpec)
		says   string
	}{
		"an event type":           {func(s *storage.CorrelationRuleSpec) { s.Event[0] = storage.CorrelationEvent{EventType: "rule-fired"} }, "Use type related_to"},
		"a related event type":    {func(s *storage.CorrelationRuleSpec) { s.Related[0].EventType = "rule-fired" }, "Use type related_to"},
		"no event":                {func(s *storage.CorrelationRuleSpec) { s.Event[0].SampleKey = "" }, "event 1: name the sample_key"},
		"no related event":        {func(s *storage.CorrelationRuleSpec) { s.Related[0].SampleKey = "" }, "related_event 1: name the sample_key"},
		"caused":                  {func(s *storage.CorrelationRuleSpec) { s.Related[0].Caused = new(true) }, "caused is read with side downstream alone"},
		"not caused":              {func(s *storage.CorrelationRuleSpec) { s.Related[0].Caused = new(false) }, "caused false is not read"},
		"an unknown effect":       {func(s *storage.CorrelationRuleSpec) { s.Related[0].AlarmEffect = "bad" }, "is not outage or degraded"},
		"downstream, not caused":  {func(s *storage.CorrelationRuleSpec) { portRule(s); s.Related[0].Caused = nil }, "side downstream needs caused true"},
		"downstream, any port":    {func(s *storage.CorrelationRuleSpec) { portRule(s); s.Event[0].SamePort = false }, "side downstream needs same_port true"},
		"downstream, not a port":  {func(s *storage.CorrelationRuleSpec) { portRule(s); s.Event[0].SampleKey = "endpoint-reachable" }, "same_port needs an event about a port"},
		"an unknown side":         {func(s *storage.CorrelationRuleSpec) { s.Relationship.Side = "left" }, "is not upstream, downstream or same_system"},
		"no protocol":             {func(s *storage.CorrelationRuleSpec) { s.Relationship.Protocols = nil }, "name at least one protocol"},
		"an unknown protocol":     {func(s *storage.CorrelationRuleSpec) { s.Relationship.Protocols = []string{"path"} }, "is not one a connection carries"},
		"no type":                 {func(s *storage.CorrelationRuleSpec) { s.Type = "" }, "type: name one"},
		"same system":             {func(s *storage.CorrelationRuleSpec) { s.Relationship.Side = "same_system" }, "related_to"},
		"another type":            {func(s *storage.CorrelationRuleSpec) { s.Type = "prevents" }, `type: "prevents" is not a type`},
		"no time limit":           {func(s *storage.CorrelationRuleSpec) { s.TimeLimit = 0 }, "time_limit: name one from"},
		"too long a time limit":   {func(s *storage.CorrelationRuleSpec) { s.TimeLimit = 8 * 24 * time.Hour }, "time_limit: name one from"},
		"an unknown key":          {func(s *storage.CorrelationRuleSpec) { s.Event[0].SampleKey = "no-such-key" }, "is not a registered property or metric"},
		"same port, not a port's": {func(s *storage.CorrelationRuleSpec) { s.Related[0].SamePort = true }, "same_port needs a related_event about a port"},
	} {
		s := ownRule()
		c.change(&s)
		if _, err := r.gw.CreateCorrelationRule(r.ctx, "", s, r.all, r.all); !errors.Is(err, storage.ErrCorrelationRuleInvalid) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s = %v, want it refused with %q", name, err, c.says)
		}
	}
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", ownRule(), scope.Set{IDs: []string{r.comps["switch-1"]}}, r.all); !errors.Is(err, storage.ErrCorrelationRuleForbidden) {
		t.Errorf("a grant on one component = %v, want it refused", err)
	}
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", ownRule(), r.all, r.all); err != nil {
		t.Fatal(err)
	}
	if _, err := r.gw.CreateCorrelationRule(r.ctx, "", ownRule(), r.all, r.all); !errors.Is(err, storage.ErrCorrelationRuleExists) {
		t.Errorf("the same name again = %v, want it taken", err)
	}
	down := ownRule()
	down.Name = "own-port-rule"
	portRule(&down)
	if got, err := r.gw.CreateCorrelationRule(r.ctx, "", down, r.all, r.all); err != nil || got.Related[0].Caused == nil || !*got.Related[0].Caused || got.Relationship.Side != "downstream" {
		t.Errorf("a rule on side downstream = %+v, %v, want it kept as written", got, err)
	}
	none := time.Duration(0)
	if _, err := r.gw.UpdateCorrelationRule(r.ctx, "", "not-a-shipped-rule", storage.CorrelationRulePatch{TimeLimit: &none}, storage.CorrelationInclude{}, r.all); !errors.Is(err, storage.ErrCorrelationRuleInvalid) {
		t.Errorf("a patch to no time limit = %v, want it refused", err)
	}
}

// When the rules cannot be asked, in time or at all, the alarm still opens,
// stands alone, and people are told.
func TestAnAlarmTheRulesCannotBeAskedAboutStandsAloneAndIsTold(t *testing.T) {
	t.Parallel()
	for name, blocked := range map[string]func(t *testing.T, r *causeRig, do func()){
		"too slow": func(t *testing.T, r *causeRig, do func()) {
			tx, err := r.conn.Begin(r.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(r.ctx) }()
			if _, err := tx.Exec(r.ctx, `lock table correlation_rule_version in access exclusive mode`); err != nil {
				t.Fatal(err)
			}
			storage.ExportCorrelationWait(r.gw, 100*time.Millisecond)
			defer storage.ExportCorrelationWait(r.gw, 0)
			do()
		},
		"an error": func(t *testing.T, r *causeRig, do func()) {
			for _, sql := range []string{`alter table correlation_rule_version rename to gone`, `alter table gone rename to correlation_rule_version`} {
				if _, err := r.conn.Exec(r.ctx, sql); err != nil {
					t.Fatal(err)
				}
				if do != nil {
					do()
					do = nil
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			r.down(t, "switch-1")
			if got := r.root(t, r.down(t, "display-1")); got != "switch-1" {
				t.Fatalf("before = under %q, want switch-1", got)
			}
			r.sent(t)
			var alarm *storage.Alarm
			told := 0
			blocked(t, r, func() {
				alarm = r.down(t, "display-2")
				told = r.sent(t)[alarm.ID]
			})
			if alarm.Caused() || told == 0 {
				t.Errorf("the alarm is caused %v and was sent %d times, want it alone and told", alarm.Caused(), told)
			}
		})
	}
}

// A rule's time limit is between two events. A severity turned on opens an
// alarm for a rule that fired long ago, and it is evaluated by when that was.
func TestAnAlarmOpenedLateIsJudgedByWhenItsEventHappened(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name          string
		outage, fired time.Duration
		want          string
	}{
		{"the switch failed with it", 2 * time.Hour, 2*time.Hour - time.Minute, "switch-1"},
		{"the switch failed two hours later", 0, 2 * time.Hour, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			if _, err := r.gw.CreateEventRule(r.ctx, "", storage.EventRuleSpec{FireEventType: "rule-fired", Name: "gone", SampleKey: correlate.ReachableKey,
				Fire: criteria("eq", "down"), Clear: ptrCriteria(criteria("eq", "up"))}, r.all); err != nil {
				t.Fatal(err)
			}
			bindEverywhere(t, r.gw, "gone")
			readsReachable(t, r.ctx, r.gw, "display-1", "down")
			for _, sql := range []string{`update component_event_rule_firing set since = now() - make_interval(secs => $1)`, `update event set ts = now() - make_interval(secs => $1)`} {
				if _, err := r.conn.Exec(r.ctx, sql, c.fired.Seconds()); err != nil {
					t.Fatal(err)
				}
			}
			r.opened(t, r.down(t, "switch-1"), c.outage)
			high := "high"
			if _, err := r.gw.UpdateEventRule(r.ctx, "", "gone", storage.EventRulePatch{Severity: &high}, r.all); err != nil {
				t.Fatal(err)
			}
			if got := r.root(t, r.raisedBy(t, "display-1", "gone")); got != c.want {
				t.Errorf("the late alarm is under %q, want %q", got, c.want)
			}
		})
	}
}

// An alarm opening while its rule is being written never waits for that write
// and is never lost to it. It names a rule that is only being changed, and no
// rule when that one is being deleted. The write is held at its audit row.
func TestAnAlarmOpensWhileItsRuleIsWritten(t *testing.T) {
	t.Parallel()
	label := "Network gone"
	for name, c := range map[string]struct {
		write func(r *causeRig) error
		names string
	}{
		"deleted": {func(r *causeRig) error {
			return r.gw.DeleteCorrelationRule(r.ctx, "", "not-a-shipped-rule", storage.CorrelationInclude{}, r.all)
		}, ""},
		"changed": {func(r *causeRig) error {
			_, err := r.gw.UpdateCorrelationRule(r.ctx, "", "not-a-shipped-rule", storage.CorrelationRulePatch{Label: &label}, storage.CorrelationInclude{}, r.all)
			return err
		}, "not-a-shipped-rule"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newCauseRig(t)
			r.own(t, ownRule())
			r.down(t, "switch-1")
			hold, err := r.conn.Begin(r.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := hold.Exec(r.ctx, `lock table audit_log in exclusive mode`); err != nil {
				t.Fatal(err)
			}
			wrote := make(chan error, 1)
			go func() { wrote <- c.write(r) }()
			writer := 0
			for tries := 0; writer == 0; tries++ {
				if err := hold.QueryRow(r.ctx, `select coalesce(max(pid), 0) from pg_locks where relation = 'audit_log'::regclass and not granted
					and database = (select oid from pg_database where datname = current_database())`).Scan(&writer); err != nil || tries > 3000 {
					t.Fatalf("the write never reached its audit row: %v", err)
				}
				time.Sleep(10 * time.Millisecond)
			}
			// The locks say whether the alarm waits, not the clock. One that does is let go.
			watch, err := pgx.Connect(r.ctx, r.dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { watch.Close(context.Background()) })
			opened, waited := make(chan struct{}), make(chan bool, 1)
			go func() {
				for {
					select {
					case <-opened:
						waited <- false
						return
					case <-time.After(10 * time.Millisecond):
					}
					var behind bool
					if err := watch.QueryRow(r.ctx, `select exists (select 1 from pg_stat_activity where $1 = any(pg_blocking_pids(pid)))`, writer).Scan(&behind); err != nil || behind {
						_ = hold.Rollback(r.ctx)
						waited <- true
						return
					}
				}
			}()
			display := r.noSignal(t, "display-1")
			close(opened)
			if <-waited {
				t.Error("the alarm waited for the rule's write")
			} else if err := hold.Rollback(r.ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-wrote; err != nil {
				t.Errorf("the write = %v", err)
			}
			got := r.alarm(t, "display-1", display.ID)
			if got.RootComponentName != "switch-1" || got.Cause == nil || got.Cause.RuleName != c.names {
				t.Errorf("the alarm = %+v cause %+v, want it under switch-1 by rule %q", got, got.Cause, c.names)
			}
		})
	}
}

// Every alarm says why no rule links it, by the first thing that failed, from
// what the reader may open alone.
func TestAnAlarmSaysWhyNoRuleLinksIt(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	r.enable(t, "source-down", false)
	r.strips(t, "pdu-1")
	ask := func(comp, id string, read scope.Set) (*storage.Alarm, map[string]storage.CorrelationVerdict) {
		t.Helper()
		a, vs, err := r.gw.ExplainAlarm(r.ctx, r.comps[comp], id, read)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]storage.CorrelationVerdict{}
		for _, v := range vs {
			out[v.RuleName] = v
		}
		return a, out
	}
	failed := func(when string, vs map[string]storage.CorrelationVerdict, want map[string]correlate.Miss) {
		t.Helper()
		for rule, miss := range want {
			if vs[rule].Failed != miss {
				t.Errorf("%s: %s failed on %q, want %q", when, rule, vs[rule].Failed, miss)
			}
		}
	}
	display := r.down(t, "display-1")
	_, vs := ask("display-1", display.ID, r.all)
	failed("nothing above is down", vs, map[string]correlate.Miss{"upstream-power-lost": correlate.MissRelated, "upstream-network-lost": correlate.MissRelated, "host-down": correlate.MissRelationship, "switch-port-down": correlate.MissRelated, "source-down": correlate.MissOff})

	pdu := r.down(t, "pdu-1")
	if a, vs := ask("display-1", display.ID, r.all); !a.Caused() || a.Cause == nil || a.Cause.AlarmID != pdu.ID || len(vs) != 0 {
		t.Errorf("a caused alarm = %+v with %d verdicts, want its cause and none", a.Cause, len(vs))
	}

	other := r.down(t, "display-2")
	_, vs = ask("display-2", other.ID, r.all)
	failed("another display", vs, map[string]correlate.Miss{"upstream-network-lost": correlate.MissRelated})
	if v := vs["upstream-network-lost"]; v.UpstreamName != "switch-1" || v.Protocol != "network" || v.AlarmID != "" {
		t.Errorf("it looked along %+v, want the network from switch-1 and no alarm", v)
	}
	r.opened(t, other, time.Hour)
	sw := r.down(t, "switch-1")
	_, vs = ask("display-2", other.ID, r.all)
	failed("the switch failed an hour later", vs, map[string]correlate.Miss{"upstream-network-lost": correlate.MissTime})
	if v := vs["upstream-network-lost"]; v.AlarmID != sw.ID {
		t.Errorf("the alarm it found = %q, want the switch's %s", v.AlarmID, sw.ID)
	}
	// A reader who may open the display alone learns of no switch.
	_, vs = ask("display-2", other.ID, scope.Set{IDs: []string{r.comps["display-2"]}})
	failed("a reader of the display alone", vs, map[string]correlate.Miss{"upstream-network-lost": correlate.MissRelationship, "switch-port-down": correlate.MissRelationship})
	for _, v := range vs {
		if v.UpstreamID != "" || v.UpstreamName != "" || v.AlarmID != "" || v.Protocol != "" {
			t.Errorf("a reader of the display alone is told %+v", v)
		}
	}
	// The switch's own root opened too late for the display. A reader who may
	// not open that root is evaluated by the switch alone, and learns no time of it.
	r.opened(t, other, 8*time.Minute)
	r.opened(t, sw, 5*time.Minute)
	if _, err := r.conn.Exec(r.ctx, `update alarm set root_alarm_id = $2::uuid, cause_alarm_id = $2::uuid where id = $1::uuid`, sw.ID, pdu.ID); err != nil {
		t.Fatal(err)
	}
	r.opened(t, pdu, time.Minute)
	_, vs = ask("display-2", other.ID, r.all)
	failed("the switch's root opened too late", vs, map[string]correlate.Miss{"upstream-network-lost": correlate.MissTime})
	_, vs = ask("display-2", other.ID, scope.Set{IDs: []string{r.comps["display-2"], r.comps["switch-1"]}})
	failed("a reader who may not open the switch's root", vs, map[string]correlate.Miss{"upstream-network-lost": ""})
	hand := r.raise(t, "display-2", "high", "cracked panel")
	_, vs = ask("display-2", hand.ID, r.all)
	failed("raised by hand", vs, map[string]correlate.Miss{"upstream-network-lost": correlate.MissEvent})
	if _, _, err := r.gw.ExplainAlarm(r.ctx, r.comps["display-1"], other.ID, r.all); !errors.Is(err, storage.ErrAlarmNotFound) {
		t.Errorf("another component's alarm = %v, want not found", err)
	}
	if err := r.gw.ClearAlarm(r.ctx, "", "display-2", hand.ID); err != nil {
		t.Fatal(err)
	}
	if a, vs := ask("display-2", hand.ID, r.all); a.Active() || len(vs) != 0 {
		t.Errorf("a cleared alarm is evaluated again: %v", vs)
	}
}

// The upgrade gives an alarm grouped before it the rule, the cause and the
// relationship, and tells nobody again.
func TestTheUpgradeNamesTheRuleOfAGroupedAlarm(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	sw := r.down(t, "switch-1")
	display := r.down(t, "display-1")
	r.sent(t)
	if _, err := r.conn.Exec(r.ctx, `update alarm set cause_alarm_id = null, correlation_rule_id = null, cause_component_id = null, cause_protocol = null, cause_port = null`); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.Exec(r.ctx, `insert into alarm_root_recheck_due (component_id) values ($1::uuid)`, r.comps["display-1"]); err != nil {
		t.Fatal(err)
	}
	r.sweep(t)
	r.sweep(t)
	got := r.alarm(t, "display-1", display.ID)
	if got.RootAlarmID != sw.ID || got.Cause == nil || got.Cause.AlarmID != sw.ID || got.Cause.RuleName != "upstream-network-lost" || got.Cause.ViaName != "switch-1" {
		t.Errorf("after the upgrade = root %s cause %+v, want the switch's by upstream-network-lost", got.RootAlarmID, got.Cause)
	}
	if sent := r.sent(t); len(sent) != 0 {
		t.Errorf("the upgrade told people of %v", sent)
	}
}

// Every value a shipped rule names is one the platform ships, so no rule waits
// for an event that cannot come.
func TestEveryShippedCorrelationRuleNamesShippedValues(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	rules, err := r.gw.ListCorrelationRules(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, rule := range rules {
		names = append(names, rule.Name)
		for _, key := range []string{rule.Event[0].SampleKey, rule.Related[0].SampleKey} {
			var n int
			if err := r.conn.QueryRow(r.ctx, `select count(*) from property_type where namespace = 'builtin' and name = $1`, key).Scan(&n); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal(err)
			}
			if n != 1 {
				t.Errorf("%s names %s, which the platform does not ship", rule.Name, key)
			}
		}
	}
	if want := []string{"connected-component-down", "host-down", "outlet-off-battery-empty", "outlet-switched-off", "source-down", "switch-port-down", "upstream-network-lost", "upstream-power-lost"}; !slices.Equal(names, want) {
		t.Errorf("shipped rules = %v, want %v", names, want)
	}
}

// An outage that takes in open alarms writes no shared row lock (a multixact)
// for them. Locked inside the read's savepoint and written outside it, each
// row would need one, and a large outage takes in thousands.
func TestAnOutageTakesInAlarmsWithNoSharedRowLock(t *testing.T) {
	t.Parallel()
	r := newCauseRig(t)
	// A rule that reads a value saves it on each alarm as it is raised, in a
	// savepoint, which locks that alarm's row by itself. The shipped battery
	// rule is one (#4175), so it is off: this is about the alarms taken in.
	r.enable(t, "outlet-switched-off", false)
	r.enable(t, "outlet-off-battery-empty", false)
	r.dropPastRules(t)
	below := []*storage.Alarm{r.down(t, "display-1"), r.down(t, "decoder-1")}
	r.down(t, "switch-1")
	for _, a := range below {
		if got := r.root(t, a); got != "switch-1" {
			t.Fatalf("an alarm below the switch is under %q, want switch-1", got)
		}
	}
	if _, err := r.conn.Exec(r.ctx, `create extension pageinspect`); err != nil {
		t.Fatal(err)
	}
	var shared int
	// 0x1000 is HEAP_XMAX_IS_MULTI.
	if err := r.conn.QueryRow(r.ctx, `select count(*) from generate_series(0, pg_relation_size('alarm') / current_setting('block_size')::int - 1) p,
		heap_page_items(get_raw_page('alarm', p::int)) i where i.t_infomask & 4096 <> 0`).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	if shared != 0 {
		t.Errorf("%d versions of the alarms carry a shared row lock, want none", shared)
	}
}
