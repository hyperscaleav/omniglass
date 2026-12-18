package storage

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A record is one thing a service reports on: a key, which is a registered
// property type every driver reporting it shares, and a value, the service's
// own id for it. An observation relationship names the record it places.

var (
	// ErrRecordKeyUnregistered is a record's key that is no registered
	// property type.
	ErrRecordKeyUnregistered = errors.New("storage: the record's key is not a registered property type")
	// ErrRecordKeyNotInEffect is a record's key given by the uuid of a property
	// type its own name does not reach: another of that name is used instead.
	ErrRecordKeyNotInEffect = errors.New("storage: the record's key is not the property type its name reaches")
	// ErrRecordValue is a record's value outside 1 to 256 characters.
	ErrRecordValue = errors.New("storage: a record's value is 1 to 256 characters")
)

// RecordValueMax is the longest record value a relationship holds, in
// characters; the table's CHECK holds the same bound.
const RecordValueMax = 256

func validRecordValue(value string) error {
	if n := utf8.RuneCountInString(value); n < 1 || n > RecordValueMax {
		return ErrRecordValue
	}
	return nil
}

// recordKeyID resolves a record's key to its registered property type's id. A
// service reports a key by its name, so a uuid is taken only when the name
// reaches that row: two rows of one name would let one record have two
// subjects.
func recordKeyID(ctx context.Context, q txQuerier, key string) (string, error) {
	var id string
	var inEffect bool
	err := q.QueryRow(ctx, `select id, exists (select 1 from property_type_in_effect() e where e.id = property_type.id)
		from `+refRows("property_type", key)+` property_type where `+catalogRefCol(key)+` = $1`, key).Scan(&id, &inEffect)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrRecordKeyUnregistered
	}
	if err != nil {
		return "", fmt.Errorf("storage: resolve the record's key: %w", err)
	}
	if !inEffect {
		return "", ErrRecordKeyNotInEffect
	}
	return id, nil
}

// recordLockKey is the advisory lock every write that places one record
// takes, so two writes racing on one record run one after the other.
func recordLockKey(upstreamID, keyID, value string) string {
	return "record/" + upstreamID + "/" + keyID + "/" + value
}

// recordKeyInUse counts the observation and management relationships whose
// record has this key, for a property type delete to refuse with (nil when
// none do).
func recordKeyInUse(ctx context.Context, q txQuerier, key string) error {
	var n int
	if err := q.QueryRow(ctx, `with k as (select id from property_type_in_effect() pt where pt.name = $1)
		select (select count(*) from observation_relationship r where r.key_id in (select id from k))
			+ (select count(*) from management_relationship r where r.key_id in (select id from k))`, key).Scan(&n); err != nil {
		return fmt.Errorf("storage: count the relationships on %q: %w", key, err)
	}
	if n > 0 {
		return &RecordKeyInUseError{Key: key, Relationships: n}
	}
	return nil
}

// isRecordKeyFK reports whether err is the record key's foreign key refusing
// a property type delete.
func isRecordKeyFK(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) &&
		(pgErr.ConstraintName == "observation_relationship_key_id_fkey" || pgErr.ConstraintName == "management_relationship_key_id_fkey")
}

// RecordKeyInUseError is a delete of a property type that relationships still
// use as their record's key. It counts them rather than
// naming their services: the catalog delete carries no component scope to say
// which services the caller may read. An ended relationship counts too: its
// history names the key.
type RecordKeyInUseError struct {
	Key           string
	Relationships int
}

func (e *RecordKeyInUseError) Error() string {
	return fmt.Sprintf("%d relationship(s), live or ended, use %q as their record's key; end and purge them before deleting it", e.Relationships, e.Key)
}
