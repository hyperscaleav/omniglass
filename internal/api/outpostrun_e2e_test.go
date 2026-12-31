package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The on-demand run routes' contract (#1163), the outpost behind them a stand-in
// that records what it was asked (the real wire is internal/outpost's
// run_ondemand_test): who may validate, preview and run now; what reaches the
// outpost; what comes back masked; and the stricter class that bounds runs in
// flight. Skipped under -short.

const outpostRunSecret = "outpost-run-pw-value"

// recordingRunner is the dependency behind the routes: it records each ask
// and answers with a fixed result, holding each answer until release closes
// when one is set.
type recordingRunner struct {
	mu       sync.Mutex
	previews [][]storage.WorklistTask
	runs     []string
	release  chan struct{}
	// held, when set, is the outpost's answer to every ask: its gates held the
	// endpoint or the target's host, so it sent nothing.
	held *collection.RunReply
}

func (r *recordingRunner) RunPreview(_ context.Context, outpost string, tasks []storage.WorklistTask, _ []string, _ time.Duration) (collection.RunReply, error) {
	r.mu.Lock()
	r.previews = append(r.previews, tasks)
	rel, held := r.release, r.held
	r.mu.Unlock()
	if rel != nil {
		<-rel
	}
	if held != nil {
		return *held, nil
	}
	return collection.RunReply{Results: []collection.RunResult{{TaskID: tasks[0].ID, Function: "identity",
		Samples: []collection.RunSample{{Name: "model-number", Text: "Edge 86"}},
		Excerpt: `{"device":{"model":"Edge 86"},"echo":"` + outpostRunSecret + `"}`}}}, nil
}

func (r *recordingRunner) RunTaskNow(_ context.Context, outpost, taskID string, _ time.Duration) (collection.RunReply, error) {
	r.mu.Lock()
	r.runs = append(r.runs, outpost+"/"+taskID)
	held := r.held
	r.mu.Unlock()
	if held != nil {
		return *held, nil
	}
	// The device echoes its credential back (a misconfigured page, a banner):
	// the answer must come back masked of it, as a preview's does.
	return collection.RunReply{Results: []collection.RunResult{{TaskID: taskID, Function: "identity",
		Samples: []collection.RunSample{{Name: "model-number", Text: "Edge 86"}, {Name: "serial-number", Text: "echo " + outpostRunSecret, Labels: map[string]string{"echo": outpostRunSecret},
			RecordKey: &collection.RunRecordKey{Key: "serial-number", Value: "echo " + outpostRunSecret}}},
		Faults:  []string{"emit firmware-version did not locate in " + outpostRunSecret},
		Excerpt: `{"echo":"` + outpostRunSecret + `"}`}}}, nil
}

type outpostRunStack struct {
	c      *apiClient
	runner *recordingRunner
	owner  string
	dsn    string
	ctx    context.Context
}

func newOutpostRunStack(t *testing.T, opts ...api.Option) *outpostRunStack {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	dsn := labSeededDSN(t)
	gw, err := storage.NewPG(ctx, dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-api"}, all, all); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "display-login", SecretType: "basic-auth", OwnerKind: "platform",
		Fields: map[string]string{"username": "admin", "password": outpostRunSecret}}, all, scope.Set{All: true}); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	srv := httptest.NewServer(api.NewHandler(gw, append([]api.Option{api.WithOutpostRunner(runner)}, opts...)...))
	t.Cleanup(srv.Close)
	return &outpostRunStack{c: &apiClient{t: t, ctx: ctx, base: srv.URL}, runner: runner, owner: bootstrapOwnerTok(t, ctx, gw), dsn: dsn, ctx: ctx}
}

var previewBody = map[string]any{"outpost": "edge-api", "driver": "boreal-edge-web", "inputs": map[string]string{"host": "10.20.4.31", "login": "display-login"}}

