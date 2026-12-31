package bus

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/auth"
	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// endedLoginsEvery is how often the open connections are checked against the
// certificates that still hold, so one that was replaced, or whose outpost was
// deleted, is cut soon after and not at its next reconnect.
var endedLoginsEvery = 15 * time.Second

const (
	tokenUsed    = "this enrollment token was already used, and it works once. If the outpost lost its identity folder, enroll it again and start it with the new token"
	tokenInvalid = "this enrollment token is no longer the outpost's: enroll the outpost again and start it with the new token"
	keyReplaced  = "this certificate is no longer the outpost's: enroll the outpost again and start it with the new token"
)

// subscribeCertificates answers an outpost's request for its first certificate
// and for each renewal (#1250). The subject grant says who is asking.
func (s *Server) subscribeCertificates() error {
	answer := func(prefix func(string) string, sign func(context.Context, string, collection.CertificateRequest) collection.CertificateReply) nats.MsgHandler {
		return func(msg *nats.Msg) {
			outpost := collection.OutpostFromSubject(msg.Subject)
			// The same confused-deputy guard as the worklist's.
			if !strings.HasPrefix(msg.Reply, prefix(outpost)+".") {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), callbackDeadline)
			defer cancel()
			var req collection.CertificateRequest
			reply := collection.CertificateReply{Refused: "the request could not be read"}
			if err := json.Unmarshal(msg.Data, &req); err == nil {
				reply = sign(ctx, outpost, req)
			}
			b, err := json.Marshal(reply)
			if err == nil {
				err = msg.Respond(b)
			}
			if err != nil {
				slog.Warn("an outpost's certificate could not be sent, it will ask again", "facility", "enrollment", "outpost", outpost, "error", err.Error())
			}
		}
	}
	for _, sub := range []struct {
		subject string
		handle  nats.MsgHandler
	}{
		{collection.EnrollWildcard, answer(collection.EnrollInboxPrefix, s.enroll)},
		{collection.RenewWildcard, answer(collection.InboxPrefix, s.renew)},
	} {
		got, err := s.nc.QueueSubscribe(sub.subject, controlPlaneQueue, sub.handle)
		if err != nil {
			return err
		}
		s.subs = append(s.subs, got)
	}
	return nil
}

// enroll signs the outpost's first certificate and uses its token up.
func (s *Server) enroll(ctx context.Context, outpost string, req collection.CertificateRequest) collection.CertificateReply {
	cert, key, err := s.ca.SignOutpost(req.Request, outpost, time.Now())
	if err != nil {
		return collection.CertificateReply{Refused: err.Error()}
	}
	switch err := s.store.UseEnrollmentToken(ctx, outpost, hex.EncodeToString(auth.HashToken(req.Secret)), key); {
	case errors.Is(err, storage.ErrTokenUsed):
		slog.Warn("an outpost tried to enroll with a token that was already used", "facility", "enrollment", "outpost", outpost)
		return collection.CertificateReply{Refused: tokenUsed}
	case errors.Is(err, storage.ErrEnrollmentInvalid):
		return collection.CertificateReply{Refused: tokenInvalid}
	case err != nil:
		slog.Error("an outpost could not be enrolled", "facility", "enrollment", "outpost", outpost, "error", err.Error())
		return collection.CertificateReply{Failed: "the server could not record it, try again"}
	}
	slog.Info("outpost enrolled", "facility", "enrollment", "outpost", outpost)
	return collection.CertificateReply{Certificate: string(cert)}
}

// renew signs another certificate over the key the outpost already has. Another
// key is refused: only an enrollment token brings a new one.
func (s *Server) renew(ctx context.Context, outpost string, req collection.CertificateRequest) collection.CertificateReply {
	cert, key, err := s.ca.SignOutpost(req.Request, outpost, time.Now())
	if err != nil {
		return collection.CertificateReply{Refused: err.Error()}
	}
	holds, err := s.store.OutpostKeyHolds(ctx, outpost, key)
	if err != nil {
		slog.Error("an outpost's certificate could not be renewed", "facility", "enrollment", "outpost", outpost, "error", err.Error())
		return collection.CertificateReply{Failed: "the server could not check it, try again"}
	}
	if !holds {
		return collection.CertificateReply{Refused: keyReplaced}
	}
	return collection.CertificateReply{Certificate: string(cert)}
}

// startEndedLogins cuts, on a timer, the connections whose certificate no
// longer holds. Every server checks its own.
func (s *Server) startEndedLogins() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.stopEndedLogins = func() { cancel(); <-done }
	go func() {
		defer close(done)
		t := time.NewTicker(endedLoginsEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pass, end := context.WithTimeout(ctx, callbackDeadline)
				err := s.cutEndedLogins(pass)
				end()
				if err != nil && ctx.Err() == nil {
					slog.Warn("the outposts' connections could not be checked", "facility", "enrollment", "error", err.Error())
				}
			}
		}
	}()
}

func (s *Server) cutEndedLogins(ctx context.Context) error {
	// The connections are listed first, so an outpost that enrolls in between
	// is not cut for a key the read was too early to see.
	list, err := s.ns.Connz(&server.ConnzOptions{Username: true, Limit: maxListedConnections})
	if err != nil {
		return err
	}
	type login struct {
		cid       uint64
		name, key string
	}
	var logins []login
	for _, c := range list.Conns {
		// One with no name yet is still signing in, and is checked as it does.
		if len(c.TLSPeerCerts) > 0 && c.AuthorizedUser != "" {
			logins = append(logins, login{c.Cid, c.AuthorizedUser, c.TLSPeerCerts[0].SubjectPKISha256})
		}
	}
	if len(logins) == 0 {
		return nil
	}
	keys, err := s.store.OutpostKeys(ctx)
	if err != nil {
		return err
	}
	for _, l := range logins {
		if keys[l.name] == l.key {
			continue
		}
		slog.Info("cut an outpost's connection: its certificate was replaced, or the outpost was deleted", "facility", "enrollment", "outpost", l.name)
		if err := s.ns.DisconnectClientByID(l.cid); err != nil {
			slog.Debug("the connection had closed already", "facility", "enrollment", "outpost", l.name)
		}
	}
	return nil
}

// maxListedConnections is past any fleet one server holds.
const maxListedConnections = 1 << 20
