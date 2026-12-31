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

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// Power cycling a component through the outlet or port that feeds it (#3753),
// over the real API and database. The PDU and switch are read by the shipped
// drivers; the test writes what their walks would report.

type powerFixture struct {
	*relationshipE2E
	pg *storage.PG
}

// newPowerFixture is rack-pdu (a Ferrite PDU) and rack-switch (a Gantry PoE
// switch), each attached on outpost edge-power, with codec-1 on outlet 4 and
// camera-1 on PoE port ge3, all of it on and reported.
func newPowerFixture(t *testing.T) *powerFixture {
	t.Helper()
	f := newRelationshipE2E(t)
	gw, err := storage.NewPG(f.ctx, f.dsn, storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	f.c = &apiClient{t: t, ctx: f.ctx, base: srv.URL}
	p := &powerFixture{relationshipE2E: f, pg: gw}
	storagetest.SeedLabCatalog(t, gw)
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(f.ctx, "", storage.OutpostSpec{Name: "edge-power"}, all, all); err != nil {
		t.Fatal(err)
	}
	p.device("rack-pdu", "codec-1", "camera-1")
	p.device("rack-switch")
	secretOf := func(name, secretType string, fields map[string]string) {
		if _, err := gw.CreateSecret(f.ctx, "", storage.SecretSpec{Name: name, SecretType: secretType, OwnerKind: "platform", Fields: fields}, all, all); err != nil {
			t.Fatal(err)
		}
	}
	secretOf("community", "snmp-community", map[string]string{"community": "public"})
	secretOf("login", "basic-auth", map[string]string{"username": "admin", "password": "admin"})
	p.attach("rack-pdu", "ferrite-pdu-snmp", "community", "community")
	p.attach("rack-pdu", "ferrite-pdu-api", "login", "login")
	p.attach("rack-switch", "gantry-poe-snmp", "community", "community")
	p.attach("rack-switch", "gantry-poe-api", "login", "login")

	f.connect(f.owner, "power-cord", "rack-pdu", "4", "codec-1")
	f.connect(f.owner, "network-link", "rack-switch", "ge3", "camera-1")
	p.outlet("4", "on")
	p.port("ge3", "on", 6.5)
	return p
}

// device makes components of the display product and keeps their ids.
func (p *powerFixture) device(names ...string) {
	p.t.Helper()
	for _, n := range names {
		p.component(n, p.display)
		p.ids[n] = entityID(p.t, p.c, p.owner, "/components", n)
	}
}

func (p *powerFixture) attach(component, driverName, input, secretName string) {
	p.t.Helper()
	all := scope.Set{All: true}
	outpost := "edge-power"
	if _, err := p.pg.CreateEndpoint(p.ctx, "", storage.EndpointSpec{Driver: &driverName, Component: &component, Outpost: &outpost,
		Choice: storage.AnyOutpost, Inputs: map[string]string{"host": "10.20.9.40", input: secretName},
		SecretRead: all, SecretBind: all, SecretAdmin: all}, all); err != nil {
		p.t.Fatalf("attach %s to %s: %v", driverName, component, err)
	}
}

func (p *powerFixture) exec(sql string, args ...any) {
	p.t.Helper()
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		p.t.Fatal(err)
	}
	defer conn.Close(p.ctx)
	if _, err := conn.Exec(p.ctx, sql, args...); err != nil {
		p.t.Fatalf("%s: %v", sql, err)
	}
}

// walk stamps a complete read of a table that saw one row.
func (p *powerFixture) walk(component, function, instance string) {
	p.t.Helper()
	p.exec(`insert into table_read (endpoint_id, function_name, read_at)
		select e.id, $2, now() from endpoint e join driver d on d.id = e.driver_id where e.component = $1::uuid and d.name like '%-snmp'
		on conflict (endpoint_id, function_name) do update set read_at = excluded.read_at, stale_since = null`, p.ids[component], function)
	p.exec(`insert into table_instance (endpoint_id, function_name, instance, last_observed_at)
		select e.id, $2, $3, now() from endpoint e join driver d on d.id = e.driver_id where e.component = $1::uuid and d.name like '%-snmp'
		on conflict (endpoint_id, function_name, instance) do update set last_observed_at = excluded.last_observed_at, missing_since = null`,
		p.ids[component], function, instance)
}

