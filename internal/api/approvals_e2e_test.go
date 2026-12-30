package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type approvalsList struct {
	Approvals []struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Subject struct {
			Name string `json:"name"`
		} `json:"subject"`
		Choices []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"choices"`
		MatchedOn struct {
			Field      string `json:"field"`
			Value      string `json:"value"`
			Components []struct {
				Name string `json:"name"`
			} `json:"components"`
		} `json:"matched_on"`
		ProposedAt  string        `json:"proposed_at"`
		CanApprove  bool          `json:"can_approve"`
		Permissions []rightWire   `json:"permissions"`
		Missing     []missingWire `json:"missing"`
	} `json:"approvals"`
}

// rightWire is a permission a link takes on one end, and missingWire one the
// reader lacks, on a thing it can read.
type rightWire struct {
	End        string `json:"end"`
	Permission string `json:"permission"`
}

type missingWire struct {
	rightWire
	On struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"on"`
}

type approvalResults struct {
	Results []struct {
		ID             string `json:"id"`
		Outcome        string `json:"outcome"`
		Status         int    `json:"status"`
		Reason         string `json:"reason"`
		RelationshipID string `json:"relationship_id"`
	} `json:"results"`
}

// The approvals inbox over the API (#3761): the list names each item's kind,
// subject and permissions, a caller with edit and command rights on both ends
// approves it, one with them on the service alone sees what is missing, one who may only read the service does neither, and several
// items are decided at once, each audited.
func TestTheApprovalsInboxOverTheAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	f := newRelationshipE2E(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	line := `record["serial-number"] == component["serial-number"]`
	f.c.do(f.owner, http.MethodPost, "/drivers", map[string]any{"name": "platform", "label": "Platform", "spec": map[string]any{
		"version": 1, "transport": "https", "inputs": []map[string]any{{"name": "host", "kind": "string", "required": true}},
		"polls": []map[string]any{{"name": "devices", "schedule": map[string]any{"every": "30s"}, "records": "devices", "request": map[string]any{"path": "/devices"},
			"record_key": map[string]any{"key": "ucc-device-id", "extract": map[string]any{"jsonpath": "id"}},
			"emits":      []map[string]any{{"name": "serial-number", "extract": map[string]any{"jsonpath": "sn"}}}}},
		"provides": []map[string]any{{"type": "manages", "instances": "records", "for": "component",
			"record_key": map[string]any{"key": "ucc-device-id"}, "match": []string{line}}}}}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/products", map[string]any{"name": "platform", "label": "Platform", "kind": "service", "component_type": "generic-device", "driver_id": "platform"}, http.StatusCreated)
	f.c.do(f.owner, http.MethodPost, "/components", map[string]any{"name": "cloud", "product": "platform"}, http.StatusCreated)
	all := scope.Set{All: true}
	for _, c := range [][2]string{{"codec-1", "SN1"}, {"codec-2", "SN1"}, {"codec-3", "SN2"}, {"codec-4", "SN2"}} {
		f.component(c[0], f.display)
		_, err := f.gw.SetProperty(f.ctx, "", "component", entityID(t, f.c, f.owner, "/components", c[0]), "serial-number", "", json.RawMessage(`"`+c[1]+`"`), all, all)
		must(err)
	}
	cloud := entityID(t, f.c, f.owner, "/components", "cloud")
	for _, r := range [][2]string{{"d1", "SN1"}, {"d2", "SN2"}} {
		now := time.Now()
		_, err := f.gw.LandBatch(f.ctx, storage.IngestBatch{BatchID: "a-" + r[0], Writer: storage.PushWriter(),
			Records:   []storage.ServiceRecordWrite{{ServiceID: cloud, Key: "ucc-device-id", Value: r[0], Fields: map[string]string{"serial-number": r[1]}}},
			Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: cloud, Key: "ucc-device-id", Value: r[0], Count: 1, FirstAt: now, LastAt: now}}})
		must(err)
	}
	_, err := f.gw.MatchRecords(f.ctx)
	must(err)

	var list approvalsList
	must(json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/approvals?kind=ambiguous_match", nil, http.StatusOK), &list))
	if len(list.Approvals) != 2 {
		t.Fatalf("%d items, want two: %+v", len(list.Approvals), list)
	}
	for _, a := range list.Approvals {
		if a.Kind != "ambiguous_match" || len(a.Permissions) != 4 || !a.CanApprove || len(a.Choices) != 2 {
			t.Errorf("the owner reads %+v", a)
		}
	}
	// One component's page asks for what waits on it, at either end (#4036).
	for ref, want := range map[string]string{"cloud": "d1 d2", "codec-3": "d2", "codec-1": "d1"} {
		var of approvalsList
		must(json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/approvals?component="+ref, nil, http.StatusOK), &of))
		var names []string
		for _, a := range of.Approvals {
			names = append(names, a.Subject.Name)
		}
		slices.Sort(names)
		if got := strings.Join(names, " "); got != want {
			t.Errorf("%s's page lists %q, want %q", ref, got, want)
		}
	}
	f.c.do(f.owner, http.MethodGet, "/approvals?component=nowhere", nil, http.StatusNotFound)
	f.c.do(f.owner, http.MethodGet, "/approvals?system=nowhere", nil, http.StatusNotFound)
	// A kind no source has is refused, naming every kind the sources have.
	bad := string(f.c.do(f.owner, http.MethodGet, "/approvals?kind=nonsense", nil, http.StatusUnprocessableEntity))
	for _, k := range storage.ApprovalKinds() {
		if !strings.Contains(bad, k) {
			t.Errorf("the refusal of a bad kind %s does not name %s", bad, k)
		}
	}

	// One who reads everything and may update nothing is not let in.
	viewer := f.user("approvals-viewer", grant{role: "viewer", scopeKind: "all"})
	f.c.do(viewer, http.MethodGet, "/approvals", nil, http.StatusForbidden)
	// One who holds edit and command on the service, and only read of what it
	// links to, sees its items and what is missing on each choice (#3889).
	svcAdmin := f.user("service-admin", grant{role: "operator", scopeKind: "component", scopeID: cloud, scopeOp: "self"}, grant{role: "viewer", scopeKind: "all"})
	var theirs approvalsList
	must(json.Unmarshal(f.c.do(svcAdmin, http.MethodGet, "/approvals", nil, http.StatusOK), &theirs))
	if len(theirs.Approvals) != 2 || theirs.Approvals[0].CanApprove || len(theirs.Approvals[0].Choices) != 2 || len(theirs.Approvals[0].Missing) != 4 {
		t.Fatalf("the service's admin reads %+v, want two items it may not approve, missing two rights on each choice", theirs)
	}
	// One who holds them on the choices of d1 too approves that one.
	both := []grant{{role: "operator", scopeKind: "component", scopeID: cloud, scopeOp: "self"}, {role: "viewer", scopeKind: "all"}}
	for _, c := range []string{"codec-1", "codec-2"} {
		both = append(both, grant{role: "operator", scopeKind: "component", scopeID: entityID(t, f.c, f.owner, "/components", c)})
	}
	svcAdmin = f.user("both-sides", both...)
	must(json.Unmarshal(f.c.do(svcAdmin, http.MethodGet, "/approvals", nil, http.StatusOK), &theirs))
	for _, a := range theirs.Approvals {
		if a.CanApprove != (a.Subject.Name == "d1") {
			t.Errorf("%s reads %+v, want d1 alone approvable", a.Subject.Name, a)
		}
	}
	var res approvalResults

	// It approves one, and the owner rejects the other; a choice is needed,
	// and an item read again after it is decided is refused.
	byName := map[string]string{}
	for _, it := range list.Approvals {
		byName[it.Subject.Name] = it.ID
	}
	var d1Choice, d1Name string
	for _, it := range list.Approvals {
		if it.Subject.Name == "d1" {
			d1Choice, d1Name = it.Choices[1].ID, it.Choices[1].Name
		}
	}
	// The choice is the candidate's uuid only (#3835): its name is refused.
	must(json.Unmarshal(f.c.do(svcAdmin, http.MethodPost, "/approvals:approve", map[string]any{"items": []map[string]any{
		{"id": byName["d1"]}, {"id": byName["d1"], "choice": d1Name}, {"id": byName["d1"], "choice": d1Choice}}}, http.StatusOK), &res))
	if res.Results[0].Status != http.StatusUnprocessableEntity || res.Results[1].Status != http.StatusUnprocessableEntity ||
		!strings.Contains(res.Results[1].Reason, "uuid") || res.Results[2].Outcome != "approved" || res.Results[2].RelationshipID == "" {
		t.Fatalf("approving d1: %+v", res)
	}
	// Rejecting takes what approving does: d2 is refused to one with rights on the
	// service and on neither of its choices.
	must(json.Unmarshal(f.c.do(svcAdmin, http.MethodPost, "/approvals:reject", map[string]any{"ids": []string{byName["d2"]}}, http.StatusOK), &res))
	if res.Results[0].Status != http.StatusForbidden || !strings.Contains(res.Results[0].Reason, "you need component:update and command:issue on codec-") || !strings.Contains(res.Results[0].Reason, " or codec-") {
		t.Fatalf("rejecting d2 with no rights on its choices: %+v", res)
	}
	must(json.Unmarshal(f.c.do(f.owner, http.MethodPost, "/approvals:reject", map[string]any{"ids": []string{byName["d2"], byName["d1"]}}, http.StatusOK), &res))
	if res.Results[0].Outcome != "rejected" || res.Results[1].Outcome != "refused" || res.Results[1].Status != http.StatusConflict {
		t.Fatalf("rejecting: %+v", res)
	}
	must(json.Unmarshal(f.c.do(f.owner, http.MethodGet, "/approvals", nil, http.StatusOK), &list))
	if len(list.Approvals) != 0 {
		t.Errorf("%d items wait after both were decided", len(list.Approvals))
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	must(err)
	t.Cleanup(func() { _ = conn.Close(f.ctx) })
	var approved, rejected int
	must(conn.QueryRow(f.ctx, `select count(*) filter (where verb = 'approve'), count(*) filter (where verb = 'reject') from audit_log where resource = 'approval'`).Scan(&approved, &rejected))
	if approved != 1 || rejected != 1 {
		t.Errorf("audit rows: %d approved, %d rejected, want one each", approved, rejected)
	}
}
