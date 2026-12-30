// Package outpost is the edge runtime (omniglass outpost): it claims its identity in
// exchange for a NATS credential, connects outbound-only to the server's bus,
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
	"net/http"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/busca"
	"github.com/hyperscaleav/omniglass/internal/redact"
)

// Credentials is what an outpost signs in to the bus with.
type Credentials struct {
	NatsURL  string
	Username string
	Password string
	// CACert is the certificate, in PEM, of the CA the bus is checked by.
	CACert []byte
}

// ErrClaimRejected is a claim the server answered and refused (a wrong name
// or token), as opposed to one that could not reach it.
var ErrClaimRejected = errors.New("outpost: claim rejected")

// Claim asks the server's public claim endpoint for the bus's address and CA,
// and returns what the outpost signs in to the bus with. The call may run over
// plain HTTP, so it sends the hash of the token's secret, never the secret, and
// takes the CA only when it matches the fingerprint in the token (#1250). A
// non-200 (e.g. a bad token) is an error.
func Claim(ctx context.Context, serverURL, name, token string) (Credentials, error) {
	enrollment, err := busca.ParseEnrollment(token)
	if err != nil {
		return Credentials{}, fmt.Errorf("%w: %w", ErrClaimRejected, err)
	}
	body, err := json.Marshal(map[string]string{"name": name, "token_hash": hex.EncodeToString(auth.HashToken(enrollment.Secret))})
	if err != nil {
		return Credentials{}, fmt.Errorf("outpost: encode claim: %w", err)
	}
	// The server URL can carry a user:password, so no error below names the
	// raw URL: redact checks the base without quoting it (refusing a password
	// misread into the path, which nothing would mask), and net/http's own
	// transport error names the URL with the password masked. sim run logs a
	// failed claim on every retry, so a raw URL here reached the logs.
	base := strings.TrimRight(serverURL, "/")
	if _, err := redact.ParseBaseURL(base, "the server URL (--server or $OMNIGLASS_SERVER)"); err != nil {
		return Credentials{}, fmt.Errorf("outpost: claim: %w", err)
	}
	url := base + "/api/v1/outposts:claim"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Credentials{}, fmt.Errorf("outpost: build claim request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Credentials{}, fmt.Errorf("outpost: claim: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Credentials{}, fmt.Errorf("%w (status %d): check the outpost name, or enroll the outpost again and start it with the new token", ErrClaimRejected, resp.StatusCode)
	}
	var reply struct {
		NatsURL       string `json:"nats_url"`
		Username      string `json:"username"`
		CACertificate string `json:"ca_certificate"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return Credentials{}, fmt.Errorf("outpost: decode claim: %w", err)
	}
	ca := []byte(reply.CACertificate)
	if err := enrollment.Check(ca); err != nil {
		return Credentials{}, fmt.Errorf("%w: %w", ErrClaimRejected, err)
	}
	return Credentials{NatsURL: reply.NatsURL, Username: reply.Username, Password: enrollment.Secret, CACert: ca}, nil
}