func (p *powerFixture) reading(component, property, instance, value string) {
	p.t.Helper()
	p.exec(`insert into property (ts, owner_kind, component_id, property_type_id, instance, value, provenance, source)
		values (clock_timestamp(), 'component', $1::uuid, (select id from property_type where name = $2), $3, to_jsonb($4::text), 'observed', 'snmp')`,
		p.ids[component], property, instance, value)
}

func (p *powerFixture) metric(component, name, instance string, value float64) {
	p.t.Helper()
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		p.t.Fatal(err)
	}
	defer conn.Close(p.ctx)
	var endpoint string
	if err := conn.QueryRow(p.ctx, `select e.id::text from endpoint e join driver d on d.id = e.driver_id
		where e.component = $1::uuid and d.name like '%-snmp'`, p.ids[component]).Scan(&endpoint); err != nil {
		p.t.Fatal(err)
	}
	if err := p.pg.InsertMetricSamples(p.ctx, storage.OutpostWriter(p.ids[component], endpoint), []storage.MetricSampleWrite{
		{OwnerKind: "component", OwnerID: p.ids[component], Key: name, Instance: instance, Value: value, Source: "snmp", TS: time.Now()},
	}); err != nil {
		p.t.Fatalf("write %s: %v", name, err)
	}
}

func (p *powerFixture) outlet(n, state string) {
	p.t.Helper()
	p.walk("rack-pdu", "outlets", n)
	p.reading("rack-pdu", "outlet-state", n, state)
	p.metric("rack-pdu", "outlet-current", n, 0.42)
}

func (p *powerFixture) port(name, state string, watts float64) {
	p.t.Helper()
	p.walk("rack-switch", "ports", name)
	p.reading("rack-switch", "poe-state", name, state)
	p.metric("rack-switch", "port-poe-power", name, watts)
}

func (p *powerFixture) cycle(tok, component, commandType string) (int, []byte) {
	p.t.Helper()
	return p.c.send(tok, http.MethodPost, "/components/"+component+"/commands:issue", map[string]any{"command_type": commandType})
}

func (p *powerFixture) on(role, component string) grant {
	return grant{role: role, scopeKind: "component", scopeID: p.ids[component]}
}

// powerWire is GET /components/{name}/power.
type powerWire struct {
	Supplies []struct {
		CommandType string   `json:"command_type"`
		Feeder      string   `json:"feeder"`
		FeederID    string   `json:"feeder_id"`
		Hidden      bool     `json:"hidden"`
		Port        string   `json:"port"`
		State       string   `json:"state"`
		Current     *float64 `json:"current"`
	} `json:"supplies"`
	CommandType string `json:"command_type"`
	Refusal     string `json:"refusal"`
}

func (p *powerFixture) power(tok, component string) powerWire {
	p.t.Helper()
	var w powerWire
	mustJSON(p.t, p.c.do(tok, http.MethodGet, "/components/"+component+"/power", nil, http.StatusOK), &w)
	return w
}

