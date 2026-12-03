package collection

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

// The driver-poll path (#814): a poll task derived from a driver spec fetches
// over its transport, and the interpreter (internal/driver) locates and types
// each emit. The runner is the seam: fetchers are injected capabilities, and
// interpretation is pure.

// DriverPollTask is one parsed driver poll: the baked function, the transport
// it rides, the endpoint's target, and the unsealed secret inputs the worklist
// delivered (secret input name to its fields).
type DriverPollTask struct {
	Fn        *driver.BakedFunction
	Transport string
	Target    string
	// Endpoint is the endpoint the poll reads (its id), which a walk holds
	// alone while it runs (#2853); empty, the target stands for it.
	Endpoint string
	Secrets  map[string]map[string]string
	Timeout  time.Duration
	// Session is the endpoint's held session, when the outpost holds one
	// (#816): a line poll borrows it instead of dialing a throwaway
	// connection, and a session that is not up faults the poll rather than
	// the poll reconnecting on its own.
	Session HeldExchanger
	// SessionOnly forbids the throwaway connection (#1049): the driver
	// declares a session (a login a throwaway would skip, or retry once
	// rejected), or the transport has no stateless line.
	SessionOnly bool
	// Datagram is a udp endpoint's own socket (#1037), which the poll's
	// request rides, re-sent up to Retries times within the timeout.
	Datagram DatagramExchanger
	Retries  int
	// Auth is the endpoint's driver's session block, whose scheme an http
	// request's credential rides and whose terminal rules classify its
	// answer (#902); TLS is an https endpoint's trust (its mode and the pin
	// its probe shares), nil over plain http.
	Auth *driver.SessionSpec
	TLS  *TLSTrust
	// HTTPState is the endpoint's learned http auth (#1114), which its
	// polls and commands share: the cookie jar, the digest challenge, a
	// login's session. Nil runs each poll on a throwaway (a login per poll).
	HTTPState *HTTPAuthState
	// Capture, when set, receives what the fetch answered before any emit
	// reads it: how an on-demand run (#1163) shows the raw answer beside
	// what was extracted. A scheduled poll sets none.
	Capture func(driver.Payload)
}

// HeldExchanger is the slice of a held session a poll borrows: one request,
// its answer. *Session satisfies it.
type HeldExchanger interface {
	Exchange(ctx context.Context, line string, reply *driver.Reply, timeout time.Duration) (string, error)
}

// snmpCommunity is the engine's credential contract for the snmp transport:
// the input named community (an snmp-community secret) supplies its community
// field. The same naming contract that maps host and port to the dial target.
func (t DriverPollTask) snmpCommunity() (string, bool) {
	c, ok := t.Secrets["community"]["community"]
	return c, ok && c != ""
}

