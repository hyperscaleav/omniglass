package bus

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/nats-io/nats.go"

	"github.com/hyperscaleav/omniglass/internal/storage"
)

// observedSubject carries the components and systems a batch read again
// (#4433) to every server, since a batch lands on one server and the page
// showing its values may be connected to another. No outpost may use it.
const observedSubject = "omniglass.server.observed"

// observedStore is the part of the gateway that carries read-again owners.
type observedStore interface {
	RelayObserved(relay func([]storage.ObservedOwner))
	PublishObserved(owners []storage.ObservedOwner)
}

// subscribeObserved takes this server's place on observedSubject, every
// server its own, and routes its store's read-again owners through it. A
// message lost costs a page one age until the next check.
func (s *Server) subscribeObserved() error {
	// Every gateway has these; a test's partial store may not.
	store, ok := s.store.(observedStore)
	if !ok {
		return nil
	}
	sub, err := s.nc.Subscribe(observedSubject, func(msg *nats.Msg) {
		var owners []storage.ObservedOwner
		if err := json.Unmarshal(msg.Data, &owners); err != nil {
			return
		}
		store.PublishObserved(owners)
	})
	if err != nil {
		return fmt.Errorf("bus: subscribe observed: %w", err)
	}
	s.subs = append(s.subs, sub)
	store.RelayObserved(func(owners []storage.ObservedOwner) {
		data, err := json.Marshal(owners)
		if err == nil {
			err = s.nc.Publish(observedSubject, data)
		}
		if err != nil {
			slog.Debug("read-again notice not sent", "facility", "bus", "error", err.Error())
		}
	})
	return nil
}
