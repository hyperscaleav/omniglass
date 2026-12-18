package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// relatedReadExempt is the guard's only allowance: a response field that may
// name a row its reader cannot open, each with the decision that admits it.
// A field here is dropped from a body before it is scanned, on every route
// when its route is "", else on that route alone; a route is never exempt as
// a whole.
var relatedReadExempt = map[string]struct{ route, why string }{
	// The dotted address is the row's own address (ADR-0089): it spells the
	// placement and the ancestors a reference resolves through. Whether it is
	// served to a reader who cannot open every row it spells is the open
	// question #3040 records for the architect; the related-row fields beside
	// it (parent, location, system) are hardened regardless.
	"path":            {"", "the address (ADR-0089), open on #3040"},
	"path_segments":   {"", "the address (ADR-0089), open on #3040"},
	"renders":         {"", "the address (ADR-0089), open on #3040"},
	"location_path":   {"/search", "the search hit's address (ADR-0089), open on #3040"},
	"location_labels": {"/search", "the search hit's address as words (ADR-0089), open on #3040"},
}

// TestNoReadNamesARowItsReaderCannotOpen is #3040's guard. Three narrowly
// scoped readers, one on a single component, one on a single system and one on
// a single location, each
// call every GET route the API publishes (path parameters filled with the row
// the reader holds), and no response may carry the name or id of a row the
// reader cannot open: the component's parent, its location, its primary
// system, the readable system's parent and location, a hidden member of it,
// the readable location's parent. A new read that names a
// related row without checking the reader's scope on that row's tier fails
// here, wherever it is registered.
func TestNoReadNamesARowItsReaderCannotOpen(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := seededDSN(t)
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	t.Cleanup(gw.Close)
	srv := httptest.NewServer(api.NewHandler(gw))
	t.Cleanup(srv.Close)
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}
	owner := userWithGrants(t, ctx, dsn, "owner-all", []grant{{role: "owner", scopeKind: "all"}})

	// A calc rule binds only to a point that reports its key (#3256): vis-comp
	// is built from a product whose contract declares the key the guarded
	// rules read.
	c.do(owner, http.MethodPost, "/property-types", map[string]any{"name": "guard-status", "data_type": "string"}, http.StatusCreated)
	calcProduct(t, c, owner, "guard-dev", nil, []string{"local/guard-status"})

	// Every row a reader must not see is named zq-*, so a leaked name is a
	// plain substring; its id is checked too.
	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "zq-site", "location_type": "building"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "zq-sys", "location": "zq-site"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "zq-psys"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/systems", map[string]any{"name": "vis-sys", "parent": "zq-psys", "location": "zq-site"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/locations", map[string]any{"name": "vis-floor", "location_type": "floor", "parent": "zq-site"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "zq-parent", "product": "generic-device", "location": "zq-site"}, http.StatusCreated)
	c.do(owner, http.MethodPost, "/components", map[string]any{
		"name": "vis-comp", "product": "guard-dev", "parent": "zq-parent", "location": "zq-site", "system": "zq-sys",
	}, http.StatusCreated)
	c.do(owner, http.MethodPut, "/systems/vis-sys/members/vis-comp", nil, http.StatusNoContent)
	c.do(owner, http.MethodPost, "/components", map[string]any{"name": "zq-member", "product": "generic-device"}, http.StatusCreated)
	c.do(owner, http.MethodPut, "/systems/vis-sys/members/zq-member", nil, http.StatusNoContent)
	// Bands on every hidden owner, so the cascades have something to name.
	c.do(owner, http.MethodPost, "/tags", map[string]any{"name": "band-key"}, http.StatusCreated)
	for _, base := range []string{"/locations/zq-site", "/systems/zq-sys", "/components/zq-parent"} {
		c.do(owner, http.MethodPost, base+":setTag", map[string]any{"key": "band-key", "value": "v"}, http.StatusOK)
	}
	for _, o := range []struct{ kind, name string }{{"location", "zq-site"}, {"system", "zq-sys"}, {"component", "zq-parent"}} {
		c.do(owner, http.MethodPost, "/variables", map[string]any{
			"name": "band-" + o.kind, "value_type": "string", "owner_kind": o.kind, "owner": o.name, "value": "v",
		}, http.StatusCreated)
	}
	// An open alarm on each member, so the alarm reads have rows.
	for _, comp := range []string{"vis-comp", "zq-member"} {
		if _, err := gw.RaiseAlarm(ctx, "", comp, storage.AlarmSpec{Severity: "high", Message: "guard", DedupKey: "guard"}); err != nil {
			t.Fatalf("raise alarm on %s: %v", comp, err)
		}
	}
	// vis-comp's alarm names a hidden service as an observer of the values
	// that hold it (#3633), so the alarm reads have an observer to leak.
	if conn, err := pgx.Connect(ctx, dsn); err != nil {
		t.Fatal(err)
	} else {
		_, err := conn.Exec(ctx, `update alarm set observed_by = array[(select id from component where name = 'zq-parent')]
			where component_id = (select id from component where name = 'vis-comp')`)
		conn.Close(ctx)
		if err != nil {
			t.Fatalf("name an observer on vis-comp's alarm: %v", err)
		}
	}
	// An event and a log line on each member, so the system's event and log
	// reads have rows.
	now := time.Now().UTC()
	for _, comp := range []string{"vis-comp", "zq-member"} {
		if err := gw.InsertEvents(ctx, storage.PushWriter(), []storage.EventWrite{
			{OwnerKind: "component", OwnerID: comp, Key: "call-started", Message: "guard", Source: "xapi", TS: now},
		}); err != nil {
			t.Fatalf("insert event on %s: %v", comp, err)
		}
		if err := gw.InsertLogLines(ctx, []storage.LogLineWrite{
			{OwnerKind: "component", OwnerID: comp, Message: "guard", Severity: "info", TS: now},
		}); err != nil {
			t.Fatalf("insert log line on %s: %v", comp, err)
		}
	}

	// A calc rule on vis-comp reading the default window, which resolves to
	// a binding on the hidden location past its fold's tier: the rule's
	// state and preview say why it did not compute, and must not name the
	// location the window came from (#3172).
	for _, m := range []string{"guard-avail", "guard-avail-preview", "guard-sys-avail", "guard-sys-avail-preview"} {
		c.do(owner, http.MethodPost, "/metric-types", map[string]any{"name": m, "data_type": "float"}, http.StatusCreated)
	}
	if err := gw.InsertPropertySamples(ctx, storage.PushWriter(), []storage.PropertySampleWrite{{OwnerKind: "component", OwnerID: "vis-comp",
		Key: "guard-status", Value: "up", Source: "test", TS: now.Add(-time.Hour)}}); err != nil {
		t.Fatalf("insert guard-status: %v", err)
	}
	guardRule := map[string]any{"name": "guard-calc",
		"inputs": []map[string]any{{"alias": "up", "key": "guard-status", "window": "default", "fold": `time_in_state("up")`}},
		"reduce": map[string]any{"expr": "up"}, "output_key": "guard-avail"}
	c.do(owner, http.MethodPost, "/calc-rules", guardRule, http.StatusCreated)
	c.do(owner, http.MethodPost, "/calc-rules/local/guard-calc/bindings", map[string]any{"component": "vis-comp"}, http.StatusCreated)
	// The system tier too: a rule on vis-sys folding the same property over
	// a window of its own, bound to the system.
	guardSysRule := map[string]any{"name": "guard-sys-calc",
		"inputs": []map[string]any{{"alias": "up", "key": "guard-status", "window": "last_7d", "fold": `time_in_state("up")`}},
		"reduce": guardRule["reduce"], "output_key": "guard-sys-avail"}
	c.do(owner, http.MethodPost, "/system-calc-rules", guardSysRule, http.StatusCreated)
	c.do(owner, http.MethodPost, "/system-calc-rules/local/guard-sys-calc/bindings", map[string]any{"system": "vis-sys"}, http.StatusCreated)
	// The preview reads every owner its reader may read, so it names no
	// point (a reader that cannot open vis-comp would be refused the point,
	// not shown the leak).
	guardPreview := map[string]any{"name": "guard-calc-preview", "inputs": guardRule["inputs"],
		"reduce": guardRule["reduce"], "output_key": "guard-avail-preview"}
	guardSysPreview := map[string]any{"name": "guard-sys-calc-preview", "inputs": guardSysRule["inputs"],
		"reduce": guardRule["reduce"], "output_key": "guard-sys-avail-preview"}
	c.do(owner, http.MethodPost, "/variables", map[string]any{"name": "calc-window", "value_type": "json", "owner_kind": "location",
		"owner": "zq-site", "value": map[string]any{"window": "previous(year)"}}, http.StatusCreated)
	if _, err := gw.DrainCalcPending(ctx, 10); err != nil {
		t.Fatalf("drain calc: %v", err)
	}
	if st := c.do(owner, http.MethodGet, "/calc-rules/local/guard-calc/state", nil, http.StatusOK); !strings.Contains(string(st), "from a location's calc-window") {
		t.Fatalf("guard-calc state %s, want the error naming the default window's rung", st)
	}

	hidden := map[string]string{}
	for _, r := range []struct{ base, name string }{
		{"/locations", "zq-site"}, {"/systems", "zq-sys"}, {"/systems", "zq-psys"}, {"/components", "zq-parent"}, {"/components", "zq-member"},
	} {
		hidden[r.name] = entityID(t, c, owner, r.base, r.name)
	}

	readers := []struct {
		name  string
		grant grant
		// The row each kind of path parameter names for this reader.
		fill map[string]string
	}{
		{"component reader", grant{role: "viewer", scopeKind: "component", scopeID: entityID(t, c, owner, "/components", "vis-comp")},
			map[string]string{"/components/": "vis-comp", "/systems/": "vis-sys", "/locations/": "zq-site", "/calc-rules/": "guard-calc", "/system-calc-rules/": "guard-sys-calc"}},
		{"system reader", grant{role: "viewer", scopeKind: "system", scopeID: entityID(t, c, owner, "/systems", "vis-sys")},
			map[string]string{"/components/": "vis-comp", "/systems/": "vis-sys", "/locations/": "zq-site", "/calc-rules/": "guard-calc", "/system-calc-rules/": "guard-sys-calc"}},
		{"location reader", grant{role: "viewer", scopeKind: "location", scopeID: entityID(t, c, owner, "/locations", "vis-floor")},
			map[string]string{"/components/": "vis-comp", "/systems/": "vis-sys", "/locations/": "vis-floor", "/calc-rules/": "guard-calc", "/system-calc-rules/": "guard-sys-calc"}},
	}
	// The routes the sweep reaches, and the ones it cannot fill, so a route
	// it silently skips is at least counted.
	queries := map[string]string{"/search": "?q=vis"}
	stream := map[string]bool{"/views:watch": true}
	client := &http.Client{Timeout: 20 * time.Second}

	var swept, skipped []string
	for i, r := range readers {
		tok := userWithGrants(t, ctx, dsn, "guard-reader-"+string(rune('a'+i)), []grant{r.grant})
		for _, op := range operations(t, storage.UnimplementedGateway{}) {
			if op.method != http.MethodGet || op.perm == "" || stream[op.path] {
				continue
			}
			path, ok := fillPath(op.path, op.pathParams, r.fill)
			if !ok {
				if i == 0 {
					skipped = append(skipped, op.path)
				}
				continue
			}
			if i == 0 {
				swept = append(swept, op.path)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1"+path+queries[op.path], nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := client.Do(req)
			if err != nil {
				t.Errorf("%s: GET %s: %v", r.name, path, err)
				continue
			}
			var body any
			err = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if err != nil {
				continue // not JSON (a file download, an image): names no row
			}
			raw, _ := json.Marshal(stripExempt(op.path, body))
			for name, id := range hidden {
				if strings.Contains(string(raw), name) || strings.Contains(string(raw), id) {
					t.Errorf("%s: GET %s (%d) names %s, which it cannot open: %s", r.name, path, resp.StatusCode, name, clip(raw, name, id))
				}
			}
		}
		// The calc preview is a POST that computes as the state does: its
		// error must not name the default window's hidden source either.
		for path, body := range map[string]map[string]any{"/calc-rules:preview": guardPreview, "/system-calc-rules:preview": guardSysPreview} {
			raw := c.do(tok, http.MethodPost, path, body, http.StatusOK)
			for name, id := range hidden {
				if strings.Contains(string(raw), name) || strings.Contains(string(raw), id) {
					t.Errorf("%s: POST %s names %s, which it cannot open: %s", r.name, path, name, clip(raw, name, id))
				}
			}
		}
	}
	sort.Strings(skipped)
	t.Logf("swept %d GET routes; %d need a parameter the sweep does not fill: %v", len(swept), len(skipped), skipped)
	if len(swept) < 60 {
		t.Errorf("the sweep reached only %d GET routes; its fill table no longer matches the API", len(swept))
	}
}

