package storage_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/rules"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// history lands what an outlet drew and what a display said, hours ago.
func (r *drawRig) drew(t *testing.T, pdu, outlet string, amps, hours float64) {
	t.Helper()
	if err := insertMetrics(r.ctx, r.gw, []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: pdu,
		Key: "outlet-current", Instance: outlet, Value: amps, TS: hoursAgo(hours)}}); err != nil {
		t.Fatal(err)
	}
}

func (r *drawRig) was(t *testing.T, comp, state string, hours float64) {
	t.Helper()
	if err := insertProperties(r.ctx, r.gw, []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: comp,
		Key: "power-state", Value: state, TS: hoursAgo(hours)}}); err != nil {
		t.Fatal(err)
	}
}

func hoursAgo(h float64) time.Time {
	return time.Now().UTC().Add(-time.Duration(h * float64(time.Hour)))
}

// previewed is a preview in one line: each transition and how many hours ago it
// was, then what is in force and what is not known.
func previewed(p *storage.RulePreview) string {
	var out []string
	for _, e := range p.Transitions {
		out = append(out, fmt.Sprintf("%s %s %.0fh", e.ComponentName, e.Kind, time.Since(e.At).Hours()))
	}
	for _, s := range p.InForce {
		out = append(out, s.ComponentName+" in force")
	}
	for _, s := range p.StateUnknown {
		out = append(out, s.ComponentName+" unknown")
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// A preview follows the value the rule reads through the relationship, so a
// display that said "on" three weeks ago and nothing since still shows when its
// outlet stopped drawing.
func TestAPreviewFollowsTheOutletsValue(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "server-1", "4")
	r.was(t, "display-1", "on", 21*24)
	r.was(t, "display-2", "on", 30)
	r.was(t, "decoder-1", "on", 30) // no outlet powers it
	r.drew(t, "server-1", "3", 1.2, 30)
	r.drew(t, "server-1", "3", 0.1, 4)
	r.drew(t, "server-1", "3", 1.1, 2)
	r.drew(t, "server-1", "4", 0.1, 30)
	const want = "display-1 clear 2h, display-1 fire 4h, display-2 in force"
	candidate := storage.RulePreviewSpec{SampleKey: "power-state", Fire: rules.Criteria{Expr: drawFire}, VariableRead: r.all}
	p, err := r.gw.PreviewEventRule(r.ctx, candidate, r.all)
	if err != nil {
		t.Fatal(err)
	}
	if got := previewed(p); got != want || p.OwnersJudged != 3 {
		t.Errorf("a new rule's preview: %q on %d components, want %q on 3", got, p.OwnersJudged, want)
	}
	saved, err := r.gw.GetEventRule(r.ctx, drawsNothing, r.all)
	if err != nil {
		t.Fatal(err)
	}
	candidate.RuleID = saved.ID
	if p, err = r.gw.PreviewEventRule(r.ctx, candidate, r.all); err != nil {
		t.Fatal(err)
	}
	if got := previewed(p); got != want {
		t.Errorf("the saved rule's preview: %q, want %q", got, want)
	}
	candidate.Fire.Expr = `upstream.power["outlet-curent"] < 0.2`
	if _, err = r.gw.PreviewEventRule(r.ctx, candidate, r.all); err == nil || !strings.Contains(err.Error(), "outlet-curent") {
		t.Errorf("a preview reading a misspelled key = %v, want it refused", err)
	}
}

// What a preview says of a display shows what its outlet drew, so a display
// whose PDU the caller may not read is left out of it.
func TestAPreviewLeavesOutAnUpstreamItsCallerMayNotRead(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	relate(t, r.gw, "power", "display-2", "amp-1", "3")
	r.was(t, "display-1", "on", 30)
	r.was(t, "display-2", "on", 30)
	r.drew(t, "server-1", "3", 0.1, 30)
	r.drew(t, "amp-1", "3", 0.1, 30)
	preview := func(fire string, read scope.Set) string {
		t.Helper()
		p, err := r.gw.PreviewEventRule(r.ctx, storage.RulePreviewSpec{SampleKey: "power-state", Fire: rules.Criteria{Expr: fire}, VariableRead: r.all}, read)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%d: %s", p.OwnersTotal, previewed(p))
	}
	displays := scope.Set{IDs: []string{r.comps["display-1"], r.comps["display-2"]}}
	if got := preview(drawFire, displays); got != "0: " {
		t.Errorf("a caller who reads neither PDU sees %q, want nothing", got)
	}
	if got := preview(`value == "on"`, displays); got != "2: display-1 in force, display-2 in force" {
		t.Errorf("the same caller, a rule that reads no PDU: %q, want both displays", got)
	}
	if got := preview(drawFire, scope.Set{IDs: append(displays.IDs, r.comps["server-1"])}); got != "1: display-1 in force" {
		t.Errorf("a caller who reads display-1's PDU sees %q, want display-1 alone", got)
	}
}

// The alarm and its event carry the display's own value, never the one read
// through the relationship: someone who may read the display but not its PDU
// learns nothing of what the outlet drew from them.
func TestAnAlarmCarriesNoValueReadThroughARelationship(t *testing.T) {
	t.Parallel()
	r := newDrawRig(t)
	relate(t, r.gw, "power", "display-1", "server-1", "3")
	r.draws(t, "server-1", "3", 0.01)
	r.is(t, "display-1", "on")
	r.want(t, "display-1", true, "outlet 3 draws 0.01 A")
	var attrs string
	if err := r.conn.QueryRow(r.ctx, `select string_agg(e.attributes::text || ' ' || coalesce(e.message, ''), '; ') from event e
		where e.component_id = (select id from component where name = 'display-1') and e.source_rule = $1`, drawsNothing).Scan(&attrs); err != nil {
		t.Fatal(err)
	}
	if attrs == "" || strings.Contains(attrs, "0.01") || strings.Contains(attrs, "outlet") {
		t.Errorf("the rule's events say %q, want them to hold no value of the outlet", attrs)
	}
}
