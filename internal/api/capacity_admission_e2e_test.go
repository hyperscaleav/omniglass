package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/capacity"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// The admission check (#3281, S7): a write that adds load warns when it takes a
// queue to 80 percent, and is refused only under a configured plan limit.

type admissionRig struct {
	ctx   context.Context
	gw    *storage.PG
	c     *apiClient
	owner string
	dsn   string
}

// calibratedCosts prices the calc tick at 10 ms and ingest at 600 s a sample,
// both as the time one holds its worker and as its CPU, so with 3000 calc
// rules a system one system saturates the calc tick, and any driver poll
// saturates ingest.
func calibratedCosts() capacity.SizingCosts {
	op := func(kind string, millicores float64) capacity.OperationCost {
		return capacity.OperationCost{Kind: kind, Millicores: millicores, WallMs: millicores, State: capacity.Calibrated}
	}
	return capacity.SizingCosts{UnitCosts: capacity.UnitCosts{Operations: []capacity.OperationCost{op("calc_tick", 10), op("ingest", 600000)}}}
}

func calibratedDeployment() capacity.Deployment {
	d := capacity.DefaultDeployment()
	d.EvaluatorConcurrency, d.CalcRulesPerSystem, d.IngestSlots = 1, 3000, 1
	return d
}

func newAdmissionRig(t *testing.T, opts ...api.Option) *admissionRig {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	return newAdmissionRigOn(t, seededDSN(t), opts...)
}

// newAdmissionRigOn is newAdmissionRig on the database given (the lab
// catalog's, for a test that needs its products).
func newAdmissionRigOn(t *testing.T, dsn string, opts ...api.Option) *admissionRig {
	t.Helper()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	r := &admissionRig{ctx: ctx, gw: gw, owner: bootstrapOwnerTok(t, ctx, gw), dsn: dsn}
	srv := httptest.NewServer(api.NewHandler(gw, opts...))
	t.Cleanup(srv.Close)
	r.c = &apiClient{t: t, ctx: ctx, base: srv.URL}
	return r
}

type warningWire struct {
	Queue             string  `json:"queue"`
	UtilizationBefore float64 `json:"utilization_before"`
	UtilizationAfter  float64 `json:"utilization_after"`
}

type warnedWire struct {
	Name     string        `json:"name"`
	Warnings []warningWire `json:"capacity_warnings"`
}

func (r *admissionRig) create(t *testing.T, name string, want int) []byte {
	t.Helper()
	return r.c.do(r.owner, http.MethodPost, "/systems", map[string]any{"name": name}, want)
}

func decode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	return v
}

// TestAdmissionWarnsPastThresholdAndNeverRefusesByDefault: with no plan limit
// a write that saturates a queue still lands, and says which queue.
func TestAdmissionWarnsPastThresholdAndNeverRefusesByDefault(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	first := decode[warnedWire](t, r.create(t, "sys-a", http.StatusCreated))
	if len(first.Warnings) != 1 || first.Warnings[0].Queue != "calc_tick" || first.Warnings[0].UtilizationAfter < capacity.ScaleThreshold ||
		first.Warnings[0].UtilizationAfter <= first.Warnings[0].UtilizationBefore {
		t.Fatalf("first create warnings = %+v, want one on calc_tick past 0.8", first.Warnings)
	}
	// Already saturated, still not refused: it only warns.
	second := decode[warnedWire](t, r.create(t, "sys-b", http.StatusCreated))
	if len(second.Warnings) != 1 || second.Warnings[0].UtilizationAfter <= first.Warnings[0].UtilizationAfter {
		t.Errorf("second create warnings = %+v, want the higher impact", second.Warnings)
	}
}

// TestAdmissionPlanLimitRefusesWithATypedProblem: a configured limit refuses
// the write, naming the queue and the limit, and leaves nothing written.
func TestAdmissionPlanLimitRefusesWithATypedProblem(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"calc_tick": 0.5}}}, http.StatusOK)
	body := r.create(t, "sys-x", http.StatusConflict)
	p := decode[struct {
		Type      string  `json:"type"`
		Limit     string  `json:"limit"`
		Queue     string  `json:"queue"`
		Ceiling   float64 `json:"ceiling"`
		Projected float64 `json:"projected"`
		Detail    string  `json:"detail"`
	}](t, body)
	if p.Limit != "max_utilization" || p.Queue != "calc_tick" || p.Ceiling != 0.5 || p.Projected < capacity.ScaleThreshold ||
		!strings.Contains(p.Detail, "calc_tick") || !strings.HasSuffix(p.Type, "plan-limit-exceeded") {
		t.Fatalf("problem = %s", body)
	}
	r.c.do(r.owner, http.MethodGet, "/systems/sys-x", nil, http.StatusNotFound)

	// The system count limit: the first system fits, the second does not.
	in, err := r.gw.CapacityInputs(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	held := 0
	for _, n := range in.SystemsByType {
		held += n
	}
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": nil, "max_systems": held + 1}}, http.StatusOK)
	r.create(t, "sys-1", http.StatusCreated)
	over := decode[struct {
		Limit     string  `json:"limit"`
		Queue     string  `json:"queue"`
		Ceiling   float64 `json:"ceiling"`
		Projected float64 `json:"projected"`
	}](t, r.create(t, "sys-2", http.StatusConflict))
	if over.Limit != "max_systems" || over.Queue != "" || over.Ceiling != float64(held+1) || over.Projected != float64(held+2) {
		t.Errorf("systems problem = %+v", over)
	}

	// Cleared, it admits again.
	r.c.do(r.owner, http.MethodDelete, "/settings/capacity", nil, http.StatusNoContent)
	r.create(t, "sys-3", http.StatusCreated)
}

