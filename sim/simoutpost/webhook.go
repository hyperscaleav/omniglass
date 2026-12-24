package simoutpost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/collection"
	"github.com/hyperscaleav/omniglass/sim"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/wire"
)

// subscriber points the simulated services at their webhook endpoints
// (ADR-1370). The server hands the simulator a component's subscription (the
// endpoint's path and how posts are signed) on the component list; the
// simulator calls the component's own subscribe route with the server URL it
// reaches plus that path, as the service's admin would. A component is
// subscribed once per instance and subscription: a re-pull with nothing
// changed sends nothing, and a restarted component, whose state began again
// from its profile's defaults, is subscribed afresh.
//
// A platform account (#1747) also learns the rooms it manages:
// the simulator adds each identity the list hands it through the profile's
// provision route, once per instance, so a newly related room is added on the
// next pull and a restarted component has every room added again.
type subscriber struct {
	server string
	cat    *spec.Catalog
	held   map[*sim.Component]subscription
	rooms  map[*sim.Component]map[string]bool
	// failing is what did not apply on the last pass that tried it, so each
	// failure is reported once, not on every pass.
	failing map[failure]bool
	operate func(*sim.Component, sim.Operation) sim.OperationResult
}

// failure names one thing that can fail to apply to a component: its
// subscription (no record), or one record it is to be given.
type failure struct{ component, record string }

// report collects what one pass has to say: the failures that started on it, and
// what applied after failing.
type report struct {
	failed    []error
	recovered []string
}

// note records how applying f went. A failure already reported stays quiet until
// it applies.
func (s *subscriber) note(out *report, f failure, what string, err error) {
	switch {
	case err != nil && !s.failing[f]:
		s.failing[f] = true
		out.failed = append(out.failed, err)
	case err == nil && s.failing[f]:
		delete(s.failing, f)
		out.recovered = append(out.recovered, what)
	}
}

// subscription is what a subscribe call set on a component: a changed one is
// sent again.
type subscription struct{ path, scheme, secret string }

func newSubscriber(server string, cat *spec.Catalog) *subscriber {
	return &subscriber{
		server: strings.TrimRight(server, "/"), cat: cat,
		held:    map[*sim.Component]subscription{},
		rooms:   map[*sim.Component]map[string]bool{},
		failing: map[failure]bool{},
		operate: func(d *sim.Component, op sim.Operation) sim.OperationResult { return d.Operate(op) },
	}
}

// reconcile subscribes each served component the list hands a subscription to,
// and forgets the components no longer served. A failed call is retried on the
// next pull. It returns what started failing and what applied after failing, so
// the caller logs each once.
func (s *subscriber) reconcile(listed []collection.SimComponent, served []*sim.Component) (failed []error, recovered []string) {
	want := map[string]collection.SimWebhook{}
	for _, d := range listed {
		if d.Webhook != nil {
			want[d.ComponentID] = *d.Webhook
		}
	}
	live := map[*sim.Component]bool{}
	wanted := map[string]bool{}
	var out report
	for _, d := range served {
		live[d] = true
		hook, ok := want[d.ComponentID]
		if !ok {
			continue
		}
		wanted[d.ComponentID] = true
		own := failure{component: d.ComponentID}
		what := "subscribe " + d.Hostname
		def, found := s.cat.Lookup(d.ProfileName)
		var wh *wire.WebhookSubscribe
		if found {
			wh = def.WebhookFace()
		}
		if wh == nil {
			s.note(&out, own, what, fmt.Errorf("%s holds a webhook endpoint, but its profile %q declares no subscribe route", d.Hostname, d.ProfileName))
			continue
		}
		sub := subscription{hook.Path, hook.Scheme, hook.Secret}
		if had, done := s.held[d]; !done || had != sub {
			if err := s.subscribe(d, wh.Subscribe, hook); err != nil {
				s.note(&out, own, what, err)
				continue
			}
			s.held[d] = sub
		}
		s.note(&out, own, what, nil)
		s.provision(&out, d, wh.Provision, hook)
	}
	for d := range s.held {
		if !live[d] {
			delete(s.held, d)
		}
	}
	for d := range s.rooms {
		if !live[d] {
			delete(s.rooms, d)
		}
	}
	for f := range s.failing {
		if !wanted[f.component] {
			delete(s.failing, f)
		}
	}
	return out.failed, out.recovered
}

// subscribe calls the component's subscribe route with the endpoint's URL and
// signing.
func (s *subscriber) subscribe(d *sim.Component, route string, hook collection.SimWebhook) error {
	body, err := json.Marshal(map[string]string{"url": s.server + hook.Path, "scheme": hook.Scheme, "secret": hook.Secret})
	if err != nil {
		return err
	}
	res := s.operate(d, sim.Operation{Kind: "http", Method: http.MethodPost, Path: route, Body: string(body)})
	if res.Error != "" || res.Status >= 300 {
		return fmt.Errorf("subscribe %s to its webhook endpoint: status %d %s", d.Hostname, res.Status, reason(res, hook))
	}
	return nil
}

// reason is why a call was refused, in the service's words. A service may echo
// what it was sent, so the endpoint's path (it holds the token) and the signing
// key are cut out of it.
func reason(res sim.OperationResult, hook collection.SimWebhook) string {
	text := strings.TrimSpace(res.Error + " " + res.Body)
	for _, private := range []string{hook.Path, hook.Secret} {
		if private != "" {
			text = strings.ReplaceAll(text, private, "[hidden]")
		}
	}
	return text
}

// provision adds each observed record the component has not been given yet
// through its profile's provision route. A failed one is retried on the
// next pull.
func (s *subscriber) provision(out *report, d *sim.Component, route string, hook collection.SimWebhook) {
	ids := hook.Identities
	// A record the component is no longer to be given has nothing left to say.
	for f := range s.failing {
		if f.component == d.ComponentID && f.record != "" && f.record != "*" && !slices.Contains(ids, f.record) {
			delete(s.failing, f)
		}
	}
	if len(ids) == 0 {
		return
	}
	if route == "" {
		s.note(out, failure{d.ComponentID, "*"}, "provision "+d.Hostname,
			fmt.Errorf("%s manages %d records, but its profile %q declares no provision route", d.Hostname, len(ids), d.ProfileName))
		return
	}
	added := s.rooms[d]
	if added == nil {
		added = map[string]bool{}
		s.rooms[d] = added
	}
	for _, id := range ids {
		if added[id] {
			continue
		}
		f, what := failure{d.ComponentID, id}, "add "+id+" to "+d.Hostname
		body, err := json.Marshal(map[string]string{"id": id})
		if err != nil {
			s.note(out, f, what, err)
			continue
		}
		res := s.operate(d, sim.Operation{Kind: "http", Method: http.MethodPost, Path: route, Body: string(body)})
		if res.Error != "" || res.Status >= 300 {
			s.note(out, f, what, fmt.Errorf("%s: status %d %s", what, res.Status, reason(res, hook)))
			continue
		}
		added[id] = true
		s.note(out, f, what, nil)
	}
}
