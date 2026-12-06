package bus

import (
	"strings"
	"testing"
)

func TestClusterConfigValidate(t *testing.T) {
	ok := ClusterConfig{Name: "omniglass", Host: "0.0.0.0", Port: 6222, Routes: []string{"nats-route://bus-0.bus:6222"}, Secret: "s3cret"}
	for _, tc := range []struct {
		name    string
		cfg     ClusterConfig
		node    string
		wantErr string
	}{
		{name: "single node", cfg: ClusterConfig{}},
		{name: "clustered", cfg: ok, node: "bus-0"},
		{name: "clustered without a secret", cfg: ClusterConfig{Port: 6222, Routes: ok.Routes}, node: "bus-0", wantErr: "secret"},
		{name: "clustered without a node name", cfg: ok, node: "", wantErr: "unique name"},
		{name: "clustered without routes", cfg: ClusterConfig{Port: 6222, Secret: "s"}, node: "bus-0", wantErr: "routes"},
		{name: "a route with no port", cfg: ClusterConfig{Port: 6222, Secret: "s", Routes: []string{"omniglass-headless"}}, node: "bus-0", wantErr: `"omniglass-headless"`},
		{name: "a route with no port never prints its credentials", cfg: ClusterConfig{Port: 6222, Secret: "s", Routes: []string{"nats-route://u:hunter2@seed"}}, node: "bus-0", wantErr: `"seed"`},
		{name: "a route that is not a URL", cfg: ClusterConfig{Port: 6222, Secret: "s", Routes: []string{"::bad"}}, node: "bus-0", wantErr: "route"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.validate(tc.node)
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
