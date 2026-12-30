package lab

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/busca"
)

// Every outpost a lab starts names the CA the lab's seed stores.
func TestALabsOutpostsTrustTheCAItsSeedStores(t *testing.T) {
	in := Options{OutpostToken: "one", SiteOutposts: []SiteOutpost{{Name: "edge-a", Token: "a", TokenHash: "h"}, {Name: "edge-b", Token: "b", TokenHash: "h"}}}
	o, err := in.withBusCA(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ca, err := busca.Decode(o.BusCA)
	if err != nil {
		t.Fatal(err)
	}
	for tok, secret := range map[string]string{o.OutpostToken: "one", o.SiteOutposts[0].Token: "a", o.SiteOutposts[1].Token: "b"} {
		e, err := busca.ParseEnrollment(tok)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Verify(ca.CertPEM()); e.Secret != secret || err != nil {
			t.Errorf("token for %s does not name the lab's CA", secret)
		}
	}
	if in.SiteOutposts[0].Token != "a" {
		t.Error("the caller's options were changed")
	}
	if again, err := o.withBusCA(time.Now()); err != nil || again.BusCA != o.BusCA || again.OutpostToken != o.OutpostToken {
		t.Errorf("a second pass changed the CA (%v)", err)
	}
	o.Image, o.Port, o.Scenario, o.SiteOutposts = "omniglass", DefaultPort, EmptyScenario, nil
	s, err := Plan(o)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Seed.Env, BusCAEnv+"="+o.BusCA) {
		t.Error("the seed is not given the CA")
	}
	if slices.ContainsFunc(s.Server.Env, func(e string) bool { return strings.HasPrefix(e, BusCAEnv) }) {
		t.Error("the server is given the CA's key it reads from the database")
	}
}
