package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestAPortWithNoPoeSettingIsRefused (#4177): the switch's port table holds
// ge8, an uplink it gives no power on, so no poe-state is read for it. A
// power command naming it is refused, naming the port, and records nothing;
// a port with a setting is accepted; and the instance read the picker draws
// its choices from leaves ge8 out.
func TestAPortWithNoPoeSettingIsRefused(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	ctx := context.Background()
	before := time.Now().Add(-time.Hour)
	for _, port := range []string{"ge1", "ge2", "ge8"} {
		r.confirm(t, port, before)
	}
	r.observe(t, "ge1", "off", before)
	r.observe(t, "ge2", "on", before)

	for _, state := range []string{"on", "off", "cycle"} {
		_, err := r.gw.IssueCommand(ctx, r.actor, "component", "sw-g", "set-port-poe", "", nil,
			json.RawMessage(`{"port": "ge8", "state": "`+state+`"}`))
		if !errors.Is(err, storage.ErrCommandInstanceNoReading) ||
			!strings.Contains(err.Error(), `port "ge8" has no poe-state reading`) || !strings.Contains(err.Error(), "ge1, ge2") {
			t.Errorf("set-port-poe %s on a port with no setting: err = %v, want refused naming the port and the ones with a setting", state, err)
		}
	}
	var commands int
	if err := connectDSN(t, r.dsn).QueryRow(ctx, `select count(*) from command`).Scan(&commands); err != nil {
		t.Fatal(err)
	}
	if commands != 0 {
		t.Errorf("refused issues recorded %d commands", commands)
	}

	// A port the table does not hold at all is still refused as before.
	_, err := r.gw.IssueCommand(ctx, r.actor, "component", "sw-g", "set-port-poe", "", nil, json.RawMessage(`{"port": "ge9", "state": "on"}`))
	if !errors.Is(err, storage.ErrCommandInstanceUnknown) || !strings.Contains(err.Error(), "ge1, ge2") || strings.Contains(err.Error(), "ge8") {
		t.Errorf("set-port-poe on ge9: err = %v, want no such row, offering only the ports with a setting", err)
	}
	r.issue(t, `{"port": "ge1", "state": "on"}`, 0)

	read, err := r.gw.ComponentInstances(ctx, "sw-g", "poe-state", scope.Set{All: true})
	if err != nil || len(read) != 1 {
		t.Fatalf("instance read of poe-state: %+v, %v", read, err)
	}
	var ports []string
	for _, i := range read[0].Instances {
		ports = append(ports, i.Instance)
	}
	if !slices.Equal(ports, []string{"ge1", "ge2"}) {
		t.Errorf("the picker's ports = %v, want ge1, ge2", ports)
	}
}

// TestASwitchWithNoPoePortRefusesEveryPort (#4177): a complete read of the
// port table that read no poe-state at all leaves nothing to set.
func TestASwitchWithNoPoePortRefusesEveryPort(t *testing.T) {
	t.Parallel()
	r := newPortRig(t)
	r.confirm(t, "ge1", time.Now().Add(-time.Hour))
	_, err := r.gw.IssueCommand(context.Background(), r.actor, "component", "sw-g", "set-port-poe", "", nil, json.RawMessage(`{"port": "ge1", "state": "off"}`))
	if !errors.Is(err, storage.ErrCommandInstanceNoReading) || !strings.Contains(err.Error(), "no row has one") {
		t.Errorf("set-port-poe on a switch that gives no power: err = %v, want refused", err)
	}
	_, err = r.gw.IssueCommand(context.Background(), r.actor, "component", "sw-g", "set-port-poe", "", nil, json.RawMessage(`{"port": "ge9", "state": "off"}`))
	if !errors.Is(err, storage.ErrCommandInstanceUnknown) || !strings.Contains(err.Error(), "no row of it has a reading") {
		t.Errorf("set-port-poe on ge9 of that switch: err = %v, want no such row, without saying the table is empty", err)
	}
}
