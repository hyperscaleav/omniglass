package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/secret"
)

// ErrBusCAUnreadable is a bus CA this server's encryption key does not open.
var ErrBusCAUnreadable = errors.New("storage: the bus CA was sealed under another encryption key: start the server with that key, or, if it is lost, run `omniglass reset-bus-ca` and enroll every outpost again")

// busCAAAD binds the sealed key to what it is.
var busCAAAD = []byte("bus_ca|key")

// EnsureBusCA reads the install's bus CA (#1250), making it the first time.
// Servers that start together settle on one: the first row wins and each reads
// it back. A CA it cannot open is an error, never a reason to make another.
func (p *PG) EnsureBusCA(ctx context.Context) (*busca.CA, error) {
	ca, err := p.readBusCA(ctx)
	if !errors.Is(err, pgx.ErrNoRows) {
		return ca, err
	}
	made, err := busca.New(time.Now())
	if err != nil {
		return nil, err
	}
	key, err := p.sealBusCAKey(ctx, made)
	if err != nil {
		return nil, err
	}
	if _, err := p.pool.Exec(ctx, `insert into bus_ca (certificate, key_sealed) values ($1, $2) on conflict (singleton) do nothing`,
		string(made.CertPEM()), key); err != nil {
		return nil, fmt.Errorf("storage: keep the bus CA: %w", err)
	}
	return p.readBusCA(ctx)
}

func (p *PG) readBusCA(ctx context.Context) (*busca.CA, error) {
	if p.secret == nil {
		return nil, ErrNoSecretProvider
	}
	var cert string
	var sealed []byte
	if err := p.pool.QueryRow(ctx, `select certificate, key_sealed from bus_ca`).Scan(&cert, &sealed); err != nil {
		return nil, fmt.Errorf("storage: read the bus CA: %w", err)
	}
	var env secret.Envelope
	if err := json.Unmarshal(sealed, &env); err != nil {
		return nil, fmt.Errorf("storage: read the bus CA's key: %w", err)
	}
	key, err := secret.Open(ctx, p.secret, env, busCAAAD)
	if err != nil {
		return nil, fmt.Errorf("%w (%w)", ErrBusCAUnreadable, err)
	}
	return busca.Parse([]byte(cert), key)
}

func (p *PG) sealBusCAKey(ctx context.Context, ca *busca.CA) ([]byte, error) {
	if p.secret == nil {
		return nil, ErrNoSecretProvider
	}
	key, err := ca.KeyPEM()
	if err != nil {
		return nil, err
	}
	env, err := secret.Seal(ctx, p.secret, key, busCAAAD)
	if err != nil {
		return nil, fmt.Errorf("storage: seal the bus CA's key: %w", err)
	}
	return json.Marshal(env)
}

// ResetBusCA replaces the bus CA with a new one. Every enrollment token made
// under the old one stops working once the servers restart.
func (p *PG) ResetBusCA(ctx context.Context) (*busca.CA, error) {
	ca, err := busca.New(time.Now())
	if err != nil {
		return nil, err
	}
	if err := p.SetBusCA(ctx, ca); err != nil {
		return nil, err
	}
	return ca, nil
}

// SetBusCA makes ca the install's bus CA: the reset's, or the one a lab made
// before its database was up, so the tokens it already handed out hold.
func (p *PG) SetBusCA(ctx context.Context, ca *busca.CA) error {
	key, err := p.sealBusCAKey(ctx, ca)
	if err != nil {
		return err
	}
	fp, err := busca.Fingerprint(ca.CertPEM())
	if err != nil {
		return err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin set bus CA: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `insert into bus_ca (certificate, key_sealed) values ($1, $2)
		on conflict (singleton) do update set certificate = excluded.certificate, key_sealed = excluded.key_sealed, created_at = now()`,
		string(ca.CertPEM()), key); err != nil {
		return fmt.Errorf("storage: set the bus CA: %w", err)
	}
	if err := writeAuditRes(ctx, tx, "", "reset", "bus_ca", "", nil, map[string]string{"fingerprint": fp}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit set bus CA: %w", err)
	}
	return nil
}
