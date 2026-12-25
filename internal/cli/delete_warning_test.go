package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

// A delete that takes history from others says how many before it deletes
// anything (#3820), and asks when there is a person to ask.
func TestADeleteSaysWhoLosesHistoryFirst(t *testing.T) {
	t.Parallel()
	const warned = "3 other components and 1 system lose history if you delete this. Everything this component reported about them goes with it. To keep that history, end the relationships and keep this component."
	for _, tc := range []struct {
		name, kind, preview string
		status              int
		in                  func(t *testing.T) io.Reader
		deletes             bool
		says, silent        string
	}{
		{"a person says no", "component", `{"components_losing_history":3,"systems_losing_history":1}`, 200, typed("n\n"), false, warned + "\nDelete the component? [y/N]", ""},
		{"a person says nothing", "component", `{"components_losing_history":3,"systems_losing_history":1}`, 200, typed(""), false, warned, ""},
		{"a person says yes", "component", `{"components_losing_history":3,"systems_losing_history":1}`, 200, typed("y\n"), true, warned, ""},
		{"a script", "component", `{"components_losing_history":3,"systems_losing_history":1}`, 200, piped, true, warned, "[y/N]"},
		{"an outpost", "outpost", `{"components_losing_history":1,"systems_losing_history":0}`, 200, typed("yes\n"), true, "1 other component loses history if you delete this. Everything this outpost reported", ""},
		{"a service in slots", "component", `{"components_losing_history":0,"systems_losing_history":2,"systems_with_empty_slot":2}`, 200, typed("y\n"), true,
			"2 systems lose history if you delete this. Everything this component reported about them goes with it. To keep that history, end the relationships and keep this component. 2 systems will have an empty slot.", ""},
		{"a service that only fills slots", "component", `{"components_losing_history":0,"systems_losing_history":0,"systems_with_empty_slot":1}`, 200, typed("n\n"), false,
			"1 system will have an empty slot if you delete this.\nDelete the component? [y/N]", "history"},
		{"nothing loses any", "component", `{"components_losing_history":0,"systems_losing_history":0}`, 200, typed(""), true, "", "history"},
		{"the preview is refused, and so is the delete", "component", `{"detail":"no"}`, 404, typed(""), true, "", "history"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				if r.Method == http.MethodGet {
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.preview)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			root := Root("test")
			var out, errs bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&errs)
			root.SetIn(tc.in(t))
			root.SetArgs([]string{tc.kind, "delete", "cloud", "--server", srv.URL, "--token", "t"})
			err := root.Execute()
			want := []string{"GET /api/v1/" + tc.kind + "s/cloud:previewDelete"}
			if tc.deletes {
				want = append(want, "DELETE /api/v1/"+tc.kind+"s/cloud")
			}
			if !slices.Equal(calls, want) {
				t.Errorf("the server saw %v, want %v", calls, want)
			}
			if (err == nil) != tc.deletes {
				t.Errorf("err = %v, want one only when nothing was deleted", err)
			}
			if !strings.Contains(errs.String(), tc.says) || tc.silent != "" && strings.Contains(errs.String(), tc.silent) {
				t.Errorf("stderr = %q, want %q in it and not %q", errs.String(), tc.says, tc.silent)
			}
			if out.Len() > 0 {
				t.Errorf("stdout = %q, want only a response there", out.String())
			}
		})
	}
}

func typed(s string) func(*testing.T) io.Reader {
	return func(*testing.T) io.Reader { return strings.NewReader(s) }
}

func piped(t *testing.T) io.Reader {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	_ = w.Close()
	return r
}

// A delete that reaches past what the caller may edit is refused by the server,
// in the server's words, with nothing asked first (#3820).
func TestADeleteTheServerWouldRefuseAsksNothing(t *testing.T) {
	t.Parallel()
	const why = "3 components and 1 system outside your access would lose history. Ask someone who can edit them."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"components_losing_history":4,"systems_losing_history":1,"refusal":%q}`, why)
			return
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, `{"status":403,"title":"Forbidden","detail":%q}`, why)
	}))
	defer srv.Close()
	root := Root("test")
	var out, errs bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errs)
	root.SetIn(strings.NewReader("y\n"))
	root.SetArgs([]string{"component", "delete", "cloud", "--server", srv.URL, "--token", "t"})
	err := root.Execute()
	if err == nil {
		t.Fatal("the refused delete passed")
	}
	said := errs.String() + out.String() + err.Error()
	if !strings.Contains(said, why) || strings.Contains(said, "[y/N]") || strings.Contains(said, "if you delete this") {
		t.Errorf("it says %q, want the refusal and no question", said)
	}
}
