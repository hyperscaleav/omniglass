package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hyperscaleav/omniglass/internal/rules"
)

// A metric or property type with stored values is not deleted (#4550,
// ADR-4550). The database holds that: the keys from the stored values to their
// type refuse a delete. What is here says why in plain words, and handles what
// a key cannot: a metric series with no values left, and an open alarm.

// TypeHeldError is a delete of a type that something kept still needs: its
// stored values, or an open alarm of a rule that reads it. It names the type
// only, since the catalog delete carries no scope to say whose they are.
type TypeHeldError struct {
	Key   string
	Alarm bool
}

func (e *TypeHeldError) Error() string {
	if e.Alarm {
		return fmt.Sprintf("%s can't be deleted: an alarm from a rule that reads it is still open. Try again once that alarm has cleared", e.Key)
	}
	return fmt.Sprintf("%s can't be deleted: it has stored values, and history is always kept", e.Key)
}

// ErrTypeBusy is a metric type delete that gave up waiting for a lock, so the
// values it holds back can land.
var ErrTypeBusy = errors.New("storage: values are being stored right now, try the delete again")

// metricTypeHeldSQL is whether metric type $1 has a value stored in any tier.
var metricTypeHeldSQL = `select exists (select 1 from metric_series s where s.metric_type_id = $1::uuid and (` + metricStoredSQL("s.id") + `
		or exists (select 1 from metric_trend t where t.series_id = s.id)
		or exists (select 1 from metric_declared d where d.series_id = s.id)))
	or exists (select 1 from service_record_field f where f.metric_type_id = $1::uuid)`

// propertyTypeHeldSQL is whether property type $1 has a value stored: its own
// rows, or a record it is the key of that holds anything.
const propertyTypeHeldSQL = `select exists (select 1 from property p where p.property_type_id = $1::uuid)
	or exists (select 1 from property_state_trend t where t.property_type_id = $1::uuid)
	or exists (select 1 from service_record_field f where f.property_type_id = $1::uuid)
	or exists (select 1 from service_record r where r.key_id = $1::uuid and (r.has_values
		or exists (select 1 from service_record_field f where f.service_id = r.service_id and f.key_id = r.key_id and f.value = r.value)))`

// openAlarmReadsSQL is whether an alarm is open whose rule reads key $1 on lane
// $2. Values age out while such an alarm stays open.
const openAlarmReadsSQL = `select exists (select 1 from alarm a join component_event_rule r on r.id = a.raised_by_rule_id
		where a.cleared_at is null and r.sample_key = $1 and r.sample_lane = $2)
	or exists (select 1 from alarm a where a.cleared_at is null
		and exists (select 1 from system_event_rule_read rr where rr.rule_id = a.system_event_rule_id and rr.key = $1))`

// refuseHeldType is a *TypeHeldError when the custom type name of table, a
// lane's catalog, cannot be deleted for what is kept.
func refuseHeldType(ctx context.Context, tx pgx.Tx, lane rules.Lane, table, name, heldSQL string) error {
	var held, alarm bool
	var id string
	if err := tx.QueryRow(ctx, `select id::text from `+refRows(table, name)+` `+table+` where `+catalogRefCol(name)+` = $1`, name).Scan(&id); err != nil {
		// Deleted by another delete since this one began.
		if errors.Is(err, pgx.ErrNoRows) {
			if lane == rules.LaneMetric {
				return ErrMetricTypeNotFound
			}
			return ErrPropertyTypeNotFound
		}
		return fmt.Errorf("storage: resolve %s %q: %w", table, name, err)
	}
	if err := tx.QueryRow(ctx, heldSQL, id).Scan(&held); err != nil {
		return fmt.Errorf("storage: look for stored values of %q: %w", name, err)
	}
	if held {
		return &TypeHeldError{Key: name}
	}
	if err := tx.QueryRow(ctx, openAlarmReadsSQL, name, string(lane)).Scan(&alarm); err != nil {
		return fmt.Errorf("storage: look for open alarms reading %q: %w", name, err)
	}
	if alarm {
		return &TypeHeldError{Key: name, Alarm: true}
	}
	return nil
}

// holdMetricSeries keeps every metric value writer out until tx ends. A sample
// names its series with no foreign key, so a value landing in a series with
// nothing left in it is seen only this way: the lock waits for the writes under
// way, and the next ones wait for the delete. Reads go on. It must be taken
// before tx holds any other lock. No lock tx waits for from here on is waited
// for long, so the writers are not held behind another's.
func holdMetricSeries(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `set local lock_timeout = '5s'; lock table metric_series in share row exclusive mode`)
	if lockTimedOut(err) {
		return ErrTypeBusy
	}
	if err != nil {
		return fmt.Errorf("storage: hold the metric series: %w", err)
	}
	return nil
}

// lockTimedOut is whether err is a lock not got within lock_timeout.
func lockTimedOut(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

// typeValueFK is whether err is one of the keys from stored values to their
// type refusing a delete: a value stored since the look above.
func typeValueFK(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.ConstraintName {
	case "metric_series_metric_type_id_fkey", "service_record_field_metric_type_id_fkey",
		"property_property_type_id_fkey", "property_state_trend_property_type_id_fkey",
		"service_record_field_property_type_id_fkey", "service_record_key_id_fkey":
		return true
	}
	return false
}
