package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A public lab (#3226) tells its seed so: the seed turns guest sign-in on and
// leaves it the only way in. The server needs no word of it: the setting is
// what it reads. A lab that is not public tells the seed nothing.
func TestPlanPublicTellsTheSeedAndTheServer(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    func() Options
	}{
		{"the empty install", testOptions},
		{"a scale lab", scaleOptions},
	} {
		s, err := Plan(tc.o())
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(s.Seed.Cmd, "--public") || s.Public {
			t.Fatalf("%s, not public: seed %v server %v, want neither told", tc.name, s.Seed.Cmd, s.Server.Cmd)
		}
		o := tc.o()
		o.Public = true
		if s, err = Plan(o); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(s.Seed.Cmd, "--public") || slices.Contains(s.Server.Cmd, "--public") || !s.Public {
			t.Fatalf("%s, public: seed %v server %v, want both told", tc.name, s.Seed.Cmd, s.Server.Cmd)
		}
	}
}

// A public lab never runs omnibot on a live model, so it is refused a model's
// key and the assistant settings that would name one, and it signs no one in
// through the script's identity provider.
func TestPlanPublicRefusesALiveModelAndSingleSignOn(t *testing.T) {
	o := testOptions()
	o.Public, o.OmnibotKey = true, "sk-x"
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "recording") {
		t.Fatalf("a public lab with a model key: %v, want a refusal naming the recording", err)
	}
	o = testOptions()
	o.Public, o.ServerEnv = true, []string{"OMNIGLASS_SETTING__ASSISTANT__PROVIDER=bedrock"}
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "OMNIGLASS_SETTING__ASSISTANT__PROVIDER") {
		t.Fatalf("a public lab with an assistant setting: %v, want a refusal naming it", err)
	}
	o = testOptions()
	o.Public, o.SSO, o.Ephemeral, o.Project = true, true, true, "walk-1"
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "--sso") {
		t.Fatalf("a public lab with single sign-on: %v, want a refusal naming --sso", err)
	}
	o = testOptions()
	o.Public, o.ServerEnv = true, []string{"OMNIGLASS_SETTING__Assistant__Provider=openai"}
	if _, err := Plan(o); err == nil {
		t.Fatal("a public lab with an assistant setting in mixed case: planned, want a refusal")
	}
	// Another setting reaches its server as on any lab.
	o = testOptions()
	o.Public, o.ServerEnv = true, []string{"OMNIGLASS_SETTING__COLLECTION__REPORT_SECONDS=30"}
	if _, err := Plan(o); err != nil {
		t.Fatalf("a public lab with a collection setting: %v", err)
	}
}

// PublicServerEnv drops the assistant settings from what a public lab's server
// takes from the shell, and names what it dropped, so a Bedrock key in
// .env.local never runs a live model on a public lab.
func TestPublicServerEnvDropsTheAssistantSettings(t *testing.T) {
	kept, dropped := PublicServerEnv([]string{
		"OMNIGLASS_SECRET__BEDROCK=x",
		"OMNIGLASS_SETTING__ASSISTANT__PROVIDER=bedrock",
		"OMNIGLASS_SETTING__ASSISTANT__KEY_SECRET=bedrock",
		"OMNIGLASS_SETTING__assistant__model=x",
		"OMNIGLASS_SETTING__COLLECTION__REPORT_SECONDS=30",
	})
	if !slices.Equal(kept, []string{"OMNIGLASS_SECRET__BEDROCK=x", "OMNIGLASS_SETTING__COLLECTION__REPORT_SECONDS=30"}) {
		t.Errorf("kept %v", kept)
	}
	if !slices.Equal(dropped, []string{"OMNIGLASS_SETTING__ASSISTANT__PROVIDER", "OMNIGLASS_SETTING__ASSISTANT__KEY_SECRET", "OMNIGLASS_SETTING__assistant__model"}) {
		t.Errorf("dropped %v", dropped)
	}
}

