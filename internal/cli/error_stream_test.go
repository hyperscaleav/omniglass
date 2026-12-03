package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/api"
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

// The documented script idiom drops the summary with `sed '/^error:/,$d'`, from
// the first line starting `error:` to the end. An ambiguous name's 409 prints
// its candidates on indented lines under that summary, so a one-line delete
// would leave them for jq to choke on; cutting at the first `error:` line must
// leave exactly the body.
func TestTheErrorSummaryCutLeavesOnlyTheBodyOnAnAmbiguousName(t *testing.T) {
	body, _ := json.Marshal(map[string]any{
		"title": "Conflict", "status": http.StatusConflict, "detail": "secret \"x\" is ambiguous",
		"errors": []map[string]any{{"location": api.AmbiguousRefLocation, "message": "x",
			"value": api.AmbiguousRefValue{Count: 2, Candidates: []string{
				"a.$sec.x (11111111-1111-1111-1111-111111111111)",
				"b.$sec.x (22222222-2222-2222-2222-222222222222)"}}}},
	})
	stdout, stderr, err := runOneCommand(t, http.StatusConflict, string(body))
	if err == nil || stdout != "" {
		t.Fatalf("stdout = %q, err = %v, want empty stdout and an error", stdout, err)
	}
	// What the binary writes: the body, then "error: <err>" with the candidates
	// on following lines.
	all := stderr + "error: " + err.Error() + "\n"
	if !strings.Contains(all, "\n  a.$sec.x") {
		t.Fatalf("the error does not carry indented candidate lines, so this test checks nothing: %q", all)
	}
	kept := all[:strings.Index(all, "\nerror:")+1]
	var shown struct {
		Detail string `json:"detail"`
	}
	dec := json.NewDecoder(strings.NewReader(kept))
	if jerr := dec.Decode(&shown); jerr != nil || shown.Detail == "" {
		t.Fatalf("cut at the first error: line, %q does not open with the body: %v", kept, jerr)
	}
	if rest := strings.TrimSpace(kept[dec.InputOffset():]); rest != "" {
		t.Errorf("text left after the body for jq to choke on: %q", rest)
	}
}

// The test above writes the "error:" line itself; this runs the function Execute
// prints it with, for both kinds of failure (an HTTP error whose body already
// went to stderr, and a usage error that printed nothing), and pins the contract
// the demo tapes' `sed '/^error:/,$d'` relies on (#3026): the summary starts with
// the literal `error:`, so cutting there leaves exactly the body, or nothing.
func TestTheErrorSummaryStartsWithErrorAfterAnyBody(t *testing.T) {
	const problem = `{"title":"Not Found","status":404,"detail":"system not found"}`
	_, stderr, err := runOneCommand(t, http.StatusNotFound, problem)
	var all bytes.Buffer
	all.WriteString(stderr)
	reportError(&all, err)
	lines := strings.Split(strings.TrimRight(all.String(), "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "error: ") {
		t.Errorf("HTTP failure: last stderr line %q does not start with \"error: \"", last)
	}
	cut := all.String()[:strings.Index(all.String(), "\nerror:")+1]
	var shown struct{ Detail string }
	if jerr := json.Unmarshal([]byte(cut), &shown); jerr != nil || shown.Detail != "system not found" {
		t.Errorf("cutting at the first error: line leaves %q, want exactly the body (%v)", cut, jerr)
	}

	root := newRoot("test", "")
	root.SetArgs([]string{"--no-such-flag"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	uerr := root.Execute()
	if uerr == nil {
		t.Fatal("an unknown flag returned no error")
	}
	var usage bytes.Buffer
	reportError(&usage, uerr)
	if !strings.HasPrefix(usage.String(), "error: ") {
		t.Errorf("usage failure: summary %q does not start with \"error: \"", usage.String())
	}
}
