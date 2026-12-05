package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A preview is no oracle (#3205): a caller who may author a standard's rules
// and read the room, but not a member of it, gets no outcome for a binding
// that member is in, nor anything it reports. Otherwise a draft criteria over
// the member's keys would read its hidden values back as fire or clear. An
// in-scope caller gets the real outcome.
func TestAPreviewIsNoOracleForAMemberOutsideComponentRead(t *testing.T) {
	t.Parallel()
	f := newStaffingFixture(t)
	all := scope.Set{All: true}
	if err := f.gw.UpsertStandard(f.ctx, storage.Standard{Name: "oracle-std"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.gw.SetSystemSlot(f.ctx, "", "standard", "oracle-std", storage.SystemSlotSpec{Name: "projection", Quorum: 1}); err != nil {
		t.Fatal(err)
	}
	std := "oracle-std"
	sys, err := f.gw.CreateSystem(f.ctx, "", storage.SystemSpec{Name: "oracle-room", StandardID: &std}, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	proj := storagetest.MintProduct(t, f.ctx, f.gw, "projector").Name
	if _, err := f.gw.CreateComponent(f.ctx, "", storage.ComponentSpec{Name: "hidden-proj", ProductName: &proj}, all, all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.AssignSlot(f.ctx, "", "oracle-room", "projection", "hidden-proj", all, all, all, all); err != nil {
		t.Fatal(err)
	}
	if err := f.gw.InsertPropertySamples(f.ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component",
		OwnerID: "hidden-proj", Key: "signal-state", Value: "absent", TS: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `insert into role (name, official, permissions, inherits) values ('rule-author', false, '{"standard:read,update","system:read"}', '{}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(f.ctx)
	author := userWithGrants(t, f.ctx, f.dsn, "rule-author-blind", []grant{{role: "rule-author", scopeKind: "system", scopeID: sys.ID}})

	type preview struct {
		Rules []struct {
			Bindings []struct {
				Applies bool   `json:"applies"`
				Would   string `json:"would"`
				Missing string `json:"missing"`
				Error   string `json:"error"`
				Slots   []struct {
					Component string            `json:"component"`
					Values    map[string]string `json:"values"`
				} `json:"slots"`
			} `json:"bindings"`
		} `json:"rules"`
	}
	ask := func(tok string) preview {
		t.Helper()
		var p preview
		raw := f.c.do(tok, http.MethodPost, "/standards/local/oracle-std/rules:preview", map[string]any{
			"system": "oracle-room", "fire_criteria": `slot.projection["signal-state"] == "absent"`}, http.StatusOK)
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Rules) != 1 || len(p.Rules[0].Bindings) != 1 {
			t.Fatalf("preview = %s, want one binding", raw)
		}
		return p
	}
	if b := ask(f.owner).Rules[0].Bindings[0]; !b.Applies || b.Would != "fire" {
		t.Fatalf("the owner's preview = %+v, want the real outcome, fire", b)
	}
	b := ask(author).Rules[0].Bindings[0]
	if b.Applies || b.Would != "hold" || b.Error != "" || b.Slots[0].Component != "" || b.Slots[0].Values != nil {
		t.Fatalf("a caller without the member's read = %+v, want no outcome and nothing the member reports", b)
	}
	// Its reason is the same whatever the member reports, so it says nothing.
	if b.Missing != "a member of this binding is outside your component read" {
		t.Fatalf("missing = %q", b.Missing)
	}
}
