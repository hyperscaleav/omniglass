//go:build linux

package simoutpost

import (
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/simtest/shipped"
)

// A subscription that cannot apply is reported when it starts to fail, with what
// the service said, stays quiet on the passes after, and is reported again when
// it applies (#3966). It is retried on every pass all along.
func TestAFailingSubscriptionIsReportedOnceAndAgainWhenItRecovers(t *testing.T) {
	platform := ""
	for _, def := range shipped.Catalog(t).Definitions() {
		if w := def.WebhookFace(); w != nil && w.Provision != "" {
			platform = def.ID()
		}
	}
	served := []*sim.Component{{ComponentID: "plat", Hostname: "plat", ProfileName: platform}}
	listed := []collection.SimComponent{{ComponentID: "plat", Webhook: &collection.SimWebhook{
		Path: "/api/v1/webhooks/TOKEN", Scheme: "hmac", Secret: "lab-key", Identities: []string{"hq-conf-1"}}}}

	refuse := map[string]bool{"/api/webhooks": true, "/api/rooms": true}
	calls := 0
	s := newSubscriber("http://server:8080", shipped.Catalog(t))
	s.operate = func(_ *sim.Component, o sim.Operation) sim.OperationResult {
		calls++
		if refuse[o.Path] {
			// A service may echo what it was sent.
			return sim.OperationResult{Status: 400, Body: `{"error":"not today","got":` + o.Body + `}`}
		}
		return sim.OperationResult{Status: 200}
	}
	pass := func(wantFailed, wantRecovered []string) {
		t.Helper()
		failed, recovered := s.reconcile(listed, served)
		check := func(kind string, got []string, want []string) {
			t.Helper()
			if len(got) != len(want) {
				t.Fatalf("%s = %q, want %d holding %q", kind, got, len(want), want)
			}
			for i := range want {
				if !strings.Contains(got[i], want[i]) {
					t.Fatalf("%s[%d] = %q, want it to hold %q", kind, i, got[i], want[i])
				}
			}
		}
		var texts []string
		for _, err := range failed {
			if strings.Contains(err.Error(), "lab-key") || strings.Contains(err.Error(), "TOKEN") {
				t.Fatalf("the failure names the signing key or the endpoint token: %v", err)
			}
			texts = append(texts, err.Error())
		}
		check("failed", texts, wantFailed)
		check("recovered", recovered, wantRecovered)
	}

	pass([]string{"not today"}, nil)
	pass(nil, nil)
	if calls != 2 {
		t.Fatalf("%d calls, want the subscribe tried again on the second pass", calls)
	}
	delete(refuse, "/api/webhooks")
	pass([]string{"add hq-conf-1 to plat: status 400"}, []string{"subscribe plat"})
	pass(nil, nil)
	delete(refuse, "/api/rooms")
	pass(nil, []string{"add hq-conf-1 to plat"})
	pass(nil, nil)

	// A record taken away while it fails is forgotten: given again, its failure
	// is news again.
	listed[0].Webhook.Identities = []string{"hq-conf-2"}
	refuse["/api/rooms"] = true
	pass([]string{"add hq-conf-2"}, nil)
	listed[0].Webhook.Identities = nil
	pass(nil, nil)
	listed[0].Webhook.Identities = []string{"hq-conf-2"}
	pass([]string{"add hq-conf-2"}, nil)
}