// TestAdmissionIgnoresAnUncalibratedDeployment: the shipped table prices no
// queue the model needs, so no queue warns and no limit refuses on one.
func TestAdmissionIgnoresAnUncalibratedDeployment(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t)
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"calc_tick": 0.01, "ingest": 0.01}}}, http.StatusOK)
	body := r.create(t, "sys-u", http.StatusCreated)
	if strings.Contains(string(body), "capacity_warnings") {
		t.Errorf("an uncalibrated create carries warnings: %s", body)
	}
}

// TestAdmissionDriverAttach: attaching a driver adds its polls' samples at its
// cadence; it warns past the threshold, and a limit on ingest refuses it
// without creating the endpoint.
func TestAdmissionDriverAttach(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	all := scope.Set{All: true}
	for _, n := range []string{"amp-1", "amp-2"} {
		if _, err := r.gw.CreateComponent(r.ctx, "", storage.ComponentSpec{Name: n}, all, all, all, all, all); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.gw.CreateSecret(r.ctx, "", storage.SecretSpec{Name: "lab-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	attach := func(comp string, want int) []byte {
		return r.c.do(r.owner, http.MethodPost, "/endpoints", map[string]any{"driver": "snmp-generic", "component": comp,
			"inputs": map[string]string{"host": "10.20.4.61", "community": "lab-community"}}, want)
	}
	w := decode[warnedWire](t, attach("amp-1", http.StatusCreated))
	if len(w.Warnings) != 1 || w.Warnings[0].Queue != "ingest" || w.Warnings[0].UtilizationAfter < capacity.ScaleThreshold {
		t.Fatalf("attach warnings = %+v, want one on ingest", w.Warnings)
	}
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"ingest": 0.5}}}, http.StatusOK)
	over := decode[struct {
		Limit string `json:"limit"`
		Queue string `json:"queue"`
	}](t, attach("amp-2", http.StatusConflict))
	if over.Limit != "max_utilization" || over.Queue != "ingest" {
		t.Errorf("attach problem = %+v", over)
	}
	tasks := decode[struct {
		Tasks []struct {
			EndpointID string `json:"endpoint_id"`
		} `json:"tasks"`
	}](t, r.c.do(r.owner, http.MethodGet, "/tasks", nil, http.StatusOK))
	eps := decode[struct {
		Endpoints []struct {
			Component string `json:"component"`
		} `json:"endpoints"`
	}](t, r.c.do(r.owner, http.MethodGet, "/endpoints", nil, http.StatusOK))
	for _, e := range eps.Endpoints {
		if e.Component == "amp-2" {
			t.Errorf("the refused attach left an endpoint on amp-2 (%d tasks in all)", len(tasks.Tasks))
		}
	}
}

