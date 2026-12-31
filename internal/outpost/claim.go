// Package outpost is the edge runtime (omniglass outpost): it trades its enrollment
// token for a certificate of its own, connects outbound-only to the server's bus,
// pulls its worklist, and heartbeats. Checkpoint 2 stops at that round trip;
// running tasks (probes) and shipping telemetry are later checkpoints.
package outpost

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/outpost/identity"
	"github.com/hyperscaleav/omniglass/internal/redact"
)

// Credentials is what an engine signs in to the bus with: an outpost its
// Identity, the server's own engine a Password the server made for it.
type Credentials struct {
	NatsURL  string
	Username string
	Password string
	// Identity is the outpost's certificate and key (#1250).
	Identity *identity.Identity
	// CACert is the certificate, in PEM, of the CA the bus is checked by.
	CACert []byte
}

// Options are the NATS options that sign in with c, trusting its CA alone.
func (c Credentials) Options() []nats.Option {
	opts := []nats.Option{busca.Trust(c.CACert), nats.UserInfo(c.Username, c.Password),
		// Without a handler the library prints each error on its own. A refused
		// sign-in comes back at every try, and is told once by whoever connects.
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			if !errors.Is(err, nats.ErrAuthorization) {
				slog.Warn("the bus reported an error", "outpost", c.Username, "error", err)
			}
		})}
	if c.Identity != nil {
		opts = append(opts, busca.Present(c.Identity.Certificate))
	}
	return opts
}

// Refused is why the first connection with c failed, with what to do about it
// when the server turned the sign-in away.
func (c Credentials) Refused(err error) error {
	if c.Identity == nil || !errors.Is(err, nats.ErrAuthorization) {
		return err
	}
	return fmt.Errorf("%w: the server refused this outpost's certificate: %s", err, replacedAdvice)
}

// A server that cannot reach its database refuses every sign-in too, so the
// advice says that before it asks for a new token.
const replacedAdvice = "the server may only be unable to check it right now. " +
	"If the outpost was enrolled again, start it with the new token. " +
	"Enroll it again only if this goes on while the server is healthy"

// ErrClaimRejected is a claim the server answered and refused (a wrong name
// or token), as opposed to one that could not reach it.
var ErrClaimRejected = errors.New("outpost: claim rejected")

// SignInConfig is what an outpost signs in from.
type SignInConfig struct {
	ServerURL string
	Name      string
	// Token is the enrollment token. An outpost that has its certificate may
	// be started without one, and then signs in where it last did.
	Token string
	// IdentityDir is the folder that keeps the outpost's key and certificate.
	// Empty keeps them in memory: a restart needs a new token.
	IdentityDir string
}

// SignIn returns what the outpost signs in to the bus with. The first time, it
// trades the enrollment token for a certificate, which uses the token up; after
// that it signs in with the certificate its folder keeps (#1250).
func SignIn(ctx context.Context, cfg SignInConfig) (Credentials, error) {
	if cfg.Token == "" {
		id, err := identity.Kept(cfg.IdentityDir, cfg.Name)
		if err != nil {
			return Credentials{}, fmt.Errorf("%w: %w", ErrClaimRejected, err)
		}
		if !id.Usable(time.Now()) {
			return Credentials{}, fmt.Errorf("%w: the outpost's certificate has ended: enroll the outpost again and start it with the new token", ErrClaimRejected)
		}
		url, ca := id.Where()
		return Credentials{NatsURL: url, Username: cfg.Name, Identity: id, CACert: ca}, nil
	}
	at, secret, err := claim(ctx, cfg.ServerURL, cfg.Name, cfg.Token)
	if err != nil {
		return Credentials{}, err
	}
	id, err := identity.Open(cfg.IdentityDir, cfg.Name, secret)
	if err != nil {
		return Credentials{}, err
	}
	if !id.Usable(time.Now()) {
		err := id.Enroll(ctx, at.NatsURL, at.CACert)
		if errors.Is(err, identity.ErrRefused) {
			return Credentials{}, fmt.Errorf("%w: %w", ErrClaimRejected, err)
		}
		if err != nil {
			return Credentials{}, err
		}
	}
	if err := id.KeepWhere(at.NatsURL, at.CACert); err != nil {
		return Credentials{}, err
	}
	id.Forget()
	at.Identity = id
	return at, nil
}

// claim asks the server's public claim endpoint for the bus's address and CA,
// and returns them with the token's secret. The call may run over
// plain HTTP, so it sends the hash of the token's secret, never the secret, and
// takes the CA only when it matches the fingerprint in the token (#1250). A
// non-200 (e.g. a bad token) is an error, and so is a reply for another name:
// the outpost keeps to the name it was started with.
func claim(ctx context.Context, serverURL, name, token string) (Credentials, string, error) {
	enrollment, err := busca.ParseEnrollment(token)
	if err != nil {
		return Credentials{}, "", fmt.Errorf("%w: %w", ErrClaimRejected, err)
	}
	body, err := json.Marshal(map[string]string{"name": name, "token_hash": hex.EncodeToString(auth.HashToken(enrollment.Secret))})
	if err != nil {
		return Credentials{}, "", fmt.Errorf("outpost: encode claim: %w", err)
	}
	// The server URL can carry a user:password, so no error below names the
	// raw URL: redact checks the base without quoting it (refusing a password
	// misread into the path, which nothing would mask), and net/http's own
	// transport error names the URL with the password masked. sim run logs a
	// failed claim on every retry, so a raw URL here reached the logs.
	base := strings.TrimRight(serverURL, "/")
	if _, err := redact.ParseBaseURL(base, "the server URL (--server or $OMNIGLASS_SERVER)"); err != nil {
		return Credentials{}, "", fmt.Errorf("outpost: claim: %w", err)
	}
	url := base + "/api/v1/outposts:claim"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Credentials{}, "", fmt.Errorf("outpost: build claim request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Credentials{}, "", fmt.Errorf("outpost: claim: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Credentials{}, "", fmt.Errorf("%w (status %d): check the outpost name, or enroll the outpost again and start it with the new token", ErrClaimRejected, resp.StatusCode)
	}
	var reply struct {
		NatsURL       string `json:"nats_url"`
		Username      string `json:"username"`
		CACertificate string `json:"ca_certificate"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return Credentials{}, "", fmt.Errorf("outpost: decode claim: %w", err)
	}
	ca, err := enrollment.Verify([]byte(reply.CACertificate))
	if err != nil {
		return Credentials{}, "", fmt.Errorf("%w: %w", ErrClaimRejected, err)
	}
	if reply.Username != name {
		return Credentials{}, "", fmt.Errorf("%w: the server answered for another outpost", ErrClaimRejected)
	}
	return Credentials{NatsURL: reply.NatsURL, Username: name, CACert: ca}, enrollment.Secret, nil
}
