package devseed

import (
	"encoding/json"
	"testing"

	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
	"github.com/hyperscaleav/omniglass/sim/spec"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/sim/simfleet"
)

// TestSimSecretsHoldWhatTheFacesDemand: each secret a simulated attach
// references holds the credential the face of every profile it is attached
// to demands (the community, the login, the key). The two are written in two
// places; edited in one alone, every simulated component on that driver
// would sit beneath an auth gate while each test that brings its own literal
// stayed green.
func TestSimSecretsHoldWhatTheFacesDemand(t *testing.T) {
	t.Parallel()
	raw, err := seed.FactsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var facts struct {
		Products []struct {
			ID       string `json:"id"`
			DriverID string `json:"driver_id"`
		} `json:"products"`
		LabProducts []struct {
			ID       string `json:"id"`
			DriverID string `json:"driver_id"`
		} `json:"lab_products"`
	}
	if err := json.Unmarshal(raw, &facts); err != nil {
		t.Fatal(err)
	}
	// A lab's products are the lab catalog's (ADR-3250).
	facts.Products = append(facts.Products, facts.LabProducts...)
	cat := shipped.Catalog(t)
	byName := map[string]map[string]string{}
	types := map[string]string{}
	for _, s := range simSecrets {
		byName[s.Name], types[s.Name] = s.Fields, s.SecretType
	}
	checked := 0
	for driver, secret := range simfleet.AttachSecret {
		fields, ok := byName[secret]
		if !ok {
			t.Errorf("%s attaches with %s, which the simulated fleet does not create", driver, secret)
			continue
		}
		for _, p := range facts.Products {
			if p.DriverID != driver {
				continue
			}
			r, served := cat.ForProduct(p.ID)
			if !served {
				continue
			}
			checked++
			if !faceDemands(r.Definition, types[secret], fields) {
				t.Errorf("%s (driver %s, profile %s): no face demands what %s holds (%v)", p.ID, driver, r.Definition.ID(), secret, fields)
			}
		}
	}
	if checked == 0 {
		t.Fatal("checked no simulated attach")
	}
}

// faceDemands reports whether one of the profile's faces asks for exactly
// the credential the secret holds.
func faceDemands(p spec.Definition, secretType string, fields map[string]string) bool {
	for _, iface := range p.Surfaces() {
		a := iface.Auth
		switch secretType {
		case "snmp-community":
			if iface.Protocol == "snmp" && a.Community == fields["community"] {
				return true
			}
		case "basic-auth":
			if a.DefaultUser == fields["username"] && a.DefaultPassword == fields["password"] {
				return true
			}
		case "api-key":
			if a.APIKey != "" && a.APIKey == fields["key"] {
				return true
			}
		}
	}
	return false
}

