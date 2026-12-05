package cli

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/bus"
	"github.com/hyperscaleav/omniglass/internal/config"
)

func TestBusClusterFromConfig(t *testing.T) {
	t.Run("unset is a single node", func(t *testing.T) {
		cc, replicas, err := busClusterFromConfig(config.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if cc.Clustered() || replicas != 1 {
			t.Fatalf("got clustered=%v replicas=%d, want a single node with 1 replica", cc.Clustered(), replicas)
		}
	})

	t.Run("a full cluster", func(t *testing.T) {
		cc, replicas, err := busClusterFromConfig(config.Config{
			BusClusterName:      "prod",
			BusClusterAddr:      "0.0.0.0:6222",
			BusRoutes:           " a:6222 , nats-route://b:6222,,",
			BusClusterAdvertise: "og-0.og:6222",
			BusClusterSecret:    "s3cret",
			BusReplicas:         "3",
		})
		if err != nil {
			t.Fatal(err)
		}
		want := bus.ClusterConfig{
			Name: "prod", Host: "0.0.0.0", Port: 6222,
			Routes:    []string{"a:6222", "nats-route://b:6222"},
			Advertise: "og-0.og:6222", Secret: "s3cret",
		}
		if cc.Name != want.Name || cc.Host != want.Host || cc.Port != want.Port ||
			cc.Advertise != want.Advertise || cc.Secret != want.Secret ||
			strings.Join(cc.Routes, "|") != strings.Join(want.Routes, "|") || replicas != 3 {
			t.Fatalf("got %+v replicas=%d, want %+v replicas=3", cc, replicas, want)
		}
	})

	for name, c := range map[string]struct {
		cfg config.Config
		env string
	}{
		"bad addr":                     {config.Config{BusClusterAddr: "6222"}, "OMNIGLASS_BUS_CLUSTER_ADDR"},
		"bad port":                     {config.Config{BusClusterAddr: "h:x"}, "OMNIGLASS_BUS_CLUSTER_ADDR"},
		"routes without an address":    {config.Config{BusRoutes: "a:6222"}, "OMNIGLASS_BUS_CLUSTER_ADDR"},
		"secret without an address":    {config.Config{BusClusterSecret: "s"}, "OMNIGLASS_BUS_CLUSTER_SECRET"},
		"advertise without an address": {config.Config{BusClusterAdvertise: "h:6222"}, "OMNIGLASS_BUS_CLUSTER_ADVERTISE"},
		"bad replicas":                 {config.Config{BusReplicas: "two"}, "OMNIGLASS_BUS_REPLICAS"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := busClusterFromConfig(c.cfg)
			if err == nil || !strings.Contains(err.Error(), c.env) {
				t.Fatalf("err = %v, want one naming %s", err, c.env)
			}
		})
	}
}
