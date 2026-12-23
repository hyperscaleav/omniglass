package api_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// A link is not a way to command a device through a platform (#3889). Someone who
// may edit the platform, and command a spare component of their own, ends the
// platform's link to a display and links its record to the spare. That is
// refused, since they hold no command rights on the platform, so a reboot of the
// spare never reaches the display.
func TestALinkToASpareComponentIsNoWayToCommandAPlatformsDisplay(t *testing.T) {
	t.Parallel()
	r := newRoutedHTTP(t)
	f := r.relationshipE2E
	f.component("spare", f.display)
	f.ids["spare"] = entityID(t, f.c, f.owner, "/components", "spare")
	on := func(role, component string) grant {
		return grant{role: role, scopeKind: "component", scopeID: f.ids[component]}
	}
	editor := f.user("platform-editor", on("component-editor", "ucc-cloud"), on("operator", "spare"))
	f.c.do(editor, http.MethodDelete, "/relationships/"+r.rel.ID, nil, http.StatusNoContent)
	st, raw := f.c.send(editor, http.MethodPost, "/relationships", manageBody("ucc-cloud", "D-1", "spare"))
	if st != http.StatusForbidden || !strings.Contains(string(raw), "command:issue on the upstream component ucc-cloud") {
		t.Errorf("linking the platform's record to the spare = %d %s, want a 403 naming command:issue on the platform", st, raw)
	}
	var sent routedWire
	mustJSON(t, f.c.do(editor, http.MethodPost, "/components/spare/commands:issue", map[string]any{"command_type": "reboot"}, http.StatusOK), &sent)
	if sent.Via != nil {
		t.Errorf("the spare's reboot went through %+v, want its own", sent.Via)
	}
	pulled, err := r.pg.PendingOutpostCommands(f.ctx, "edge-cloud")
	if err != nil {
		t.Fatal(err)
	}
	if len(pulled) != 0 {
		t.Errorf("the platform's outpost pulled %+v, want nothing", pulled)
	}
}

// linkRightsOf are the four rights a link between two components takes, each as
// the role that gives it on one end.
var linkRightsOf = []struct{ role, component, end, permission string }{
	{"component-editor", "cloud", "upstream", "component:update"},
	{"component-commander", "cloud", "upstream", "command:issue"},
	{"component-editor", "panel-9", "downstream", "component:update"},
	{"component-commander", "panel-9", "downstream", "command:issue"},
}

// Making a link between two components, by hand or by approving a proposal,
// takes component:update and command:issue on both of them (#3889). Missing any
// one of the four is a 403 that says which and on what, and the proposal says it
// before anyone tries.
func TestALinkTakesEditAndCommandOnBothComponents(t *testing.T) {
	t.Parallel()
	f := newFirstMatchE2E(t)
	f.types(t, f.owner, "SN4")
	f.match(t)
	link := map[string]any{"type": "manages", "upstream": "cloud", "downstream_kind": "component", "downstream": "panel-9", "key": "ucc-device-id", "value": "d1"}
	but := func(name string, missing int) string {
		var gs []grant
		for i, r := range linkRightsOf {
			if i != missing {
				gs = append(gs, grant{role: r.role, scopeKind: "component", scopeID: f.ids[r.component]})
			}
		}
		return f.user(name, gs...)
	}
	for i, r := range linkRightsOf {
		who := but("lacks-"+r.end+"-"+strings.ReplaceAll(r.permission, ":", "-"), i)
		want := r.permission + " on the " + r.end + " component " + r.component
		st, raw := f.c.send(who, http.MethodPost, "/relationships", link)
		if st != http.StatusForbidden || !strings.Contains(string(raw), want) {
			t.Errorf("making it without %s = %d %s, want a 403 that says so", want, st, raw)
		}
		for _, o := range linkRightsOf {
			if other := o.permission + " on the " + o.end; o != r && strings.Contains(string(raw), other) {
				t.Errorf("without %s the refusal also names %s: %s", want, other, raw)
			}
		}
		waits := f.approvals(t, who).Approvals
		if len(waits) != 1 {
			t.Errorf("without %s, %+v waits, want the proposal", want, waits)
			continue
		}
		a := waits[0]
		if a.CanApprove || len(a.Missing) != 1 || a.Missing[0].End != r.end || a.Missing[0].Permission != r.permission || a.Missing[0].On.Name != r.component {
			t.Errorf("without %s the proposal says %+v (may approve: %v)", want, a.Missing, a.CanApprove)
		}
		if len(a.Permissions) != len(linkRightsOf) {
			t.Errorf("the proposal takes %+v, want the four rights", a.Permissions)
		}
		var res approvalResults
		mustJSON(t, f.c.do(who, http.MethodPost, "/approvals:approve", map[string]any{"items": []map[string]any{{"id": a.ID}}}, http.StatusOK), &res)
		if got := res.Results[0]; got.Outcome != "refused" || got.Status != http.StatusForbidden || !strings.Contains(got.Reason, want) {
			t.Errorf("approving it without %s = %+v, want a 403 that says so", want, got)
		}
	}
	if got := f.landsOn(t); got != "" {
		t.Fatalf("d1's values land on %s, want nowhere", got)
	}
	all := but("holds-all-four", -1)
	a := f.approvals(t, all).Approvals
	if len(a) != 1 || !a[0].CanApprove || len(a[0].Missing) != 0 {
		t.Fatalf("with all four, %+v waits, want one it may approve", a)
	}
	var res approvalResults
	mustJSON(t, f.c.do(all, http.MethodPost, "/approvals:approve", map[string]any{"items": []map[string]any{{"id": a[0].ID}}}, http.StatusOK), &res)
	if res.Results[0].Outcome != "approved" {
		t.Fatalf("approving with all four = %+v", res.Results)
	}
	f.c.do(all, http.MethodDelete, "/relationships/"+res.Results[0].RelationshipID, nil, http.StatusNoContent)
	f.c.do(all, http.MethodPost, "/relationships", link, http.StatusCreated)
}

