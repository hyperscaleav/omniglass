package cli

import (
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab"
	labscenario "github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// fakeMint mints a distinct, recognizable token each call.
func fakeMint() func() (string, []byte, string, error) {
	n := 0
	return func() (string, []byte, string, error) {
		n++
		return fmt.Sprintf("tok-%d", n), []byte{byte(n), 0xab}, fmt.Sprintf("pfx%d", n), nil
	}
}

// The scale plan provisions one user and token per declared pusher
// (#1743): a corporate lab's every pusher, on its own site's outpost, with a
// token of its own whose hash is what the seed sets, and each one handed to
// the seed by name.
func TestScaleLabMintsATokenPerDeclaredPusher(t *testing.T) {
	m, err := labscenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := labscenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := labscenario.Resolve(m, cat, 100)
	if err != nil {
		t.Fatal(err)
	}
	want, profile := map[string]string{}, map[string]string{} // pusher -> its site's outpost, its profile
	for _, site := range plan.Sites {
		for _, p := range site.Pushers {
			if !p.Pushes {
				continue // it sends nothing through the push route, so it holds no token (#1747)
			}
			want[p.Name], profile[p.Name] = labscenario.SiteOutpost(site.Name), p.Profile
		}
	}
	if len(want) != len(plan.Sites)+1 {
		t.Fatalf("corporate at 100 declares %d pushers over %d sites, want one a site and the fleet's support desk", len(want), len(plan.Sites))
	}
	ps, err := scaleLabPushers(plan, fakeMint())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != len(want) {
		t.Fatalf("minted %d pushers, want %d", len(ps), len(want))
	}
	tokens := map[string]bool{}
	for _, p := range ps {
		if outpost, ok := want[p.Name]; !ok || p.Outpost != outpost {
			t.Errorf("pusher %s on outpost %s, want it declared and on %s", p.Name, p.Outpost, outpost)
		}
		if p.Profile != profile[p.Name] {
			t.Errorf("pusher %s runs %q, want %s", p.Name, p.Profile, profile[p.Name])
		}
		if p.Token == "" || tokens[p.Token] {
			t.Errorf("pusher %s token %q, want one of its own", p.Name, p.Token)
		}
		tokens[p.Token] = true
		if _, err := hex.DecodeString(p.TokenHash); err != nil || p.TokenHash == "" || p.TokenPrefix == "" {
			t.Errorf("pusher %s hash %q prefix %q, want hex and a prefix", p.Name, p.TokenHash, p.TokenPrefix)
		}
	}
	got, err := lab.ParsePusherTokens(lab.FormatPusherTokens(ps))
	if err != nil || len(got) != len(want) {
		t.Fatalf("the seed reads %d pusher tokens (%v), want %d", len(got), err, len(want))
	}
	if strings.Contains(lab.FormatPusherTokens(ps), "tok-") {
		t.Error("the seed's pusher tokens carry a plaintext token")
	}
}