// CollectDriverPoll runs one driver poll: fetch the response over the
// transport, interpret every emit against it. The returned faults are the
// collection-failed stories (a failed fetch, a missing credential, an emit
// that did not locate or type); samples and faults are independent, so a
// payload missing one emit still lands the rest, while a failed fetch lands
// nothing at all.
func (r *Runner) CollectDriverPoll(ctx context.Context, t DriverPollTask) ([]Sample, []error) {
	if t.Fn == nil || t.Fn.Request == nil {
		return nil, []error{fmt.Errorf("collection: driver poll carries no request")}
	}
	if t.Target == "" {
		return nil, []error{fmt.Errorf("collection: driver poll %s/%s: empty target", t.Fn.Driver, t.Fn.Function)}
	}

	var payload driver.Payload
	var proven []Sample
	switch {
	case driver.IsHTTP(t.Transport):
		p, auth, faults := r.fetchHTTPPoll(ctx, t)
		if faults != nil {
			return auth, faults
		}
		payload, proven = p, auth
	case t.Transport == "snmp":
		community, ok := t.snmpCommunity()
		if !ok {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: no community credential was delivered for the snmp fetch", t.Fn.Driver, t.Fn.Function)}
		}
		if r.SNMP == nil {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: no snmp fetcher wired", t.Fn.Driver, t.Fn.Function)}
		}
		if t.Fn.Walks() {
			if r.SNMPWalk == nil {
				return nil, []error{fmt.Errorf("collection: driver poll %s/%s: no snmp walker wired", t.Fn.Driver, t.Fn.Function)}
			}
			var faults []error
			payload, faults = r.fetchSNMPWalk(ctx, t, community)
			if payload.Values == nil && payload.Walked == nil {
				return nil, faults
			}
			if t.Capture != nil {
				t.Capture(payload)
			}
			emitted, more := t.Fn.Interpret(payload, time.Now().UTC())
			out := make([]Sample, 0, len(emitted))
			for _, e := range emitted {
				out = append(out, FromEmitted(e))
			}
			return out, append(faults, more...)
		}
		values, err := r.SNMP.Get(ctx, t.Target, community, t.Fn.Request.Get, t.Timeout)
		if err != nil {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: %w", t.Fn.Driver, t.Fn.Function, err)}
		}
		payload.Values = values
	case t.Transport == "udp":
		if t.Datagram == nil {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: no udp socket is bound for this endpoint", t.Fn.Driver, t.Fn.Function)}
		}
		ans, err := t.Datagram.Exchange(ctx, t.Fn.Request.Line, t.Fn.Request.Reply, t.Timeout, t.Retries)
		if err != nil {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: %w", t.Fn.Driver, t.Fn.Function, err)}
		}
		payload.Text = ans.Line
	case IsLineTransport(t.Transport):
		if t.Session != nil {
			line, reply := t.Fn.Request.Line, t.Fn.Request.Reply
			if driver.IsWebSocket(t.Transport) {
				// A frame: the line, or the JSON body, with a fresh id
				// minted into it when its reply correlates (#1034).
				var err error
				if line, reply, err = t.Fn.Request.Bind(); err != nil {
					return nil, []error{fmt.Errorf("collection: driver poll %s/%s: %w", t.Fn.Driver, t.Fn.Function, err)}
				}
			}
			answer, err := t.Session.Exchange(ctx, line, reply, t.Timeout)
			if err != nil {
				return nil, []error{fmt.Errorf("collection: driver poll %s/%s: %w", t.Fn.Driver, t.Fn.Function, err)}
			}
			// A line reads as text, and a JSON one by jsonpath too.
			payload = driver.LineMessage(answer).Payload()
			break
		}
		if t.SessionOnly || t.Transport != "tcp" {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: no session is held for this endpoint, and its %s line rides only a held session", t.Fn.Driver, t.Fn.Function, t.Transport)}
		}
		if r.Line == nil {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: no line fetcher wired", t.Fn.Driver, t.Fn.Function)}
		}
		answer, err := r.Line.Exchange(ctx, t.Target, t.Fn.Request.Line, t.Timeout)
		if err != nil {
			return nil, []error{fmt.Errorf("collection: driver poll %s/%s: %w", t.Fn.Driver, t.Fn.Function, err)}
		}
		payload.Text = answer
	default:
		return nil, []error{fmt.Errorf("collection: driver poll %s/%s: no fetcher for transport %q", t.Fn.Driver, t.Fn.Function, t.Transport)}
	}

	if t.Capture != nil {
		t.Capture(payload)
	}
	emitted, faults := t.Fn.Interpret(payload, time.Now().UTC())
	out := make([]Sample, 0, len(emitted)+len(proven))
	out = append(out, proven...)
	for _, e := range emitted {
		out = append(out, FromEmitted(e))
	}
	return out, faults
}

// fetchSNMPWalk makes a walk poll's two reads (#2853): the get, when the
// poll declares one, and the walk, run while no other walk of the endpoint
// runs. Each read the fetch could not make is a fault and is left unset in
// the payload (Values, Walked), so the other still lands.
func (r *Runner) fetchSNMPWalk(ctx context.Context, t DriverPollTask, community string) (driver.Payload, []error) {
	name := t.Fn.Driver + "/" + t.Fn.Function
	var p driver.Payload
	var faults []error
	if len(t.Fn.Request.Get) > 0 {
		values, err := r.SNMP.Get(ctx, t.Target, community, t.Fn.Request.Get, t.Timeout)
		if err != nil {
			faults = append(faults, fmt.Errorf("collection: driver poll %s: %w", name, err))
		} else {
			if values == nil {
				values = map[string]string{}
			}
			p.Values = values
		}
	}
	key := t.Endpoint
	if key == "" {
		key = t.Target
	}
	release, err := r.walks.hold(ctx, key)
	if err != nil {
		return p, append(faults, fmt.Errorf("collection: driver poll %s: a walk of the endpoint is still running, and this one waited until %w", name, err))
	}
	defer release()
	walked, err := r.SNMPWalk.Walk(ctx, t.Target, community, *t.Fn.Request.Walk, t.Timeout)
	if err != nil {
		return p, append(faults, fmt.Errorf("collection: driver poll %s: %w", name, err))
	}
	p.Walked = walked
	return p, faults
}

// endpointHolds lets one walk at a time run per endpoint (#2853): a walk
// waits for its endpoint's running walk to finish, or for its own context to
// end. The zero value is ready.
type endpointHolds struct {
	mu   sync.Mutex
	held map[string]chan struct{}
}

