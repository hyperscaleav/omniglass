//go:build labintegration

package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
)

// The lab's UCC platform manages the codecs it lists (#3633). A codec that
// locks up stops answering on its own, and a reboot asked of the codec goes
// out through the platform and clears it. A volume set on the codec goes out
// through the platform too, and the platform's next list of volumes shows it.
func TestIntegrationCorporateUCCPlatformManagesACodec(t *testing.T) {
	ctx := context.Background()
	const systems = 20
	m, err := scenario.Shipped("corporate")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := scenario.ShippedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := scenario.Resolve(m, cat, systems)
	if err != nil {
		t.Fatal(err)
	}
	w, err := scenario.SiteWorld(m, cat, plan, "hq")
	if err != nil {
		t.Fatal(err)
	}
	var platform string
	for _, svc := range w.Services {
		if svc.Webhook && svc.Polled {
			platform = svc.Name
		}
	}
	if platform == "" {
		t.Fatal("the headquarters' world holds no meeting platform")
	}
	codec := ""
	for _, l := range w.Listed(platform) {
		if l.Slot == "codec" && l.Product == "kestrel-relay-c1" {
			codec = l.Name
			break
		}
	}
	if codec == "" {
		t.Fatalf("the platform %s lists no codec", platform)
	}
	base, client := startCorporateLabWith(t, "uccmanage", systems)
	api := base + "/api/v1"

	// The seed made the platform manage the codec.
	var rels struct {
		Relationships []struct {
			Type string `json:"type"`
			By   string `json:"by"`
		} `json:"relationships"`
	}
	waitUntil(t, 5*time.Minute, "the seeded management relationship on "+codec, func() bool {
		if err := getJSON(ctx, client, api+"/relationships?type=management&downstream_kind=component&downstream="+url.QueryEscape(codec), &rels); err != nil {
			return false
		}
		for _, r := range rels.Relationships {
			if r.Type == "management" && r.By == "seed" {
				return true
			}
		}
		return false
	})

	// The codec reads up, then the hang fault makes its own endpoint read down.
	waitUntil(t, 8*time.Minute, codec+" reads up", func() bool { return verdicts(t, client, base, codec) == "up" })
	put(t, client, api+"/components/"+url.PathEscape(codec)+"/impairment", `{"faults":[{"name":"hangs"}]}`)
	waitUntil(t, 5*time.Minute, codec+" reads down while it is hung", func() bool { return verdicts(t, client, base, codec) == "down" })

	type commandBody struct {
		ID         int    `json:"id"`
		Status     string `json:"status"`
		Phase      string `json:"phase"`
		Settlement string `json:"settlement"`
		Via        *struct {
			Component        string `json:"component"`
			RelationshipType string `json:"relationship_type"`
		} `json:"via"`
	}
	issue := func(body string) commandBody {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost,
			api+"/components/"+url.PathEscape(codec)+"/commands:issue?wait=true&wait_timeout=90", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 300 {
			t.Fatalf("issuing %s on %s: %s %s", body, codec, resp.Status, b)
		}
		var c commandBody
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("reading the command answer %s: %v", b, err)
		}
		return c
	}

	// A reboot asked of the hung codec goes through the platform.
	rb := issue(`{"command_type":"reboot"}`)
	if rb.Via == nil || rb.Via.Component != platform || rb.Via.RelationshipType != "management" {
		t.Fatalf("the reboot went via %+v, want the platform %s through its management relationship", rb.Via, platform)
	}
	t.Logf("reboot: status %q phase %q settlement %q", rb.Status, rb.Phase, rb.Settlement)
	if rb.Status == "failed" || rb.Status == "rejected" {
		t.Fatalf("the reboot ended %q", rb.Status)
	}
	waitUntil(t, 5*time.Minute, codec+" reads up again after the reboot", func() bool { return verdicts(t, client, base, codec) == "up" })

	// The command stays on the codec and has settled.
	var got commandBody
	waitUntil(t, 2*time.Minute, "the reboot to settle on "+codec, func() bool {
		if err := getJSON(ctx, client, api+"/components/"+url.PathEscape(codec)+"/commands/"+fmt.Sprint(rb.ID), &got); err != nil {
			return false
		}
		return got.Status != "issued"
	})
	if got.Status != "settled" {
		t.Fatalf("the reboot on %s ended %q, want settled", codec, got.Status)
	}

	// Clear the planted fault so the next steps start from a healthy codec.
	put(t, client, api+"/components/"+url.PathEscape(codec)+"/impairment", `{}`)
	waitUntil(t, 3*time.Minute, codec+" reads up with the fault cleared", func() bool { return verdicts(t, client, base, codec) == "up" })

	// A volume set on the codec goes through the platform and a later reading agrees.
	want := 0.35
	sv := issue(fmt.Sprintf(`{"command_type":"set-volume","value":%v}`, want))
	t.Logf("set-volume: status %q via %+v", sv.Status, sv.Via)
	if sv.Via == nil || sv.Via.Component != platform {
		t.Fatalf("the volume set went via %+v, want the platform %s", sv.Via, platform)
	}
	var samples struct {
		Samples []struct {
			Value any `json:"value"`
		} `json:"samples"`
	}
	waitUntil(t, 4*time.Minute, "a volume reading of "+fmt.Sprint(want)+" on "+codec, func() bool {
		if err := getJSON(ctx, client, api+"/components/"+url.PathEscape(codec)+"/metrics/volume/samples?hours=1", &samples); err != nil {
			return false
		}
		for _, s := range samples.Samples {
			if v, ok := s.Value.(float64); ok && v > want-0.005 && v < want+0.005 {
				return true
			}
		}
		return false
	})
	waitUntil(t, 2*time.Minute, "the volume set to settle on "+codec, func() bool {
		if err := getJSON(ctx, client, api+"/components/"+url.PathEscape(codec)+"/commands/"+fmt.Sprint(sv.ID), &got); err != nil {
			return false
		}
		return got.Status != "issued"
	})
	if got.Status != "settled" {
		t.Fatalf("the volume set on %s ended %q, want settled", codec, got.Status)
	}
}
