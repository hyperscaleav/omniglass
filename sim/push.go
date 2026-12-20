package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/sim/spec"
)

// The push face (#1743, #3633): a service that sends its data itself. It
// holds a bearer token for a user who may push as its one component, and posts
// its records through POST /telemetry:push on its family's cadence, one record
// per system the world says it speaks for, each named by its record key. The
// service never says where a record lands. The booking service pushes every
// record on a cadence; the support desk pushes a record only when it
// changes.

// pushTimeout bounds one call to the server, so a server that accepts and
// never answers does not stall the face past its next tick.
const pushTimeout = 10 * time.Second

var pushClient = &http.Client{Timeout: pushTimeout}

// pushSystems is how many records one push carries, so a service that speaks
// for a whole fleet stays inside the route's limit of 1000 values.
const pushSystems = 200

// pushFace is a component's compiled push face and its live credential.
type pushFace struct {
	spec.PushFace

	// sending holds one push at a time, so what was accepted is kept in
	// order.
	sending sync.Mutex

	mu     sync.Mutex
	server string
	token  string
	// cut is whether the service's link is cut, so nothing it sends arrives.
	cut bool
	// accepted is each system's record as the server last accepted it, kept
	// for a face that pushes on change.
	accepted map[string]string

	// kick wakes the loop when the credential arrives, so a pusher pushes
	// as soon as it can rather than a cadence later.
	kick chan struct{}

	loopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
}

// compilePush is the component's push face from its family's declaration. Nil
// when the family declares none.
func compilePush(p *spec.PushFace) *pushFace {
	if p == nil {
		return nil
	}
	return &pushFace{PushFace: *p, accepted: map[string]string{}, kick: make(chan struct{}, 1)}
}

var errNoPushFace = errors.New("the component's family declares no push face")

// The body of POST /telemetry:push, as a service writes it.
type (
	pushBody struct {
		Owner   pushOwner         `json:"owner"`
		Records []json.RawMessage `json:"records"`
	}
	pushOwner struct {
		Kind string `json:"kind"`
		Ref  string `json:"ref"`
	}
	pushRecord struct {
		RecordKey  pushKey   `json:"record_key"`
		Metrics    []pushVal `json:"metrics,omitempty"`
		Properties []pushVal `json:"properties,omitempty"`
	}
	pushKey struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	pushVal struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	}
)

// RenderRecord is the record the component pushes for one system now.
func (d *Component) RenderRecord(system string) ([]byte, error) {
	if d.push == nil {
		return nil, errNoPushFace
	}
	r, err := d.push.Record(goComponent{d}, system)
	if err != nil {
		return nil, fmt.Errorf("rendering the record for %s: %w", system, err)
	}
	out := pushRecord{RecordKey: pushKey{Key: d.push.Key, Value: system}}
	for _, name := range slices.Sorted(maps.Keys(r.Metrics)) {
		out.Metrics = append(out.Metrics, pushVal{Name: name, Value: r.Metrics[name]})
	}
	for _, name := range slices.Sorted(maps.Keys(r.Properties)) {
		out.Properties = append(out.Properties, pushVal{Name: name, Value: r.Properties[name]})
	}
	return json.Marshal(out)
}

// PushEvery is the component's push cadence, zero when it has no push face.
func (d *Component) PushEvery() time.Duration {
	if d.push == nil {
		return 0
	}
	return d.push.Every
}

// SetPushCredential hands the push face the server it pushes to and its
// bearer token, and wakes a running loop to push now. One it holds already
// changes nothing. The token is held for the calls and never logged. A
// component with no push face ignores it.
func (d *Component) SetPushCredential(server, token string) {
	if d.push == nil {
		return
	}
	server = strings.TrimRight(server, "/")
	d.push.mu.Lock()
	same := d.push.server == server && d.push.token == token
	d.push.server, d.push.token = server, token
	d.push.mu.Unlock()
	if same {
		return
	}
	select {
	case d.push.kick <- struct{}{}:
	default:
	}
}

// CutPush says whether the service's link is cut, as an unplugged component's
// is: nothing it pushes arrives until it is not. A component with no push face
// ignores it.
func (d *Component) CutPush(cut bool) {
	if d.push == nil {
		return
	}
	d.push.mu.Lock()
	d.push.cut = cut
	d.push.mu.Unlock()
}

