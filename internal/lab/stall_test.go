package lab

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A lab that stops getting closer to up says so long before its timeout: which
// site, which components, and what that site's outpost last warned of (#3414).
// It says it once, and still waits its full time.
func TestALabThatStallsSaysWhereBeforeItsTimeout(t *testing.T) {
	srv := scaleServer(t, testSites, nil, map[string]bool{"hq-dsp-1": true})
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	eng.logs = map[string]string{
		"edge-hq": `time=1 level=INFO msg="WARN some components did not start sim=edge-hq error=\"old\""
time=2 level=INFO msg="udp socket bound"
time=3 level=INFO msg="WARN some components did not start sim=edge-hq error=\"address already in use\""
`,
		"edge-branch-01": `time=1 level=WARN msg="a site that is up"`,
	}
	cfg := scaleConfig()
	cfg.ScaleRun.Timeout = 2 * time.Second
	var out bytes.Buffer
	r := testRunner(eng, &out)
	r.StallAfter = 100 * time.Millisecond
	start := time.Now()
	_, err := r.Run(context.Background(), cfg)
	var notUp *SitesNotUpError
	if !errors.As(err, &notUp) {
		t.Fatalf("got %v, want the sites not up named", err)
	}
	if waited := time.Since(start); waited < cfg.ScaleRun.Timeout {
		t.Errorf("the lab gave up after %s, want its full %s waited", waited, cfg.ScaleRun.Timeout)
	}
	got := out.String()
	if n := strings.Count(got, "  stalled "); n != 1 {
		t.Errorf("the stall was said %d times, want once:\n%s", n, got)
	}
	for _, want := range []string{"nothing new has come up for 100ms", "edge-hq: 1 of 3 components not up: hq-dsp-1 at 127.0.7.3", "address already in use"} {
		if !strings.Contains(got, want) {
			t.Errorf("the stall lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"old", "udp socket bound", "a site that is up"} {
		if strings.Contains(got, not) {
			t.Errorf("the stall says %q, want only the last of each warning at a site not up:\n%s", not, got)
		}
	}
}

// A lab that comes up says nothing of a stall.
func TestALabThatComesUpSaysNoStall(t *testing.T) {
	srv := scaleServer(t, testSites, nil, nil)
	var out bytes.Buffer
	r := testRunner(newFakeEngine(strings.TrimPrefix(srv.URL, "http://")), &out)
	if _, err := r.Run(context.Background(), scaleConfig()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "stalled") {
		t.Fatalf("a lab that came up said it stalled:\n%s", out.String())
	}
}

// A component its simulator could not start reads apart from one that is only
// slow: waiting does not bring it up.
func TestReadSitesSaysWhichComponentsDidNotStart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"connected":true,"devices":[
{"component_id":"c1","component":"panel-1","address":"127.60.0.1","status":"failed"},
{"component_id":"c2","component":"panel-2","address":"127.60.0.2","status":"starting"}]}`))
	}))
	t.Cleanup(srv.Close)
	states, err := readSites(context.Background(), srv.Client(), srv.URL, []SiteOutpost{{Name: "edge-hq", Components: 2}},
		map[string]bool{}, map[string]bool{}, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(states[0].NotUp, "; "), "panel-1 at 127.60.0.1 (did not start); panel-2 at 127.60.0.2"; got != want {
		t.Fatalf("not up %q, want %q", got, want)
	}
}

func TestLastWarningsKeepsTheLastOfEachAndCutsALongOne(t *testing.T) {
	got := lastWarnings("level=WARN msg=\"a\" n=1\nlevel=INFO msg=\"b\"\nlevel=ERROR msg=\"c\" x=" + strings.Repeat("y", 2*warningShown) + "\nlevel=WARN msg=\"a\" n=2\n")
	if len(got) != 2 || !strings.Contains(got[1], "n=2") {
		t.Fatalf("warnings %q, want c then the last a", got)
	}
	if n := len([]rune(got[0])); n > warningShown+3 {
		t.Fatalf("a long warning kept %d characters, want it cut at %d", n, warningShown)
	}
}
