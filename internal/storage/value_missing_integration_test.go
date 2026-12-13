package storage_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// A starred value its driver polls reads missing once it has been quiet for
// the missing-data intervals, and the shipped rule for it raises nothing until
// it is turned on (#3564, ADR-3556).
func TestAStarredPolledValueReadsMissingAndTheRuleIsOffUntilTurnedOn(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, storagetest.NewDSN(t), storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		t.Fatal(err)
	}
	all := scope.Set{All: true}

	comp, err := gw.CreateComponent(ctx, "", storage.ComponentSpec{Name: "amp-1"}, all, all, all, all, all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.CreateSecret(ctx, "", storage.SecretSpec{Name: "lab-community", SecretType: "snmp-community", OwnerKind: "platform",
		Fields: map[string]string{"community": "public"}}, all, true); err != nil {
		t.Fatal(err)
	}
	starred := strings.Replace(snmpSpec, `"version": 1,`, `"version": 1, "stars": ["uptime"],`, 1)
	if _, err := gw.CreateDriver(ctx, "", storage.Driver{Name: "snmp-scalar", Label: "SNMP Scalar", Version: "1.0.0", Spec: []byte(starred)}); err != nil {
		t.Fatalf("create driver: %v", err)
	}
	name, drv := "amp-1", "snmp-scalar"
	if _, err := gw.CreateEndpoint(ctx, "", storage.EndpointSpec{Driver: &drv, Component: &name,
		Inputs:     map[string]string{"host": "10.20.4.40", "community": "lab-community"},
		SecretRead: all, SecretBind: all, CanAdmin: true}, all); err != nil {
		t.Fatalf("attach: %v", err)
	}

	// The value was last read ten minutes ago, against a 60 second poll.
	now := time.Now().UTC()
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "uptime-old", Writer: storage.OutpostWriter(comp.ID, "snmp"),
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: "uptime", Source: "snmp",
			Value: 5, TS: now.Add(-10 * time.Minute)}}}); err != nil {
		t.Fatalf("land the reading: %v", err)
	}

	ages, err := gw.PolledValueAges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ages) != 1 || ages[0].Key != "uptime" || ages[0].Every != 60*time.Second {
		t.Fatalf("polled value ages = %+v, want the one starred uptime due every 60s", ages)
	}
	write := func() {
		t.Helper()
		if err := gw.RecordMissingValues(ctx, time.Now().UTC()); err != nil {
			t.Fatalf("record value-missing: %v", err)
		}
	}
	write()

	// The shipped rule binds to products by their driver's stars; this amp has
	// no product, so bind it by hand the way an operator would.
	if _, err := gw.CreateEventRuleBinding(ctx, "", "starred-value-missing",
		storage.EventRuleBindingSpec{Component: "amp-1", VariableRead: all}, all, all); err != nil {
		t.Fatalf("bind the rule to the amp: %v", err)
	}

	// Off by default: the reading is 1, and no alarm is raised.
	if err := gw.SweepEventRules(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := openAlarmsByRule(t, ctx, gw, "amp-1", "starred-value-missing"); n != 0 {
		t.Fatalf("the shipped rule is off, but %d alarms are open", n)
	}

	// Turned on at the amp (alarm-on-missing-value 1 there), the next reading
	// raises one alarm.
	if _, err := gw.CreateVariable(ctx, "", storage.VariableSpec{Name: "alarm-on-missing-value", ValueType: "float",
		OwnerKind: "component", OwnerName: &name, Value: json.RawMessage("1"), OwnerRead: all}, all); err != nil {
		t.Fatalf("turn the alarm on for the amp: %v", err)
	}
	write()
	if err := gw.SweepEventRules(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if n := openAlarmsByRule(t, ctx, gw, "amp-1", "starred-value-missing"); n != 1 {
		t.Fatalf("a missing value with the alarm on left %d alarms open, want 1", n)
	}

	// The value reads again: the next reading is 0 and the alarm clears.
	if _, err := gw.LandBatch(ctx, storage.IngestBatch{BatchID: "uptime-new", Writer: storage.OutpostWriter(comp.ID, "snmp"),
		Metrics: []storage.MetricSampleWrite{{OwnerKind: "component", OwnerID: comp.ID, Key: "uptime", Source: "snmp",
			Value: 6, TS: time.Now().UTC()}}}); err != nil {
		t.Fatal(err)
	}
	if ages, err = gw.PolledValueAges(ctx); err != nil {
		t.Fatal(err)
	}
	write()
	if n := openAlarmsByRule(t, ctx, gw, "amp-1", "starred-value-missing"); n != 0 {
		t.Fatalf("a value read again left %d alarms open, want 0", n)
	}
}