// TestAdmissionStandardBind: binding a standard to a system adds the standard's
// calc rules to the calc tick; a standard with none adds nothing.
func TestAdmissionStandardBind(t *testing.T) {
	t.Parallel()
	dep := calibratedDeployment()
	dep.CalcRulesPerSystem = 1
	costs := calibratedCosts()
	costs.Operations[0].Millicores, costs.Operations[0].WallMs = 30000, 30000 // one rule on one system saturates the tick: 1/30 x 30 s
	r := newAdmissionRig(t, api.WithCapacityCosts(costs), api.WithCapacityDeployment(dep))
	r.c.do(r.owner, http.MethodPost, "/metric-types", map[string]any{"name": "avg-temp", "data_type": "float"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/standards", map[string]any{"name": "bare", "label": "Bare"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/standards", map[string]any{"name": "busy", "label": "Busy"}, http.StatusCreated)
	if _, err := r.gw.SetSystemSlot(r.ctx, "", "standard", "busy", storage.SystemSlotSpec{Name: "left", Label: "left", Quorum: new(0)}); err != nil {
		t.Fatal(err)
	}
	r.c.do(r.owner, http.MethodPost, "/system-calc-rules", map[string]any{"name": "temp-mean",
		"inputs": []map[string]any{{"alias": "t", "key": "room-temperature"}}, "reduce": map[string]any{"expr": "avg(t)"}, "output_key": "avg-temp"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/system-calc-rules/local/temp-mean/bindings", map[string]any{"standard": "busy"}, http.StatusCreated)
	r.c.do(r.owner, http.MethodPost, "/systems", map[string]any{"name": "sys-s"}, http.StatusCreated)

	none := decode[warnedWire](t, r.c.do(r.owner, http.MethodPatch, "/systems/sys-s", map[string]any{"standard_id": "bare"}, http.StatusOK))
	if len(none.Warnings) != 0 {
		t.Errorf("a standard with no calc rules warned %+v", none.Warnings)
	}
	bound := decode[warnedWire](t, r.c.do(r.owner, http.MethodPatch, "/systems/sys-s", map[string]any{"standard_id": "busy"}, http.StatusOK))
	if len(bound.Warnings) != 1 || bound.Warnings[0].Queue != "calc_tick" || bound.Warnings[0].UtilizationAfter <= bound.Warnings[0].UtilizationBefore {
		t.Errorf("binding a standard with a calc rule warnings = %+v, want calc_tick up", bound.Warnings)
	}
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func nowUTC() time.Time { return time.Now().UTC().Truncate(time.Second) }

// TestAdmissionDoesNotWarnOrRefuseOnTheHiddenEvaluationForecast (#3613): the
// evaluation queue's forecast has not passed its accuracy check, so a write
// that would push it past its scale point does not warn on it, and a
// utilization limit on that queue does not refuse. The system count limit and
// every other queue's warning stand. The database pool and the server CPU are
// hidden too, and the calc tick is read through the evaluation pipeline, so
// this rig, which saturates the evaluation queue, shows no warning at all.
func TestAdmissionDoesNotWarnOrRefuseOnTheHiddenEvaluationForecast(t *testing.T) {
	t.Parallel()
	costs := calibratedCosts()
	costs.Operations = append(costs.Operations, capacity.OperationCost{Kind: "evaluation:threshold", Millicores: 600000, WallMs: 600000, State: capacity.Calibrated})
	costs.Rates = capacity.EvaluationRates{PerSystem: 1000, From: capacity.EvaluationsBench}
	r := newAdmissionRig(t, api.WithCapacityCosts(costs), api.WithCapacityDeployment(calibratedDeployment()))
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": map[string]any{"evaluation": 0.01}}}, http.StatusOK)

	got := decode[warnedWire](t, r.create(t, "sys-a", http.StatusCreated))
	for _, w := range got.Warnings {
		t.Errorf("warned on a hidden forecast: %+v", w)
	}

	// The count limit still refuses.
	in, err := r.gw.CapacityInputs(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	held := 0
	for _, n := range in.SystemsByType {
		held += n
	}
	r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": nil, "max_systems": held}}, http.StatusOK)
	over := decode[struct {
		Limit string `json:"limit"`
	}](t, r.create(t, "sys-b", http.StatusConflict))
	if over.Limit != "max_systems" {
		t.Errorf("limit = %q, want max_systems", over.Limit)
	}
}

// TestAdmissionPlanLimitHoldsUnderConcurrentCreates (#3434): creates sent at
// the same moment, with room for one more system, land exactly one and the
// rest are refused. Each round raises the limit by one and sends several
// creates at once.
func TestAdmissionPlanLimitHoldsUnderConcurrentCreates(t *testing.T) {
	t.Parallel()
	r := newAdmissionRig(t, api.WithCapacityCosts(calibratedCosts()), api.WithCapacityDeployment(calibratedDeployment()))
	count := func() int {
		in, err := r.gw.CapacityInputs(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, v := range in.SystemsByType {
			n += v
		}
		return n
	}
	const rounds, racers = 5, 6
	for round := 0; round < rounds; round++ {
		held := count()
		r.c.do(r.owner, http.MethodPatch, "/settings/capacity", map[string]any{"plan_limit": map[string]any{"max_utilization": nil, "max_systems": held + 1}}, http.StatusOK)
		start := make(chan struct{})
		codes := make(chan int, racers)
		for i := 0; i < racers; i++ {
			name := fmt.Sprintf("race-%d-%d", round, i)
			go func() {
				<-start
				code, _ := r.c.send(r.owner, http.MethodPost, "/systems", map[string]any{"name": name})
				codes <- code
			}()
		}
		close(start)
		created, refused := 0, 0
		for i := 0; i < racers; i++ {
			switch code := <-codes; code {
			case http.StatusCreated:
				created++
			case http.StatusConflict:
				refused++
			default:
				t.Fatalf("round %d: unexpected status %d", round, code)
			}
		}
		if created != 1 || refused != racers-1 || count() != held+1 {
			t.Fatalf("round %d: %d created, %d refused, %d systems, want 1 created, %d refused, %d systems", round, created, refused, count(), racers-1, held+1)
		}
	}
}
