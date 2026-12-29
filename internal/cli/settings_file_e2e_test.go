package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// buildBinary builds the real omniglass binary.
func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "omniglass")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/omniglass").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// serverCmd is `omniglass server` with a settings file holding body.
func serverCmd(ctx context.Context, t *testing.T, bin, dsn, addr, body string) (*exec.Cmd, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, bin, "server")
	cmd.Dir = dir // no .env of the repo's
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir,
		"OMNIGLASS_DSN=" + dsn, "OMNIGLASS_ADDR=" + addr,
		"OMNIGLASS_NATS_ADDR=127.0.0.1:0", "OMNIGLASS_NATS_STORE_DIR=" + filepath.Join(dir, "nats"),
		"OMNIGLASS_DATA_DIR=" + filepath.Join(dir, "data"), "OMNIGLASS_SETTINGS_FILE=" + path,
	}
	return cmd, path
}

// A server with a bad settings file stops before it touches the database (the
// DSN here answers nothing) and names every bad value (#4193).
func TestServerBinaryRefusesABadSettingsFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd, path := serverCmd(ctx, t, buildBinary(t), "postgres://nobody@127.0.0.1:1/none", "127.0.0.1:0",
		"retention: {metric_days: -5}\ncollection: {report_seconds: banana}\nui: {theme: purple}\n")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("the server exited 0:\n%s", out)
	}
	for _, want := range []string{
		path + ": retention.metric_days: ", path + ": collection.report_seconds: ", path + ": ui.theme: ",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestServerBinaryStartsWithAGoodSettingsFile(t *testing.T) {
	bin := buildBinary(t)
	dsn := migratedDSN(t, bin)
	// A role this install holds that no release ships counts too.
	gw, err := storage.NewPG(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()
	if err := gw.EnsureRole(t.Context(), "", storage.Role{Name: "night-shift"}); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "ready.json")
	ctx, cancel := context.WithCancel(t.Context())
	cmd, _ := serverCmd(ctx, t, bin, dsn, "127.0.0.1:0", "retention: {metric_days: 30}\nui: {theme: omniglass-light}\n"+
		"agent: {tools: {list-roles: never}, roles: {viewer: {write: never}, night-shift: {write: ask}}}\n")
	cmd.Env = append(cmd.Env, "OMNIGLASS_READY_FILE="+ready)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	stopped := false
	defer func() {
		cancel()
		if !stopped {
			<-exited
		}
	}()

	deadline := time.After(90 * time.Second)
	for {
		// The server writes the ready file, with the port it bound, once it
		// is listening.
		var report struct {
			Addr string `json:"addr"`
		}
		if b, err := os.ReadFile(ready); err == nil && json.Unmarshal(b, &report) == nil {
			resp, err := http.Get("http://" + report.Addr + "/api/v1/auth/status")
			if err != nil {
				t.Fatalf("the server said it was ready and did not answer: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("auth status = %d", resp.StatusCode)
			}
			return
		}
		select {
		case err := <-exited:
			stopped = true
			t.Fatalf("the server exited: %v\n%s", err, out.String())
		case <-deadline:
			cancel()
			<-exited
			stopped = true
			t.Fatalf("the server did not answer:\n%s", out.String())
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// migratedDSN is a fresh database the built binary has migrated.
func migratedDSN(t *testing.T, bin string) string {
	t.Helper()
	dsn := storagetest.NewDSN(t)
	migrate := exec.Command(bin, "migrate")
	migrate.Env = []string{"OMNIGLASS_DSN=" + dsn}
	migrate.Dir = t.TempDir()
	if out, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("migrate: %v\n%s", err, out)
	}
	return dsn
}

// A role or tool the install does not have stops the server, which names every
// one with its line, as the console refuses the same names on a save (#4200).
func TestServerBinaryRefusesUnknownAgentNames(t *testing.T) {
	bin := buildBinary(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd, path := serverCmd(ctx, t, bin, migratedDSN(t, bin), "127.0.0.1:0", `agent:
  tools:
    no-such-tool: never
    get-auth-me: never
    list-roles: never
  roles:
    viewer: {write: never}
    no-such-role: {write: never}
    nobody: {read: ask}
`)
	out, err := cmd.CombinedOutput()
	if err == nil || ctx.Err() != nil {
		t.Fatalf("the server did not stop on its own:\n%s", out)
	}
	for _, want := range []string{
		path + ": agent.roles: line 8: unknown role no-such-role",
		path + ": agent.roles: line 9: unknown role nobody",
		path + ": agent.tools: line 3: unknown tool no-such-tool",
		path + ": agent.tools: line 4: get-auth-me answers every agent, so it takes no override",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"viewer", "list-roles"} {
		if strings.Contains(string(out), "unknown role "+not) || strings.Contains(string(out), "unknown tool "+not) {
			t.Errorf("output refuses %q, which the install has:\n%s", not, out)
		}
	}
}
