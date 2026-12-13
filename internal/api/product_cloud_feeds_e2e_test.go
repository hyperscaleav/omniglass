package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

type productCloudFeedWire struct {
	Driver   string `json:"driver"`
	MatchKey string `json:"match_key"`
}

type productCloudFeedsWire struct {
	CloudFeeds []productCloudFeedWire `json:"cloud_feeds"`
}

// TestProductCloudFeedsAPI drives the clouds that feed a product over HTTP
// (#3562): a PUT names a cloud driver and its match key, the GET lists it, a
// second PUT revises the key in place, the DELETE takes the cloud off and a
// second DELETE is a 404. An unknown driver or a match key that is no
// registered property type is a 422, and an official product is read-only.
func TestProductCloudFeedsAPI(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test needs Postgres")
	}
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(tok, http.MethodPost, "/products", map[string]any{
		"name": "acme-codec", "label": "Acme Codec", "kind": "device", "component_type": "generic-device",
	}, http.StatusCreated)
	list := func() productCloudFeedsWire {
		var out productCloudFeedsWire
		if err := json.Unmarshal(c.do(tok, http.MethodGet, "/products/local/acme-codec/cloud-feeds", nil, http.StatusOK), &out); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		return out
	}
	if got := list(); len(got.CloudFeeds) != 0 {
		t.Fatalf("new product feeds = %+v, want none", got.CloudFeeds)
	}

	var set productCloudFeedWire
	if err := json.Unmarshal(c.do(tok, http.MethodPut, "/products/local/acme-codec/cloud-feeds/snmp-generic",
		map[string]any{"match_key": "serial-number"}, http.StatusOK), &set); err != nil {
		t.Fatalf("decode set: %v", err)
	}
	if set.Driver != "snmp-generic" || set.MatchKey != "serial-number" {
		t.Fatalf("set = %+v", set)
	}
	if got := list(); len(got.CloudFeeds) != 1 || got.CloudFeeds[0].MatchKey != "serial-number" {
		t.Fatalf("feeds = %+v, want one serial-number line", got.CloudFeeds)
	}

	// A second PUT revises the line, it does not add one.
	c.do(tok, http.MethodPut, "/products/local/acme-codec/cloud-feeds/snmp-generic",
		map[string]any{"match_key": "model-number"}, http.StatusOK)
	if got := list(); len(got.CloudFeeds) != 1 || got.CloudFeeds[0].MatchKey != "model-number" {
		t.Fatalf("feeds after revise = %+v, want one model-number line", got.CloudFeeds)
	}

	// Request faults are 422, never 500.
	c.do(tok, http.MethodPut, "/products/local/acme-codec/cloud-feeds/no-such-driver",
		map[string]any{"match_key": "serial-number"}, http.StatusUnprocessableEntity)
	c.do(tok, http.MethodPut, "/products/local/acme-codec/cloud-feeds/snmp-generic",
		map[string]any{"match_key": "not-a-property"}, http.StatusUnprocessableEntity)
	c.do(tok, http.MethodPut, "/products/local/nope/cloud-feeds/snmp-generic",
		map[string]any{"match_key": "serial-number"}, http.StatusNotFound)
	// A shipped product's feeds ship with the release.
	c.do(tok, http.MethodPut, "/products/builtin/generic-device/cloud-feeds/snmp-generic",
		map[string]any{"match_key": "serial-number"}, http.StatusUnprocessableEntity)

	c.do(tok, http.MethodDelete, "/products/local/acme-codec/cloud-feeds/snmp-generic", nil, http.StatusNoContent)
	if got := list(); len(got.CloudFeeds) != 0 {
		t.Fatalf("feeds after delete = %+v, want none", got.CloudFeeds)
	}
	c.do(tok, http.MethodDelete, "/products/local/acme-codec/cloud-feeds/snmp-generic", nil, http.StatusNotFound)
}