// TestPlantedSecretsAreNotReferencedBeneathTheirOwner: an outpost refuses a secret
// name with more than one copy cascading onto a component (#820, it does not
// rank them as the effective view does), so a name planted below the platform
// must be referenced by no endpoint on a component the extra copy covers: the
// location's whole subtree, or the one component. Every owner a scene secret
// names must also resolve to a place of the world, and sit over a platform
// copy to shadow. Read on the training scene at the learner's size.
func TestPlantedSecretsAreNotReferencedBeneathTheirOwner(t *testing.T) {
	t.Parallel()
	p := trainingPlan(t)
	k, err := ShippedScene("training", p)
	if err != nil {
		t.Fatal(err)
	}
	doc := k.Doc
	rows := rowsOf(p)
	nameOf, parent := map[string]string{}, map[string]string{}
	for _, l := range rows.Locations {
		nameOf[l.Key], parent[l.Key] = l.Name, l.Parent
	}
	comps, placed := map[string]string{}, map[string]string{}
	for _, c := range rows.Components {
		comps[c.Name], placed[c.Name] = c.Name, c.Room
	}
	locs := map[string]string{}
	for _, n := range nameOf {
		locs[n] = n
	}
	// covers: the component sits in the location (or is the component) the copy is owned by.
	covers := func(s SimSecret, comp string) bool {
		if s.OwnerKind == "component" {
			return comp == s.Owner
		}
		for l := placed[comp]; l != ""; l = parent[l] {
			if nameOf[l] == s.Owner {
				return true
			}
		}
		return false
	}
	platform := map[string]bool{}
	for _, s := range doc.SimSecrets {
		if s.OwnerKind == "" {
			platform[s.Name] = true
		}
	}
	attached := map[string]bool{}
	for _, name := range simfleet.AttachSecret {
		attached[name] = true
	}
	planted := 0
	for _, s := range doc.SimSecrets {
		if _, err := s.secretSpec(locs, comps); err != nil {
			t.Error(err)
			continue
		}
		if s.OwnerKind == "" {
			continue
		}
		planted++
		if !platform[s.Name] {
			t.Errorf("%s is planted at %s %s with no platform copy beneath it", s.Name, s.OwnerKind, s.Owner)
		}
		if attached[s.Name] {
			t.Errorf("%s is planted at %s %s, and the plan's attaches reference it on every component", s.Name, s.OwnerKind, s.Owner)
		}
		for _, e := range doc.SimEndpoints {
			for _, ref := range e.Inputs {
				if ref == s.Name && covers(s, e.Component) {
					t.Errorf("%s is planted at %s %s, and the endpoint %q on %s references it: the outpost would refuse the ambiguous name",
						s.Name, s.OwnerKind, s.Owner, e.Label, e.Component)
				}
			}
		}
	}
	if planted == 0 {
		t.Fatal("the scene plants no secret below the platform")
	}
}

// trainingPlan is the corporate world at the learner's size, the plan the
// training scene resolves against.
func trainingPlan(t testing.TB) *scenario.Plan {
	t.Helper()
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scenario.Resolve(m, cat, 20)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestSecretSpecRejectsABadOwner: an owner the fixture does not declare, a
// platform secret naming one, and an unknown kind each fail the seed loudly.
func TestSecretSpecRejectsABadOwner(t *testing.T) {
	t.Parallel()
	ids := map[string]string{"room": "room-id"}
	for name, s := range map[string]SimSecret{
		"unknown key":      {Name: "x", OwnerKind: "location", Owner: "nope"},
		"platform + owner": {Name: "x", Owner: "room"},
		"unknown kind":     {Name: "x", OwnerKind: "system", Owner: "room"},
	} {
		if _, err := s.secretSpec(ids, ids); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	spec, err := SimSecret{Name: "x", OwnerKind: "component", Owner: "room"}.secretSpec(nil, ids)
	if err != nil || spec.OwnerKind != "component" || spec.OwnerName == nil || *spec.OwnerName != "room-id" {
		t.Errorf("component owner = %+v, %v", spec, err)
	}
}

// TestSimSecretSpecsIsACopy: a harness reads the simulated fleet's secrets
// to land them through the API; editing what it read leaves the dev seed's
// own list, fields included, as it was.
func TestSimSecretSpecsIsACopy(t *testing.T) {
	t.Parallel()
	got := SimSecretSpecs()
	if len(got) != len(simSecrets) {
		t.Fatalf("got %d secrets, want %d", len(got), len(simSecrets))
	}
	for i := range got {
		if got[i].Name != simSecrets[i].Name {
			t.Fatalf("secret %d is %s, want %s", i, got[i].Name, simSecrets[i].Name)
		}
		for k := range got[i].Fields {
			got[i].Fields[k] = "edited"
		}
		got[i].Name = "edited"
	}
	for _, s := range simSecrets {
		if s.Name == "edited" {
			t.Fatal("editing the copy renamed a dev seed secret")
		}
		for k, v := range s.Fields {
			if v == "edited" {
				t.Fatalf("editing the copy changed %s's %s", s.Name, k)
			}
		}
	}
}
