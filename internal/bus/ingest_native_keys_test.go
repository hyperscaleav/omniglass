package bus_test

import (
	"context"
	"encoding/json"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity/identitytest"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/collection/probekeys"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
	ogv1 "github.com/hyperscaleav/omniglass/proto/og/v1"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
)

// TestOutpostLaneLandsEveryNativeKey is the other half of #1080: the push lane
// refuses every key only an outpost may write, and the outpost itself still writes
// each one. An outpost publishes every native key (read from probekeys, so a key
// added there is covered here, collection-failed on the event lane among them)
// on its own telemetry subject, for its own task, and every one lands under
// the task's component, instanced by the endpoint: the outpost's writer is the
// one the outpost-probe class admits (ADR-0161).
func TestOutpostLaneLandsEveryNativeKey(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test needs Postgres + nats-server")
	}
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	all := scope.Set{All: true}
	if _, err := gw.CreateOutpost(ctx, "", storage.OutpostSpec{Name: "outpost-a"}, all, all); err != nil {
		t.Fatalf("create outpost: %v", err)
	}
	const token = "secret-a"
	if _, err := gw.SetEnrollmentToken(ctx, "", "outpost-a", hashHex(token), all); err != nil {
		t.Fatalf("mint token: %v", err)
	}
	if _, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "disp-1"}, all, all, all, all, all); err != nil {
		t.Fatalf("create component: %v", err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into endpoint (name, transport, component, outpost_id, params) values
		('ssh', 'ssh', (select id from component where name = 'disp-1'), (select user_id from outpost where name = 'outpost-a'), '{"target":"127.0.0.1:22"}'::jsonb)`); err != nil {
		t.Fatalf("insert endpoint: %v", err)
	}
	if _, err := conn.Exec(ctx, `insert into task (id, mode, endpoint_id, enabled) values
		('t-ssh', 'poll', (select id from endpoint where name = 'ssh'), true)`); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	conn.Close(ctx)

	srv, err := bus.New(bus.Config{Host: "127.0.0.1", Port: -1}, gw)
	if err != nil {
		t.Fatalf("start bus: %v", err)
	}
	defer srv.Shutdown()
	nc, err := nats.Connect(srv.ClientURL(), busca.Trust(srv.CACert()),
		identitytest.Login(t, srv.ClientURL(), srv.CACert(), "outpost-a", token),
		nats.CustomInboxPrefix(collection.InboxPrefix("outpost-a")),
	)
	if err != nil {
		t.Fatalf("outpost connect: %v", err)
	}
	defer nc.Close()

	// One batch carrying every native key on its seeded lane, with a value its
	// type accepts (a property's first enum member, else a plain string).
	metricTypes, err := gw.ListMetricTypes(ctx)
	if err != nil {
		t.Fatalf("metric types: %v", err)
	}
	propertyTypes, err := gw.ListPropertyTypes(ctx)
	if err != nil {
		t.Fatalf("property types: %v", err)
	}
	isMetric := map[string]bool{}
	for _, mt := range metricTypes {
		isMetric[mt.Name] = true
	}
	propertyValue := map[string]string{}
	for _, pt := range propertyTypes {
		v := `"from-the-outpost"`
		var schema struct {
			Enum []any `json:"enum"`
		}
		if len(pt.Validation) > 0 {
			if err := json.Unmarshal(pt.Validation, &schema); err != nil {
				t.Fatalf("property type %s validation: %v", pt.Name, err)
			}
		}
		if len(schema.Enum) > 0 {
			raw, _ := json.Marshal(schema.Enum[0])
			v = string(raw)
		}
		propertyValue[pt.Name] = v
	}
	eventTypes, err := gw.ListEventTypes(ctx)
	if err != nil {
		t.Fatalf("event types: %v", err)
	}
	isEvent := map[string]bool{}
	for _, et := range eventTypes {
		isEvent[et.Name] = true
	}
	group := &ogv1.TaskGroup{TaskId: "t-ssh"}
	native := probekeys.Native()
	for _, key := range native {
		if isMetric[key] {
			group.Metrics = append(group.Metrics, &ogv1.MetricSample{Name: key, Value: 7})
			continue
		}
		if isEvent[key] {
			group.Events = append(group.Events, &ogv1.EventSample{Name: key, Message: "from the outpost"})
			continue
		}
		v, ok := propertyValue[key]
		if !ok {
			t.Fatalf("native key %s is seeded on no lane", key)
		}
		group.Properties = append(group.Properties, &ogv1.PropertySample{Name: key, ValueJson: v})
	}
	publishEvent(t, nc, "outpost-a", &ogv1.TelemetryBatch{OutpostId: "outpost-a", Groups: []*ogv1.TaskGroup{group}})

	for _, key := range native {
		deadline := time.Now().Add(5 * time.Second)
		for {
			var landed bool
			switch {
			case isEvent[key]:
				evs, err := gw.ListComponentEvents(ctx, "disp-1", storage.HistoryRange{}, 10, storage.EventFilter{})
				if err != nil {
					t.Fatalf("events: %v", err)
				}
				for _, e := range evs {
					landed = landed || (e.Key == key && e.Instance == "ssh" && e.Message == "from the outpost")
				}
			case isMetric[key]:
				m, err := gw.LatestMetricInstance(ctx, "disp-1", key, "ssh")
				if err != nil {
					t.Fatalf("latest metric %s: %v", key, err)
				}
				landed = m != nil && m.Value == 7 && m.Provenance == "observed"
			default:
				p, err := gw.LatestProperty(ctx, "disp-1", key, "ssh")
				if err != nil {
					t.Fatalf("latest property %s: %v", key, err)
				}
				var want string
				_ = json.Unmarshal([]byte(propertyValue[key]), &want)
				landed = p != nil && p.Value == want && p.Provenance == "observed"
			}
			if landed {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the outpost's own %s never landed", key)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