// PushOnce pushes the component's records now: one for each system the world
// says it speaks for, or only those that changed for a face that pushes on
// change. It sends nothing, and that is no error, when none did or when the
// service has stopped pushing.
func (d *Component) PushOnce(ctx context.Context) error {
	if d.push == nil {
		return errNoPushFace
	}
	d.push.sending.Lock()
	defer d.push.sending.Unlock()
	d.push.mu.Lock()
	server, token, cut := d.push.server, d.push.token, d.push.cut
	d.push.mu.Unlock()
	if server == "" || token == "" {
		return errors.New("the push face holds no credential yet")
	}
	if cut || (d.push.Holds != nil && d.push.Holds(goComponent{d})) {
		return nil
	}
	var systems []string
	var records []json.RawMessage
	for _, sys := range d.worldSystems() {
		rec, err := d.RenderRecord(sys)
		if err != nil {
			return err
		}
		if d.push.OnChange && d.push.accepted[sys] == string(rec) {
			continue
		}
		systems, records = append(systems, sys), append(records, rec)
	}
	for at := 0; at < len(records); at += pushSystems {
		end := min(at+pushSystems, len(records))
		if err := d.pushRecords(ctx, server, token, records[at:end]); err != nil {
			return err
		}
		if d.push.OnChange {
			for i := at; i < end; i++ {
				d.push.accepted[systems[i]] = string(records[i])
			}
		}
	}
	return nil
}

// worldSystems is the systems the world says this component speaks for, by
// name: the same name its records carry as their key, as a platform's own id
// for a place would be. None with no world, or one that does not name the
// component.
func (d *Component) worldSystems() []string {
	w := d.world()
	if w == nil {
		return nil
	}
	var out []string
	for _, s := range w.Services {
		if s.Name != d.Hostname {
			continue
		}
		for _, c := range s.Covers {
			out = append(out, c.System)
		}
	}
	return out
}

// pushRecords pushes one batch of records as the component.
func (d *Component) pushRecords(ctx context.Context, server, token string, records []json.RawMessage) error {
	body, err := json.Marshal(pushBody{Owner: pushOwner{Kind: "component", Ref: d.Hostname}, Records: records})
	if err != nil {
		return err
	}
	var out struct {
		Rejected []struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		} `json:"rejected"`
	}
	if err := pushCall(ctx, server, token, http.MethodPost, "/api/v1/telemetry:push", body, &out); err != nil {
		return fmt.Errorf("push as %s: %w", d.Hostname, err)
	}
	if len(out.Rejected) > 0 {
		return fmt.Errorf("the server rejected %s from %s: %s", out.Rejected[0].Name, d.Hostname, out.Rejected[0].Reason)
	}
	return nil
}

func pushCall(ctx context.Context, server, token, method, path string, in []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, server+path, bytes.NewReader(in))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := pushClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s %s", method, path, resp.Status, bytes.TrimSpace(b))
	}
	return json.Unmarshal(b, out)
}

// StartPush runs the push face's loop: a push on every tick of its cadence,
// and one as soon as a credential arrives. A tick with no credential yet
// pushes nothing. A failed push is logged with the component and the error,
// never the token. A no-op for a component with no push face, or one already
// running.
func (d *Component) StartPush() {
	if d.push == nil {
		return
	}
	d.push.loopMu.Lock()
	defer d.push.loopMu.Unlock()
	if d.push.stop != nil {
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	d.push.stop, d.push.done = stop, done
	go d.pushLoop(stop, done)
}

func (d *Component) pushLoop(stop, done chan struct{}) {
	defer close(done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	t := time.NewTicker(d.push.Every)
	defer t.Stop()
	tick := func() {
		d.push.mu.Lock()
		held := d.push.token != ""
		d.push.mu.Unlock()
		if !held {
			return
		}
		if err := d.PushOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("sim: push failed", "component", d.ComponentID, "error", err)
		}
	}
	// A credential set before the loop started left a wake the first tick
	// already answers; spend it, so the pusher does not push twice at once.
	select {
	case <-d.push.kick:
	default:
	}
	tick()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			tick()
		case <-d.push.kick:
			tick()
		}
	}
}

// StopPush stops the push loop and waits for it. Idempotent.
func (d *Component) StopPush() {
	if d.push == nil {
		return
	}
	d.push.loopMu.Lock()
	stop, done := d.push.stop, d.push.done
	d.push.stop, d.push.done = nil, nil
	d.push.loopMu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
}
