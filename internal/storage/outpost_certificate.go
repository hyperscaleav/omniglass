package storage

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ErrTokenUsed is an enrollment token another key has used already.
var ErrTokenUsed = errors.New("storage: enrollment token already used")

// UseEnrollmentToken makes the key with this hash the outpost's, if the token
// is its current one and no other key has used it (#1250). The same key may use
// it again, so an outpost whose answer was lost asks once more. It returns
// ErrEnrollmentInvalid for a token that is not the outpost's.
func (p *PG) UseEnrollmentToken(ctx context.Context, name, tokenHashHex, keyHashHex string) error {
	key, err := hex.DecodeString(keyHashHex)
	if err != nil || len(key) == 0 {
		return fmt.Errorf("storage: use the enrollment token of %q: bad key hash", name)
	}
	user, err := p.authenticateOutpostCredential(ctx, name, tokenHashHex)
	if err != nil {
		return err
	}
	if user == nil {
		return ErrEnrollmentInvalid
	}
	token, err := hex.DecodeString(tokenHashHex)
	if err != nil {
		return ErrEnrollmentInvalid
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin use enrollment token: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The outpost's row is what a new token (SetEnrollmentToken) and two keys
	// racing for one token are held apart by.
	if err := lockOutpostCredentials(ctx, tx, user.ID); err != nil {
		return err
	}
	var current bool
	if err := tx.QueryRow(ctx,
		`select exists (select 1 from credential where user_id = $1 and kind = 'bearer' and secret_hash = $2)`,
		user.ID, token).Scan(&current); err != nil {
		return fmt.Errorf("storage: read the enrollment token of %q: %w", name, err)
	}
	if !current {
		return ErrEnrollmentInvalid
	}
	var held []byte
	err = tx.QueryRow(ctx, `select secret_hash from credential where user_id = $1 and kind = 'certificate'`, user.ID).Scan(&held)
	switch {
	case err == nil && bytes.Equal(held, key):
		return nil
	case err == nil:
		return ErrTokenUsed
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("storage: read the certificate of %q: %w", name, err)
	}
	if _, err := tx.Exec(ctx,
		`insert into credential (user_id, kind, secret_hash, prefix) values ($1, 'certificate', $2, $3)`,
		user.ID, key, name); err != nil {
		return fmt.Errorf("storage: keep the certificate of %q: %w", name, err)
	}
	// Whoever used the token now holds a standing identity on the bus, so the
	// key it bound goes on record, in the outpost's own name. The key's hash is
	// not a secret: the certificate carries the key itself.
	if err := writeAuditRes(ctx, tx, user.ID, "certify", "outpost", user.ID, nil,
		map[string]string{"name": name, "key_sha256": keyHashHex}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit use enrollment token: %w", err)
	}
	return nil
}

func lockOutpostCredentials(ctx context.Context, tx pgx.Tx, userID string) error {
	if _, err := tx.Exec(ctx, `select 1 from outpost where user_id = $1 for update`, userID); err != nil {
		return fmt.Errorf("storage: lock the outpost: %w", err)
	}
	return nil
}

// OutpostKeyHolds reports whether the key with this hash is the outpost's now:
// not one a later enrollment replaced, nor a deleted or disabled outpost's.
func (p *PG) OutpostKeyHolds(ctx context.Context, name, keyHashHex string) (bool, error) {
	key, err := hex.DecodeString(keyHashHex)
	if err != nil {
		return false, nil
	}
	var holds bool
	if err := p.pool.QueryRow(ctx, `
		select exists (select 1 from credential c
			join outpost o on o.user_id = c.user_id
			join users u on u.id = c.user_id
			where o.name = $1 and c.kind = 'certificate' and c.secret_hash = $2 and u.active)`, name, key).Scan(&holds); err != nil {
		return false, fmt.Errorf("storage: check the certificate of %q: %w", name, err)
	}
	return holds, nil
}

// OutpostKeys is the hash, in hex, of every key that may sign in as an outpost
// now, by the outpost's name: what open connections are checked against.
func (p *PG) OutpostKeys(ctx context.Context) (map[string]string, error) {
	rows, err := p.pool.Query(ctx, `
		select o.name, encode(c.secret_hash, 'hex') from credential c
		join outpost o on o.user_id = c.user_id
		join users u on u.id = c.user_id
		where c.kind = 'certificate' and u.active`)
	if err != nil {
		return nil, fmt.Errorf("storage: read the outposts' certificates: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, key string
		if err := rows.Scan(&name, &key); err != nil {
			return nil, fmt.Errorf("storage: read the outposts' certificates: %w", err)
		}
		out[name] = key
	}
	return out, rows.Err()
}
