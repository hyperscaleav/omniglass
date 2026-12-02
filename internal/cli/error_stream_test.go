package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
)

// runOneCommand runs a command that calls runAPICommand against a canned server
// and returns what it wrote to stdout and to stderr separately, plus its error.
// The two streams are the subject: a pipeline reads stdout as data and a person
// reads stderr, so a merged buffer would hide exactly the bug under test (#2921).
func runOneCommand(t *testing.T, status int, body string) (stdout, stderr string, err error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	root := &cobra.Command{Use: "omniglass", SilenceUsage: true, SilenceErrors: true}
	addClientFlags(root)
	root.AddCommand(&cobra.Command{
		Use: "get",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runAPICommand(cmd, http.MethodGet, "/systems/x", nil)
		},
	})
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs([]string{"get", "--server", srv.URL})
	err = root.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

// TestAnErrorBodyGoesToStderrNotStdout pins #2921: on an HTTP error stdout stays
// empty, so `omniglass system get x | jq .id` cannot read the ErrorModel as data,
// and the body (the part that tells the operator what to fix) is on stderr with
// the command still failing.
func TestAnErrorBodyGoesToStderrNotStdout(t *testing.T) {
	const problem = `{"title":"Not Found","status":404,"detail":"system not found"}`
	stdout, stderr, err := runOneCommand(t, http.StatusNotFound, problem)
	if err == nil {
		t.Fatal("a 404 returned no error, so the command would exit 0")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want it empty on an HTTP error", stdout)
	}
	var shown struct {
		Detail string `json:"detail"`
		Status int    `json:"status"`
	}
	if jerr := json.NewDecoder(bytes.NewReader([]byte(stderr))).Decode(&shown); jerr != nil {
		t.Fatalf("stderr does not open with the problem document: %v (%q)", jerr, stderr)
	}
	if shown.Detail != "system not found" || shown.Status != http.StatusNotFound {
		t.Errorf("stderr carried %+v, want the server's own body", shown)
	}
}

// TestASuccessBodyStaysOnStdout is the other half: the move is for errors only.
func TestASuccessBodyStaysOnStdout(t *testing.T) {
	stdout, stderr, err := runOneCommand(t, http.StatusOK, `{"id":"abc"}`)
	if err != nil {
		t.Fatalf("a 200 returned an error: %v", err)
	}
	var got struct {
		ID string `json:"id"`
	}
	if jerr := json.Unmarshal([]byte(stdout), &got); jerr != nil || got.ID != "abc" {
		t.Errorf("stdout = %q (%v), want the response body", stdout, jerr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want it empty on success", stderr)
	}
}

// TestANonJSONErrorBodyIsStillShownOnStderr covers a proxy's plain-text 502: not
// JSON, still not data, so it goes to stderr as written.
func TestANonJSONErrorBodyIsStillShownOnStderr(t *testing.T) {
	stdout, stderr, err := runOneCommand(t, http.StatusBadGateway, "upstream unavailable")
	if err == nil {
		t.Fatal("a 502 returned no error")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want it empty on an HTTP error", stdout)
	}
	if stderr != "upstream unavailable\n" {
		t.Errorf("stderr = %q, want the body as written", stderr)
	}
}