// Who may cycle: command:issue on the component that is fed, and nothing on
// the PDU that does it.
func TestWhoMayPowerCycleOverHTTP(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	// A location that holds codec-1 and not the PDU.
	p.c.do(p.owner, http.MethodPost, "/locations", map[string]any{"name": "desk", "location_type": "campus"}, http.StatusCreated)
	p.c.do(p.owner, http.MethodPost, "/components/codec-1:move", map[string]any{"location": "desk"}, http.StatusOK)
	desk := entityID(t, p.c, p.owner, "/locations", "desk")

	fed := p.user("fed-only", p.on("component-commander", "codec-1"))
	for name, c := range map[string]struct {
		tok  string
		code int
	}{
		"command:issue on the PDU only":                          {p.user("pdu-only", p.on("component-commander", "rack-pdu")), http.StatusNotFound},
		"command:issue on neither":                               {p.user("reads-the-codec", p.on("viewer", "codec-1")), http.StatusForbidden},
		"command:issue on the fed only":                          {fed, http.StatusOK},
		"command:issue on both":                                  {p.user("both", p.on("component-commander", "codec-1"), p.on("component-commander", "rack-pdu")), http.StatusOK},
		"a role at a location that holds only the fed component": {p.user("desk-commander", grant{role: "component-commander", scopeKind: "location", scopeID: desk}), http.StatusOK},
	} {
		if st, raw := p.cycle(c.tok, "codec-1", "power-cycle"); st != c.code {
			t.Errorf("%s = %d %s, want %d", name, st, raw, c.code)
		}
	}

	// What it sent is the codec's own command, through the PDU, on outlet 4.
	var sent routedWire
	st, raw := p.cycle(fed, "codec-1", "power-cycle")
	if st != http.StatusOK {
		t.Fatalf("cycle = %d %s", st, raw)
	}
	mustJSON(t, raw, &sent)
	if sent.Component != "codec-1" || sent.CommandType != "power-cycle" || sent.Via == nil || sent.Via.Component != "rack-pdu" ||
		!sent.Via.Hidden || sent.Via.ComponentID != "" || sent.Via.RelationshipType != "connection" || sent.Settlement != "pending" {
		t.Errorf("the cycle = %s", raw)
	}
	for _, secret := range []string{p.ids["rack-pdu"], "ferrite", "edge-power", "10.20.9.40"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the answer to someone who may not read the PDU holds %q: %s", secret, raw)
		}
	}
	// And nothing else of the PDU: not the page, not its commands, not a
	// command of its own.
	for _, path := range []string{"/components/rack-pdu", "/components/rack-pdu/power"} {
		if st, raw := p.c.send(fed, http.MethodGet, path, nil); st != http.StatusNotFound {
			t.Errorf("GET %s = %d %s, want 404", path, st, raw)
		}
	}
	if st, raw := p.c.send(fed, http.MethodPost, "/components/rack-pdu/commands:issue", map[string]any{"command_type": "set-outlet", "params": map[string]any{"outlet": 1, "state": "off"}}); st != http.StatusNotFound {
		t.Errorf("set-outlet on the PDU = %d %s, want 404", st, raw)
	}

	read := p.power(fed, "codec-1")
	if len(read.Supplies) != 1 || read.Supplies[0].Feeder != "rack-pdu" || !read.Supplies[0].Hidden || read.Supplies[0].FeederID != "" ||
		read.Supplies[0].Port != "" || read.Supplies[0].State != "" || read.Supplies[0].Current != nil ||
		read.CommandType != "power-cycle" || read.Refusal != "" {
		t.Errorf("what feeds the codec = %+v", read)
	}
	open := p.power(p.owner, "codec-1")
	if len(open.Supplies) != 1 || open.Supplies[0].Port != "4" || open.Supplies[0].State != "on" || open.Supplies[0].Current == nil || *open.Supplies[0].Current != 0.42 {
		t.Errorf("what feeds the codec, to someone who reads the PDU = %+v", open)
	}

	// Which outlet it went through goes with the closed end (ADR-4472): not on
	// the command, and not on the codec's timeline.
	for _, path := range []string{fmt.Sprintf("/components/codec-1/commands/%d", sent.ID), "/components/codec-1/commands"} {
		if raw := string(p.c.do(fed, http.MethodGet, path, nil, http.StatusOK)); strings.Contains(raw, `"outlet"`) || strings.Contains(raw, `"instance":"4"`) {
			t.Errorf("GET %s names the outlet: %s", path, raw)
		}
	}
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(p.ctx)
	var named int
	if err := conn.QueryRow(p.ctx, `select count(*) from event where component_id = $1 and source = 'command'
		and (coalesce(instance, '') <> '' or attributes ? 'outlet')`, p.ids["codec-1"]).Scan(&named); err != nil {
		t.Fatal(err)
	}
	if named != 0 {
		t.Errorf("%d command events on the codec name the outlet", named)
	}
}

func TestAPoECycleOverHTTP(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	fed := p.user("camera-only", p.on("component-commander", "camera-1"))
	var sent routedWire
	st, raw := p.cycle(fed, "camera-1", "poe-cycle")
	if st != http.StatusOK {
		t.Fatalf("poe-cycle = %d %s", st, raw)
	}
	mustJSON(t, raw, &sent)
	if sent.Component != "camera-1" || sent.Via == nil || sent.Via.Component != "rack-switch" {
		t.Errorf("the cycle = %s", raw)
	}
}

