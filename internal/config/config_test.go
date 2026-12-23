package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("OMNIGLASS_DSN", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("OMNIGLASS_ADDR", "")

	got := Load()
	if got.DSN != "" {
		t.Errorf("DSN = %q, want none, so the program brings its own database", got.DSN)
	}
	if got.Addr != DefaultAddr {
		t.Errorf("Addr = %q, want default %q", got.Addr, DefaultAddr)
	}
}

func TestLoadOmniglassDSNWinsOverDatabaseURL(t *testing.T) {
	t.Setenv("OMNIGLASS_DSN", "postgres://a/og")
	t.Setenv("DATABASE_URL", "postgres://b/other")

	if got := Load().DSN; got != "postgres://a/og" {
		t.Errorf("DSN = %q, want OMNIGLASS_DSN to win", got)
	}
}

func TestLoadFallsBackToDatabaseURL(t *testing.T) {
	t.Setenv("OMNIGLASS_DSN", "")
	t.Setenv("DATABASE_URL", "postgres://b/other")

	if got := Load().DSN; got != "postgres://b/other" {
		t.Errorf("DSN = %q, want DATABASE_URL fallback", got)
	}
}

// With no database configured everything the program keeps is under the user's
// data folder, so a start from another folder finds the same database and the
// same encryption key. With one configured nothing moves.
func TestLoadDataDirFollowsTheDatabase(t *testing.T) {
	t.Setenv("HOME", "/home/ana")
	for _, key := range []string{"DATABASE_URL", "OMNIGLASS_DATA_DIR", "OMNIGLASS_EMBEDDED_DATA_DIR", "OMNIGLASS_EMBEDDED_PORT"} {
		t.Setenv(key, "")
	}
	t.Setenv("OMNIGLASS_DSN", "postgres://a/og")
	if got := Load().DataDir; got != DefaultDataDir {
		t.Errorf("DataDir with a DSN = %q, want %q", got, DefaultDataDir)
	}

	t.Setenv("OMNIGLASS_DSN", "")
	home := userDataDir(runtime.GOOS, "/home/ana", "")
	if got := Load(); got.DataDir != home || got.EmbeddedDataDir != filepath.Join(home, "postgres") || got.EmbeddedPort != "15432" {
		t.Errorf("no DSN: data %q, postgres %q, port %q", got.DataDir, got.EmbeddedDataDir, got.EmbeddedPort)
	}

	t.Setenv("OMNIGLASS_DATA_DIR", "/srv/og")
	if got := Load(); got.DataDir != "/srv/og" || got.EmbeddedDataDir != filepath.Join("/srv/og", "postgres") {
		t.Errorf("OMNIGLASS_DATA_DIR: data %q, postgres %q", got.DataDir, got.EmbeddedDataDir)
	}
	t.Setenv("OMNIGLASS_EMBEDDED_DATA_DIR", "/srv/pg")
	if got := Load().EmbeddedDataDir; got != "/srv/pg" {
		t.Errorf("OMNIGLASS_EMBEDDED_DATA_DIR: postgres %q", got)
	}
}

func TestUserDataDir(t *testing.T) {
	for _, tc := range []struct{ goos, home, local, want string }{
		{"linux", "/home/ana", "", "/home/ana/.local/share/omniglass"},
		{"darwin", "/Users/ana", "", "/Users/ana/Library/Application Support/omniglass"},
		{"windows", "/Users/ana", "/local", "/local/omniglass"},
		{"linux", "", "", ""},
		{"windows", "/Users/ana", "", ""},
	} {
		if got := filepath.ToSlash(userDataDir(tc.goos, tc.home, tc.local)); got != tc.want {
			t.Errorf("userDataDir(%q, %q, %q) = %q, want %q", tc.goos, tc.home, tc.local, got, tc.want)
		}
	}
}

func TestLoadAddrOverride(t *testing.T) {
	t.Setenv("OMNIGLASS_ADDR", ":9999")

	if got := Load().Addr; got != ":9999" {
		t.Errorf("Addr = %q, want :9999", got)
	}
}

// An unset bus URL stays empty, so the server advertises the address its bus
// bound rather than a fixed port it may not hold.
func TestLoadLeavesAnUnsetBusURLToTheServer(t *testing.T) {
	t.Setenv("OMNIGLASS_NATS_URL", "")
	if got := Load().NatsURL; got != "" {
		t.Errorf("NatsURL = %q, want empty for the server to derive", got)
	}
	t.Setenv("OMNIGLASS_NATS_URL", "nats://bus.example:4222")
	if got := Load().NatsURL; got != "nats://bus.example:4222" {
		t.Errorf("NatsURL = %q, want the configured URL", got)
	}
}

func TestLoadReadyFile(t *testing.T) {
	t.Setenv("OMNIGLASS_READY_FILE", "/run/omniglass/ready.json")
	if got := Load().ReadyFile; got != "/run/omniglass/ready.json" {
		t.Errorf("ReadyFile = %q, want the configured path", got)
	}
}

// A server's omnibot plays a recording only when one is named (#2121):
// unset, it has no model and a run is refused.
func TestLoadOmnibotReplay(t *testing.T) {
	if got := Load().OmnibotReplay; got != "" {
		t.Errorf("OmnibotReplay = %q unset, want empty", got)
	}
	t.Setenv("OMNIGLASS_OMNIBOT_REPLAY", "/srv/omnibot/demo.yaml")
	if got := Load().OmnibotReplay; got != "/srv/omnibot/demo.yaml" {
		t.Errorf("OmnibotReplay = %q, want the configured path", got)
	}
}

// A server is named for its host unless OMNIGLASS_SERVER_NAME says otherwise:
// the name its own platform component carries, so two servers on one
// database are two components (#1627).
func TestLoadServerName(t *testing.T) {
	t.Setenv("OMNIGLASS_SERVER_NAME", "")
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = DefaultServerName
	}
	if got := Load().ServerName; got != host {
		t.Errorf("ServerName = %q, want the hostname %q", got, host)
	}
	t.Setenv("OMNIGLASS_SERVER_NAME", "api-east-1")
	if got := Load().ServerName; got != "api-east-1" {
		t.Errorf("ServerName = %q, want the configured name", got)
	}
}