// fillPath fills every path parameter of a route from fill, keyed by the
// route's collection prefix, or reports that one has no value to take.
func fillPath(route string, params []string, fill map[string]string) (string, bool) {
	out := route
	for _, p := range params {
		var v string
		switch p {
		case "name":
			for prefix, name := range fill {
				if strings.HasPrefix(route, prefix) {
					v = name
				}
			}
		case "component":
			v = fill["/components/"]
		case "namespace":
			if strings.HasPrefix(route, "/calc-rules/") || strings.HasPrefix(route, "/system-calc-rules/") {
				v = "local"
			}
		case "binding":
			if strings.HasPrefix(route, "/calc-rules/") {
				v = "component:vis-comp"
			} else if strings.HasPrefix(route, "/system-calc-rules/") {
				v = "system:vis-sys"
			}
		}
		if v == "" {
			return "", false
		}
		out = strings.Replace(out, "{"+p+"}", v, 1)
	}
	return out, true
}

// stripExempt drops every relatedReadExempt field that applies on route from
// a decoded JSON value.
func stripExempt(route string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k := range x {
			if e, ok := relatedReadExempt[k]; ok && (e.route == "" || e.route == route) {
				delete(x, k)
				continue
			}
			x[k] = stripExempt(route, x[k])
		}
	case []any:
		for i := range x {
			x[i] = stripExempt(route, x[i])
		}
	}
	return v
}

// clip is the stretch of raw around the first leaked name or id.
func clip(raw []byte, needles ...string) string {
	s := string(raw)
	for _, n := range needles {
		if i := strings.Index(s, n); i >= 0 {
			lo, hi := max(0, i-120), min(len(s), i+len(n)+60)
			return s[lo:hi]
		}
	}
	return ""
}
