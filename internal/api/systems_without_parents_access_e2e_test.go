package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// systemsWithoutParentsVersion is the migration that turns every system parent
// into a membership and drops the column (#4588).
const systemsWithoutParentsVersion = "20270101164927"

// Access to a system another system is in comes from a role on that system, or
// on a location it is in, and from nothing else (#4588). The fleet is nested
// the way it was before the upgrade, upgraded, and then every way to reach each
// system and component is asked as each person. A person reaches a thing every
// way or no way, and is told about its alarm exactly when they can open it.
//
//	av (r1)                    loose (no location)
//	  audio (b2)                 loose-inner (no location)
//	    mics (none stored)
//	  video (none stored)
//	signage: added to av, never made inside it
//
// Each component is in the system its name follows; amp is in av and audio.
func TestAnInnerSystemIsReachedByItsOwnRolesAndLocationsAlone(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	own := p.owner
	locs := map[string]string{}
	for _, l := range [][3]string{{"hq", "campus", ""}, {"b1", "building", "hq"}, {"r1", "room", "b1"}, {"b2", "building", "hq"}} {
		body := map[string]any{"name": l[0], "location_type": l[1]}
		if l[2] != "" {
			body["parent"] = l[2]
		}
		locs[l[0]] = idOfReply(t, p.c.do(own, http.MethodPost, "/locations", body, http.StatusCreated))
	}
	systems := map[string]string{}
	for _, s := range [][2]string{{"av", "r1"}, {"audio", "b2"}, {"mics", ""}, {"video", ""}, {"loose", ""}, {"loose-inner", ""}, {"signage", ""}} {
		body := map[string]any{"name": s[0]}
		if s[1] != "" {
			body["location"] = s[1]
		}
		systems[s[0]] = idOfReply(t, p.c.do(own, http.MethodPost, "/systems", body, http.StatusCreated))
	}
	p.c.do(own, http.MethodPut, "/systems/av/member-systems/signage", nil, http.StatusNoContent)
	comps := map[string]string{}
	for _, c := range [][2]string{{"mic", "audio"}, {"capsule", "mics"}, {"screen", "video"}, {"spare", "loose-inner"}, {"amp", "av"},
		{"cloud", "audio"}, {"codec-a", "audio"}, {"codec-b", "audio"}} {
		product := "generic-device"
		if c[0] == "cloud" {
			product = matchingService(p)
		}
		comps[c[0]] = idOfReply(t, p.c.do(own, http.MethodPost, "/components", map[string]any{"name": c[0], "product": product, "system": c[1]}, http.StatusCreated))
	}
	p.c.do(own, http.MethodPut, "/systems/audio/members/amp", nil, http.StatusNoContent)

	// Nest the fleet as it stood before the upgrade, then upgrade it.
	if err := migrate.RollbackBelow(p.dsn, systemsWithoutParentsVersion); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(p.ctx) }()
	for _, n := range [][2]string{{"audio", "av"}, {"mics", "audio"}, {"video", "av"}, {"loose-inner", "loose"}} {
		if _, err := conn.Exec(p.ctx, `update system set parent_id = $2 where id = $1`, systems[n[0]], systems[n[1]]); err != nil {
			t.Fatalf("nest %s in %s: %v", n[0], n[1], err)
		}
	}
	if err := migrate.Run(p.dsn); err != nil {
		t.Fatalf("upgrade: %v", err)
	}

	// A role on the outer system, on the inner one, on each location and on
	// everything.
	for _, s := range []string{"av", "audio", "loose"} {
		p.person("on-"+s, "admin", "system", systems[s])
	}
	for l, id := range locs {
		p.person("at-"+l, "admin", "location", id)
	}
	p.person("everywhere", "admin", "all", "")

	hq := func(more ...string) []string { return append([]string{"everywhere", "at-hq"}, more...) }
	systemReach := map[string][]string{
		"av":          hq("at-b1", "at-r1", "on-av"),
		"audio":       hq("at-b2", "on-audio"),
		"mics":        hq("at-b2"),
		"video":       hq("at-b1", "at-r1"),
		"loose":       {"everywhere", "on-loose"},
		"loose-inner": {"everywhere"},
		"signage":     {"everywhere"},
	}
	compReach := map[string][]string{
		"mic":     hq("at-b2", "on-audio"),
		"capsule": hq("at-b2"),
		"screen":  hq("at-b1", "at-r1"),
		"spare":   {"everywhere"},
		"amp":     hq("at-b1", "at-r1", "at-b2", "on-av", "on-audio"),
	}

	// Messages: every person is in the group the rule tells.
	p.c.do(own, http.MethodPost, "/user-groups", map[string]any{"name": "on-call"}, http.StatusCreated)
	for _, id := range p.ids {
		p.c.do(own, http.MethodPost, "/user-groups/on-call/members", map[string]any{"user_id": id}, http.StatusNoContent)
	}
	p.c.do(own, http.MethodPost, "/notification-targets", map[string]any{"name": "page", "kind": "user_group",
		"user_group": "on-call", "channels": []string{"inbox"}}, http.StatusCreated)
	p.c.do(own, http.MethodPost, "/action-rules", map[string]any{"name": "page-on-call", "on": []string{"raised"}, "targets": []string{"page"}}, http.StatusCreated)

	compAlarm, systemAlarm, secrets := map[string]string{}, map[string]string{}, map[string]string{}
	for name := range compReach {
		compAlarm[name] = idOfReply(t, p.c.do(own, http.MethodPost, "/components/"+name+"/alarms", map[string]any{"severity": "high", "message": "down"}, http.StatusCreated))
		secrets[name] = idOfReply(t, p.c.do(own, http.MethodPost, "/secrets", secretReq("key-"+name, "component", name, "c"), http.StatusCreated))
	}
	for name := range systemReach {
		var id string
		if err := conn.QueryRow(p.ctx, `insert into alarm (owner_kind, system_id, severity, message, dedup_key) values ('system', $1, 'high', 'fault', 'fault') returning id`,
			systems[name]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		systemAlarm[name] = id
	}
	approval := ambiguousMatch(p, comps["cloud"])

	for who, tok := range p.toks {
		ask := func(way, thing string, got, want bool) {
			t.Helper()
			if got != want {
				t.Errorf("%s, %s %s: %t, want %t", who, way, thing, got, want)
			}
		}
		status := func(method, path string, body any) int {
			code, _ := p.c.send(tok, method, path, body)
			return code
		}
		listed := func(path, id string) bool {
			return strings.Contains(string(p.c.do(tok, http.MethodGet, path, nil, http.StatusOK)), `"`+id+`"`)
		}
		for name, id := range systems {
			want := slices.Contains(systemReach[name], who)
			ask("opens system", name, status(http.MethodGet, "/systems/"+name, nil) == http.StatusOK, want)
			ask("lists system", name, listed("/systems", id), want)
			ask("finds system", name, listed("/search?q="+name, id), want)
			ask("sees in the fleet view", name, listed("/views/fleet", id), want)
			ask("opens the health of", name, status(http.MethodGet, "/systems/"+name+"/health", nil) == http.StatusOK, want)
			ask("opens the alarms of", name, status(http.MethodGet, "/systems/"+name+"/alarms", nil) == http.StatusOK, want)
			ask("lists the alarm on", name, listed("/alarms", systemAlarm[name]), want)
			ask("acknowledges the alarm on", name, status(http.MethodPost, "/systems/"+name+"/alarms/"+systemAlarm[name]+":acknowledge", nil) == http.StatusOK, want)
		}
		// The count a person reads is the count of what they reach.
		want := 0
		for _, people := range systemReach {
			if slices.Contains(people, who) {
				want++
			}
		}
		got := 0
		for _, n := range listNames(t, p.c, tok, "/systems") {
			if _, ours := systems[n]; ours {
				got++
			}
		}
		if got != want {
			t.Errorf("%s counts %d systems, want %d", who, got, want)
		}
		inbox := p.inbox(who)
		for name := range compReach {
			want := slices.Contains(compReach[name], who)
			ask("opens component", name, status(http.MethodGet, "/components/"+name, nil) == http.StatusOK, want)
			ask("lists component", name, listed("/components", comps[name]), want)
			ask("finds component", name, listed("/search?q="+name, comps[name]), want)
			ask("opens the commands of", name, status(http.MethodGet, "/components/"+name+"/commands", nil) == http.StatusOK, want)
			ask("opens the alarms of", name, status(http.MethodGet, "/components/"+name+"/alarms", nil) == http.StatusOK, want)
			ask("lists the alarm on", name, listed("/alarms", compAlarm[name]), want)
			ask("lists the secret of", name, listed("/secrets", secrets[name]), want)
			ask("reveals the secret of", name, status(http.MethodPost, "/secrets/"+secrets[name]+":reveal", nil) == http.StatusOK, want)
			told := slices.ContainsFunc(inbox.Notifications, func(n inboxNotice) bool { return n.Alarm == compAlarm[name] })
			ask("is told about", name, told, want)
		}
		wantApproval := slices.Contains(compReach["mic"], who)
		ask("lists the approval on", "audio's components", listed("/approvals", approval), wantApproval)
	}
}