// One case per refusal: each says why in plain words, and gives nothing away
// about what else is fed.
func TestPowerCycleRefusalsOverHTTP(t *testing.T) {
	t.Parallel()
	type refusal struct {
		set  func(p *powerFixture)
		send string
		says string
	}
	for name, c := range map[string]refusal{
		"nothing feeds it": {
			set:  func(p *powerFixture) { p.device("bare-1"); p.ids["codec-1"] = p.ids["bare-1"] },
			says: "no power connection says what feeds this component",
		},
		"two power connections": {
			set:  func(p *powerFixture) { p.device("ups-1"); p.connect(p.owner, "power-cord", "ups-1", "1", "codec-1") },
			says: "this component has more than one power connection",
		},
		"the other command type": {send: "poe-cycle", says: "the outlet on rack-pdu feeds this component, so send power-cycle"},
		"the port gives no power": {
			set: func(p *powerFixture) {
				p.device("cam-2")
				p.ids["codec-1"] = p.ids["cam-2"]
				p.connect(p.owner, "network-link", "rack-switch", "ge5", "cam-2")
				p.port("ge5", "on", 0)
			},
			send: "poe-cycle",
			says: "the port on rack-switch gives no power",
		},
		"the outlet is off": {set: func(p *powerFixture) { p.outlet("4", "off") }, says: "the outlet on rack-pdu is off"},
		"the outlet was never reported": {
			set: func(p *powerFixture) {
				p.exec(`delete from property where component_id = $1::uuid and instance = '4'`, p.ids["rack-pdu"])
			},
			says: "rack-pdu has never reported the outlet",
		},
		"the outlet is gone": {
			set: func(p *powerFixture) {
				p.exec(`update table_instance set missing_since = now() where instance = '4'`)
			},
			says: "the outlet on rack-pdu is gone",
		},
		"the PDU is down": {
			set: func(p *powerFixture) {
				if _, err := p.pg.RaiseAlarm(p.ctx, "", "rack-pdu", storage.AlarmSpec{Severity: "high", Message: "out"}); err != nil {
					p.t.Fatal(err)
				}
			},
			says: "rack-pdu is down",
		},
		"the outlet feeds another component": {
			set: func(p *powerFixture) {
				p.device("panel-9")
				p.connect(p.owner, "power-cord", "rack-pdu", "4", "panel-9")
			},
			says: "the outlet on rack-pdu also feeds something else",
		},
		"a power strip hides another component": {
			set: func(p *powerFixture) {
				p.device("strip-1", "panel-9")
				p.c.do(p.owner, http.MethodDelete, "/relationships/"+p.connections(p.owner, "codec-1")[0].ID, nil, http.StatusNoContent)
				p.connect(p.owner, "power-cord", "rack-pdu", "4", "strip-1")
				p.connect(p.owner, "power-cord", "strip-1", "a", "codec-1")
				p.connect(p.owner, "power-cord", "strip-1", "b", "panel-9")
			},
			says: "the outlet on rack-pdu also feeds something else",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPowerFixture(t)
			fed := p.user("fed-only", p.on("component-commander", "codec-1"))
			target := "codec-1"
			if c.set != nil {
				c.set(p)
			}
			if name == "nothing feeds it" {
				target = "bare-1"
				fed = p.user("fed-bare", p.on("component-commander", "bare-1"))
			}
			if name == "the port gives no power" {
				target = "cam-2"
				fed = p.user("fed-cam", p.on("component-commander", "cam-2"))
			}
			if c.send == "" {
				c.send = "power-cycle"
			}
			st, raw := p.cycle(fed, target, c.send)
			if st != http.StatusConflict || !strings.Contains(string(raw), c.says) {
				t.Errorf("cycle = %d %s, want a 409 saying %q", st, raw, c.says)
			}
			for _, secret := range []string{"panel-9", "strip-1", p.ids["rack-pdu"], "ferrite", "10.20.9.40"} {
				if strings.Contains(string(raw), secret) {
					t.Errorf("the refusal holds %q: %s", secret, raw)
				}
			}
			// The same reason is read before anyone presses anything.
			if c.send == "power-cycle" {
				if got := p.power(fed, target); !strings.Contains(got.Refusal, c.says) {
					t.Errorf("GET power refusal = %q, want %q", got.Refusal, c.says)
				}
			}
			// Nothing read of a PDU that is down, or of an outlet that is
			// gone, is shown as current.
			if name == "the PDU is down" || name == "the outlet is gone" {
				if got := p.power(p.owner, target); len(got.Supplies) != 1 || got.Supplies[0].State != "" || got.Supplies[0].Current != nil {
					t.Errorf("what was last read is served as current: %+v", got.Supplies)
				}
			}
			// Someone who reads the PDU is told which outlet.
			if strings.Contains(c.says, "the outlet") && c.send == "power-cycle" {
				if got := p.power(p.owner, target); !strings.Contains(got.Refusal, "outlet 4") {
					t.Errorf("GET power refusal to a reader of the PDU = %q, want it to name outlet 4", got.Refusal)
				}
			}
			var issued int
			conn, err := pgx.Connect(p.ctx, p.dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(p.ctx)
			if err := conn.QueryRow(p.ctx, `select count(*) from command`).Scan(&issued); err != nil {
				t.Fatal(err)
			}
			if issued != 0 {
				t.Errorf("%d commands were recorded by a refused cycle", issued)
			}
		})
	}
}