// A preview reaches the outpost named with the spec's polls and the secret
// unsealed, and its answer comes back masked of that secret.
func TestPreviewReachesTheOutpostAndComesBackMasked(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	raw := s.c.do(s.owner, http.MethodPost, "/drivers:preview", previewBody, http.StatusOK)
	var out struct {
		Outpost, Target string
		Stored          bool
		Results         []struct {
			Poll    string `json:"poll"`
			Excerpt string `json:"excerpt"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Outpost != "edge-api" || out.Target != "10.20.4.31:80" || out.Stored || len(out.Results) != 1 || out.Results[0].Poll != "identity" {
		t.Fatalf("preview = %s", raw)
	}
	if strings.Contains(string(raw), outpostRunSecret) || !strings.Contains(out.Results[0].Excerpt, "[redacted]") {
		t.Errorf("the answer carries the secret: %s", raw)
	}
	if len(s.runner.previews) != 1 || s.runner.previews[0][0].Secrets["login"]["password"] != outpostRunSecret {
		t.Errorf("the outpost was asked %+v", s.runner.previews)
	}
}

// A run now of an attached endpoint's poll comes back masked of the
// endpoint's own secrets wherever the device could echo them: the samples'
// text, labels and identity, and the faults (#2025).
func TestARunNowComesBackMasked(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "display-echo", "product": "generic-device"}, http.StatusCreated)
	var ep struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodPost, "/endpoints", map[string]any{"component": "display-echo", "driver": "boreal-edge-web", "outpost": "edge-api",
		"inputs": map[string]string{"host": "10.20.4.33", "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
		t.Fatal(err)
	}
	raw := s.c.do(s.owner, http.MethodPost, "/endpoints/display-echo%2F"+ep.Name+"/polls/identity:run", nil, http.StatusOK)
	if strings.Contains(string(raw), outpostRunSecret) || !strings.Contains(string(raw), "[redacted]") {
		t.Errorf("the run now answer carries the endpoint's secret: %s", raw)
	}
}

// An outpost's refusal of a run now can quote what the device said, so the
// refusal comes back masked of the endpoint's secrets too, whichever answer
// carries it (#2025).
func TestARunNowRefusalComesBackMasked(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "display-refused", "product": "generic-device"}, http.StatusCreated)
	var ep struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodPost, "/endpoints", map[string]any{"component": "display-refused", "driver": "boreal-edge-web", "outpost": "edge-api",
		"inputs": map[string]string{"host": "10.20.4.34", "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
		t.Fatal(err)
	}
	quote := "login refused: banner echoed " + outpostRunSecret
	for name, reply := range map[string]collection.RunReply{
		"gated":   {Gated: true, GateReason: "refused", Error: quote},
		"held":    {Gated: true, GateReason: "unreachable", Error: quote},
		"pending": {Pending: true, Error: quote},
		"full":    {Full: true, Error: quote},
		"failed":  {Error: quote},
	} {
		s.runner.mu.Lock()
		s.runner.held = &reply
		s.runner.mu.Unlock()
		code, raw := s.c.send(s.owner, http.MethodPost, "/endpoints/display-refused%2F"+ep.Name+"/polls/identity:run", nil)
		if code == http.StatusOK || strings.Contains(string(raw), outpostRunSecret) || !strings.Contains(string(raw), "[redacted]") {
			t.Errorf("a %s run now = %d %s, want the refusal masked of the endpoint's secret", name, code, raw)
		}
	}
}

// An outpost whose probe reads the endpoint, or the preview's target host,
// unreachable answers at once, gated with that reason (#1650): the route
// answers 409 naming it, never a 502 as though the outpost had failed, and a
// run now's answer is not a refusal's (no retry-endpoint lifts it).
func TestAHeldRunAnswersConflictNamingTheReason(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "display-held", "product": "generic-device"}, http.StatusCreated)
	var ep struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodPost, "/endpoints", map[string]any{"component": "display-held", "driver": "boreal-edge-web", "outpost": "edge-api",
		"inputs": map[string]string{"host": "10.20.4.31", "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
		t.Fatal(err)
	}
	s.runner.mu.Lock()
	s.runner.held = &collection.RunReply{Gated: true, GateReason: "unreachable",
		Error: "outpost: the endpoint is unreachable since 2026-11-09T14:03:00Z (probe t1); it reopens on the probe's next up verdict"}
	s.runner.mu.Unlock()
	code, raw := s.c.send(s.owner, http.MethodPost, "/endpoints/display-held%2F"+ep.Name+"/polls/identity:run", nil)
	if code != http.StatusConflict || !strings.Contains(string(raw), "unreachable since 2026-11-09T14:03:00Z") || strings.Contains(string(raw), "retry-endpoint") {
		t.Errorf("a held run now = %d %s, want 409 naming unreachable", code, raw)
	}
	s.runner.mu.Lock()
	s.runner.held = &collection.RunReply{Gated: true, GateReason: "unreachable",
		Error: "outpost: the host is unreachable since 2026-11-09T14:03:00Z (probe t1), so the preview was not sent; it reopens on the probe's next up verdict"}
	s.runner.mu.Unlock()
	if code, raw := s.c.send(s.owner, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusConflict || !strings.Contains(string(raw), "unreachable since") {
		t.Errorf("a held preview = %d %s, want 409 naming unreachable, not 502", code, raw)
	}
	// A preview that resolved to an inventoried endpoint (#1249) is held by
	// that endpoint's gate, a disruption or a refusal included.
	for reason, text := range map[string]string{
		"disrupted": "outpost: the endpoint at 10.20.4.31:443 is disrupted by reboot (command 42) since 2026-11-09T14:03:00Z, so the preview was not sent",
		"refused":   "outpost: the endpoint at 10.20.4.31:443 is gated: auth: 401, so the preview was not sent",
	} {
		s.runner.mu.Lock()
		s.runner.held = &collection.RunReply{Gated: true, GateReason: reason, Error: text}
		s.runner.mu.Unlock()
		if code, raw := s.c.send(s.owner, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusConflict || !strings.Contains(string(raw), text) {
			t.Errorf("a preview held %s = %d %s, want 409 naming the reason", reason, code, raw)
		}
	}
}

// Operator work past the outpost's operator lane cap (#1249) is refused there
// unrun: a 429 for a run now and a preview alike, never a gateway fault.
func TestFullOperatorLanesAnswerTooManyRequests(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "display-full", "product": "generic-device"}, http.StatusCreated)
	var ep struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodPost, "/endpoints", map[string]any{"component": "display-full", "driver": "boreal-edge-web", "outpost": "edge-api",
		"inputs": map[string]string{"host": "10.20.4.32", "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
		t.Fatal(err)
	}
	full := "the outpost's operator lanes are full; retry in a moment"
	s.runner.mu.Lock()
	s.runner.held = &collection.RunReply{Full: true, Error: full}
	s.runner.mu.Unlock()
	if code, raw := s.c.send(s.owner, http.MethodPost, "/endpoints/display-full%2F"+ep.Name+"/polls/identity:run", nil); code != http.StatusTooManyRequests || !strings.Contains(string(raw), full) {
		t.Errorf("a run now on full lanes = %d %s, want 429", code, raw)
	}
	if code, raw := s.c.send(s.owner, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusTooManyRequests || !strings.Contains(string(raw), full) {
		t.Errorf("a preview on full lanes = %d %s, want 429", code, raw)
	}
}

// A spec that does not validate is a 422 listing its findings, and the outpost is
// never asked; exactly one of driver or spec is required.
func TestPreviewRefusals(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	code, raw := s.c.send(s.owner, http.MethodPost, "/drivers:preview", map[string]any{"outpost": "edge-api",
		"spec": map[string]any{"version": 1, "transport": "http", "polls": []map[string]any{{"name": "p", "schedule": map[string]any{"every": "soon"},
			"request": map[string]any{"path": "/x"}, "emits": []map[string]any{{"name": "uptime", "extract": map[string]any{"jsonpath": "a"}}}}}}})
	if code != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "schedule") {
		t.Errorf("an invalid spec = %d %s, want 422 with its findings", code, raw)
	}
	if code, _ := s.c.send(s.owner, http.MethodPost, "/drivers:preview", map[string]any{"outpost": "edge-api"}); code != http.StatusUnprocessableEntity {
		t.Errorf("neither driver nor spec = %d, want 422", code)
	}
	if code, _ := s.c.send(s.owner, http.MethodPost, "/drivers:preview", map[string]any{"outpost": "no-such-outpost", "driver": "boreal-edge-web", "inputs": map[string]string{"host": "10.0.0.1", "login": "display-login"}}); code != http.StatusNotFound {
		t.Errorf("an unknown outpost = %d, want 404", code)
	}
	if len(s.runner.previews) != 0 {
		t.Errorf("a refused preview asked the outpost: %+v", s.runner.previews)
	}
}

// A viewer may validate (a pure check under driver:read) but neither preview
// nor run a poll now; an operator may do both.
func TestOnDemandRunPermissions(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	viewer := userWithGrants(t, s.ctx, s.dsn, "run-viewer", []grant{{role: "viewer", scopeKind: "all"}})
	operator := userWithGrants(t, s.ctx, s.dsn, "run-operator", []grant{{role: "operator", scopeKind: "all"}})
	spec := map[string]any{"spec": map[string]any{"version": 1, "transport": "tcp"}}
	if code, _ := s.c.send(viewer, http.MethodPost, "/drivers:validate", spec); code != http.StatusOK {
		t.Errorf("viewer validate = %d, want 200", code)
	}
	if code, _ := s.c.send(viewer, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusForbidden {
		t.Errorf("viewer preview = %d, want 403", code)
	}
	if code, _ := s.c.send(operator, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusOK {
		t.Errorf("operator preview = %d, want 200", code)
	}

	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "display-api", "product": "generic-device"}, http.StatusCreated)
	var ep struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodPost, "/endpoints", map[string]any{"component": "display-api", "driver": "boreal-edge-web", "outpost": "edge-api",
		"inputs": map[string]string{"host": "10.20.4.31", "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
		t.Fatal(err)
	}
	// Outposts take an all-scope outpost:read, so an operator scoped to one
	// component may not name one for a preview: a 403, not a 500.
	compID := entityID(t, s.c, s.owner, "/components", "display-api")
	scoped := userWithGrants(t, s.ctx, s.dsn, "run-scoped", []grant{{role: "operator", scopeKind: "component", scopeID: compID}})
	if code, _ := s.c.send(scoped, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusForbidden {
		t.Errorf("a component-scoped preview = %d, want 403", code)
	}
	path := "/endpoints/display-api%2F" + ep.Name + "/polls/identity:run"
	if code, _ := s.c.send(viewer, http.MethodPost, path, nil); code != http.StatusForbidden {
		t.Errorf("viewer run now = %d, want 403", code)
	}
	if code, raw := s.c.send(operator, http.MethodPost, path, nil); code != http.StatusOK || !strings.Contains(string(raw), `"stored":true`) {
		t.Errorf("operator run now = %d %s", code, raw)
	}
	if len(s.runner.runs) != 1 || !strings.HasPrefix(s.runner.runs[0], "edge-api/") {
		t.Errorf("the outpost was asked %v", s.runner.runs)
	}
}

// A Deploy user scoped to a location can run a poll on an endpoint placed in
// that location, which is the test step of Add a component (#3873). The same
// grant is refused for an endpoint outside it. This is the scope its endpoint
// create already reaches, so the role may test what it may add.
func TestADeployGrantAtALocationRunsAPollThereAndNotElsewhere(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "run-east", "location_type": "campus"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "run-annex", "location_type": "building", "parent": "run-east"}, http.StatusCreated)
	s.c.do(s.owner, http.MethodPost, "/locations", map[string]any{"name": "run-west", "location_type": "campus"}, http.StatusCreated)
	paths := map[string]string{}
	for comp, loc := range map[string]string{"run-near": "run-annex", "run-far": "run-west"} {
		s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": comp, "product": "generic-device", "location": loc}, http.StatusCreated)
		var ep struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(s.c.do(s.owner, http.MethodPost, "/endpoints", map[string]any{"component": comp, "driver": "boreal-edge-web", "outpost": "edge-api",
			"inputs": map[string]string{"host": "10.20.4.41", "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
			t.Fatal(err)
		}
		paths[comp] = "/endpoints/" + comp + "%2F" + ep.Name + "/polls/identity:run"
	}
	eastID := entityID(t, s.c, s.owner, "/locations", "run-east")
	tech := userWithGrants(t, s.ctx, s.dsn, "run-deploy-east", []grant{
		{role: "deploy", scopeKind: "location", scopeID: eastID, scopeOp: "subtree_excl_root"},
		{role: "viewer", scopeKind: "all"},
	})
	if code, raw := s.c.send(tech, http.MethodPost, paths["run-near"], nil); code != http.StatusOK {
		t.Errorf("deploy run now in its location = %d %s, want 200", code, raw)
	}
	if code, raw := s.c.send(tech, http.MethodPost, paths["run-far"], nil); code != http.StatusForbidden {
		t.Errorf("deploy run now outside its location = %d %s, want 403", code, raw)
	}
}

// The stricter class: past the per-caller bound a run is refused before
// anything is planned or asked.
func TestOnDemandRunsAreBounded(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t, api.WithOutpostRunLimits(8, 1))
	s.runner.release = make(chan struct{})
	done := make(chan int, 1)
	go func() {
		code, _ := s.c.send(s.owner, http.MethodPost, "/drivers:preview", previewBody)
		done <- code
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		s.runner.mu.Lock()
		n := len(s.runner.previews)
		s.runner.mu.Unlock()
		if n == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if code, _ := s.c.send(s.owner, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusTooManyRequests {
		t.Errorf("a second run in flight = %d, want 429", code)
	}
	close(s.runner.release)
	if code := <-done; code != http.StatusOK {
		t.Errorf("the first run = %d, want 200", code)
	}
}

// Without a bus nothing can reach an outpost: 503, not a hang.
func TestOnDemandRunsWithoutABus(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	storagetest.SeedLabCatalog(t, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	if code, _ := c.send(bootstrapOwnerTok(t, ctx, gw), http.MethodPost, "/drivers:preview", previewBody); code != http.StatusServiceUnavailable {
		t.Errorf("preview without a bus = %d, want 503", code)
	}
}

// Handing a secret to an outpost, by a preview or an attach, takes secret:bind
// over it (#2047): one that may read the secret but not bind it is refused
// both, and an edit moving the endpoint's address, naming the right; one that
// may bind it but never reveal it does all three.
func TestHandingASecretToAOutpostTakesSecretBind(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	conn, err := pgx.Connect(s.ctx, s.dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(s.ctx, `insert into role (name, permissions, inherits) values
		('bind-less', '{"driver:preview","endpoint:create,update","secret:read"}', '{viewer}'),
		('binder', '{"driver:preview","endpoint:create,update","secret:read,bind"}', '{viewer}')`); err != nil {
		t.Fatal(err)
	}
	conn.Close(s.ctx)
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "display-bind", "product": "generic-device"}, http.StatusCreated)
	attach := map[string]any{"component": "display-bind", "driver": "boreal-edge-web", "outpost": "edge-api",
		"inputs": map[string]string{"host": "10.20.4.31", "login": "display-login"}}

	reader := userWithGrants(t, s.ctx, s.dsn, "bind-less", []grant{{role: "bind-less", scopeKind: "all"}})
	if code, raw := s.c.send(reader, http.MethodPost, "/drivers:preview", previewBody); code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") {
		t.Errorf("a preview without secret:bind = %d %s, want 403 naming it", code, raw)
	}
	if code, raw := s.c.send(reader, http.MethodPost, "/endpoints", attach); code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") {
		t.Errorf("an attach without secret:bind = %d %s, want 403 naming it", code, raw)
	}

	binder := userWithGrants(t, s.ctx, s.dsn, "binder", []grant{{role: "binder", scopeKind: "all"}})
	s.c.do(binder, http.MethodPost, "/drivers:preview", previewBody, http.StatusOK)
	var ep struct {
		ID     string            `json:"id"`
		Inputs map[string]string `json:"inputs"`
	}
	if err := json.Unmarshal(s.c.do(binder, http.MethodPost, "/endpoints", attach, http.StatusCreated), &ep); err != nil || ep.ID == "" {
		t.Fatalf("binder attach: %v", err)
	}
	s.c.do(binder, http.MethodPost, "/secrets/display-login:reveal", nil, http.StatusForbidden)

	// Moving a bound endpoint's address sends its credential somewhere new, so
	// it takes secret:bind too: the bind-less edit is refused and the stored
	// host stays put.
	move := map[string]any{"inputs": map[string]string{"host": "10.20.4.32"}}
	if code, raw := s.c.send(reader, http.MethodPatch, "/endpoints/"+ep.ID, move); code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") {
		t.Errorf("an address edit without secret:bind = %d %s, want 403 naming it", code, raw)
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodGet, "/endpoints/"+ep.ID, nil, http.StatusOK), &ep); err != nil {
		t.Fatal(err)
	}
	if ep.Inputs["host"] != "10.20.4.31" {
		t.Errorf("the refused edit moved the host to %q", ep.Inputs["host"])
	}
	s.c.do(binder, http.MethodPatch, "/endpoints/"+ep.ID, move, http.StatusOK)

	// Pinning the endpoint to the server moves its credential off the outpost
	// too (#3513), so it takes secret:bind as a move to another outpost does.
	pin := map[string]any{"pinned_to_server": true}
	if code, raw := s.c.send(reader, http.MethodPatch, "/endpoints/"+ep.ID, pin); code != http.StatusForbidden || !strings.Contains(string(raw), "secret:bind") {
		t.Errorf("a pin to the server without secret:bind = %d %s, want 403 naming it", code, raw)
	}
	var placed struct {
		Outpost string `json:"outpost"`
		Pinned  bool   `json:"pinned_to_server"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodGet, "/endpoints/"+ep.ID, nil, http.StatusOK), &placed); err != nil {
		t.Fatal(err)
	}
	if placed.Outpost != "edge-api" || placed.Pinned {
		t.Errorf("the refused pin moved the endpoint: outpost %q, pinned %v", placed.Outpost, placed.Pinned)
	}
	s.c.do(binder, http.MethodPatch, "/endpoints/"+ep.ID, pin, http.StatusOK)
}