// idOfReply is the id a create replied with.
func idOfReply(t *testing.T, body []byte) string {
	t.Helper()
	var r struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.ID == "" {
		t.Fatalf("no id in %s: %v", body, err)
	}
	return r.ID
}

// matchingService makes a service product whose driver matches records to
// components by serial number, and returns its name.
func matchingService(p *people) string {
	p.t.Helper()
	line := `record["serial-number"] == component["serial-number"]`
	p.c.do(p.owner, http.MethodPost, "/drivers", map[string]any{"name": "platform", "label": "Platform", "spec": map[string]any{
		"version": 1, "transport": "https", "inputs": []map[string]any{{"name": "host", "kind": "string", "required": true}},
		"polls": []map[string]any{{"name": "devices", "schedule": map[string]any{"every": "30s"}, "records": "devices", "request": map[string]any{"path": "/devices"},
			"record_key": map[string]any{"key": "ucc-device-id", "extract": map[string]any{"jsonpath": "id"}},
			"emits":      []map[string]any{{"name": "serial-number", "extract": map[string]any{"jsonpath": "sn"}}}}},
		"provides": []map[string]any{{"type": "manages", "instances": "records", "for": "component",
			"record_key": map[string]any{"key": "ucc-device-id"}, "match": []string{line}}}}}, http.StatusCreated)
	p.c.do(p.owner, http.MethodPost, "/products", map[string]any{"name": "platform", "label": "Platform", "kind": "service", "component_type": "generic-device", "driver_id": "platform"}, http.StatusCreated)
	return "platform"
}

