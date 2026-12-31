package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestCommandIssueAPI drives the command pillar's composition over HTTP: issuing a
// command records a caused event, opens the intended value the observed value settles
// against, and returns the computed settlement verdict. A zero settle window makes the
// verdict immediate: observed matching intended is settled, a mismatch is failed. An
// unknown command_type is a 422, an out-of-scope component a 404, and an ungranted
// caller a 403.
func TestCommandIssueAPI(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	ownerTok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	// A settleable command with a zero window, so settlement is immediate.
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "set-input-now", Label: "Set input (now)", TargetPropertyType: "video-input", SettleWindowSeconds: 0,
	}); err != nil {
		t.Fatalf("create command type: %v", err)
	}
	// The device already reports hdmi2 (an observed series row the command
	// settles against; the current value is the latest row, #591).
	if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{
		OwnerKind: "component", OwnerID: "disp-1", Key: "video-input", Instance: "",
		Value: "hdmi2", TS: time.Now().UTC(),
	}}); err != nil {
		t.Fatalf("seed observed: %v", err)
	}

	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	// Issue set-input-now to hdmi2: the observed value already matches, but no
	// outpost reported running it inside the zero window (#4348).
	// The response carries the caused event id and the recorded status (#590),
	// which round-trips the terminal outcome.
	var matched struct {
		CausedEventID int64  `json:"caused_event_id"`
		Settlement    string `json:"settlement"`
		Status        string `json:"status"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{
		"command_type": "set-input-now", "value": "hdmi2",
	}, http.StatusOK), &matched)
	if matched.Settlement != "failed" || matched.CausedEventID == 0 {
		t.Fatalf("issue to matching value: want failed with a caused event, got %+v", matched)
	}
	if matched.Status != "timed-out" {
		t.Fatalf("issue to matching value: want recorded status timed-out, got %q", matched.Status)
	}

	// The caused event was recorded: a command-issued occurrence with origin caused.
	var events struct {
		Events []struct {
			Key    string `json:"key"`
			Origin string `json:"origin"`
		} `json:"events"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/disp-1/events", nil, http.StatusOK), &events)
	var foundCaused bool
	for _, e := range events.Events {
		if e.Key == "command-issued" && e.Origin == "caused" {
			foundCaused = true
		}
	}
	if !foundCaused {
		t.Fatalf("no caused command-issued event recorded: %+v", events.Events)
	}

	// Issue to hdmi3: the observed value (hdmi2) no longer matches the intended one,
	// so past the zero window it is a failed command, and the failure is recorded.
	var failed struct {
		Settlement string `json:"settlement"`
		Status     string `json:"status"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{
		"command_type": "set-input-now", "value": "hdmi3",
	}, http.StatusOK), &failed)
	if failed.Settlement != "failed" {
		t.Fatalf("issue to mismatched value: want failed, got %q", failed.Settlement)
	}
	if failed.Status != "failed" {
		t.Fatalf("issue to mismatched value: want recorded status failed, got %q", failed.Status)
	}

	// A fire-and-forget command reads issued until its outpost reports it run
	// (#1630): the computed verdict stays none (nothing was told), and the
	// execution report settles it.
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "edge-1"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "reboot-proto", Label: "Reboot Proto", Version: "1.0.0", Spec: []byte(`{"version": 1, "transport": "tcp",
		"inputs": [{"name": "host", "kind": "string", "required": true}, {"name": "port", "kind": "number", "default": "4998"}],
		"commands": [{"command_type": "reboot", "request": {"line": "REBOOT"}}]}`)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	comp, drv, outpost := "disp-1", "reboot-proto", "edge-1"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &comp, Outpost: &outpost, Choice: storage.AnyOutpost,
		Inputs: map[string]string{"host": "10.20.4.80"}}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}
	var ff struct {
		ID         int64  `json:"id"`
		Settlement string `json:"settlement"`
		Status     string `json:"status"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{
		"command_type": "reboot",
	}, http.StatusOK), &ff)
	if ff.Settlement != "none" || ff.Status != "issued" {
		t.Fatalf("fire-and-forget: want verdict none with status issued, got %+v", ff)
	}
	pulled, err := gw.PendingOutpostCommands(ctx, "edge-1")
	if err != nil || len(pulled) != 1 || pulled[0].ID != ff.ID {
		t.Fatalf("the outpost's pull = %+v (%v), want the reboot", pulled, err)
	}
	if err := gw.RecordCommandExecution(ctx, "edge-1", ff.ID, "", ""); err != nil {
		t.Fatalf("report: %v", err)
	}
	var carried struct {
		Status    string `json:"status"`
		SettledBy string `json:"settled_by"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, fmt.Sprintf("/components/disp-1/commands/%d", ff.ID), nil, http.StatusOK), &carried)
	if carried.Status != "sent-not-confirmed" || carried.SettledBy != "reply" {
		t.Fatalf("fire-and-forget once the outpost ran it: want sent-not-confirmed by its report, got %+v", carried)
	}
	var listed struct {
		Commands []struct {
			ID    int64  `json:"id"`
			Phase string `json:"phase"`
		} `json:"commands"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodGet, "/components/disp-1/commands?status=sent-not-confirmed", nil, http.StatusOK), &listed)
	if len(listed.Commands) != 1 || listed.Commands[0].ID != ff.ID || listed.Commands[0].Phase != "sent-not-confirmed" {
		t.Fatalf("list by status sent-not-confirmed = %+v, want the reboot", listed)
	}

	// An unknown command_type is a 422.
	c.do(ownerTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{"command_type": "no_such_command"}, http.StatusUnprocessableEntity)

	// A params payload that violates the type's params_schema is a 422 (#595);
	// one within the schema issues as before.
	if _, err := gw.CreateCommandType(ctx, "", storage.CommandTypeSpec{
		Name: "set-level", ParamsSchema: []byte(`{"type":"object","required":["level"],"properties":{"level":{"type":"integer"}}}`),
	}); err != nil {
		t.Fatalf("create parameterized command type: %v", err)
	}
	c.do(ownerTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{
		"command_type": "set-level", "params": map[string]any{"level": "loud"},
	}, http.StatusUnprocessableEntity)
	c.do(ownerTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{
		"command_type": "set-level", "params": map[string]any{"level": 50},
	}, http.StatusOK)

	// An operator with command:issue but scoped to a different component gets a
	// non-disclosing 404 on disp-1 (permission gate passes, scope injection hides it).
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "other-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create other: %v", err)
	}
	other, err := gw.GetComponent(ctx, "other-1", all)
	if err != nil {
		t.Fatalf("get other: %v", err)
	}

	// other-1 reports nothing, so past the zero window there is no observation to
	// match: the verdict keeps its shipped meaning (failed) while the recorded
	// status distinguishes the unanswered command as timed-out.
	var unanswered struct {
		Settlement string `json:"settlement"`
		Status     string `json:"status"`
	}
	json.Unmarshal(c.do(ownerTok, http.MethodPost, "/components/other-1/commands:issue", map[string]any{
		"command_type": "set-input-now", "value": "hdmi2",
	}, http.StatusOK), &unanswered)
	if unanswered.Settlement != "failed" || unanswered.Status != "timed-out" {
		t.Fatalf("unanswered command: want verdict failed with status timed-out, got %+v", unanswered)
	}
	opTok := setupScopedViewer(t, ctx, dsn, "op-other", "operator", "component", other.ID)
	c.do(opTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{"command_type": "reboot"}, http.StatusNotFound)

	// An ungranted user is forbidden to issue.
	noneTok := userWithGrants(t, ctx, dsn, "nocmd", nil)
	c.do(noneTok, http.MethodPost, "/components/disp-1/commands:issue", map[string]any{"command_type": "reboot"}, http.StatusForbidden)
}
