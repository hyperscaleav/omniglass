package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// The approvals inbox over HTTP (#3754): every waiting change in one list,
// decided one by one or many at a time. A proposed relationship is the first
// kind. Proposals are written as a discovery pass writes them, and the routes
// are driven as people would: listed with what approving does and who may,
// made only when approved, and seen and decided only within the caller's scope.

type approvalsWire struct {
	Items []struct {
		ID         string `json:"id"`
		Kind       string `json:"kind"`
		State      string `json:"state"`
		Summary    string `json:"summary"`
		Permission string `json:"permission"`
		CanApprove bool   `json:"can_approve"`
		Requires   []struct {
			Permission string `json:"permission"`
			Held       bool   `json:"held"`
			Subject    struct {
				Name string `json:"name"`
			} `json:"subject"`
		} `json:"requires"`
		Subjects []struct {
			Role string `json:"role"`
			Name string `json:"name"`
		} `json:"subjects"`
		Evidence []struct {
			Table string `json:"table"`
			Port  string `json:"port"`
		} `json:"evidence"`
		Details struct {
			Relationship struct {
				Type             string `json:"type"`
				Source           string `json:"source"`
				Upstream         string `json:"upstream"`
				UpstreamInstance string `json:"upstream_instance"`
				Downstream       string `json:"downstream"`
			} `json:"relationship"`
		} `json:"details"`
		DecidedAt *string `json:"decided_at"`
	} `json:"items"`
	Hidden     int  `json:"hidden"`
	Waiting    int  `json:"waiting"`
	Approvable int  `json:"approvable"`
	More       bool `json:"more"`
}

type decisionWire struct {
	Results []struct {
		ID           string  `json:"id"`
		Kind         string  `json:"kind"`
		Result       string  `json:"result"`
		Reason       string  `json:"reason"`
		Relationship anyJSON `json:"relationship"`
		Ended        anyJSON `json:"ended"`
	} `json:"results"`
	Decided, Refused, Approved, Rejected int
}

func (f *relationshipE2E) inbox(tok, query string) approvalsWire {
	f.t.Helper()
	var w approvalsWire
	mustJSON(f.t, f.c.do(tok, http.MethodGet, "/approvals"+query, nil, http.StatusOK), &w)
	return w
}

func (f *relationshipE2E) decide(tok, verb string, status int, ids ...string) decisionWire {
	f.t.Helper()
	var w decisionWire
	raw := f.c.do(tok, http.MethodPost, "/approvals:"+verb, anyJSON{"ids": ids}, status)
	if status == http.StatusOK {
		mustJSON(f.t, raw, &w)
	}
	return w
}

func summaries(w approvalsWire) []string {
	var out []string
	for _, it := range w.Items {
		out = append(out, it.Summary+" ("+it.State+")")
	}
	return out
}

