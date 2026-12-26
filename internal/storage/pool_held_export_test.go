package storage

import "github.com/jackc/pgx/v5/pgxpool"

// PoolOf is the gateway's pool, so a test can take and give back a connection
// by every way pgx offers and read what the hold tally booked.
func PoolOf(p *PG) *pgxpool.Pool { return p.pool }
