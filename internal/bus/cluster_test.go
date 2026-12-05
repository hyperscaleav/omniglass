package bus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestClusterConfigValidate(t *testing.T) {
	ok := ClusterConfig{Name: "omniglass", Host: "0.0.0.0", Port: 6222, Routes: []string{"nats-route://bus-0.bus:6222"}, Secret: "s3cret"}
	for _, tc := range []struct {
		name     string
		cfg      ClusterConfig
		node     string
		replicas int
		wantErr  string
	}{
		{name: "single node, defaults", cfg: ClusterConfig{}, replicas: 0},
		{name: "single node, one replica", cfg: ClusterConfig{}, replicas: 1},
		{name: "single node refuses three replicas", cfg: ClusterConfig{}, replicas: 3, wantErr: "single bus member"},
		{name: "clustered, three replicas", cfg: ok, node: "bus-0", replicas: 3},
		{name: "clustered, one replica", cfg: ok, node: "bus-0", replicas: 1},
		{name: "clustered without a secret", cfg: ClusterConfig{Port: 6222, Routes: ok.Routes}, node: "bus-0", replicas: 3, wantErr: "secret"},
		{name: "clustered without a node name", cfg: ok, node: "", replicas: 3, wantErr: "unique name"},
		{name: "clustered without routes", cfg: ClusterConfig{Port: 6222, Secret: "s"}, node: "bus-0", replicas: 3, wantErr: "routes"},
		{name: "even replicas", cfg: ok, node: "bus-0", replicas: 2, wantErr: "1, 3 or 5"},
		{name: "too many replicas", cfg: ok, node: "bus-0", replicas: 7, wantErr: "1, 3 or 5"},
		{name: "a route with no port", cfg: ClusterConfig{Port: 6222, Secret: "s", Routes: []string{"omniglass-headless"}}, node: "bus-0", replicas: 3, wantErr: `"omniglass-headless"`},
		{name: "a route with no port never prints its credentials", cfg: ClusterConfig{Port: 6222, Secret: "s", Routes: []string{"nats-route://u:hunter2@seed"}}, node: "bus-0", replicas: 3, wantErr: `"seed"`},
		{name: "a route that is not a URL", cfg: ClusterConfig{Port: 6222, Secret: "s", Routes: []string{"::bad"}}, node: "bus-0", replicas: 3, wantErr: "route"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.validate(tc.node, tc.replicas)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validate: %v, want an error naming %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("validate leaked a route credential: %v", err)
			}
		})
	}
}

// The routes a node dials carry the cluster secret, and the node only accepts
// routes that present it, so a process that can reach the route port but lacks
// the secret cannot join the bus.
func TestClusterOptionsCarryTheSecretBothWays(t *testing.T) {
	cfg := ClusterConfig{Name: "og", Host: "0.0.0.0", Port: 6222, Advertise: "bus-0.bus:6222",
		Routes: []string{"nats-route://bus-0.bus:6222", "bus-1.bus:6222"}, Secret: "s3cret"}
	opts, routes, err := cfg.options()
	if err != nil {
		t.Fatal(err)
	}
	if opts.Name != "og" || opts.Host != "0.0.0.0" || opts.Port != 6222 || opts.Advertise != "bus-0.bus:6222" {
		t.Fatalf("cluster opts %+v", opts)
	}
	if opts.Username != routeUser || opts.Password != "s3cret" {
		t.Fatalf("the node accepts routes as %q/%q, want %q and the secret", opts.Username, opts.Password, routeUser)
	}
	if len(routes) != 2 {
		t.Fatalf("routes %v", routes)
	}
	for _, r := range routes {
		if r.Scheme != "nats-route" {
			t.Errorf("route %s: scheme %q, want nats-route", r.Redacted(), r.Scheme)
		}
		if p, _ := r.User.Password(); r.User.Username() != routeUser || p != "s3cret" {
			t.Errorf("route %s does not present the secret", r.Redacted())
		}
	}
	if cfg.Clustered() != true || (ClusterConfig{}).Clustered() {
		t.Error("Clustered reports the route port")
	}
}

// A single node tries JetStream once: a failure there is a real fault and
// refuses the boot at once, rather than after a cluster's wait.
func TestUntilJetStreamWithNoWaitTriesOnce(t *testing.T) {
	calls := 0
	err := untilJetStream(0, func(context.Context) error { calls++; return errors.New("broken") })
	if err == nil || calls != 1 {
		t.Fatalf("untilJetStream(0): %d calls, err %v; want one call and the error", calls, err)
	}
	calls = 0
	err = untilJetStream(time.Minute, func(context.Context) error {
		calls++
		if calls < 3 {
			return errors.New("no leader yet")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("untilJetStream(1m): %d calls, err %v; want success on the third", calls, err)
	}
}
