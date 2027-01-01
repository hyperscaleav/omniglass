package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestDeleteATypeWithStoredValuesAPI: the delete of a metric or property type
// with a stored value is a 409 that says why (#4550).
func TestDeleteATypeWithStoredValuesAPI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, seededDSN(t))
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok, hash, prefix, err := auth.NewBearerToken()
	if err != nil {
		t.Fatalf("mint owner: %v", err)
	}
	if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	c.do(tok, http.MethodPost, "/metric-types", map[string]any{"name": "pump-speed", "data_type": "int"}, http.StatusCreated)
	c.do(tok, http.MethodPost, "/property-types", map[string]any{"name": "pump-state", "data_type": "string"}, http.StatusCreated)
	c.do(tok, http.MethodPost, "/locations", map[string]any{"name": "hq", "location_type": "campus"}, http.StatusCreated)
	owner := "hq"
	if err := gw.InsertMetricSamples(ctx, storage.PushWriter(), []storage.MetricSampleWrite{{OwnerKind: "location", OwnerID: owner, Key: "pump-speed", Value: 1, Source: "feed", TS: time.Now().UTC()}}); err != nil {
		t.Fatalf("store metric: %v", err)
	}
	c.do(tok, http.MethodPut, "/locations/hq/properties/pump-state", map[string]any{"value": "on"}, http.StatusOK)

	for _, path := range []string{"/metric-types/local/pump-speed", "/property-types/local/pump-state"} {
		body := c.do(tok, http.MethodDelete, path, nil, http.StatusConflict)
		if !strings.Contains(string(body), "it has stored values, and history is always kept") {
			t.Errorf("DELETE %s: %s", path, body)
		}
		c.do(tok, http.MethodGet, path, nil, http.StatusOK)
	}
}

// TestTwoDeletesOfOneTypeAPI: of two deletes of one unused type at once, the
// second answers as a delete of a type that is not there (#4550).
func TestTwoDeletesOfOneTypeAPI(t *testing.T) {
	t.Parallel()
	for table, path := range map[string]string{"metric_type": "/metric-types", "property_type": "/property-types"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			dsn := seededDSN(t)
			gw, err := storage.NewPG(ctx, dsn)
			if err != nil {
				t.Fatalf("open gateway: %v", err)
			}
			defer gw.Close()
			tok, hash, prefix, err := auth.NewBearerToken()
			if err != nil {
				t.Fatalf("mint owner: %v", err)
			}
			if _, err := gw.BootstrapOwner(ctx, storage.OwnerSpec{Username: "root", SecretHash: hash, Prefix: prefix}); err != nil {
				t.Fatalf("bootstrap: %v", err)
			}
			srv := httptest.NewServer(api.NewHandler(gw))
			defer srv.Close()
			c := &apiClient{t: t, ctx: ctx, base: srv.URL}
			c.do(tok, http.MethodPost, path, map[string]any{"name": "spare", "data_type": map[string]string{"metric_type": "int", "property_type": "string"}[table]}, http.StatusCreated)

			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			defer func() { _ = conn.Close(ctx) }()
			exec := func(sql string) {
				t.Helper()
				if _, err := conn.Exec(ctx, sql); err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
			}
			exec(`create function hold_4550() returns trigger language plpgsql as $f$ begin
				perform pg_advisory_xact_lock(4550); return old; end $f$`)
			exec(`create trigger hold_4550 before delete on ` + table + ` for each row execute function hold_4550()`)
			exec(`select pg_advisory_lock(4550)`)

			status := make(chan int, 2)
			send := func() {
				req, err := http.NewRequestWithContext(ctx, http.MethodDelete, srv.URL+"/api/v1"+path+"/local/spare", nil)
				if err != nil {
					status <- 0
					return
				}
				req.Header.Set("Authorization", "Bearer "+tok)
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					status <- 0
					return
				}
				_ = res.Body.Close()
				status <- res.StatusCode
			}
			waiting := func(n int) {
				t.Helper()
				for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
					var got int
					if err := conn.QueryRow(ctx, `select count(*) from pg_stat_activity where datname = current_database() and wait_event_type = 'Lock'`).Scan(&got); err != nil {
						t.Fatalf("look for waiters: %v", err)
					}
					if got >= n {
						return
					}
				}
				t.Fatalf("fewer than %d sessions waiting on a lock", n)
			}
			go send()
			waiting(1)
			go send()
			waiting(2)
			exec(`select pg_advisory_unlock(4550)`)
			got := []int{<-status, <-status}
			slices.Sort(got)
			if !slices.Equal(got, []int{http.StatusNoContent, http.StatusNotFound}) {
				t.Errorf("two deletes answered %v, want 204 and 404", got)
			}
		})
	}
}
