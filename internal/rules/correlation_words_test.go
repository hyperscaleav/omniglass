package rules

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// The fields a correlation rule's when reads are told in the API and on a page of
// the docs, by hand (#4197). Each has to name every one there is.
func TestEveryFieldOfACorrelationWhenIsDocumented(t *testing.T) {
	t.Parallel()
	w, err := CompileCorrelation(CorrelationEnvSpec{Property: func(string) (string, bool) { return "string", true }}, `related_event.component.has["k"] && event.component.has["k"]`)
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]bool{}
	top := w.envType(false)
	for i := range top.NumField() {
		f := top.Field(i)
		fields[f.Tag.Get("expr")] = true
		if f.Type.Kind() != reflect.Struct {
			t.Fatalf("%s is no record", f.Name)
		}
		for j := range f.Type.NumField() {
			of := f.Type.Field(j)
			fields[of.Tag.Get("expr")] = true
			if of.Type.Kind() == reflect.Struct {
				for k := range of.Type.NumField() {
					fields[of.Type.Field(k).Tag.Get("expr")] = true
				}
			}
		}
	}
	if len(fields) < 10 {
		t.Fatalf("the environment has the fields %v, want both events and the relationship with theirs", fields)
	}
	for path, starts := range map[string]string{
		"../../docs/src/content/docs/concepts/rules/expressions.mdx": "- **correlation**",
		"../../api/openapi.yaml": "An expression that narrows what the other fields picked",
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, text, found := strings.Cut(string(raw), starts)
		if !found {
			t.Errorf("%s has no %q", path, starts)
			continue
		}
		text = text[:min(len(text), 3500)]
		for f := range fields {
			if !strings.Contains(text, f) {
				t.Errorf("%s does not say that a when reads %s", path, f)
			}
		}
	}
}
