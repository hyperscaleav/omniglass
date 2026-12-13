package evalbench

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/hyperscaleav/omniglass/internal/containerowner"
)

// PostgresImage is the repo's Postgres major, as the lab and the test harness
// run it.
const PostgresImage = "postgres:18"

// database is the Postgres a run measures: a throwaway container, or the
// primary the VM run names by DSN.
type database struct {
	dsn       string
	container *tcpostgres.PostgresContainer
}

// startContainer runs a throwaway Postgres 18 on a random port, fsync on (a
// commit's cost is the point), and returns its DSN, by the container's own
// address where the host can reach it (no userland port proxy in the path).
func startContainer(ctx context.Context) (*database, error) {
	c, err := tcpostgres.Run(ctx, PostgresImage,
		tcpostgres.WithDatabase("evalbench"),
		tcpostgres.WithUsername("evalbench"),
		tcpostgres.WithPassword("evalbench"),
		testcontainers.WithCmd("postgres", "-c", "fsync=on", "-c", "max_connections=200"),
		containerowner.WithOwner(),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(2*time.Minute)),
	)
	if err != nil {
		_ = testcontainers.TerminateContainer(c)
		return nil, fmt.Errorf("evalbench: start %s: %w", PostgresImage, err)
	}
	db := &database{container: c}
	db.dsn, err = c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		db.stop()
		return nil, err
	}
	if ip, err := c.ContainerIP(ctx); err == nil && ip != "" {
		if d, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "5432"), time.Second); err == nil {
			_ = d.Close()
			db.dsn = fmt.Sprintf("postgres://evalbench:evalbench@%s/evalbench?sslmode=disable", net.JoinHostPort(ip, "5432"))
		}
	}
	return db, nil
}

// hostPID is the postmaster's pid as this host sees it, 0 when unknown.
func (d *database) hostPID(ctx context.Context) int {
	if d.container == nil {
		return 0
	}
	in, err := d.container.Inspect(ctx)
	if err != nil || in.State == nil {
		return 0
	}
	return in.State.Pid
}

func (d *database) stop() {
	if d.container != nil {
		_ = testcontainers.TerminateContainer(d.container)
	}
}

// serverFacts reads the server's version and the settings a commit's cost
// depends on.
func serverFacts(ctx context.Context, conn *pgx.Conn) (string, map[string]string, error) {
	var ver string
	if err := conn.QueryRow(ctx, "show server_version").Scan(&ver); err != nil {
		return "", nil, err
	}
	out := map[string]string{}
	for _, name := range []string{"synchronous_commit", "synchronous_standby_names", "fsync", "wal_sync_method", "full_page_writes", "shared_buffers", "max_connections"} {
		var v string
		if err := conn.QueryRow(ctx, "select current_setting($1)", name).Scan(&v); err != nil {
			return "", nil, err
		}
		out[name] = v
	}
	return ver, out, nil
}

// walPosition is the server's WAL insert position in bytes.
func walPosition(ctx context.Context, conn *pgx.Conn) (int64, error) {
	var n int64
	err := conn.QueryRow(ctx, "select pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '0/0')::bigint").Scan(&n)
	return n, err
}
