package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// A log line a service sends about a system lands on that system and names the
// service (#3772): on the system's lines, its Timeline's read, and the
// service's page and side panel. A reader who may not view the service sees
// its name with no id, and a reader who may not view the system never sees the
// line.
func TestALogLineAboutASystemLandsOnItOverHTTP(t *testing.T) {
	t.Parallel()
	r := newRelayedRig(t)
	conn, err := pgx.Connect(r.ctx, r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(r.ctx)
	sysID := entityID(t, r.c, r.owner, "/systems", "boardroom")
	var rel string
	if err := conn.QueryRow(r.ctx, `select id::text from manages_relationship where downstream_system_id = $1`, sysID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	const message = "meeting ended early"
	if _, err := r.gw.LandBatch(r.ctx, storage.IngestBatch{BatchID: "sys-line", Writer: storage.PushWriter(), Fanned: &storage.FannedRows{
		Writer: storage.FanoutWriter(r.manager), Relationships: []string{rel},
		LogLines: []storage.LogLineWrite{{OwnerKind: "system", OwnerID: sysID, UpstreamID: r.manager, Source: "rooms-feed", Severity: "warning",
			Message: message, TS: time.Now().UTC().Add(-time.Minute), Record: linkedRecord(t, r.ctx, conn, rel)}}}}); err != nil {
		t.Fatal(err)
	}

	type line struct {
		Message   string `json:"message"`
		Component string `json:"component"`
		OwnerKind string `json:"owner_kind"`
		Owner     string `json:"owner"`
		ManagedBy *upRef `json:"managed_by"`
	}
	var got struct {
		Logs    []line   `json:"logs"`
		Sources []string `json:"sources"`
		Results []struct {
			Logs []line `json:"logs"`
		} `json:"results"`
	}
	read := func(tok, path string, status int) []byte {
		t.Helper()
		got.Logs, got.Sources, got.Results = nil, nil, nil
		raw := r.c.do(tok, http.MethodGet, path, nil, status)
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
		}
		return raw
	}
	views := func(tok string, status int) []byte {
		t.Helper()
		got.Results = nil
		raw := r.c.do(tok, http.MethodPost, "/views:run", map[string]any{"bindings": []map[string]any{{"primitive": "log", "kind": "system", "refs": []string{sysID}, "window_seconds": 3600}}}, status)
		if status == http.StatusOK {
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
		}
		return raw
	}
	named := upRef{Name: "meetings-cloud", ID: r.manager, Label: "Meetings Cloud"}
	check := func(who string, lines []line, want upRef) {
		t.Helper()
		if len(lines) != 1 || lines[0].Message != message || lines[0].ManagedBy == nil || *lines[0].ManagedBy != want {
			t.Errorf("%s: %+v, want the one line, managed by %+v", who, lines, want)
		}
	}

	read(r.owner, "/systems/boardroom/logs", http.StatusOK)
	check("the system's lines", got.Logs, named)
	if len(got.Logs) == 1 && got.Logs[0].Component != "" {
		t.Errorf("the system's own line names the component %q, want none", got.Logs[0].Component)
	}
	if strings.Join(got.Sources, ",") != "rooms-feed" {
		t.Errorf("sources = %v, want rooms-feed", got.Sources)
	}
	views(r.owner, http.StatusOK)
	if len(got.Results) != 1 {
		t.Fatalf("views = %+v, want one result", got)
	}
	check("the system's Timeline read", got.Results[0].Logs, named)

	// The service's page, and its side panel for this system.
	for _, q := range []string{"", "?owner_kind=system&owner=boardroom"} {
		read(r.owner, "/components/meetings-cloud/reported/logs"+q, http.StatusOK)
		var mine []line
		for _, l := range got.Logs {
			if l.Message == message {
				mine = append(mine, l)
			}
		}
		if len(mine) != 1 || mine[0].OwnerKind != "system" || mine[0].Owner != "boardroom" {
			t.Errorf("reported/logs%s = %+v, want the line, on the system boardroom", q, got.Logs)
		}
	}
	// It is not one of the service's own lines any more.
	if raw := read(r.owner, "/components/meetings-cloud/logs", http.StatusOK); strings.Contains(string(raw), message) {
		t.Errorf("the service's own Logs holds the system's line: %s", raw)
	}

	// May view the system, not the service: the name, and no id.
	sysOnly := userWithGrants(t, r.ctx, r.dsn, "sys-only", []grant{{role: "viewer", scopeKind: "system", scopeID: sysID}})
	name := upRef{Name: "meetings-cloud", Label: "Meetings Cloud"}
	raw := read(sysOnly, "/systems/boardroom/logs", http.StatusOK)
	check("a reader of the system alone", got.Logs, name)
	if strings.Contains(string(raw), r.manager) {
		t.Errorf("the service's id reaches a reader who may not view it: %s", raw)
	}
	raw = views(sysOnly, http.StatusOK)
	check("a reader of the system alone, on its Timeline", got.Results[0].Logs, name)
	if strings.Contains(string(raw), r.manager) {
		t.Errorf("the service's id reaches a reader who may not view it, on the Timeline: %s", raw)
	}

	// May view the service, not the system: never the line.
	svcOnly := userWithGrants(t, r.ctx, r.dsn, "svc-only", []grant{{role: "viewer", scopeKind: "component", scopeID: r.manager}})
	for _, path := range []string{"/components/meetings-cloud/reported/logs", "/components/meetings-cloud/logs"} {
		if raw := read(svcOnly, path, http.StatusOK); strings.Contains(string(raw), message) {
			t.Errorf("%s shows a reader of the service alone the system's line: %s", path, raw)
		}
	}
	read(svcOnly, "/components/meetings-cloud/reported/logs?owner_kind=system&owner=boardroom", http.StatusNotFound)
	read(svcOnly, "/systems/boardroom/logs", http.StatusNotFound)
	if raw := views(svcOnly, http.StatusNotFound); strings.Contains(string(raw), message) {
		t.Errorf("the Timeline read shows the line: %s", raw)
	}
}