// The check and the send use the same state: a connection that changes before
// the outpost takes the command means nothing is cycled.
func TestACycleWhoseConnectionChangedIsNotSent(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(p *powerFixture, cord string){
		"the cord moved to another outlet": func(p *powerFixture, cord string) {
			p.c.do(p.owner, http.MethodDelete, "/relationships/"+cord, nil, http.StatusNoContent)
			p.outlet("5", "on")
			p.connect(p.owner, "power-cord", "rack-pdu", "5", "codec-1")
		},
		"the cord was removed": func(p *powerFixture, cord string) {
			p.c.do(p.owner, http.MethodDelete, "/relationships/"+cord, nil, http.StatusNoContent)
		},
		"another component was plugged into the outlet": func(p *powerFixture, _ string) {
			p.device("panel-9")
			p.connect(p.owner, "power-cord", "rack-pdu", "4", "panel-9")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPowerFixture(t)
			cord := p.connections(p.owner, "codec-1")[0].ID
			var sent routedWire
			st, raw := p.cycle(p.owner, "codec-1", "power-cycle")
			if st != http.StatusOK {
				t.Fatalf("cycle = %d %s", st, raw)
			}
			mustJSON(t, raw, &sent)
			change(p, cord)
			pending, err := p.pg.PendingOutpostCommands(p.ctx, "edge-power")
			if err != nil {
				t.Fatal(err)
			}
			if len(pending) != 0 {
				b, _ := json.Marshal(pending)
				t.Errorf("the outpost was handed %s, want nothing", b)
			}
			var got routedWire
			mustJSON(t, p.c.do(p.owner, http.MethodGet, fmt.Sprintf("/components/codec-1/commands/%d", sent.ID), nil, http.StatusOK), &got)
			if got.Status != "failed" || !strings.Contains(got.Reason, "not sent: ") {
				t.Errorf("the command = %+v, want failed, not sent", got)
			}
		})
	}
}

// A cycle already handed out, whose connection then changed, is not sent
// again, and is not called failed: the first copy may have run (#4494).
func TestARedeliveryAfterTheConnectionChangedIsNotSentAgain(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	cord := p.connections(p.owner, "codec-1")[0].ID
	var sent routedWire
	st, raw := p.cycle(p.owner, "codec-1", "power-cycle")
	if st != http.StatusOK {
		t.Fatalf("cycle = %d %s", st, raw)
	}
	mustJSON(t, raw, &sent)
	if pending, err := p.pg.PendingOutpostCommands(p.ctx, "edge-power"); err != nil || len(pending) != 1 {
		t.Fatalf("first delivery = %d %v, want the cycle", len(pending), err)
	}
	p.c.do(p.owner, http.MethodDelete, "/relationships/"+cord, nil, http.StatusNoContent)
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(p.ctx)
	if _, err := conn.Exec(p.ctx, `update command set dispatched_at = now() - interval '1 hour' where id = $1`, sent.ID); err != nil {
		t.Fatal(err)
	}
	if pending, err := p.pg.PendingOutpostCommands(p.ctx, "edge-power"); err != nil || len(pending) != 0 {
		t.Fatalf("redelivery = %d %v, want nothing", len(pending), err)
	}
	var got routedWire
	mustJSON(t, p.c.do(p.owner, http.MethodGet, fmt.Sprintf("/components/codec-1/commands/%d", sent.ID), nil, http.StatusOK), &got)
	if got.Status != "sent-not-confirmed" || !strings.Contains(got.Reason, "not sent again: ") {
		t.Errorf("the command = %+v, want sent, not confirmed, and not sent again", got)
	}
}

