package scripts

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// A checkout can stall, or crawl, with GitHub sending little or nothing (#4095).
// git waits as long as it takes, so the job sat there until its own limit and a
// good pull request read as failed. These two settings make git give up on such
// a transfer, and the checkout step then tries again by itself, three times in
// all. The code is about 500 MB and comes in under half a minute, history and
// all, so a minute under 1 MB a second is never a healthy fetch.
// They sit on the checkout steps alone: a push has no second try.
const (
	lowSpeedLimit = "GIT_HTTP_LOW_SPEED_LIMIT" // bytes a second
	lowSpeedTime  = "GIT_HTTP_LOW_SPEED_TIME"  // seconds under it
)

func TestEveryCheckoutGivesUpOnAStalledFetch(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", ".github", "workflows", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows found: %v", err)
	}
	checked := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Env  map[string]string `yaml:"env"`
			Jobs map[string]struct {
				Env   map[string]string `yaml:"env"`
				Steps []struct {
					Uses string            `yaml:"uses"`
					Env  map[string]string `yaml:"env"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(b, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		name := filepath.Base(f)
		if wf.Env[lowSpeedLimit] != "" {
			t.Errorf("%s sets %s for every git command; a push has no second try, so set it on the checkout steps", name, lowSpeedLimit)
		}
		for job, j := range wf.Jobs {
			if j.Env[lowSpeedLimit] != "" {
				t.Errorf("%s: job %s sets %s for every git command; a push has no second try, so set it on the checkout steps", name, job, lowSpeedLimit)
			}
			for _, st := range j.Steps {
				if !strings.HasPrefix(st.Uses, "actions/checkout@") {
					continue
				}
				checked++
				limit, _ := strconv.Atoi(st.Env[lowSpeedLimit])
				secs, _ := strconv.Atoi(st.Env[lowSpeedTime])
				if limit < 1_000_000 || secs <= 0 || secs > 60 {
					t.Errorf("%s: a checkout in job %s needs env %s: 1000000 (a crawl counts too) and %s: 60 (three tries fit in a job's limit)", name, job, lowSpeedLimit, lowSpeedTime)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no workflow checks out the code: this test looks for the wrong step")
	}
}

// git itself honors the two settings: against a server that answers and then
// sends a trickle, a fetch ends on its own.
func TestGitGivesUpOnAStalledFetch(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		w.WriteHeader(http.StatusOK)
		for {
			w.(http.Flusher).Flush()
			select {
			case <-done:
				return
			case <-time.After(100 * time.Millisecond):
				_, _ = w.Write(make([]byte, 2_000)) // 20 kB a second
			}
		}
	}))
	defer srv.Close()
	defer close(done)

	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "fetch", "--depth=1", srv.URL+"/x.git", "main")
	cmd.Env = append(os.Environ(), lowSpeedLimit+"=1000000", lowSpeedTime+"=2")
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("git was still waiting after 30s: %s", out)
	}
	if err == nil || !strings.Contains(string(out), "too slow") {
		t.Fatalf("git fetch = %v %s, want it to give up as too slow", err, out)
	}
}
