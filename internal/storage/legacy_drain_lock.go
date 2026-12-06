package storage

import (
	"context"
	"fmt"
)

// legacyTelemetryDrainLockKey names the advisory lock the boot's drain of an
// upgraded install's OG_TELEMETRY stream takes (#3300).
const legacyTelemetryDrainLockKey = "omniglass.legacy_telemetry_drain"

// WithLegacyTelemetryDrainLock runs fn holding the lock that lets one bus
// member at a time drain the telemetry stream an older release left behind:
// a member that boots while another drains waits here, and finds the stream
// gone when it gets the lock. It is a session advisory lock on a connection of
// its own, released when fn returns (or the connection drops).
func (p *PG) WithLegacyTelemetryDrainLock(ctx context.Context, fn func() error) error {
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("storage: acquire legacy telemetry drain lock: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `select pg_advisory_lock(hashtext($1))`, legacyTelemetryDrainLockKey); err != nil {
		return fmt.Errorf("storage: take legacy telemetry drain lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), `select pg_advisory_unlock(hashtext($1))`, legacyTelemetryDrainLockKey)
	}()
	return fn()
}
