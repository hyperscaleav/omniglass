package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// TestZeroByteTextRefused pins #4188: PostgreSQL text holds no zero byte, so a
// write carrying one answers 422 naming the field, never a 500. File bytes are
// base64 on the wire and may hold anything. Skipped under -short.
func TestZeroByteTextRefused(t *testing.T) {
	t.Parallel()
	dsn := seededDSN(t)
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		t.Fatalf("open gateway: %v", err)
	}
	defer gw.Close()
	tok := bootstrapOwnerTok(t, ctx, gw)
	srv := httptest.NewServer(api.NewHandler(gw))
	defer srv.Close()
	c := &apiClient{t: t, ctx: ctx, base: srv.URL}

	refused := func(method, path string, body map[string]any, fields ...string) {
		t.Helper()
		var got struct {
			Errors []struct {
				Location string `json:"location"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(c.do(tok, method, path, body, http.StatusUnprocessableEntity), &got); err != nil {
			t.Fatalf("decode %s %s: %v", method, path, err)
		}
		var at []string
		for _, e := range got.Errors {
			at = append(at, e.Location)
		}
		if !slices.Equal(at, fields) {
			t.Errorf("%s %s names %q, want %q", method, path, at, fields)
		}
	}

	refused(http.MethodPost, "/vendors", map[string]any{"name": "nul-vendor", "label": "a\x00b"}, "body.label")
	refused(http.MethodPost, "/notification-types",
		map[string]any{"name": "nul-type", "label": "a\x00b", "subject": "s", "text": "t"}, "body.label")

	c.do(tok, http.MethodPost, "/components", map[string]any{"name": "nul-cmp", "product": "generic-device"}, http.StatusCreated)
	refused(http.MethodPatch, "/components/nul-cmp", map[string]any{"label": "a\x00b"}, "body.label")

	// A route that resolves its catalog key first wraps the request.
	c.do(tok, http.MethodPost, "/vendors", map[string]any{"name": "nul-ok", "label": "ok"}, http.StatusCreated)
	refused(http.MethodPatch, "/vendors/local/nul-ok", map[string]any{"label": "a\x00b"}, "body.label")

	// The backslash and the six characters after it are ordinary text.
	c.do(tok, http.MethodPatch, "/components/nul-cmp", map[string]any{"label": `a\u0000b`}, http.StatusOK)

	// A caller with no credential learns nothing about the body.
	c.do("", http.MethodPost, "/vendors", map[string]any{"name": "nul-vendor", "label": "a\x00b"}, http.StatusUnauthorized)

	// A device's reading may hold one, and storage replaces it, so the push
	// reaches its handler (which answers 503 here: this server has no bus).
	c.do(tok, http.MethodPost, "/telemetry:push", map[string]any{
		"owner":      map[string]any{"kind": "component", "ref": "nul-cmp"},
		"properties": []map[string]any{{"name": "serial-number", "value": "SN\x001"}},
	}, http.StatusServiceUnavailable)

	// A body over the route's limit is still Huma's to refuse.
	c.do(tok, http.MethodPost, "/vendors",
		map[string]any{"name": "nul-vendor", "label": strings.Repeat("a", 2<<20) + "\x00"}, http.StatusRequestEntityTooLarge)

	// A file's bytes are anything at all; its name is text.
	content := base64.StdEncoding.EncodeToString([]byte{0, 1, 0, 255})
	refused(http.MethodPost, "/files",
		map[string]any{"name": "a\x00b.bin", "content_type": "application/octet-stream", "content": content}, "body.name")
	c.do(tok, http.MethodPost, "/files",
		map[string]any{"name": "zeros.bin", "content_type": "application/octet-stream", "content": content}, http.StatusCreated)
	var file struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(c.do(tok, http.MethodGet, "/files/zeros.bin:download", nil, http.StatusOK), &file); err != nil {
		t.Fatal(err)
	}
	if file.Content != content {
		t.Errorf("downloaded %q, want %q", file.Content, content)
	}
}