// ambiguousMatch gives codec-a and codec-b one serial number and has the
// service report it, and returns the id of the approval that leaves waiting.
func ambiguousMatch(p *people, cloud string) string {
	p.t.Helper()
	all := scope.Set{All: true}
	for _, name := range []string{"codec-a", "codec-b"} {
		if _, err := p.gw.SetProperty(p.ctx, "", "component", entityID(p.t, p.c, p.owner, "/components", name), "serial-number", "", json.RawMessage(`"SN1"`), all, all); err != nil {
			p.t.Fatal(err)
		}
	}
	now := time.Now()
	if _, err := p.gw.LandBatch(p.ctx, storage.IngestBatch{BatchID: "a-d1", Writer: storage.PushWriter(),
		Records:   []storage.ServiceRecordWrite{{ServiceID: cloud, Key: "ucc-device-id", Value: "d1", Fields: map[string]string{"serial-number": "SN1"}}},
		Unmatched: []storage.UnmatchedRecordWrite{{ManagedByID: cloud, Key: "ucc-device-id", Value: "d1", Count: 1, FirstAt: now, LastAt: now}}}); err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.gw.MatchRecords(p.ctx); err != nil {
		p.t.Fatal(err)
	}
	var list approvalsList
	if err := json.Unmarshal(p.c.do(p.owner, http.MethodGet, "/approvals?kind=ambiguous_match", nil, http.StatusOK), &list); err != nil || len(list.Approvals) != 1 {
		p.t.Fatalf("approvals = %+v: %v, want one", list, err)
	}
	return list.Approvals[0].ID
}