// With nothing changed, the outpost is handed the PDU's own reboot of outlet 4.
func TestACycleIsSentAsThePDUsReboot(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	if st, raw := p.cycle(p.owner, "codec-1", "power-cycle"); st != http.StatusOK {
		t.Fatalf("cycle = %d %s", st, raw)
	}
	pending, err := p.pg.PendingOutpostCommands(p.ctx, "edge-power")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("pending = %+v, want one", pending)
	}
	b, _ := json.Marshal(pending[0])
	if !strings.Contains(string(b), "set-outlet") || !strings.Contains(string(b), "reboot") {
		t.Errorf("the outpost was handed %s, want a set-outlet reboot", b)
	}
}

// walkOutlet lands what the PDU's walk reports of an outlet's state, as its
// outpost would.
func (p *powerFixture) walkOutlet(instance, state string) {
	p.t.Helper()
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		p.t.Fatal(err)
	}
	defer conn.Close(p.ctx)
	var endpoint string
	if err := conn.QueryRow(p.ctx, `select e.id::text from endpoint e join driver d on d.id = e.driver_id
		where e.component = $1::uuid and d.name like '%-snmp'`, p.ids["rack-pdu"]).Scan(&endpoint); err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.pg.LandBatch(p.ctx, storage.IngestBatch{BatchID: fmt.Sprintf("walk-%d", time.Now().UnixNano()),
		Writer: storage.OutpostWriter(p.ids["rack-pdu"], endpoint), Properties: []storage.PropertySampleWrite{
			{OwnerKind: "component", OwnerID: p.ids["rack-pdu"], Key: "outlet-state", Instance: instance, Value: state, Source: "snmp", TS: time.Now()},
		}}); err != nil {
		p.t.Fatalf("land outlet-state: %v", err)
	}
}

// The fed component's live read wakes when its outlet's values are read: a
// watch on the component alone, by someone who may not read the PDU, hears it.
func TestAWatchOnAFedComponentHearsItsOutletOverHTTP(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	tok := p.user("watches-codec", p.on("viewer", "codec-1"))
	w := (&viewsFixture{ctx: p.ctx, base: p.c.base}).openWatchQuery(t, tok,
		"topics=component%3Acodec-1&observed=component%3Acodec-1", "")
	if w.status != http.StatusOK {
		t.Fatalf("watch = %d", w.status)
	}
	w.until(t, "the stream's opening mark", func(ev sseEvent) bool { return ev.Event == "mark" })
	p.walkOutlet("4", "off")
	w.until(t, "the codec's topic to hear the outlet", func(ev sseEvent) bool {
		if ev.Event != "observed" {
			return false
		}
		c := changedOf(t, ev)
		if strings.Contains(ev.Data, "rack-pdu") || strings.Contains(ev.Data, p.ids["rack-pdu"]) {
			t.Errorf("the notice names the PDU: %s", ev.Data)
		}
		return c.Topic == "component:codec-1"
	})
}

