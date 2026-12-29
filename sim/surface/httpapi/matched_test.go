package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/spec/spectest"
)

func TestLookedReadsTextAsTheTemplateEngineDid(t *testing.T) {
	for in, want := range map[string]any{"c9001": "c9001", "9001": int64(9001), "-5": int64(-5), "3.5": 3.5, "true": true, "": "", " 12 ": int64(12)} {
		if got := looked(in); got != want {
			t.Errorf("looked(%q) = %v (%T), want %v (%T)", in, got, got, want, want)
		}
	}
}

// A Matched field takes any value whose text fits its pattern, falls back to
// its default when the request leaves it out or empty, and Done sees each field
// as it was sent and as it was kept.
func TestAMatchedFieldIsHeldToItsPatternAndReported(t *testing.T) {
	var done map[string]Taken
	route := Control{Match: "POST /dial", Fields: []Field{
		{Path: "status.call.id", Name: "id", Kind: Matched, Pattern: "^[a-z0-9]{1,8}$"},
		{Path: "status.call.peers", Name: "peers", Kind: Matched, Pattern: "^[1-9]$", Default: 2},
	}, Done: func(_ spec.Component, taken map[string]Taken) { done = taken }, Ack: func(spec.Component) any { return struct{}{} }}.Route()
	send := func(body string) (*spectest.Fake, spec.HTTPResponse) {
		done = nil
		f := spectest.NewFake(spec.Spec{Name: "m", State: map[string]any{"status": map[string]any{}}}, "m")
		req := spec.HTTPRequest{Raw: []byte(body)}
		_ = json.Unmarshal([]byte(body), &req.Body)
		return f, route.Handle(f, req)
	}
	f, res := send(`{"id":"007","peers":"3"}`)
	if res.Status != 0 || f.Read("status.call.id") != int64(7) || f.Read("status.call.peers") != int64(3) {
		t.Fatalf("status %d, id %v, peers %v", res.Status, f.Read("status.call.id"), f.Read("status.call.peers"))
	}
	if done["id"] != (Taken{"007", int64(7)}) || done["peers"] != (Taken{"3", int64(3)}) {
		t.Errorf("done saw %+v", done)
	}
	for _, body := range []string{`{"id":"a"}`, `{"id":"a","peers":0}`, `{"id":"a","peers":""}`, `{"id":"a","peers":[]}`, `{"id":"a","peers":false}`} {
		if f, res := send(body); res.Status != 0 || f.Read("status.call.peers") != int64(2) {
			t.Errorf("%s: status %d, peers %v, want the default 2", body, res.Status, f.Read("status.call.peers"))
		}
	}
	f, res = send(`{"id":"no spaces","peers":12}`)
	want := `{"error":"validation failed","fields":[{"path":"status.call.id","value":"no spaces","pattern":"^[a-z0-9]{1,8}$"},{"path":"status.call.peers","value":"12","pattern":"^[1-9]$"}]}`
	if res.Status != 400 || string(res.Body.([]byte)) != want || len(f.Writes) != 0 || done != nil {
		t.Errorf("a refused request: %d %s, %d writes, done %v", res.Status, res.Body, len(f.Writes), done)
	}
}
