// Package config reads the single binary's runtime configuration from the
// environment. Every environment variable the binary reads is declared in the
// Registry here and read through Get (an unregistered read panics), so the
// rest of the code takes a typed Config and stays testable, and the generated
// env-var reference can never omit a variable.
//
// Configuration is intentionally minimal for the walking skeleton: the
// database DSN and the HTTP listen address. Later slices add their own keys
// through this same package so there remains exactly one config seam.
package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

// Defaults applied when the corresponding env var is unset or empty.
const (
	// DefaultEmbeddedPort is the loopback port the Postgres Omniglass brings with
	// it listens on. It is fixed so a tool can be pointed at it, and is not
	// 5432, which a Postgres already on the machine would hold. Override with
	// OMNIGLASS_EMBEDDED_PORT.
	DefaultEmbeddedPort = 15432
	// DefaultAddr is the HTTP API listen address. Override with OMNIGLASS_ADDR;
	// port 0 asks the kernel for a free port, which the ready file reports.
	DefaultAddr = ":8080"
	// DefaultNatsAddr is the embedded NATS listen address (host:port). Override
	// with OMNIGLASS_NATS_ADDR; port 0 asks for a free port, as for the API.
	// Bound to loopback by default: an outpost reaches it through the same host
	// the API is on.
	DefaultNatsAddr = "127.0.0.1:4222"
	// DefaultServerName is the server's identity on a host with no hostname.
	DefaultServerName = "omniglass-server"
	// DefaultDataDir holds local server state that is not in Postgres, notably
	// the fallback encryption key when no KEK is provided. Override with
	// OMNIGLASS_DATA_DIR; a real deployment sets OMNIGLASS_ENCRYPTION_KEY_FILE
	// and never touches this. With no database configured the default is the
	// user's data folder instead (userDataDir).
	DefaultDataDir = ".omniglass"
	// DefaultSettingsFile is empty: most deployments have no operator settings
	// file, so the settings engine's base layer is just the embedded code
	// defaults. Point OMNIGLASS_SETTINGS_FILE at a JSON or YAML file to add the
	// file layer between code defaults and the DB override.
	DefaultSettingsFile = ""
)

// Config is the resolved runtime configuration for one process.
type Config struct {
	// DSN is the Postgres connection string the Storage Gateway dials. Empty
	// means none is configured, and the program starts the Postgres it brings
	// with it (internal/embeddedpg).
	DSN string
	// EmbeddedDataDir is the folder that Postgres and its data live in, used
	// only while DSN is empty. Set OMNIGLASS_EMBEDDED_DATA_DIR.
	EmbeddedDataDir string
	// EmbeddedPort is the raw OMNIGLASS_EMBEDDED_PORT: the program parses it
	// when it starts that Postgres, so a bad value fails there, not this Load.
	EmbeddedPort string
	// Addr is the host:port the HTTP API listens on.
	Addr string
	// SecureCookies marks the session cookie Secure (https only). Set
	// OMNIGLASS_SECURE_COOKIES=true behind TLS; off by default for local http dev.
	SecureCookies bool
	// TrustedProxies is the raw OMNIGLASS_TRUSTED_PROXIES list: the peers a
	// forwarded header is believed from (#1185). The server parses it at boot
	// (clientaddr.Parse), so a bad entry fails the boot, not this Load.
	TrustedProxies string
	// NatsAddr is the host:port the embedded NATS server binds.
	NatsAddr string
	// NatsStoreDir is the JetStream store directory.
	NatsStoreDir string
	// NatsURL is the address the outpost-claim reply advertises to outposts. Empty
	// means the URL of the address the bus bound (loopback when it bound a
	// wildcard host), so a bus asked for port 0 advertises the port it got.
	// Set OMNIGLASS_NATS_URL when the outpost reaches the bus at another address.
	NatsURL string
	// DataDir is the directory for local, non-Postgres server state (the fallback
	// encryption key). Override with OMNIGLASS_DATA_DIR.
	DataDir string
	// SettingsFile is the path to an optional operator settings file, the middle
	// layer of the settings engine (between embedded code defaults and the DB
	// override). Empty means no file layer. Set OMNIGLASS_SETTINGS_FILE.
	SettingsFile string
	// ReadyFile is where the server writes the addresses it bound once it
	// serves, for a supervisor or a test that asked for port 0. Empty means no
	// file. Set OMNIGLASS_READY_FILE.
	ReadyFile string
	// ServerName is the server's identity: the name its own platform
	// component is ensured under at boot (#1627), so each server of several
	// on one database reports its request and query timing as itself.
	// Defaults to the hostname. Set OMNIGLASS_SERVER_NAME. It is also the bus
	// node's name in a cluster (#3267), so it must be stable and unique.
	ServerName string
	// ClosedLoop is the raw closed-loop settings (#1647): the ring's bracket
	// and the outpost cadence the server assumes. The server parses them at boot
	// (closedloop.ParseSettings), so a bad value fails the boot, not this Load.
	ClosedLoopBracket, ClosedLoopHeartbeat, ClosedLoopProbeEvery string
	// IngestPartitions is the raw value of OMNIGLASS_INGEST_PARTITIONS, which
	// sized the ingest lanes until #3302. It is deprecated and ignored: the
	// server only warns that it is set, and does not parse it.
	IngestPartitions string
	// The bus cluster (#3267), all raw: the server parses them at boot
	// (busClusterFromConfig), so a bad value fails the boot, not this Load.
	// BusClusterAddr is the route listen address, empty for a single bus node;
	// BusRoutes the other nodes' route addresses or one seed; BusClusterAdvertise
	// and BusClientAdvertise the addresses this node gives peers and clients;
	// BusClusterName the
	// cluster's name. BusClusterSecret is the shared route secret: never log it.
	BusClusterAddr, BusRoutes, BusClusterAdvertise, BusClientAdvertise string
	BusClusterName, BusClusterSecret                                   string
	// OmnibotReplay is the path of a recorded model the server's omnibot
	// plays (#2121): a demo or a test, never a live model. Empty means the
	// server has no model and a run is refused. Set OMNIGLASS_OMNIBOT_REPLAY.
	OmnibotReplay string
}

