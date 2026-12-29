package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testOwnerPassword = "quiet-harbor-lantern-42"

// The owner's password (#4375) reaches the seed alone, and only as a hash in
// its environment: no container's command line, environment or labels carry
// the password.
func TestThePlanHandsTheSeedOnlyAHashOfTheOwnersPassword(t *testing.T) {
	for name, o := range map[string]Options{"seeded": testOptions(), "scale": scaleOptions()} {
		o.OwnerPassword, o.OwnerPasswordHash = testOwnerPassword, "a-hash"
		s, err := Plan(o)
		if err != nil {
			t.Fatal(err)
		}
		for _, svc := range s.Services() {
			if b, _ := json.Marshal(svc); strings.Contains(string(b), testOwnerPassword) {
				t.Errorf("%s: the %s container carries the password: %s", name, svc.Name, b)
			}
			if got, want := slices.Contains(svc.Env, OwnerPasswordHashEnv+"=a-hash"), svc.Name == "seed"; got != want {
				t.Errorf("%s: the %s container has the hash: %v, want %v", name, svc.Name, got, want)
			}
		}
		o.OwnerPassword, o.OwnerPasswordHash = "", ""
		if s, err = Plan(o); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(s.Seed.Env, " "), OwnerPasswordHashEnv) {
			t.Errorf("%s: a lab with no password set hands its seed one", name)
		}
	}
}

// A lab given the owner's password (#4375) proves sign-in with it, and says so
// without showing it, in its output and its ready file alike.
func TestRunProvesTheOwnersPasswordAndNeverShowsIt(t *testing.T) {
	inner := fakeServer(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			var in struct{ Username, Password string }
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &in)
			if in.Username != LoginUser || in.Password != testOwnerPassword {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		if r.URL.Path == "/api/v1/auth/me/tokens" {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"token":"ogp_minted"}`)
			return
		}
		inner.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	file := filepath.Join(t.TempDir(), "lab.env")
	cfg := testConfig()
	cfg.OwnerPassword, cfg.OwnerPasswordHash, cfg.Listen = testOwnerPassword, "a-hash", "0.0.0.0"
	cfg.Hold, cfg.ReadyFile = true, file
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var out syncBuffer
	go func() {
		_, err := testRunner(newFakeEngine(strings.TrimPrefix(srv.URL, "http://")), &out).Run(ctx, cfg)
		done <- err
	}()
	eventually(t, "the ready file", func() bool { _, err := os.Stat(file); return err == nil })
	ready, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(string(ready), "LAB_USER='dev'\nLAB_PASSWORD=''\n") {
		t.Errorf("the ready file: %s\nwant the owner's name and no password", ready)
	}
	all := out.String() + string(ready)
	for _, never := range []string{testOwnerPassword, "a-hash", "dev / dev", "password dev", "well-known login."} {
		if strings.Contains(all, never) {
			t.Errorf("the lab shows %q:\n%s", never, all)
		}
	}
	for _, want := range []string{"user dev, with the password in " + OwnerPasswordEnv, "Keep " + OwnerPasswordEnv + " set"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the output lacks %q:\n%s", want, out.String())
		}
	}
}

// A lab published beyond loopback with no password set warns loudly and says
// how to set one (#4375).
func TestRunWarnsLoudlyWhenTheWellKnownLoginIsPublished(t *testing.T) {
	srv := fakeServer(t)
	cfg := testConfig()
	cfg.Listen = "0.0.0.0"
	cfg.Hold = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var out syncBuffer
	go func() {
		_, err := testRunner(newFakeEngine(strings.TrimPrefix(srv.URL, "http://")), &out).Run(ctx, cfg)
		done <- err
	}()
	eventually(t, "the lab to be ready", func() bool { return strings.Contains(out.String(), "is published on") })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("WARNING: the console is published on %s", cfg.Listen); !strings.Contains(out.String(), want) || !strings.Contains(out.String(), OwnerPasswordEnv) {
		t.Errorf("the output lacks %q or how to set a password:\n%s", want, out.String())
	}
}