// An agent acting for its person binds a credential it never reads (#2047): it
// previews with it and attaches it, runs the endpoint's poll now, and every
// answer comes back masked of it; the attach is audited as the agent's, and
// the plaintext stays out of its reach.
func TestAnAgentRunsAPollWithACredentialItNeverReads(t *testing.T) {
	t.Parallel()
	s := newOutpostRunStack(t)
	agent := mintAgent(t, s.c, s.owner, map[string]any{"description": "claude", "agent": "claude", "ttl_days": 7})

	if raw := s.c.do(agent.Token, http.MethodPost, "/drivers:preview", previewBody, http.StatusOK); strings.Contains(string(raw), outpostRunSecret) {
		t.Errorf("the agent's preview carries the secret: %s", raw)
	}
	s.c.do(s.owner, http.MethodPost, "/components", map[string]any{"name": "display-agent", "product": "generic-device"}, http.StatusCreated)
	var ep struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(s.c.do(agent.Token, http.MethodPost, "/endpoints", map[string]any{"component": "display-agent", "driver": "boreal-edge-web", "outpost": "edge-api",
		"inputs": map[string]string{"host": "10.20.4.34", "login": "display-login"}}, http.StatusCreated), &ep); err != nil {
		t.Fatal(err)
	}
	raw := s.c.do(agent.Token, http.MethodPost, "/endpoints/display-agent%2F"+ep.Name+"/polls/identity:run", nil, http.StatusOK)
	if strings.Contains(string(raw), outpostRunSecret) || !strings.Contains(string(raw), "[redacted]") {
		t.Errorf("the agent's run now carries the secret: %s", raw)
	}

	var audit struct {
		Events []struct {
			Verb  string `json:"verb"`
			Agent string `json:"agent"`
		} `json:"events"`
	}
	if err := json.Unmarshal(s.c.do(s.owner, http.MethodGet, "/audit-log?agent=claude&resource=endpoint", nil, http.StatusOK), &audit); err != nil {
		t.Fatal(err)
	}
	if len(audit.Events) == 0 || audit.Events[0].Agent != "claude" {
		t.Errorf("the agent's attach is not audited as its own: %+v", audit.Events)
	}
	s.c.do(agent.Token, http.MethodPost, "/secrets/display-login:reveal", nil, http.StatusForbidden)
	s.c.do(agent.Token, http.MethodPost, "/secrets/display-login:copy", nil, http.StatusForbidden)
}