// Load resolves the configuration from the environment, applying defaults for
// any unset key. It never fails: a genuinely bad DSN surfaces later as a
// connection error, not a config error.
//
// DSN precedence is OMNIGLASS_DSN, then the conventional DATABASE_URL.
// OMNIGLASS_DSN wins so an operator can pin the binary's database
// independently of any DATABASE_URL the surrounding platform sets. With
// neither, the program brings its own database, so what it keeps has to be in
// one place whatever folder it is started from: the data folder's default is
// then the user's own, and the encryption key stays with the secrets it seals.
func Load() Config {
	dsn := firstNonEmpty(Get("OMNIGLASS_DSN"), Get("DATABASE_URL"))
	dataDir := Get("OMNIGLASS_DATA_DIR")
	if dataDir == "" && dsn == "" {
		home, _ := os.UserHomeDir()
		local := ""
		if runtime.GOOS == "windows" {
			local, _ = os.UserCacheDir() // %LocalAppData%
		}
		dataDir = userDataDir(runtime.GOOS, home, local)
	}
	dataDir = firstNonEmpty(dataDir, DefaultDataDir)
	return Config{
		DSN:             dsn,
		EmbeddedDataDir: firstNonEmpty(Get("OMNIGLASS_EMBEDDED_DATA_DIR"), filepath.Join(dataDir, "postgres")),
		EmbeddedPort:    firstNonEmpty(Get("OMNIGLASS_EMBEDDED_PORT"), strconv.Itoa(DefaultEmbeddedPort)),

		Addr:           firstNonEmpty(Get("OMNIGLASS_ADDR"), DefaultAddr),
		SecureCookies:  Get("OMNIGLASS_SECURE_COOKIES") == "true",
		TrustedProxies: Get("OMNIGLASS_TRUSTED_PROXIES"),
		NatsAddr:       firstNonEmpty(Get("OMNIGLASS_NATS_ADDR"), DefaultNatsAddr),
		NatsStoreDir:   firstNonEmpty(Get("OMNIGLASS_NATS_STORE_DIR"), filepath.Join(os.TempDir(), "omniglass-nats")),
		NatsURL:        Get("OMNIGLASS_NATS_URL"),
		DataDir:        dataDir,
		SettingsFile:   firstNonEmpty(Get("OMNIGLASS_SETTINGS_FILE"), DefaultSettingsFile),
		ReadyFile:      Get("OMNIGLASS_READY_FILE"),
		ServerName:     firstNonEmpty(Get("OMNIGLASS_SERVER_NAME"), hostname()),

		ClosedLoopBracket:    Get("OMNIGLASS_CLOSED_LOOP_BRACKET"),
		ClosedLoopHeartbeat:  Get("OMNIGLASS_CLOSED_LOOP_HEARTBEAT"),
		ClosedLoopProbeEvery: Get("OMNIGLASS_CLOSED_LOOP_PROBE_EVERY"),

		IngestPartitions: Get("OMNIGLASS_INGEST_PARTITIONS"),

		BusClusterAddr:      Get("OMNIGLASS_BUS_CLUSTER_ADDR"),
		BusRoutes:           Get("OMNIGLASS_BUS_ROUTES"),
		BusClusterAdvertise: Get("OMNIGLASS_BUS_CLUSTER_ADVERTISE"),
		BusClientAdvertise:  Get("OMNIGLASS_BUS_CLIENT_ADVERTISE"),
		BusClusterName:      Get("OMNIGLASS_BUS_CLUSTER_NAME"),
		BusClusterSecret:    Get("OMNIGLASS_BUS_CLUSTER_SECRET"),

		OmnibotReplay: Get("OMNIGLASS_OMNIBOT_REPLAY"),
	}
}

// hostname is the host's name, or DefaultServerName when it has none.
func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return DefaultServerName
	}
	return h
}

// userDataDir is where a system keeps one user's application data, plus
// omniglass: %LocalAppData% on Windows, Application Support on macOS, and
// ~/.local/share elsewhere. It is empty when the system does not say where the
// user's home is.
func userDataDir(goos, home, localAppData string) string {
	switch {
	case goos == "windows" && localAppData != "":
		return filepath.Join(localAppData, "omniglass")
	case goos == "darwin" && home != "":
		return filepath.Join(home, "Library", "Application Support", "omniglass")
	case goos != "windows" && home != "":
		return filepath.Join(home, ".local", "share", "omniglass")
	}
	return ""
}

// firstNonEmpty returns the first non-empty string, or "" if all are empty.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
