package api

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// unmarkedAnswers are the JSON successes that carry no $schema, each one the
// console never calls. A webhook sender reads its own answer.
var unmarkedAnswers = map[string]bool{"GET /webhooks/{token}": true, "HEAD /webhooks/{token}": true}

// answersWithoutMark lists each operation with a 2xx application/json answer
// whose schema has no $schema property. The console counts a JSON success as
// the server's only when it carries that mark (#4398), so such an answer would
// be read as lost.
func answersWithoutMark(t *testing.T, raw []byte) []string {
	t.Helper()
	type schema struct {
		Ref        string                     `json:"$ref"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Responses map[string]struct {
				Content map[string]struct {
					Schema schema `json:"schema"`
				} `json:"content"`
			} `json:"responses"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]schema `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatalf("parse spec: %v", err)
	}
	var out []string
	for path, methods := range spec.Paths {
		for method, op := range methods {
			name := strings.ToUpper(method) + " " + path
			for status, response := range op.Responses {
				content, ok := response.Content["application/json"]
				if !strings.HasPrefix(status, "2") || !ok || unmarkedAnswers[name] {
					continue
				}
				s := content.Schema
				if s.Ref != "" {
					s = spec.Components.Schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
				}
				if _, marked := s.Properties["$schema"]; !marked {
					out = append(out, name+" "+status)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

func TestEveryJSONSuccessCarriesTheSchemaMark(t *testing.T) {
	t.Parallel()
	for _, v := range answersWithoutMark(t, liveSpec(t)) {
		t.Errorf("%s answers JSON with no $schema: the console would read it as lost", v)
	}
}

func TestAnUnmarkedAnswerIsFound(t *testing.T) {
	t.Parallel()
	got := answersWithoutMark(t, []byte(`{
		"paths": {
			"/list": {"get": {"responses": {"200": {"content": {"application/json": {"schema": {"type": "array"}}}}}}},
			"/map": {"post": {"responses": {"201": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Map"}}}}}}},
			"/ok": {"get": {"responses": {"200": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Ok"}}}}, "default": {"content": {"application/json": {"schema": {"type": "string"}}}}}}}
		},
		"components": {"schemas": {"Map": {"type": "object"}, "Ok": {"properties": {"$schema": {}}}}}
	}`))
	want := []string{"GET /list 200", "POST /map 201"}
	if strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Fatalf("answersWithoutMark = %v, want %v", got, want)
	}
}