// publicFakeServer answers as a public lab's server does: guest sign-in starts
// a session, no password signs in, and the guest may mint no token.
func publicFakeServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	mux.HandleFunc("POST /api/v1/auth/guest", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "og-session", Value: "ogs_guest", Path: "/"})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "ogs_guest"})
	})
	mux.HandleFunc("GET /api/v1/outposts/edge-hq/simulation", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"connected":true,"devices":[{"component_id":"c-1","status":"running"}]}`)
	})
	mux.HandleFunc("GET /api/v1/components/c-1/reachability", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"endpoints":[{"label":"","reachability":{"value":"up"}}]}`)
	})
	mux.HandleFunc("POST /api/v1/auth/me/tokens", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// A public lab proves guest sign-in works, prints it as the way in
// and warns that the whole network can use it, and a script's ready file
// carries the guest's own session, since the guest may mint no token.
func TestRunAPublicLabSignsInAsTheGuest(t *testing.T) {
	srv := publicFakeServer(t)
	eng := newFakeEngine(strings.TrimPrefix(srv.URL, "http://"))
	file := filepath.Join(t.TempDir(), "lab.env")
	cfg := testConfig()
	cfg.Public, cfg.Listen = true, "0.0.0.0"
	cfg.Hold, cfg.ReadyFile = true, file
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var out syncBuffer
	go func() { _, err := testRunner(eng, &out).Run(ctx, cfg); done <- err }()
	eventually(t, "the ready file", func() bool { _, err := os.Stat(file); return err == nil })
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"LAB_TOKEN='ogs_guest'", "LAB_USER='guest'", "LAB_PASSWORD=''"} {
		if !strings.Contains(string(b), want+"\n") {
			t.Errorf("the ready file lacks %s:\n%s", want, b)
		}
	}
	for _, want := range []string{"guest sign-in works", "Sign in    Sign in as guest, on the sign-in page (read-only)", "a public lab"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the lab's output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "user dev") {
		t.Errorf("a public lab prints the owner's login:\n%s", out.String())
	}
}

// A kept public lab (#3577) tells its seed to keep, on the empty install and
// a scale lab alike; a public lab that is not kept never does, so its seed
// refuses a database that holds data, the learner's lab that keeps by default
// included. Keep without public, or with a throwaway lab, is refused.
func TestPlanPublicKeepTellsTheSeedToKeep(t *testing.T) {
	kept := func() Options { o := scaleOptions(); o.Ephemeral = false; return o }
	learner := func() Options { o := kept(); o.Learner = true; return o }
	for _, tc := range []struct {
		name string
		o    func() Options
	}{
		{"the empty install", testOptions},
		{"a kept scale lab", kept},
		{"the learner's lab", learner},
	} {
		o := tc.o()
		o.Public = true
		s, err := Plan(o)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(s.Seed.Cmd, "--keep") {
			t.Errorf("%s, public and not kept: seed %v, want no --keep", tc.name, s.Seed.Cmd)
		}
		o.PublicKeep = true
		if s, err = Plan(o); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(s.Seed.Cmd, "--keep") || !slices.Contains(s.Seed.Cmd, "--public") {
			t.Errorf("%s, public and kept: seed %v, want --public --keep", tc.name, s.Seed.Cmd)
		}
	}
	o := testOptions()
	o.PublicKeep = true
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "--public") {
		t.Fatalf("a kept lab that is not public: %v, want a refusal naming --public", err)
	}
	o = testOptions()
	o.Public, o.PublicKeep, o.Ephemeral, o.Project = true, true, true, "walk-1"
	if _, err := Plan(o); err == nil || !strings.Contains(err.Error(), "--ephemeral") {
		t.Fatalf("a kept public lab that is throwaway: %v, want a refusal naming --ephemeral", err)
	}
}

// A public lab's stop line brings it back public and kept (#3577): a restart
// without --public would sign its owner in again.
func TestRestartCommandBringsAPublicLabBackPublicAndKept(t *testing.T) {
	o := testOptions()
	o.Public = true
	if got := RestartCommand(o); got != "omniglass lab run --scenario empty --public --keep" {
		t.Errorf("the empty install's public restart = %q", got)
	}
	o = scaleOptions()
	o.Public, o.PublicKeep, o.Ephemeral = true, true, false
	if got := RestartCommand(o); !strings.HasSuffix(got, " --public --keep") || strings.Count(got, "--keep") != 1 {
		t.Errorf("a kept public scale lab's restart = %q, want it to end --public --keep, once", got)
	}
}