// How a cycle ended is read from the outlet's reading, which is the PDU's: a
// reader who may not open the PDU gets the ending and not the reading.
func TestAPowerCycleOutcomeKeepsTheOutletReadingClosed(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	fed := p.user("fed-only", p.on("component-commander", "codec-1"))
	var sent routedWire
	st, raw := p.cycle(fed, "codec-1", "power-cycle")
	if st != http.StatusOK {
		t.Fatalf("cycle = %d %s", st, raw)
	}
	mustJSON(t, raw, &sent)
	path := fmt.Sprintf("/components/codec-1/commands/%d", sent.ID)
	type outcome struct {
		Status    string          `json:"status"`
		SettledBy string          `json:"settled_by"`
		Reason    string          `json:"reason"`
		Observed  json.RawMessage `json:"observed"`
	}
	for _, end := range []struct{ status, reading, reason string }{
		{"settled", "on", "observed on, the intended value"},
		{"failed", "off", "observed off, not the intended on"},
	} {
		// The verdict as the outlet's reading records it.
		p.exec(`update command set status = $2, settled_at = now(), settled_by = 'observation', reason = $3,
			observed_value = to_jsonb($4::text), observed_at = now() where id = $1`, sent.ID, end.status, end.reason, end.reading)
		var open, closed outcome
		mustJSON(t, p.c.do(p.owner, http.MethodGet, path, nil, http.StatusOK), &open)
		mustJSON(t, p.c.do(fed, http.MethodGet, path, nil, http.StatusOK), &closed)
		if open.Reason != end.reason || len(open.Observed) == 0 {
			t.Fatalf("to a reader of the PDU = %+v", open)
		}
		if closed.Status != end.status || len(closed.Observed) != 0 || strings.Contains(closed.Reason, "observed") || closed.Reason == "" {
			t.Errorf("to a reader of the codec alone = %+v", closed)
		}
	}
}

