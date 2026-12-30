package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The console takes an error answer as the server's only as a JSON problem
// answer with the schema mark and the status (#4398, #4462). These are the
// refusals made before an operation runs, the router's own included.
func TestEveryRefusalIsAMarkedProblem(t *testing.T) {
	t.Parallel()
	h := NewHandler(nil)
	for _, c := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/v1/nope", "", http.StatusNotFound},
		{"DELETE", "/api/v1/vendors", "", http.StatusMethodNotAllowed},
		{"GET", "/api/v1/auth/guest", "", http.StatusMethodNotAllowed},
		{"GET", "/api/v1/vendors", "", http.StatusUnauthorized},
		{"POST", "/api/v1/auth/login", "{", http.StatusBadRequest},
		{"POST", "/api/v1/auth/login", "{}", http.StatusUnprocessableEntity},
		{"POST", "/api/v1/auth/login", `{"username":"` + strings.Repeat("a", 2<<20) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		if c.body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		h.ServeHTTP(w, r)
		var got struct {
			Schema string `json:"$schema"`
			Status int    `json:"status"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		name := c.method + " " + c.path
		if w.Code != c.status || got.Status != c.status || !strings.Contains(got.Schema, "/api/v1/schemas/") || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/problem+json") {
			t.Errorf("%s: %d %q %q, want a marked %d problem", name, w.Code, w.Header().Get("Content-Type"), w.Body.String(), c.status)
		}
	}
}