// An item lists with what approving it would do and its evidence, and makes
// nothing until it is approved. A decided one is refused, a rejected one stays
// listed, and one outside the caller's read is a count and "Not found".
func TestApprovalsOverHTTP(t *testing.T) {
	t.Parallel()
	f := newPowerE2E(t)
	moved := f.propose("connection", "sw-1", "ge1", "display-1")
	power := f.propose("power", "pdu-1", "4", "display-1")
	f.c.do(f.owner, http.MethodPost, "/relationships", joinBody("connection", "sw-1", "ge7", "display-1"), http.StatusCreated)

	all := f.inbox(f.owner, "")
	if len(all.Items) != 2 || all.Waiting != 2 || all.Hidden != 0 || all.More {
		t.Fatalf("inbox = %+v, want two waiting", all)
	}
	first := all.Items[0]
	if first.ID != moved || first.Kind != "relationship_proposal" || first.State != "waiting" || !first.CanApprove || first.Permission != "component:update" ||
		!strings.Contains(first.Summary, "connects") || !strings.Contains(first.Summary, "ge1") {
		t.Errorf("the first item = %+v", first)
	}
	if r := first.Details.Relationship; r.Type != "connection" || r.Source != "switch-tables" || r.Upstream != "sw-1" || r.UpstreamInstance != "ge1" || r.Downstream != "display-1" {
		t.Errorf("the first item's details = %+v", r)
	}
	if len(first.Evidence) != 1 || first.Evidence[0].Table != "lldpRemTable" || first.Evidence[0].Port != "ge1" || len(first.Requires) != 2 || len(first.Subjects) != 2 {
		t.Errorf("the first item's evidence, requirements and subjects = %+v", first)
	}
	if got := f.inbox(f.owner, "?kind=relationship_proposal&component=pdu-1&state=waiting"); len(got.Items) != 1 || got.Items[0].ID != power {
		t.Errorf("filtered to the pdu = %v", summaries(got))
	}
	if got := f.inbox(f.owner, "?limit=1"); len(got.Items) != 1 || !got.More || got.Waiting != 2 {
		t.Errorf("a page of one = %+v", got)
	}
	f.c.do(f.owner, http.MethodGet, "/approvals?state=maybe", nil, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodGet, "/approvals?kind=teleports", nil, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodGet, "/approvals?component=nobody", nil, http.StatusNotFound)
	f.c.do(f.owner, http.MethodGet, "/approvals?location=nowhere", nil, http.StatusNotFound)

	// One who reads and updates the display alone: neither item is in its read,
	// both are counted, and deciding says only "Not found".
	panel := f.user("display-editor", grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["display-1"]})
	if got := f.inbox(panel, ""); len(got.Items) != 0 || got.Hidden != 2 || got.Waiting != 0 {
		t.Errorf("to a reader of the display only = %+v, want 2 hidden", got)
	}
	if res := f.decide(panel, "approve", http.StatusOK, power); res.Refused != 1 || res.Results[0].Reason != "Not found" || res.Results[0].Result != "refused" {
		t.Errorf("approve outside read = %+v, want Not found", res)
	}
	// One who only reads: the route is not theirs at all.
	viewer := f.user("looker", grant{role: "viewer", scopeKind: "all"})
	if got := f.inbox(viewer, ""); len(got.Items) != 2 || got.Items[0].CanApprove || got.Items[1].CanApprove {
		t.Errorf("to a reader = %v, want both listed and neither approvable", summaries(got))
	} else if got.Waiting != 2 || got.Approvable != 0 {
		t.Errorf("a reader's counts = waiting %d, approvable %d; want 2 and 0", got.Waiting, got.Approvable)
	}
	if got := f.inbox(f.owner, ""); got.Approvable != 2 {
		t.Errorf("an owner's approvable = %d, want 2", got.Approvable)
	}
	f.c.do(viewer, http.MethodPost, "/approvals:approve", anyJSON{"ids": []string{power}}, http.StatusForbidden)
	f.c.do(viewer, http.MethodPost, "/approvals:reject", anyJSON{"ids": []string{power}}, http.StatusForbidden)

	done := f.decide(f.owner, "approve", http.StatusOK, moved)
	made, ended := done.Results[0].Relationship, done.Results[0].Ended
	if done.Approved != 1 || done.Decided != 1 || done.Results[0].Result != "approved" || done.Results[0].Kind != "relationship_proposal" ||
		made["by"] != "proposal" || made["upstream_instance"] != "ge1" || ended["upstream_instance"] != "ge7" || ended["ended_at"] == nil {
		t.Errorf("approve = %+v", done)
	}
	if again := f.decide(f.owner, "reject", http.StatusOK, moved); again.Refused != 1 || again.Results[0].Reason != "Already approved" {
		t.Errorf("reject an approved one = %+v", again)
	}
	down := f.decide(f.owner, "reject", http.StatusOK, power)
	if down.Rejected != 1 || down.Results[0].Result != "rejected" || down.Results[0].Relationship != nil {
		t.Errorf("reject = %+v", down)
	}
	if again := f.decide(f.owner, "approve", http.StatusOK, power); again.Results[0].Reason != "Already rejected" {
		t.Errorf("approve a rejected one = %+v", again)
	}
	if got := f.inbox(f.owner, "?state=rejected"); len(got.Items) != 1 || got.Items[0].ID != power || got.Items[0].DecidedAt == nil {
		t.Errorf("rejected = %v", summaries(got))
	}
	if res := f.decide(f.owner, "approve", http.StatusOK, "nope"); res.Results[0].Reason != "Not found" {
		t.Errorf("approve a bad id = %+v", res)
	}
	f.c.do(f.owner, http.MethodPost, "/approvals:approve", anyJSON{"ids": []string{}}, http.StatusUnprocessableEntity)
	f.c.do(f.owner, http.MethodPost, "/approvals:approve", anyJSON{"ids": make([]string, 101)}, http.StatusUnprocessableEntity)
	var raw = f.c.do(f.owner, http.MethodGet, "/components/display-1/relationships?type=power", nil, http.StatusOK)
	if strings.Contains(string(raw), "pdu-1") {
		t.Errorf("a rejected proposal made a relationship: %s", raw)
	}
}

// The same three-way split every write route is held to, for the route that
// decides many: a reader is turned away, one who may not read an item is told
// it is not found, and one who reads it but may not write its ends is refused
// with what it needs, item by item, while the items it may decide are decided.
func TestApprovalDecisionsHoldTheCallerToTheItemsEnds(t *testing.T) {
	t.Parallel()
	f := newPowerE2E(t)
	mine := f.propose("connection", "sw-1", "ge1", "display-1")
	theirs := f.propose("power", "pdu-1", "4", "display-1")
	// Reads everything, may update the display but not the switch or the PDU.
	mixed := f.user("mixed", grant{role: "viewer", scopeKind: "all"}, grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["display-1"]})
	// A connection asks update on the upstream, and so does power: both refused.
	for _, verb := range []string{"approve", "reject"} {
		res := f.decide(mixed, verb, http.StatusOK, mine, theirs)
		if res.Refused != 2 || res.Decided != 0 {
			t.Fatalf("%s as one who may not write the upstream = %+v", verb, res)
		}
		for i, want := range []string{"You need update access to sw-1", "You need update access to pdu-1"} {
			if res.Results[i].Result != "refused" || res.Results[i].Reason != want {
				t.Errorf("%s result %d = %+v, want refused: %s", verb, i, res.Results[i], want)
			}
		}
	}
	got := f.inbox(mixed, "")
	for _, it := range got.Items {
		if it.CanApprove {
			t.Errorf("%s is approvable by one who may not write its upstream", it.Summary)
		}
	}
	if n := f.inbox(f.owner, "?state=waiting").Waiting; n != 2 {
		t.Errorf("%d waiting after the refusals, want both", n)
	}
	// One who may update the switch too: decided in the same call as one it may
	// not, which is refused alone.
	editor := f.user("editor", grant{role: "viewer", scopeKind: "all"},
		grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["display-1"]}, grant{role: "observer-editor", scopeKind: "component", scopeID: f.ids["sw-1"]})
	res := f.decide(editor, "approve", http.StatusOK, theirs, mine)
	if res.Decided != 1 || res.Refused != 1 || res.Results[0].Reason != "You need update access to pdu-1" || res.Results[1].Result != "approved" {
		t.Errorf("a bulk of one refused and one approved = %+v", res)
	}
}