// A system takes no commands itself, so a link to one takes update on both ends
// and no command right (#3889), for a manages and a schedules relationship alike.
func TestALinkToASystemTakesUpdateOnBothEnds(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	service := grant{role: "component-editor", scopeKind: "component", scopeID: f.ids["ucc-cloud"]}
	system := grant{role: "room-editor", scopeKind: "system", scopeID: f.ids["room-a"]}
	reader := grant{role: "viewer", scopeKind: "all"}
	both, serviceOnly, systemOnly := f.user("both", service, system), f.user("service-only", service, reader), f.user("system-only", system, reader)
	commander := f.user("reads-and-commands", grant{role: "component-commander", scopeKind: "all"}, reader)
	for _, typ := range []string{"manages", "schedules"} {
		link := map[string]any{"type": typ, "upstream": "ucc-cloud", "downstream_kind": "system", "downstream": "room-a", "key": "ucc-room-id", "value": "R-" + typ}
		for tok, want := range map[string]string{serviceOnly: "system:update on the downstream system room-a", systemOnly: "", commander: ""} {
			if st, raw := f.c.send(tok, http.MethodPost, "/relationships", link); st != http.StatusForbidden || !strings.Contains(string(raw), want) {
				t.Errorf("%s with one side = %d %s, want a 403 with %q", typ, st, raw, want)
			}
		}
		f.c.do(both, http.MethodPost, "/relationships", link, http.StatusCreated)
	}
}

// The console offers a component to link to by its row's own actions (#3889):
// link is there exactly when the row's end of a link would be allowed, by the
// scope of both permissions and not only by holding them somewhere.
func TestAComponentsRowSaysWhetherItMayBeLinked(t *testing.T) {
	t.Parallel()
	f := newRelationshipE2E(t)
	for _, c := range []string{"edited", "both", "seen"} {
		f.component(c, f.display)
		f.ids[c] = entityID(t, f.c, f.owner, "/components", c)
	}
	on := func(role, component string) grant {
		return grant{role: role, scopeKind: "component", scopeID: f.ids[component]}
	}
	tok := f.user("linker", grant{role: "viewer", scopeKind: "all"}, on("operator", "ucc-cloud"), on("operator", "both"), on("component-editor", "edited"))
	var l struct {
		Components []struct {
			Name    string   `json:"name"`
			Actions []string `json:"actions"`
		} `json:"components"`
	}
	mustJSON(t, f.c.do(tok, http.MethodGet, "/components", nil, http.StatusOK), &l)
	offered := map[string]bool{}
	for _, c := range l.Components {
		offered[c.Name] = slices.Contains(c.Actions, "link")
	}
	if !offered["ucc-cloud"] {
		t.Error("the service's own row has no link action")
	}
	for i, c := range []string{"edited", "both", "seen"} {
		st, raw := f.c.send(tok, http.MethodPost, "/relationships", manageBody("ucc-cloud", fmt.Sprintf("D-%d", i), c))
		if want := st == http.StatusCreated; offered[c] != want || want != (c == "both") {
			t.Errorf("%s: its row offers a link %v, and making one answers %d %s", c, offered[c], st, raw)
		}
	}
}

// The built-in roles (#3889): a link to a component takes what Operator holds and
// Deploy lacks (command:issue), and one to a system what Deploy holds and Operator
// lacks (system:update). Admin holds both.
func TestWhichBuiltInRolesMakeALink(t *testing.T) {
	t.Parallel()
	f := newFirstMatchE2E(t)
	f.types(t, f.owner, "SN4")
	f.match(t)
	both := func(role string) string {
		return f.user(role+"-both", grant{role: role, scopeKind: "component", scopeID: f.ids["cloud"]}, grant{role: role, scopeKind: "component", scopeID: f.ids["panel-9"]})
	}
	deploy := f.approvals(t, both("deploy")).Approvals
	if len(deploy) != 1 || deploy[0].CanApprove || len(deploy[0].Missing) != 2 ||
		slices.ContainsFunc(deploy[0].Missing, func(m missingWire) bool { return m.Permission != "command:issue" }) {
		t.Errorf("Deploy on both ends reads %+v, want command:issue missing on each", deploy)
	}
	for _, role := range []string{"operator", "admin"} {
		if got := f.approvals(t, both(role)).Approvals; len(got) != 1 || !got[0].CanApprove {
			t.Errorf("%s on both ends reads %+v, want one it may approve", role, got)
		}
	}
	for role, want := range map[string]int{"operator": http.StatusForbidden, "deploy": http.StatusCreated, "admin": http.StatusCreated} {
		tok := f.user(role+"-everywhere", grant{role: role, scopeKind: "all"})
		st, raw := f.c.send(tok, http.MethodPost, "/relationships", map[string]any{"type": "schedules", "upstream": "cloud", "downstream_kind": "system", "downstream": "room-a", "key": "ucc-room-id", "value": "R-" + role})
		if st != want {
			t.Errorf("%s linking a system = %d %s, want %d", role, st, raw, want)
		}
	}
}
