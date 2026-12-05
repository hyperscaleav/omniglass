package statebench

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// PostgresImage is the repo's Postgres major, as the lab and the test harness run it.
const PostgresImage = "postgres:18"

type pgHome struct {
	c    *tcpostgres.PostgresContainer
	conn *pgx.Conn
}

// startPostgres runs a throwaway Postgres 18 on a random port, with the
// image's default settings and fsync on, and connects to it by the container's own address
// where the host can reach it (no userland port proxy in the path).
func startPostgres(ctx context.Context) (*pgHome, string, error) {
	c, err := tcpostgres.Run(ctx, PostgresImage,
		tcpostgres.WithDatabase("bench"),
		tcpostgres.WithUsername("bench"),
		tcpostgres.WithPassword("bench"),
		// The postgres module turns fsync off by default; a commit's cost is
		// the point, so run the server as an install does.
		testcontainers.WithCmd("postgres", "-c", "fsync=on"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(2*time.Minute)),
	)
	if err != nil {
		return nil, "", fmt.Errorf("start %s: %w", PostgresImage, err)
	}
	h := &pgHome{c: c}
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		h.stop()
		return nil, "", err
	}
	if ip, err := c.ContainerIP(ctx); err == nil && ip != "" {
		if d, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "5432"), time.Second); err == nil {
			_ = d.Close()
			dsn = fmt.Sprintf("postgres://bench:bench@%s/bench?sslmode=disable", net.JoinHostPort(ip, "5432"))
		}
	}
	h.conn, err = pgx.Connect(ctx, dsn)
	if err != nil {
		h.stop()
		return nil, "", err
	}
	var ver string
	if err := h.conn.QueryRow(ctx, "show server_version").Scan(&ver); err != nil {
		h.stop()
		return nil, "", err
	}
	return h, ver, nil
}

// durabilitySettings reads the settings a commit's cost depends on.
func (h *pgHome) durabilitySettings(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	for _, name := range []string{"synchronous_commit", "fsync", "wal_sync_method", "full_page_writes", "shared_buffers"} {
		var v string
		if err := h.conn.QueryRow(ctx, "select current_setting($1)", name).Scan(&v); err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

func (h *pgHome) stop() {
	if h.conn != nil {
		_ = h.conn.Close(context.Background())
	}
	_ = testcontainers.TerminateContainer(h.c)
}

// walPosition is the server's WAL insert position in bytes; the bench is the
// only writer, so its delta is the WAL the timed writes made.
func (h *pgHome) walPosition(ctx context.Context) counter {
	return func() (int64, error) {
		var n int64
		err := h.conn.QueryRow(ctx, "select pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '0/0')::bigint").Scan(&n)
		return n, err
	}
}

// run measures upsert, batched upsert and point read at one value size over a
// table of keys rows, all present before the timed run so an upsert updates.
func (h *pgHome) run(ctx context.Context, s Settings, size int) ([]Result, error) {
	table := fmt.Sprintf("state_bench_%d", size)
	for _, q := range []string{
		"drop table if exists " + table,
		"create table " + table + " (k text primary key, v bytea not null)",
		fmt.Sprintf("insert into %s select 'k' || lpad(g::text, 6, '0'), $1::bytea from generate_series(0, %d) g", table, s.Keys-1),
		"vacuum analyze " + table,
		"checkpoint",
	} {
		args := []any{}
		if q[0] == 'i' {
			args = append(args, value(size, 0))
		}
		if _, err := h.conn.Exec(ctx, q, args...); err != nil {
			return nil, fmt.Errorf("postgres setup %q: %w", q, err)
		}
	}
	upsert := "insert into " + table + " (k, v) values ($1, $2) on conflict (k) do update set v = excluded.v"
	batch := "insert into " + table + " (k, v) select * from unnest($1::text[], $2::bytea[]) on conflict (k) do update set v = excluded.v"
	get := "select v from " + table + " where k = $1"
	wal := h.walPosition(ctx)

	var out []Result
	r, err := timed(HomePostgres, OpUpsert, size, 1, s.Warmup, s.Iterations, wal, "wal", func(i int) error {
		_, err := h.conn.Exec(ctx, upsert, key(i, s.Keys), value(size, i))
		return err
	})
	if err != nil {
		return nil, err
	}
	out = append(out, r)

	calls := max(10, s.Iterations/10)
	keys := make([]string, s.Batch)
	vals := make([][]byte, s.Batch)
	r, err = timed(HomePostgres, OpUpsertBatch, size, s.Batch, max(1, s.Warmup/s.Batch), calls, wal, "wal", func(i int) error {
		for j := range keys {
			keys[j] = key(i*s.Batch+j, s.Keys)
			vals[j] = value(size, i*s.Batch+j)
		}
		_, err := h.conn.Exec(ctx, batch, keys, vals)
		return err
	})
	if err != nil {
		return nil, err
	}
	out = append(out, r)

	var v []byte
	r, err = timed(HomePostgres, OpGet, size, 1, s.Warmup, s.Iterations, nil, "", func(i int) error {
		return h.conn.QueryRow(ctx, get, key(i*7919, s.Keys)).Scan(&v)
	})
	if err != nil {
		return nil, err
	}
	return append(out, r), nil
}