// A power read holds one database connection, so many at once cannot each hold
// one and wait for a second.
func TestAPowerReadNeedsOneConnection(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	sep := "?"
	if strings.Contains(p.dsn, "?") {
		sep = "&"
	}
	gw, err := storage.NewPG(p.ctx, p.dsn+sep+"pool_max_conns=1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	defer cancel()
	got, err := gw.ComponentPower(ctx, "codec-1", scope.Set{IDs: []string{p.ids["codec-1"]}})
	if err != nil {
		t.Fatalf("read with one connection: %v", err)
	}
	if len(got.Supplies) != 1 || !got.Supplies[0].FeederHidden {
		t.Errorf("supplies = %+v", got.Supplies)
	}
	gw.Close()
}

// An install that had its own power-cycle type before one shipped keeps it:
// its name is the operator's command, not a cycle of what feeds the component.
func TestAnOperatorsOwnPowerCycleTypeIsTheirsOverHTTP(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	p.exec(`delete from command_type where name = 'power-cycle'`)
	p.c.do(p.owner, http.MethodPost, "/command-types", map[string]any{"name": "power-cycle", "label": "Ours"}, http.StatusCreated)
	if err := seed.Run(p.ctx, p.pg); err != nil {
		t.Fatal(err)
	}
	st, raw := p.cycle(p.owner, "codec-1", "power-cycle")
	if st != http.StatusOK {
		t.Fatalf("issue = %d %s", st, raw)
	}
	var sent routedWire
	mustJSON(t, raw, &sent)
	if sent.Via != nil {
		t.Errorf("the operator's own type went through %s: %s", sent.Via.Component, raw)
	}
	if got := p.power(p.owner, "codec-1"); got.Refusal == "" {
		t.Errorf("the card offers a cycle that would send the operator's type: %+v", got)
	}
}

// One pull hands out a few power cycles, since each is checked again under the
// connection lock; the rest go with the next.
func TestAPullHandsOutAFewPowerCyclesOverHTTP(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	for i := 5; i < 16; i++ {
		name, outlet := fmt.Sprintf("panel-%d", i), fmt.Sprint(i)
		p.device(name)
		p.connect(p.owner, "power-cord", "rack-pdu", outlet, name)
		p.outlet(outlet, "on")
		if st, raw := p.cycle(p.owner, name, "power-cycle"); st != http.StatusOK {
			t.Fatalf("cycle %s = %d %s", name, st, raw)
		}
	}
	// One walk saw every outlet.
	p.exec(`update table_read set read_at = now() - interval '1 minute'`)
	seen := map[int64]bool{}
	for pull, want := range []int{8, 3} {
		got, err := p.pg.PendingOutpostCommands(p.ctx, "edge-power")
		if err != nil {
			t.Fatal(err)
		}
		fresh := 0
		for _, d := range got {
			if !seen[d.ID] {
				seen[d.ID], fresh = true, fresh+1
			}
		}
		if len(got) > 8 || fresh != want {
			t.Errorf("pull %d handed out %d, %d of them new, want %d new and at most 8", pull, len(got), fresh, want)
		}
	}
}

// A command keeps the name of the PDU it went through once that PDU is gone.
func TestAPowerCycleKeepsADeletedPDUsNameOverHTTP(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	if st, raw := p.cycle(p.owner, "codec-1", "power-cycle"); st != http.StatusOK {
		t.Fatalf("cycle = %d %s", st, raw)
	}
	p.exec(`delete from component where name = 'rack-pdu'`)
	conn, err := pgx.Connect(p.ctx, p.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(p.ctx)
	var via string
	if err := conn.QueryRow(p.ctx, `select coalesce(via_name, '') from command where via_component_id is null`).Scan(&via); err != nil {
		t.Fatal(err)
	}
	if via != "rack-pdu" {
		t.Errorf("the command names %q as its sender, want rack-pdu", via)
	}
	raw := p.c.do(p.owner, http.MethodGet, "/components/codec-1/commands", nil, http.StatusOK)
	if !strings.Contains(string(raw), `"rack-pdu"`) {
		t.Errorf("the history lost the PDU's name: %s", raw)
	}
}

// Cycling a component takes the network from whatever gets it through that
// component (#3753). The power read counts them, each once, however far down,
// and names none of them.
func TestThePowerReadCountsWhatLosesItsNetworkOverHTTP(t *testing.T) {
	t.Parallel()
	p := newPowerFixture(t)
	p.device("panel-a", "panel-b", "panel-c", "panel-d")
	count := func(tok, component string) (int, string) {
		t.Helper()
		raw := p.c.do(tok, http.MethodGet, "/components/"+component+"/power", nil, http.StatusOK)
		var w struct {
			NetworkDependents *int `json:"network_dependents"`
		}
		mustJSON(t, raw, &w)
		if w.NetworkDependents == nil {
			return 0, string(raw)
		}
		if *w.NetworkDependents == 0 {
			t.Errorf("%s gives a count of 0, want none: %s", component, raw)
		}
		return *w.NetworkDependents, string(raw)
	}
	link := func(from, port, to string) { p.connect(p.owner, "network-link", from, port, to) }
	if n, raw := count(p.owner, "codec-1"); n != 0 {
		t.Errorf("with nothing behind it = %d: %s", n, raw)
	}
	// Two behind codec-1, one more behind the first, and that one linked back.
	link("codec-1", "1", "panel-a")
	link("codec-1", "2", "panel-b")
	link("panel-a", "1", "panel-c")
	link("panel-b", "1", "panel-c")
	// A link back up makes a loop. The connection writers refuse one, so it is
	// written as a row, to hold the walk to ending.
	p.exec(`with made as (
			insert into connection_relationship (from_component_id, to_component_id, kind, medium, reached_through, by)
			values ($1::uuid, $2::uuid, 'network-link', 'cat6', true, 'hand') returning id
		), carried as (
			insert into connection_relationship_protocol (connection_id, protocol, direction, provider) select id, 'network', 'both', 'from' from made
		), claimed as (
			insert into connection_claim (connection_id, source) select id, 'hand' from made
		)
		insert into connection_edge (connection_id, protocol, provider_component_id, dependent_component_id, reached_through)
		select id, 'network', $1::uuid, $2::uuid, true from made`, p.ids["panel-c"], p.ids["codec-1"])
	if n, raw := count(p.owner, "codec-1"); n != 3 {
		t.Errorf("behind codec-1 = %d, want 3: %s", n, raw)
	}
	n, raw := count(p.user("codec-only", p.on("component-commander", "codec-1")), "codec-1")
	if n != 3 {
		t.Errorf("for a reader who cannot open them = %d, want 3: %s", n, raw)
	}
	for _, secret := range []string{"panel-", p.ids["panel-a"], p.ids["panel-c"]} {
		if strings.Contains(raw, secret) {
			t.Errorf("the count names what it counted, %q: %s", secret, raw)
		}
	}
	// A component fed over PoE counts the same way.
	link("camera-1", "1", "panel-d")
	if n, raw := count(p.owner, "camera-1"); n != 1 {
		t.Errorf("behind camera-1 = %d, want 1: %s", n, raw)
	}
}
