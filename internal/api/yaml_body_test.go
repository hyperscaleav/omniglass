package api

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
)

// What each kind of YAML value becomes. The plain ones follow the core schema
// of YAML 1.2, so a leading zero is not octal and yes is a word.
func TestYAMLToJSON(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"{a: 2026-12-01, b: 2026-12-01T00:00:00Z, c: 2026-12-01 10:30:00}": `{"a":"2026-12-01","b":"2026-12-01T00:00:00Z","c":"2026-12-01 10:30:00"}`,
		"a: !!timestamp 2026-12-01":                                        `{"a":"2026-12-01"}`,
		"[1.10, 0123, +5, -007, 0x1F, 0o17, 1e3, .5, -3., 00.5]":           `[1.10,123,5,-7,31,15,1e3,0.5,-3,0.5]`,
		"[90071992547409931, 1_000, 0b11, 12:30:00]":                       `[90071992547409931,"1_000","0b11","12:30:00"]`,
		"[yes, on, y, true, False, ~, null, '', ]":                         `["yes","on","y",true,false,null,null,""]`,
		"{y: 1, on: 2, 2026-12-01: 3, '4': 5}":                             `{"2026-12-01":3,"4":5,"on":2,"y":1}`,
		"['1', \"true\", !!str 5, !!float 5, !!int 5]":                     `["1","true","5",5,5]`,
		"a: |\n  <one>\n  & two\n":                                         `{"a":"<one>\n& two\n"}`,
		"{a: {}, b: [], c:  }":                                             `{"a":{},"b":[],"c":null}`,
	} {
		got, err := yamlToJSON([]byte(in))
		if err != nil || strings.TrimSpace(string(got)) != want {
			t.Errorf("%s\n got %s %v\nwant %s", in, got, err, want)
		}
	}
}

// A YAML body that could grow in memory, or that JSON cannot say, is refused
// with the line it is on.
func TestYAMLRefusals(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ in, want string }{
		"an alias":         {"a: 1\nb: &x long\nc: [*x, *x]\n", "line 2: anchors"},
		"an anchored list": {"a: 1\nb:\n  - &x [1]\n", "line 3: anchors"},
		"a merge key":      {"a: 1\n<<: {b: 2}\n", "line 2: "},
		"binary":           {"a: 1\nb: !!binary aGk=\n", "line 2: the tag !!binary"},
		"a tag of its own": {"a: !thing 1\n", "line 1: the tag !thing"},
		"a set":            {"a: !!set {b: null}\n", "line 1: the tag !!set"},
		"a wrong tag":      {"a: !!int hello\n", "line 1: "},
		"infinity":         {"a: 1\nb: -.inf\n", "line 2: "},
		"a long number":    {"a: " + strings.Repeat("9", 200) + "\n", "line 1: "},
		"a key twice":      {"a: 1\nb: 1\n\"a\": 2\n", "line 3: the key a "},
		"a number key":     {"a: {1: b}\n", "line 1: the key 1 "},
		"a null key":       {"~: b\n", "line 1: the key ~ "},
		"a list key":       {"? [a]\n: b\n", "line 1: "},
		"two documents":    {"a: 1\n---\nb: 1\n", "one document"},
		"nothing":          {"# only a comment\n", "empty"},
	} {
		if got, err := yamlToJSON([]byte(tc.in)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %s %v, want an error with %q", name, got, err, tc.want)
		}
	}
}

// A body that stops arriving is given up on, as Huma does for every other
// route, and one that arrived leaves the handler all the time it needs.
func TestYAMLBodyReadHasATimeLimit(t *testing.T) {
	t.Parallel()
	const limit = 200 * time.Millisecond
	r := chi.NewRouter()
	registerYAML(humachi.New(r, huma.DefaultConfig("t", "1")), huma.Operation{OperationID: "t", Method: http.MethodPost, Path: "/t", BodyReadTimeout: limit}, nil,
		func(ctx context.Context, _ *struct {
			Body struct {
				A int `json:"a"`
			}
		}) (*struct{}, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(3 * limit):
				return nil, nil
			}
		})
	srv := httptest.NewServer(r)
	defer srv.Close()
	for _, tc := range []struct {
		body string
		want int
	}{{"a: 1", http.StatusRequestTimeout}, {"a: 1\n#", http.StatusNoContent}} {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		length := 6
		_, _ = fmt.Fprintf(conn, "POST /t HTTP/1.1\r\nHost: x\r\nContent-Type: application/yaml\r\nContent-Length: %d\r\n\r\n%s", length, tc.body)
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("%q: no answer: %v", tc.body, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%q = %d, want %d", tc.body, resp.StatusCode, tc.want)
		}
	}
}