// hold waits until key is free and takes it; release frees it.
func (h *endpointHolds) hold(ctx context.Context, key string) (release func(), err error) {
	h.mu.Lock()
	if h.held == nil {
		h.held = map[string]chan struct{}{}
	}
	ch, ok := h.held[key]
	if !ok {
		ch = make(chan struct{}, 1)
		h.held[key] = ch
	}
	h.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fetchHTTPPoll sends an http poll's request with the endpoint's credential
// and judges the answer (#902): the payload a 2xx carries in its request's
// format, the endpoint-authenticated rung a credentialed answer proves
// (decision 7 of #1113), and the fault an answer or a failed request is,
// classified so a refused credential gates (a TerminalError), a request's own
// fault waits its interval (a RequestFault) and a 5xx backs off.
func (r *Runner) fetchHTTPPoll(ctx context.Context, t DriverPollTask) (driver.Payload, []Sample, []error) {
	name := t.Fn.Driver + "/" + t.Fn.Function
	if r.HTTPFetch == nil {
		return driver.Payload{}, nil, []error{fmt.Errorf("collection: driver poll %s: no http fetcher wired", name)}
	}
	cred, err := driver.ResolveHTTPCredential(t.Auth, t.Secrets)
	if err != nil {
		return driver.Payload{}, nil, []error{fmt.Errorf("collection: driver poll %s: %w", name, err)}
	}
	x := HTTPExchange{Target: t.Target, Request: *t.Fn.Request, Credential: cred, Session: t.Auth, Timeout: t.Timeout, State: t.HTTPState}
	if t.Transport == "https" {
		if t.TLS == nil {
			return driver.Payload{}, nil, []error{fmt.Errorf("collection: driver poll %s: no tls trust for the https endpoint", name)}
		}
		x.TLS = t.TLS
	}
	if pg := t.Fn.Request.Paginate; pg != nil {
		return r.fetchPagedPoll(ctx, t, x, pg, name)
	}
	body, _, proven, err := r.fetchHTTPPage(ctx, t, x, name)
	if err != nil {
		return driver.Payload{}, proven, []error{err}
	}
	return driver.HTTPPayload(body, t.Fn.Request), proven, nil
}

// fetchPagedPoll walks a paged list (#2789): every page's request is the
// declared one plus the page's cursor or number, and the records of all
// pages come back as the one answer the function reads. A failed page fails
// the poll with its number and lands nothing.
func (r *Runner) fetchPagedPoll(ctx context.Context, t DriverPollTask, x HTTPExchange, pg *driver.Pagination, name string) (driver.Payload, []Sample, []error) {
	endpoint := fmt.Sprintf("driver poll %s %s %s", name, x.Request.MethodOf(), x.Request.Path)
	var proven []Sample
	merged, err := pg.Walk(endpoint, t.Fn.Records, func(pr driver.PageRequest) (driver.Page, error) {
		px := x
		px.Request.Query = make(map[string]string, len(x.Request.Query)+len(pr.Query))
		for k, v := range x.Request.Query {
			px.Request.Query[k] = v
		}
		for k, v := range pr.Query {
			px.Request.Query[k] = v
		}
		if len(pr.Header) > 0 {
			px.Request.Headers = make(map[string]string, len(x.Request.Headers)+len(pr.Header))
			for k, v := range x.Request.Headers {
				px.Request.Headers[k] = v
			}
			for k, v := range pr.Header {
				px.Request.Headers[k] = v
			}
		}
		body, hdr, samples, err := r.fetchHTTPPage(ctx, t, px, name)
		if proven == nil {
			proven = samples
		}
		return driver.Page{Body: body, Header: hdr}, err
	})
	if err != nil {
		return driver.Payload{}, proven, []error{fmt.Errorf("collection: %w", err)}
	}
	return driver.HTTPPayload(merged, t.Fn.Request), proven, nil
}

// fetchHTTPPage sends one request and judges its answer.
func (r *Runner) fetchHTTPPage(ctx context.Context, t DriverPollTask, x HTTPExchange, name string) ([]byte, map[string]string, []Sample, error) {
	ans, sx, err := r.DoHTTP(ctx, x, t.Secrets)
	if err != nil {
		// A login the component refused proves the credential wrong, as a
		// refused request does.
		var proven []Sample
		if terr, ok := AsTerminal(err); ok && terr.Class == driver.ClassAuth {
			proven = authenticatedSample("no", terr.Error())
		}
		return nil, nil, proven, fmt.Errorf("collection: driver poll %s: %w", name, err)
	}
	judged := JudgeHTTPAnswer(ans, sx)
	var proven []Sample
	if verdict, ok := Authenticated(ans, judged); ok {
		reason := "the component accepted the credential"
		if verdict == "no" {
			reason = judged.Error()
		}
		proven = authenticatedSample(verdict, reason)
	}
	if judged != nil {
		return nil, nil, proven, fmt.Errorf("collection: driver poll %s: %w", name, judged)
	}
	return ans.Body, ans.Header, proven, nil
}

// authenticatedSample is the endpoint-authenticated rung's sample.
func authenticatedSample(verdict, reason string) []Sample {
	return []Sample{{Name: SignalEndpointAuthenticated, Text: verdict, IsText: true, TS: time.Now().UTC(),
		Labels: map[string]string{ReasonLabel: reason}}}
}
